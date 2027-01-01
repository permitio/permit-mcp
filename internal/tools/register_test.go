package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/limits"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

const (
	orgA = "aaaaaaaa-0000-4000-8000-00000000000a"
	// orgASent is orgA as a request to the Permit API has it.
	orgASent = "aaaaaaaa00004000800000000000000a"
	orgB     = "bbbbbbbb-0000-4000-8000-00000000000b"
	secret   = "planted-secret"
)

// lockedBuffer is a buffer that the goroutines of a server share with the test.
type lockedBuffer struct {
	mu   sync.Mutex
	text bytes.Buffer
	// grown is closed by the next write, for those who wait for it.
	grown chan struct{}
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.grown != nil {
		close(b.grown)
		b.grown = nil
	}
	return b.text.Write(p)
}

// next returns a channel that the next write closes.
func (b *lockedBuffer) next() <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.grown == nil {
		b.grown = make(chan struct{})
	}
	return b.grown
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.String()
}

// bench is a server with tools of the test, and a client of it.
type bench struct {
	t        *testing.T
	registry *registry
	server   *mcp.Server
	logs     *lockedBuffer
	// caller is who the next calls come from; nil is nobody.
	caller *oauth.Caller
	// person answers the questions of the server. A client without one cannot ask anybody. The
	// other fields change the client too, so set them before the first call: protocol is the
	// version that it speaks, the latest when it is empty, and capabilities what it says that it
	// can do.
	person       func(*mcp.ElicitParams) (*mcp.ElicitResult, error)
	protocol     string
	capabilities *mcp.ClientCapabilities
	// alter changes the next calls on their way, as a client that does what it likes could.
	alter func(*mcp.CallToolParamsRaw)

	connected *mcp.ClientSession
}

// answersWith returns a person who always gives the same answer.
func answersWith(
	action string, content map[string]any,
) func(*mcp.ElicitParams) (*mcp.ElicitResult, error) {
	return func(*mcp.ElicitParams) (*mcp.ElicitResult, error) {
		return &mcp.ElicitResult{Action: action, Content: content}, nil
	}
}

// agrees is a person who confirms every change.
var agrees = answersWith("accept", map[string]any{"confirm": true})

// newBench returns a bench whose tools reach the Permit API that api stands in for. A person at its
// client confirms every change.
func newBench(t *testing.T, apiKey bool, api http.HandlerFunc) *bench {
	t.Helper()
	if api == nil {
		api = http.NotFound
	}
	backend := httptest.NewTestServer(t, api)
	client, err := permitapi.New("http://api.permit.test", subjects{}, backend.Client())
	if err != nil {
		t.Fatal(err)
	}
	b := &bench{t: t, logs: new(lockedBuffer), caller: member("dana"), person: agrees}
	logger := slog.New(slog.NewJSONHandler(b.logs, nil))
	b.server = mcp.NewServer(&mcp.Implementation{Name: "test"}, nil)
	b.registry = newRegistry(b.server, Deps{
		API: client, APIKey: apiKey, Logger: logger,
		Audit: audit.New(logger, sdktrace.NewTracerProvider()),
	})
	return b
}

// subjects gives each caller their subject for a credential, and the API key its own.
type subjects struct{}

func (subjects) Token(_ context.Context, caller *oauth.Caller) (logging.Secret, error) {
	if caller == nil {
		return logging.NewSecret("api-key"), nil
	}
	return logging.NewSecret(caller.Subject), nil
}

func (subjects) Refused(*oauth.Caller, logging.Secret) bool { return false }

func member(subject string, scopes ...string) *oauth.Caller {
	if scopes == nil {
		scopes = []string{oauth.ScopeRead}
	}
	return &oauth.Caller{
		Issuer: "https://issuer.test", Subject: subject, ClientID: "client-of-" + subject,
		Scopes: scopes, Token: logging.NewSecret(secret), ExpiresAt: time.Now().Add(time.Hour),
	}
}

// tokenInfo is what Protect passes along for a caller.
func tokenInfo(t *testing.T, caller *oauth.Caller) *auth.TokenInfo {
	t.Helper()
	if caller == nil {
		return nil
	}
	return &auth.TokenInfo{Extra: map[string]any{"permit.caller": caller}}
}

// session connects a client, once.
func (b *bench) session() *mcp.ClientSession {
	b.t.Helper()
	if b.connected != nil {
		return b.connected
	}
	b.server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (_ mcp.Result, err error) {
			defer func() {
				if recover() != nil {
					err = errors.New("panicked")
				}
			}()
			if call, ok := req.(*mcp.CallToolRequest); ok {
				if call.Extra == nil {
					call.Extra = &mcp.RequestExtra{}
				}
				if b.alter != nil {
					b.alter(call.Params)
				}
				call.Extra.TokenInfo = tokenInfo(b.t, b.caller)
			}
			return next(ctx, method, req)
		}
	})
	forServer, forClient := mcp.NewInMemoryTransports()
	served, err := b.server.Connect(b.t.Context(), forServer, nil)
	if err != nil {
		b.t.Fatal(err)
	}
	options := &mcp.ClientOptions{Capabilities: b.capabilities}
	if b.person != nil {
		options.ElicitationHandler = func(
			_ context.Context, req *mcp.ElicitRequest,
		) (*mcp.ElicitResult, error) {
			return b.person(req.Params)
		}
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "planted-client"}, options)
	connected, err := client.Connect(b.t.Context(), forClient,
		&mcp.ClientSessionOptions{ProtocolVersion: b.protocol})
	if err != nil {
		b.t.Fatal(err)
	}
	b.t.Cleanup(func() {
		_ = connected.Close()
		_ = served.Wait()
	})
	b.connected = connected
	return connected
}

// call calls a tool and returns its text, and whether it is that of an error.
func (b *bench) call(name string, arguments any) (string, bool) {
	b.t.Helper()
	result, err := b.session().CallTool(b.t.Context(),
		&mcp.CallToolParams{Name: name, Arguments: arguments})
	if err != nil {
		return err.Error(), true
	}
	var text strings.Builder
	for _, content := range result.Content {
		if part, ok := content.(*mcp.TextContent); ok {
			text.WriteString(part.Text)
		}
	}
	return text.String(), result.IsError
}

// records returns the audit records so far.
func (b *bench) records() []map[string]any {
	b.t.Helper()
	var records []map[string]any
	for line := range strings.Lines(b.logs.String()) {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			b.t.Fatal(err)
		}
		if record["msg"] == "tool call" {
			records = append(records, record)
		}
	}
	return records
}

// wantRecords waits until there are n records. A client that gives up does not wait for the call.
func (b *bench) wantRecords(n int) {
	b.t.Helper()
	for {
		written := b.logs.next()
		if len(b.records()) >= n {
			return
		}
		<-written
	}
}

type input struct {
	Organization string `json:"organization,omitempty"`
}

type output struct {
	Text string `json:"text"`
}

// planted returns the definition of a tool that does what run does.
func planted(run func(context.Context, *call, input) (output, error)) definition[input, output] {
	return definition[input, output]{
		name: "planted", title: "A planted tool", description: "It does what a test wants.",
		scope: oauth.ScopeRead, operation: "test.read", tier: catalog.TierRead, idempotent: true,
		targets: func(in input) []string { return []string{in.Organization, "no id"} },
		run:     run,
	}
}

func answers(context.Context, *call, input) (output, error) { return output{Text: "done"}, nil }

func opens(ctx context.Context, c *call, in input) (output, error) {
	session, err := c.open(ctx, in.Organization)
	if err != nil {
		return output{}, err
	}
	return output{Text: session.Organization().Name}, nil
}

// api is a stand-in for the Permit API: every member has a grant in the organizations A and B.
func api(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/v2/members/me":
		_, _ = fmt.Fprintf(w, `{"id": "11111111-0000-4000-8000-000000000001", "is_superuser": false,
			"grants": [{"object_type": "org", "access_level": "admin", "organization_id": %q},
				{"object_type": "org", "access_level": "read", "organization_id": %q}]}`,
			orgA, orgB)
	case "/v2/api-key/scope":
		_, _ = fmt.Fprintf(w, `{"organization_id": %q}`, orgA)
	case "/v2/orgs/active/org":
		//nolint:gosec // G705: a test reads it, not a browser.
		_, _ = fmt.Fprintf(w, `{"id": %q, "key": "k", "name": "n"}`,
			r.Header.Get("X-Permit-Active-Org-Id"))
	default:
		http.NotFound(w, r)
	}
}

// TestEveryToolGoesThroughAdd compares the tools that clients see with those that add registered.
// With an API key a client sees every tool, one that did not go through add too.
func TestEveryToolGoesThroughAdd(t *testing.T) {
	s := mcp.NewServer(&mcp.Implementation{Name: "test"}, nil)
	registered := Register(s, Deps{APIKey: true, Changes: &Changes{}})
	b := &bench{t: t, server: s}
	listed, err := b.session().ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Tools) == 0 || len(listed.Tools) != len(registered) {
		t.Fatalf("%d tools are listed, and %d went through add",
			len(listed.Tools), len(registered))
	}
	for _, tool := range listed.Tools {
		i := slices.IndexFunc(registered, func(info Info) bool { return info.Name == tool.Name })
		if i < 0 {
			t.Fatalf("%s did not go through add", tool.Name)
		}
		info := registered[i]
		if info.Scope == "" || info.Operation == "" || info.Tier == "" {
			t.Errorf("%s is registered as %+v", tool.Name, info)
		}
		if tool.Title == "" || tool.Description == "" || tool.OutputSchema == nil {
			t.Errorf("%s has no title, description or output schema", tool.Name)
		}
		if hints := tool.Annotations; hints == nil || hints.DestructiveHint == nil ||
			hints.ReadOnlyHint != (info.Tier.Scope() == oauth.ScopeRead) {
			t.Errorf("%s of the tier %s has the hints %+v", tool.Name, info.Tier, hints)
		}
	}
}

// TestClientsHearThatAToolDeletes has a tool that does more than read, and an API key, with which
// every tool is listed.
func TestClientsHearThatAToolDeletes(t *testing.T) {
	deletes := planted(answers)
	deletes.scope, deletes.tier, deletes.destructive = oauth.ScopeDelete, catalog.TierDelete, true
	b := newBench(t, true, nil)
	add(b.registry, deletes)
	listed, err := b.session().ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if hints := listed.Tools[0].Annotations; hints.ReadOnlyHint || !*hints.DestructiveHint {
		t.Errorf("the hints are %+v", hints)
	}
}

// TestAResultCanGrow checks that the schema of no result refuses a field that a later version adds.
// A client keeps the schemas that it listed, and may check each result with them.
func TestAResultCanGrow(t *testing.T) {
	s := mcp.NewServer(&mcp.Implementation{Name: "test"}, nil)
	registered := Register(s, Deps{APIKey: true, Changes: &Changes{}})
	listed, err := (&bench{t: t, server: s}).session().ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(registered) == 0 || len(listed.Tools) != len(registered) {
		t.Errorf("%d of %d tools are listed", len(listed.Tools), len(registered))
	}
	for _, tool := range listed.Tools {
		schema, err := json.Marshal(tool.OutputSchema)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(schema), `"additionalProperties":false`) {
			t.Errorf("%s allows no other fields in its result: %s", tool.Name, schema)
		}
	}
}

// TestAResultWithAMapCanGrow has objects that are the values of a map, which no tool returns yet.
func TestAResultWithAMapCanGrow(t *testing.T) {
	schema, err := jsonschema.For[map[string]output](nil)
	if err != nil {
		t.Fatal(err)
	}
	allowMore(schema)
	got, err := json.Marshal(schema)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got), `"additionalProperties":false`) ||
		!strings.Contains(string(got), `"text"`) {
		t.Errorf("the schema is %s", got)
	}
}

func TestAddRefuses(t *testing.T) {
	for name, spoil := range map[string]func(*definition[input, output]){
		"no name":        func(d *definition[input, output]) { d.name = "" },
		"a long name":    func(d *definition[input, output]) { d.name = strings.Repeat("n", 65) },
		"no title":       func(d *definition[input, output]) { d.title = "" },
		"no description": func(d *definition[input, output]) { d.description = "" },
		"no operation":   func(d *definition[input, output]) { d.operation = "" },
		"no targets":     func(d *definition[input, output]) { d.targets = nil },
		"nothing to run": func(d *definition[input, output]) { d.run = nil },
		"no scope":       func(d *definition[input, output]) { d.scope = "" },
		"an unknown one": func(d *definition[input, output]) { d.scope = "openid" },
		"no tier":        func(d *definition[input, output]) { d.tier = "" },
		"a tool that writes with the scope to read": func(d *definition[input, output]) {
			d.tier = catalog.TierDataWrite
		},
		"a tool that reads and destroys": func(d *definition[input, output]) {
			d.destructive = true
		},
		"a tool that deletes and does not destroy": func(d *definition[input, output]) {
			d.tier, d.scope = catalog.TierDelete, oauth.ScopeDelete
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t, false, nil)
			d := planted(answers)
			spoil(&d)
			defer func() {
				if recover() == nil {
					t.Error("the tool was registered")
				}
			}()
			add(b.registry, d)
		})
	}
	t.Run("a name twice", func(t *testing.T) {
		b := newBench(t, false, nil)
		d := planted(answers)
		d.name = strings.Repeat("n", 64) // The longest name is fine once.
		add(b.registry, d)
		defer func() {
			if recover() == nil {
				t.Error("the tool was registered")
			}
		}()
		add(b.registry, d)
	})
}

// deletesInB is a tool that reads, but deletes what is in the organization B.
func deletesInB(
	run func(context.Context, *call, input) (output, error),
) definition[input, output] {
	d := planted(run)
	d.scopeOf = func(in input, _ bool) string {
		if in.Organization == orgB {
			return oauth.ScopeDelete
		}
		return ""
	}
	return d
}

// TestNeeds checks what a call needs and is about by its arguments, which nobody has checked yet.
func TestNeeds(t *testing.T) {
	b := newBench(t, false, nil)
	add(b.registry, deletesInB(answers))
	usual := planted(answers)
	usual.name = "usual"
	add(b.registry, usual)
	for name, tt := range map[string]struct{ arguments, scope, target string }{
		"input that needs more":  {`{"organization":"` + orgB + `"}`, oauth.ScopeDelete, orgB},
		"input that does not":    {`{"organization":"` + orgA + `"}`, oauth.ScopeRead, orgA},
		"no arguments":           {"", oauth.ScopeRead, ""},
		"null":                   {"null", oauth.ScopeRead, ""},
		"another type":           {`{"organization":5}`, oauth.ScopeRead, ""},
		"a list":                 {`["` + orgB + `"]`, oauth.ScopeRead, ""},
		"a name in another case": {`{"Organization":"` + orgB + `"}`, oauth.ScopeRead, ""},
		"a name that is not listed": {
			`{"organization":"` + orgB + `","x":1}`, oauth.ScopeRead, "",
		},
		"broken JSON": {`{"organization":"` + orgB, oauth.ScopeRead, ""},
		// The SDK takes both of these, and the last of two values.
		"a name twice, and text that is cut off": {
			`{"organization":"\ud83d","organization":"` + orgB + `"}`, oauth.ScopeDelete, orgB,
		},
	} {
		t.Run(name, func(t *testing.T) {
			var want []uuid.UUID
			if tt.target != "" {
				want = []uuid.UUID{uuid.MustParse(tt.target)}
			}
			scope, targets := b.registry.byName["planted"].Needs([]byte(tt.arguments), nil)
			if scope != tt.scope || !slices.Equal(targets, want) {
				t.Errorf("got %q and %v, want %q and %v", scope, targets, tt.scope, want)
			}
			scope, targets = b.registry.byName["usual"].Needs([]byte(tt.arguments), nil)
			if scope != oauth.ScopeRead || !slices.Equal(targets, want) {
				t.Errorf("without scopeOf got %q and %v", scope, targets)
			}
		})
	}
}

// TestAPanicOfScopeOfIsLeftToTheHandler checks that a bug in scopeOf does not end the request
// before the guard of the server covers it. The handler then runs into the same bug.
func TestAPanicOfScopeOfIsLeftToTheHandler(t *testing.T) {
	b := newBench(t, false, nil)
	d := planted(answers)
	d.scopeOf = func(input, bool) string { panic(secret) }
	add(b.registry, d)
	if scope, _ := b.registry.byName["planted"].Needs(nil, nil); scope != oauth.ScopeRead {
		t.Errorf("the scope is %q", scope)
	}
	if text, failed := b.call("planted", input{}); !failed || strings.Contains(text, secret) {
		t.Errorf("the answer is %q", text)
	}
	if got := b.records(); len(got) != 1 || got[0]["outcome"] != "failed" {
		t.Errorf("the records are %v", got)
	}
}

// TestTheHandlerChecksTheScopeOfTheInput has no check over HTTP before the call, so the handler is
// the one that refuses it.
func TestTheHandlerChecksTheScopeOfTheInput(t *testing.T) {
	for name, tt := range map[string]struct {
		scopes       []string
		organization string
		missing      string
	}{
		"input that needs more":           {[]string{oauth.ScopeRead}, orgB, oauth.ScopeDelete},
		"input that needs more, granted":  {[]string{oauth.ScopeDelete}, orgB, ""},
		"input that does not":             {[]string{oauth.ScopeRead}, orgA, ""},
		"input that does not, no reading": {[]string{oauth.ScopeDelete}, orgA, oauth.ScopeRead},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t, false, nil)
			var ran []string
			add(b.registry, deletesInB(func(_ context.Context, _ *call, in input) (output, error) {
				ran = append(ran, in.Organization)
				return output{}, nil
			}))
			b.caller = member("dana", tt.scopes...)
			text, failed := b.call("planted", input{tt.organization})
			outcome, runs := "ok", []string{tt.organization}
			if tt.missing != "" {
				outcome, runs = "missing_scope", nil
			}
			if failed != (tt.missing != "") || !strings.Contains(text, tt.missing) ||
				!slices.Equal(ran, runs) {
				t.Errorf(
					"the answer is %q (failed: %v), and the tool ran for %q",
					text,
					failed,
					ran,
				)
			}
			if got := b.records(); len(got) != 1 || got[0]["outcome"] != outcome {
				t.Errorf("the records are %v, want one that is %s", got, outcome)
			}
		})
	}
}

// TestOneRecordPerCall makes calls that end in every way, and checks the one record of each.
func TestOneRecordPerCall(t *testing.T) {
	panics := func(context.Context, *call, input) (output, error) { panic(secret) }
	fails := func(context.Context, *call, input) (output, error) {
		return output{}, errors.New(secret)
	}
	for name, tt := range map[string]struct {
		run       func(context.Context, *call, input) (output, error)
		caller    *oauth.Caller
		tool      string
		arguments any
		outcome   string
		org       string
		targets   []any
		text      string
		known     bool // whether Permit has said who the member is
	}{
		"served": {
			run: opens, arguments: input{orgB}, outcome: "ok", org: orgB, targets: []any{orgB},
			text: `{"text":"n"}`, known: true,
		},
		"a result": {
			run: func(context.Context, *call, input) (output, error) {
				return output{Text: secret}, nil
			},
			outcome: "ok", text: secret,
		},
		"without a scope": {
			run: opens, caller: member("dana", "permit:admin"), outcome: "missing_scope",
			text: "permit:read",
		},
		"another organization": {
			run: opens, arguments: input{"cccccccc-0000-4000-8000-00000000000c"},
			outcome: "refused", targets: []any{"cccccccc-0000-4000-8000-00000000000c"},
			text: "no access to this organization", known: true,
		},
		"no organization": {
			run: opens, outcome: "invalid_input", text: "several organizations", known: true,
		},
		"an organization without its id": {
			run: opens, arguments: input{"key-a"}, outcome: "refused",
			text: "no access to this organization",
		},
		"invalid input": {
			arguments: map[string]any{secret: secret}, outcome: "invalid_input", text: "additional",
		},
		"input of another type": {
			arguments: map[string]any{"organization": 5}, outcome: "invalid_input",
		},
		"an unknown tool": {tool: secret + "\n{}", outcome: "unknown_tool", text: "unknown tool"},
		"a panic":         {run: panics, outcome: "failed", text: "panicked"},
		"a failure":       {run: fails, outcome: "failed", text: "went wrong in this server"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newBench(t, false, api)
				if tt.run == nil {
					tt.run = answers
				}
				add(b.registry, planted(tt.run))
				if tt.caller != nil {
					b.caller = tt.caller
				}
				tool, arguments := "planted", tt.arguments
				if tt.tool != "" {
					tool = tt.tool
				}
				if arguments == nil {
					arguments = input{}
				}
				text, failed := b.call(tool, arguments)
				if !strings.Contains(text, tt.text) || failed != (tt.outcome != "ok") {
					t.Errorf("the answer is %q (failed: %v)", text, failed)
				}
				records := b.records()
				if len(records) != 1 {
					t.Fatalf("%d records, want 1: %s", len(records), b.logs)
				}
				want := map[string]any{
					"organization": tt.org, "member": "dana", "client": "client-of-dana",
					"tool": "planted", "operation": "test.read", "tier": "read",
					"outcome": tt.outcome,
				}
				if tt.tool != "" {
					want["tool"], want["operation"], want["tier"] = "", "", ""
				}
				if want["member_id"] = ""; tt.known {
					want["member_id"] = memberID
				}
				for field, value := range want {
					if records[0][field] != value {
						t.Errorf("%s is %v, want %v", field, records[0][field], value)
					}
				}
				if got := records[0]["target_ids"]; fmt.Sprint(got) != fmt.Sprint(tt.targets) {
					t.Errorf("target_ids is %v, want %v", got, tt.targets)
				}
				if id, ok := records[0]["trace_id"].(string); !ok || len(id) != 32 {
					t.Errorf("trace_id is %v", records[0]["trace_id"])
				}
				if logs := b.logs.String(); strings.Contains(logs, secret) ||
					strings.Contains(logs, "planted-client") {
					t.Errorf("the log has what a client or an error says: %s", logs)
				}
				if tt.outcome == "failed" && strings.Contains(text, secret) {
					t.Errorf("the client sees the error: %s", text)
				}
			})
		})
	}
}

// TestAToolIsCheckedAgainstItsOwnScope has tools that ask for another scope than all others do.
func TestAToolIsCheckedAgainstItsOwnScope(t *testing.T) {
	writes, deletes := planted(answers), planted(answers)
	writes.scope, writes.tier = oauth.ScopeDataWrite, catalog.TierDataWrite
	deletes.scope, deletes.tier, deletes.destructive = oauth.ScopeDelete, catalog.TierDelete, true
	for _, tool := range []definition[input, output]{writes, deletes} {
		for outcome, caller := range map[string]*oauth.Caller{
			"missing_scope": member("dana", oauth.ScopeRead),
			"ok":            member("dana", tool.scope),
		} {
			b := newBench(t, false, api)
			add(b.registry, tool)
			b.caller = caller
			text, failed := b.call("planted", input{})
			if failed != (outcome != "ok") || strings.Contains(text, tool.scope) != failed {
				t.Errorf("with %q the answer is %q", caller.Scopes, text)
			}
			if got := b.records(); len(got) != 1 || got[0]["outcome"] != outcome {
				t.Errorf("with %q the records are %v, want %q", caller.Scopes, got, outcome)
			}
		}
	}
}

// TestAnInvalidResultIsAFailure has a tool whose result does not fit its schema, which the SDK
// finds out after the tool is done.
func TestAnInvalidResultIsAFailure(t *testing.T) {
	b := newBench(t, false, nil)
	add(b.registry, definition[input, map[string]any]{
		name: "planted", title: "t", description: "d", scope: oauth.ScopeRead,
		operation: "test.read", tier: catalog.TierRead,
		targets: func(input) []string { return nil },
		run: func(context.Context, *call, input) (map[string]any, error) {
			return map[string]any{secret: func() {}}, nil
		},
	})
	text, failed := b.call("planted", input{})
	if !failed || !strings.Contains(text, "internal error") || strings.Contains(text, secret) {
		t.Errorf("the answer is %q", text)
	}
	if records := b.records(); len(records) != 1 || records[0]["outcome"] != "failed" {
		t.Errorf("the records are %v", records)
	}
	if logs := b.logs.String(); strings.Contains(logs, secret) ||
		!strings.Contains(logs, `"a tool gave a result that is not valid","tool":"planted"`) {
		t.Errorf("the log is %s", logs)
	}
}

// TestACancelledCall has a client that gives up a call that runs.
func TestACancelledCall(t *testing.T) {
	for want, fail := range map[string]func(context.Context) error{
		"canceled": func(ctx context.Context) error {
			return fmt.Errorf("%w: %w", permitapi.ErrUnavailable, ctx.Err())
		},
		// It would have been refused anyway.
		"limited": func(context.Context) error { return &limitError{"You make", time.Second} },
	} {
		t.Run(want, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := newBench(t, false, nil)
				ctx, giveUp := context.WithCancel(t.Context())
				defer giveUp()
				add(b.registry, planted(
					func(ctx context.Context, _ *call, _ input) (output, error) {
						giveUp()
						<-ctx.Done()
						return output{}, fail(ctx)
					}))
				_, err := b.session().CallTool(ctx, &mcp.CallToolParams{Name: "planted"})
				if !errors.Is(err, context.Canceled) {
					t.Errorf("the error is %v", err)
				}
				synctest.Wait() // The client does not wait for the call to end.
				if records := b.records(); len(records) != 1 || records[0]["outcome"] != want {
					t.Errorf("the records are %v", records)
				}
			})
		})
	}
}

// TestACallHasADeadline has a tool that waits for as long as it may. Its call is to be answered and
// recorded before those who wait for it give up, which many clients and proxies do after a minute.
// The keys for the token can take 5 seconds of that.
func TestACallHasADeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBench(t, false, nil)
		add(b.registry, planted(func(ctx context.Context, _ *call, _ input) (output, error) {
			<-ctx.Done()
			return output{}, fmt.Errorf("%w: %w", permitapi.ErrUnavailable, ctx.Err())
		}))
		begun := time.Now()
		text, failed := b.call("planted", input{})
		if took := time.Since(begun); took < 45*time.Second || took >= 55*time.Second {
			t.Errorf("the call took %s", took)
		}
		// It says nothing about Permit, which may have answered every request.
		if !failed || text != "The call took too long and was given up." {
			t.Errorf("the answer is %q", text)
		}
		if records := b.records(); len(records) != 1 || records[0]["outcome"] != "unavailable" {
			t.Errorf("the records are %v", records)
		}
	})
}

// TestTheModeIsNotGuessed checks that a call without a caller acts with the API key only where the
// configuration says so.
func TestTheModeIsNotGuessed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, apiKey := range []bool{false, true} {
			b := newBench(t, apiKey, api)
			add(b.registry, planted(opens))
			b.caller = nil
			text, failed := b.call("planted", input{})
			if failed == apiKey {
				t.Errorf("with APIKey %v a call without a caller gave %q", apiKey, text)
			}
			want := "refused"
			if apiKey {
				want = "ok"
			}
			if got := b.records(); len(got) != 1 || got[0]["outcome"] != want ||
				got[0]["member"] != "" || got[0]["member_id"] != "" {
				t.Errorf("with APIKey %v the records are %v", apiKey, got)
			}
		}
	})
}

func TestACallerHasALimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBench(t, false, api)
		b.registry.caller = limits.NewShared(
			"caller", limits.Limit{PerMinute: 1, Burst: 2}, nil, b.registry.deps.Logger)
		ran := 0
		add(b.registry, planted(func(context.Context, *call, input) (output, error) {
			ran++
			return output{}, nil
		}))
		b.call("planted", input{})
		// What the SDK refuses counts too.
		b.call("no such tool", input{})
		for _, tool := range []string{"planted", "no such tool"} {
			text, failed := b.call(tool, input{})
			if !failed || !strings.Contains(text, "Try again in 60 seconds") {
				t.Errorf("%s over the limit gave %q", tool, text)
			}
		}
		b.caller = member("eve")
		if text, failed := b.call("planted", input{}); failed {
			t.Errorf("another caller is limited too: %s", text)
		}
		// The same subject at another issuer is another member.
		b.caller = member("dana")
		b.caller.Issuer = "https://other.test"
		if text, failed := b.call("planted", input{}); failed {
			t.Errorf("the member of another issuer is limited too: %s", text)
		}
		if ran != 3 {
			t.Errorf("the tool ran %d times, want 3", ran)
		}
		var outcomes []any
		for _, record := range b.records() {
			outcomes = append(outcomes, record["outcome"])
		}
		if got := fmt.Sprint(outcomes); got != "[ok unknown_tool limited limited ok ok]" {
			t.Errorf("the outcomes are %s", got)
		}
	})
}

// TestAnOrganizationHasALimit checks that an organization has one limit for all its members, that
// it takes nothing from another one, and that a caller without access cannot use it up.
func TestAnOrganizationHasALimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBench(t, false, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") == "Bearer stranger" &&
				r.URL.Path == "/v2/members/me" {
				_, _ = io.WriteString(w, `{"is_superuser": false, "grants": []}`)
				return
			}
			api(w, r)
		})
		b.registry.organization = limits.NewShared(
			"organization", limits.Limit{PerMinute: 1, Burst: 2}, nil, b.registry.deps.Logger)
		add(b.registry, planted(opens))

		b.caller = member("stranger")
		for range 5 {
			if text, failed := b.call("planted", input{orgA}); !failed {
				t.Fatalf("a stranger got %s", text)
			}
		}
		for _, subject := range []string{"dana", "eve"} {
			b.caller = member(subject)
			if text, failed := b.call("planted", input{orgA}); failed {
				t.Errorf("%s got %s", subject, text)
			}
		}
		text, failed := b.call("planted", input{orgA})
		if !failed || !strings.Contains(text, "organization") ||
			!strings.Contains(text, "Try again in 60 seconds") {
			t.Errorf("a call over the limit of the organization gave %q", text)
		}
		records := b.records()
		if last := records[len(records)-1]; last["outcome"] != "limited" ||
			last["organization"] != orgA {
			t.Errorf("the record is %v", last)
		}
		if text, failed := b.call("planted", input{orgB}); failed {
			t.Errorf("another organization is limited too: %s", text)
		}
	})
}

func TestExplain(t *testing.T) {
	const host = "internal-host.example"
	unavailable := fmt.Errorf("%w: dial %s", permitapi.ErrUnavailable, host)
	// The time for the connection is over before it begins, so nothing is sent.
	late := net.Dialer{Deadline: time.Unix(1, 0)}
	_, noConnection := late.DialContext(t.Context(), "tcp", "127.0.0.1:1")
	for name, tt := range map[string]struct {
		err     error
		apiKey  bool
		outcome audit.Outcome
		text    string
	}{
		"no caller":    {oauth.ErrNoCaller, false, audit.Refused, "Sign in"},
		"a new member": {permitapi.ErrSignInFirst, false, audit.Refused, "Permit dashboard"},
		"a revoked token": {
			permitapi.ErrSignInFirst, false, audit.Refused, "sign in to this server again",
		},
		"a superuser":    {permitapi.ErrSuperuser, false, audit.Refused, "superuser can only read"},
		"no credential":  {permitapi.ErrCredentialRefused, false, audit.Refused, "Sign in again"},
		"a refused key":  {permitapi.ErrCredentialRefused, true, audit.Refused, "PERMIT_API_KEY"},
		"none granted":   {permitapi.ErrNoOrganization, false, audit.Refused, "to invite you"},
		"not granted":    {permitapi.ErrOrganizationNotGranted, false, audit.Refused, "whoami"},
		"not active yet": {permitapi.ErrOrganizationNotActive, false, audit.Refused, "in a minute"},
		// It can be the one of the key too, given by its key or name.
		"not of the key": {permitapi.ErrOrganizationNotGranted, true, audit.Refused, "not its id"},
		"several organizations": {
			&permitapi.ChooseOrganizationError{Organizations: []uuid.UUID{uuid.MustParse(orgA)}},
			false, audit.InvalidInput, "organization_id",
		},
		"unavailable": {unavailable, false, audit.Unavailable, "cannot be reached"},
		"too slow": {
			fmt.Errorf("%w: %w", unavailable, context.DeadlineExceeded), false,
			audit.Unavailable, "took too long to answer",
		},
		"no connection in time": {
			fmt.Errorf("%w: %w", unavailable, noConnection), false,
			audit.Unavailable, "cannot be reached",
		},
		"429 with a time": {
			&permitapi.StatusError{Code: 429, RetryAfter: 1500 * time.Millisecond}, false,
			audit.Limited, "Permit API allows no more requests now. Try again in 2 seconds.",
		},
		"429 with a second": {
			&permitapi.StatusError{Code: 429, RetryAfter: time.Second}, false,
			audit.Limited, "Try again in 1 second.",
		},
		"429 without one": {
			&permitapi.StatusError{Code: 429}, false, audit.Limited, "Try again in a minute.",
		},
		"403": {&permitapi.StatusError{Code: 403}, false, audit.Refused, "no access"},
		"403 with a code": {
			&permitapi.StatusError{Code: 403, ErrorCode: "ANOTHER"}, false,
			audit.Refused, "no access",
		},
		"403 of a policy guard": {
			&permitapi.StatusError{Code: 403, ErrorCode: "POLICY_GUARD_PROTECTED"}, false,
			audit.Refused, "policy guard",
		},
		"403 for one of several reasons": {
			&permitapi.StatusError{Code: 403, ErrorCode: "FORBIDDEN_ACCESS"}, false,
			audit.Refused, "Some possible reasons are that you have no access to it, that a" +
				" policy guard protects the object, or that the object is built into Permit.",
		},
		"404": {&permitapi.StatusError{Code: 404}, false, audit.InvalidInput, "ids and keys"},
		"409": {&permitapi.StatusError{Code: 409}, false, audit.Failed, "went wrong"},
		"400": {&permitapi.StatusError{Code: 400}, false, audit.InvalidInput, "input schema"},
		"422": {&permitapi.StatusError{Code: 422}, false, audit.InvalidInput, "input schema"},
		"a segment": {
			permitapi.ErrSegment, false, audit.InvalidInput, "id of the object instead of its key",
		},
		"500":     {&permitapi.StatusError{Code: 500}, false, audit.Unavailable, "Try again"},
		"another": {errors.New(host), false, audit.Failed, "went wrong"},
		"an input": {
			inputError("Say what to look for."), false, audit.InvalidInput, "Say what to look for.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			outcome, text := explain(fmt.Errorf("wrapped %s: %w", host, tt.err), tt.apiKey)
			if outcome != tt.outcome || !strings.Contains(text, tt.text) {
				t.Errorf("got %s, %q", outcome, text)
			}
			if strings.Contains(text, host) {
				t.Errorf("the user sees the text of the error: %q", text)
			}
		})
	}
}

// TestARefusedCredentialNamesTheRemedy checks that a server with an API key tells its user to set
// another key, and one without to sign in.
func TestARefusedCredentialNamesTheRemedy(t *testing.T) {
	for _, apiKey := range []bool{false, true} {
		b := newBench(t, apiKey, nil)
		add(b.registry, planted(func(context.Context, *call, input) (output, error) {
			return output{}, permitapi.ErrCredentialRefused
		}))
		text, _ := b.call("planted", input{})
		if strings.Contains(text, "PERMIT_API_KEY") != apiKey {
			t.Errorf("with an API key (%t) the user sees %q", apiKey, text)
		}
	}
}

// TestTheRecordNamesTheOperation has a tool that runs one of several operations.
func TestTheRecordNamesTheOperation(t *testing.T) {
	b := newBench(t, false, nil)
	add(b.registry, planted(func(_ context.Context, c *call, _ input) (output, error) {
		c.record.Operation = "list_users"
		return output{}, nil
	}))
	b.call("planted", input{})
	if records := b.records(); len(records) != 1 || records[0]["operation"] != "list_users" ||
		records[0]["tool"] != "planted" {
		t.Errorf("the records are %v", records)
	}
}

// TestOperatorsSeeWhy checks that the reason of a failure that a user does not see is logged, with
// the trace of its call.
func TestOperatorsSeeWhy(t *testing.T) {
	const host = "internal-host.example"
	for name, tt := range map[string]struct {
		err error
		// says is in the log and not in the answer.
		says string
	}{
		"unavailable":        {fmt.Errorf("%w: dial "+host, permitapi.ErrUnavailable), host},
		"a refused sign-in":  {fmt.Errorf("%w: "+host, permitapi.ErrCredentialRefused), host},
		"a member with none": {permitapi.ErrSignInFirst, "its audience or issuer is set up wrong"},
		"a status without a meaning": {
			fmt.Errorf("planted: %w", &permitapi.StatusError{Code: 409}),
			`"reason":"the Permit API answered with the status 409"`,
		},
		"a limit of the Permit API": {&permitapi.StatusError{Code: 429}, "the status 429"},
		"a limit of the PDP": {
			fmt.Errorf("planted: %w", &permitapi.PDPError{Status: 429}),
			`"reason":"the PDP gave no decision: it answered with the status 429"`,
		},
		// Its text could hold what the call was about, so the log has only its type.
		"a failure that nobody foresaw": {
			fmt.Errorf("planted: %w", errors.New("planted")), `"reason":"*errors.errorString"`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t, false, nil)
			add(b.registry, planted(func(context.Context, *call, input) (output, error) {
				return output{}, tt.err
			}))
			if text, failed := b.call("planted", input{}); !failed ||
				strings.Contains(text, tt.says) {
				t.Errorf("the user sees %q", text)
			}
			logs := b.logs.String()
			trace, _ := b.records()[0]["trace_id"].(string)
			if !strings.Contains(logs, tt.says) || strings.Count(logs, trace) != 2 {
				t.Errorf("the log is %s", logs)
			}
		})
	}
}

// TestARefusalIsNotForOperators has a call refused for a reason that is up to who made it.
func TestARefusalIsNotForOperators(t *testing.T) {
	for want, err := range map[string]error{
		"no access":      &permitapi.StatusError{Code: http.StatusForbidden},
		"too many calls": &limitError{"You make", time.Second},
	} {
		b := newBench(t, false, nil)
		add(b.registry, planted(func(context.Context, *call, input) (output, error) {
			return output{}, err
		}))
		if text, failed := b.call("planted", input{}); !failed || !strings.Contains(text, want) {
			t.Errorf("the user sees %q, want %q", text, want)
		}
		if logs := b.logs.String(); len(b.records()) != 1 || strings.Count(logs, "\n") != 1 {
			t.Errorf("the log has more than the record of the call: %s", logs)
		}
	}
}
