package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/server"
)

// challenge is the Challenge of the resource server at the public URL.
func challenge(w http.ResponseWriter, caller *oauth.Caller, scope string) {
	resource, err := oauth.New(oauth.Config{
		Resource: publicURL,
		Issuers: []oauth.Issuer{{
			URL: "https://issuer.test", JWKSURL: "https://issuer.test/keys",
			Algorithms: []string{"RS256"}, PermitAudience: "https://api.permit.test",
		}},
	}, new(http.Client), slog.New(slog.DiscardHandler))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	resource.Challenge(w, caller, scope)
}

// challengeFor is the challenge that names the scopes.
func challengeFor(scopes string) string {
	return `Bearer error="insufficient_scope", resource_metadata="http://` + publicHost +
		`/.well-known/oauth-protected-resource/mcp", scope="` + scopes + `"`
}

// signInWith is Protect for a member who granted these scopes. The real one lets nobody through
// without the scope to read.
func signInWith(scopes ...string) func(http.Handler) http.Handler {
	verify := func(context.Context, string, *http.Request) (*auth.TokenInfo, error) {
		return &auth.TokenInfo{Expiration: time.Now().Add(time.Hour), Extra: map[string]any{
			"permit.caller": &oauth.Caller{
				Issuer:   "https://issuer.test",
				Subject:  "dana",
				ClientID: "a-client",
				Scopes:   scopes,
			},
		}}, nil
	}
	return auth.RequireBearerToken(verify, nil)
}

// callOf is a call of a tool.
func callOf(version, tool string) request {
	header := versioned(version)
	if version == latest {
		header.Set("Mcp-Name", tool)
	}
	return request{header: header, body: strings.Replace(call(version), "planted", tool, 1)}
}

// sendOnce sends a request to a server of its own, whose callers protect signs in, and returns the
// answer and the log once the server is done with it.
func sendOnce(
	t *testing.T, protect func(http.Handler) http.Handler, r request,
) (response, *lockedBuffer) {
	t.Helper()
	s, log, logs := audited()
	return sendTo(t, s, log, protect, r), logs
}

// sendTo is sendOnce for the server s, which writes its records to log.
func sendTo(
	t *testing.T, s *server.Server, log *audit.Log, protect func(http.Handler) http.Handler,
	r request,
) response {
	t.Helper()
	h, err := server.NewHTTPServer(s, config(server.HTTPConfig{Audit: log}),
		server.Auth{Protect: protect, Challenge: challenge})
	if err != nil {
		t.Fatal(err)
	}
	listening := httptest.NewServer(h.Handler())
	defer listening.Close() // It waits for the handler, whose last act is the record.
	return send(t, listening.URL, r)
}

// TestEveryToolIsChallenged calls each tool of the server with each scope alone, and with none.
func TestEveryToolIsChallenged(t *testing.T) {
	registered := newWritingServer().Tools
	if len(registered) == 0 {
		t.Fatal("the server has no tools")
	}
	for _, version := range []string{latest, legacy} {
		for _, tool := range registered {
			for _, granted := range []string{
				"", oauth.ScopeRead, oauth.ScopeDataWrite, oauth.ScopePolicyWrite,
				oauth.ScopeDelete, oauth.ScopeAdmin,
			} {
				t.Run(version+" "+tool.Name+" "+granted, func(t *testing.T) {
					t.Parallel()
					res, logs := sendOnce(t, signInWith(granted), callOf(version, tool.Name))
					var records []audit.Tool
					var outcomes []string
					for line := range strings.Lines(logs.String()) {
						var record struct{ Msg, Tool, Operation, Tier, Outcome string }
						if err := json.Unmarshal([]byte(line), &record); err != nil {
							t.Fatal(err)
						}
						if record.Msg == "tool call" {
							records = append(records, audit.Tool{
								Name: record.Tool, Operation: record.Operation, Tier: record.Tier,
							})
							outcomes = append(outcomes, record.Outcome)
						}
					}
					if !slices.Equal(records, []audit.Tool{{
						Name: tool.Name, Operation: tool.Operation, Tier: string(tool.Tier),
					}}) {
						t.Errorf("the records are of %+v", records)
					}
					got := res.header.Values("WWW-Authenticate")
					if granted == tool.Scope {
						if res.status != http.StatusOK || len(got) != 0 ||
							slices.Contains(outcomes, "missing_scope") {
							t.Errorf("with the scope: status %d, challenge %q, %q: %s",
								res.status, got, outcomes, res.body)
						}
						return
					}
					scopes := []string{oauth.ScopeRead}
					for _, scope := range []string{
						oauth.ScopeDataWrite, oauth.ScopePolicyWrite, oauth.ScopeDelete,
						oauth.ScopeAdmin,
					} {
						if scope == tool.Scope || scope == granted {
							scopes = append(scopes, scope)
						}
					}
					if res.status != http.StatusForbidden ||
						!slices.Equal(got, []string{challengeFor(strings.Join(scopes, " "))}) ||
						!slices.Equal(outcomes, []string{"missing_scope"}) ||
						!strings.Contains(res.body, tool.Scope) {
						t.Errorf("without the scope: status %d, challenge %q, %q: %s",
							res.status, got, outcomes, res.body)
					}
				})
			}
		}
	}
}

// TestAPlanIsChallengedForItsOperation plans operations of each tier with a token that only reads,
// and with one that also grants the scope of the operation. This is where a client finds out that
// it can ask for more, as it does not see the tools that it lacks the scope of.
func TestAPlanIsChallengedForItsOperation(t *testing.T) {
	operations, err := catalog.Default()
	if err != nil {
		t.Fatal(err)
	}
	for operation, needs := range map[string]struct {
		scope string
		// asked says that the server makes the change only once a person said yes to its question.
		asked bool
	}{
		"create_user":        {oauth.ScopeDataWrite, false},
		"create_role":        {oauth.ScopePolicyWrite, false},
		"delete_role":        {oauth.ScopeDelete, true},
		"delete_environment": {oauth.ScopeAdmin, true},
	} {
		for client, version := range map[string]string{
			"with forms": latest, "without forms": latest, "that is older": legacy,
			"with forms in _META": latest, // The SDK does not read them there.
		} {
			for _, granted := range [][]string{{oauth.ScopeRead}, {oauth.ScopeRead, needs.scope}} {
				name := operation + " of a client " + client + " " + strings.Join(granted, " ")
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					logs := new(lockedBuffer)
					logger := slog.New(slog.NewJSONHandler(logs, nil))
					deps := writing
					deps.Audit, deps.Catalog = audit.New(logger, nil), operations
					r := callOf(version, "plan_change")
					r.body = strings.Replace(r.body, `{}`, `{"operation":"`+operation+`"}`, 1)
					const shown = `Capabilities":{"elicitation":{"form":{}}}`
					forms := client == "with forms"
					if forms {
						r.body = strings.Replace(r.body, `Capabilities":{}`, shown, 1)
					}
					if client == "with forms in _META" {
						r.body = strings.Replace(r.body, `Capabilities":{}}`, `Capabilities":{}},`+
							`"_META":{"io.modelcontextprotocol/client`+shown+`}`, 1)
					}
					res := sendTo(t, server.New("v9.9.9", deps, logger), deps.Audit,
						signInWith(granted...), r)

					// With the scope the tool runs, and misses what the operation takes. It also
					// does where no scope would let the client apply the plan.
					status, challenges, outcome := http.StatusOK, []string(nil), "invalid_input"
					if len(granted) == 1 && (forms || !needs.asked) {
						status, outcome = http.StatusForbidden, "missing_scope"
						challenges = []string{challengeFor(oauth.ScopeRead + " " + needs.scope)}
					}
					got := res.header.Values("WWW-Authenticate")
					if res.status != status || !slices.Equal(got, challenges) {
						t.Errorf("status %d, challenge %q: %s", res.status, got, res.body)
					}
					if got := outcomes(t, logs, "dana"); !slices.Equal(got, []string{outcome}) {
						t.Errorf("the outcomes are %q, want %q", got, outcome)
					}
				})
			}
		}
	}
}

// changesOff are switches with which every organization is served and nothing can be changed.
type changesOff struct{}

func (changesOff) Changes() bool                               { return false }
func (changesOff) Serves(uuid.UUID) bool                       { return true }
func (changesOff) Blocks(string, uuid.UUID) bool               { return false }
func (changesOff) MayChange(uuid.UUID, string, uuid.UUID) bool { return false }

// TestNoChallengeWhileChangesAreOff has a member who may only read call the tools that change
// something. The client must not ask its user for a scope that no call can use.
func TestNoChallengeWhileChangesAreOff(t *testing.T) {
	for _, version := range []string{latest, legacy} {
		for _, tool := range newWritingServer().Tools {
			if tool.Scope == oauth.ScopeRead {
				continue
			}
			t.Run(version+" "+tool.Name, func(t *testing.T) {
				t.Parallel()
				logs := new(lockedBuffer)
				logger := slog.New(slog.NewJSONHandler(logs, nil))
				deps := writing
				deps.Audit, deps.Switches = audit.New(logger, nil), changesOff{}
				r := callOf(version, tool.Name)
				r.body = strings.Replace(r.body, `{}`,
					`{"operation":"delete_role","arguments":{},"plan_id":"a-plan"}`, 1)
				res := sendTo(t, server.New("v9.9.9", deps, logger), deps.Audit,
					signInWith(oauth.ScopeRead), r)
				if got := res.header.Values("WWW-Authenticate"); res.status != http.StatusOK ||
					len(got) > 0 || !strings.Contains(res.body, "has turned changes off") {
					t.Errorf("status %d, challenge %q: %s", res.status, got, res.body)
				}
				if got := outcomes(t, logs, "dana"); !slices.Equal(got, []string{"refused"}) {
					t.Errorf("the outcomes are %q", got)
				}
			})
		}
	}
}

// blocks are switches with which one member is blocked and nothing is turned off.
type blocks string

func (blocks) Changes() bool                           { return true }
func (blocks) Serves(uuid.UUID) bool                   { return true }
func (b blocks) Blocks(login string, _ uuid.UUID) bool { return login == string(b) }
func (b blocks) MayChange(_ uuid.UUID, login string, id uuid.UUID) bool {
	return !b.Blocks(login, id)
}

// inputFor returns an input that fits the schema of the tool: what it requires, each of its type.
func inputFor(t *testing.T, tool *mcp.Tool) string {
	t.Helper()
	text, err := json.Marshal(tool.InputSchema)
	if err != nil {
		t.Fatal(err)
	}
	var schema jsonschema.Schema
	if err = json.Unmarshal(text, &schema); err != nil {
		t.Fatal(err)
	}
	var sample func(schema *jsonschema.Schema) any
	sample = func(schema *jsonschema.Schema) any {
		kind := schema.Type
		if len(schema.Types) == 2 && schema.Types[0] == "null" { // A list of Go can be null.
			kind = schema.Types[1]
		}
		switch kind {
		case "string":
			return "a"
		case "integer":
			return 1
		case "array":
			return []any{sample(schema.Items)}
		case "object":
			fields := map[string]any{}
			for _, name := range schema.Required {
				fields[name] = sample(schema.Properties[name])
			}
			return fields
		default:
			t.Fatalf("%s: this test has no value of the type %q", tool.Name, kind)
			return nil
		}
	}
	input, err := json.Marshal(sample(&schema))
	if err != nil {
		t.Fatal(err)
	}
	return string(input)
}

// TestABlockedMemberIsRefusedByEveryTool has a member who is blocked call each tool of the server
// with an input that it takes, with every scope and with the one to read alone. Their client must
// not ask them for a scope that no call can use.
func TestABlockedMemberIsRefusedByEveryTool(t *testing.T) {
	const text = "This server is not open to you, and this call did nothing. Do not call it" +
		" again. Tell the person to write to Permit's support at support@permit.io."
	listed, err := connect(t, newKeyServer(), "").ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	inputs := map[string]string{}
	for _, tool := range listed.Tools {
		inputs[tool.Name] = inputFor(t, tool)
	}
	everything := []string{
		oauth.ScopeRead, oauth.ScopeDataWrite, oauth.ScopePolicyWrite, oauth.ScopeDelete,
		oauth.ScopeAdmin,
	}
	for _, version := range []string{latest, legacy} {
		for _, tool := range newWritingServer().Tools {
			for _, granted := range [][]string{everything[:1], everything} {
				t.Run(fmt.Sprint(version, " ", tool.Name, " ", len(granted)), func(t *testing.T) {
					t.Parallel()
					input, known := inputs[tool.Name]
					if !known {
						t.Fatal("a server that acts with an API key does not list the tool")
					}
					logs := new(lockedBuffer)
					logger := slog.New(slog.NewJSONHandler(logs, nil))
					deps := writing
					deps.Audit, deps.Switches = audit.New(logger, nil), blocks("dana")
					r := callOf(version, tool.Name)
					r.body = strings.Replace(r.body, `{}`, input, 1)
					res := sendTo(t, server.New("v9.9.9", deps, logger), deps.Audit,
						signInWith(granted...), r)
					if got := res.header.Values("WWW-Authenticate"); res.status != http.StatusOK ||
						len(got) > 0 || !strings.Contains(res.body, text) {
						t.Errorf("status %d, challenge %q: %s", res.status, got, res.body)
					}
					if got := outcomes(t, logs, "dana"); !slices.Equal(got, []string{"refused"}) {
						t.Errorf("the outcomes are %q", got)
					}
				})
			}
		}
	}
}

// TestWhichRequestsAreChallenged sends requests of a member who granted no scope. The tool is the
// one that the body names, by the same names of fields that the SDK reads.
func TestWhichRequestsAreChallenged(t *testing.T) {
	const missing = "missing_scope"
	header := func(r *request, name, value string) { r.header.Set(name, value) }
	replace := func(r *request, old, text string) {
		r.body = strings.Replace(r.body, old, text, 1)
	}
	for name, tt := range map[string]struct {
		change     func(*request)
		protect    func(http.Handler) http.Handler
		challenged bool
		code       int64
		want       []string
	}{
		"a call": {func(*request) {}, nil, true, 0, []string{missing}},
		"the name in Base64": {
			func(r *request) { header(r, "Mcp-Name", base64Name("whoami")) },
			nil, true, 0,
			[]string{missing},
		},
		"a call that asks for its progress": {
			func(r *request) {
				if strings.Contains(r.body, `"_meta":{`) {
					replace(r, `"_meta":{`, `"_meta":{"progressToken":"p",`)
				} else {
					replace(r, `{}`, `{},"_meta":{"progressToken":"p"}`)
				}
			},
			nil, true, 0,
			[]string{missing},
		},
		"no arguments": {
			func(r *request) { replace(r, `,"arguments":{}`, "") }, nil, true, 0, []string{missing},
		},
		"input that the tool does not take": {
			func(r *request) { replace(r, `{}`, `{"planted":1}`) }, nil, true, 0, []string{missing},
		},
		"a header that names another tool": {
			func(r *request) { header(r, "Mcp-Name", "planted") },
			nil, false, mcp.CodeHeaderMismatch,
			[]string{"invalid_input"},
		},
		"a header that names another tool in Base64": {
			func(r *request) { header(r, "Mcp-Name", base64Name("planted")) },
			nil, false, mcp.CodeHeaderMismatch,
			[]string{"invalid_input"},
		},
		"a header that names a tool, and a body that does not": {
			func(r *request) { header(r, "Mcp-Name", "whoami"); replace(r, "whoami", "planted") },
			nil, false, mcp.CodeHeaderMismatch,
			[]string{"invalid_input"},
		},
		"a header with another method": {
			func(r *request) { header(r, "Mcp-Method", "tools/list") },
			nil, false, mcp.CodeHeaderMismatch,
			[]string{"invalid_input"},
		},
		"another tool as Name": {
			func(r *request) { replace(r, `"name":"whoami"`, `"name":"whoami","Name":"planted"`) },
			nil, true, 0,
			[]string{missing},
		},
		"another tool as Name, in front": {
			func(r *request) { replace(r, `"name":"whoami"`, `"Name":"planted","name":"whoami"`) },
			nil, true, 0,
			[]string{missing},
		},
		"the tool as Name only": {
			func(r *request) {
				r.header.Del("Mcp-Name")
				if r.header.Get("Mcp-Protocol-Version") == latest {
					header(r, "Mcp-Name", "planted")
				}
				replace(r, `"name":"whoami"`, `"Name":"whoami","name":"planted"`)
			},
			nil, false, jsonrpc.CodeInvalidParams,
			[]string{"unknown_tool"},
		},
		// The SDK takes the last of two names, and text that is cut off.
		"two names": {
			func(r *request) { replace(r, `"name":"whoami"`, `"name":"planted","name":"whoami"`) },
			nil, true, 0,
			[]string{missing},
		},
		"text that is cut off": {
			func(r *request) { replace(r, `{}`, `{"organization_id":"\ud83d"}`) },
			nil, true, 0,
			[]string{missing},
		},
		"an unknown tool": {
			func(r *request) {
				replace(r, "whoami", "planted")
				if r.header.Get("Mcp-Name") != "" {
					header(r, "Mcp-Name", "planted")
				}
			},
			nil, false, jsonrpc.CodeInvalidParams,
			[]string{"unknown_tool"},
		},
		"no id": {
			func(r *request) { replace(r, `"id":1,`, "") },
			nil, false, 0,
			[]string{"invalid_input"},
		},
		"a batch": {
			func(r *request) { r.body = "[" + r.body + "]" },
			nil, false, jsonrpc.CodeInvalidRequest, nil,
		},
		"a call and more": {
			func(r *request) { r.body += "more" },
			nil, false, jsonrpc.CodeParseError,
			[]string{"invalid_input"},
		},
		"a version that is not served": {
			func(r *request) { header(r, "Mcp-Protocol-Version", "2025-06-18") },
			nil, false, mcp.CodeUnsupportedProtocolVersion,
			[]string{"invalid_input"},
		},
		"another method": {
			func(r *request) {
				replace(r, "tools/call", "tools/list")
				if r.header.Get("Mcp-Method") != "" {
					header(r, "Mcp-Method", "tools/list")
				}
			},
			nil, false, 0, nil,
		},
		"nobody signed in": {func(*request) {}, protect, false, 0, []string{"refused"}},
	} {
		for _, version := range []string{latest, legacy} {
			t.Run(version+" "+name, func(t *testing.T) {
				t.Parallel()
				r, member, signedIn := callOf(version, "whoami"), "dana", tt.protect
				if signedIn == nil {
					signedIn = signInWith()
				} else {
					member = ""
				}
				tt.change(&r)
				res, logs := sendOnce(t, signedIn, r)
				var challenges []string
				if tt.challenged {
					challenges = []string{challengeFor(oauth.ScopeRead)}
				}
				got := res.header.Values("WWW-Authenticate")
				if (res.status == http.StatusForbidden) != tt.challenged ||
					!slices.Equal(got, challenges) || parse(res).code() != tt.code {
					t.Errorf("status %d, challenge %q: %s", res.status, got, res.body)
				}
				if got := outcomes(t, logs, member); !slices.Equal(got, tt.want) {
					t.Errorf("the outcomes are %q, want %q", got, tt.want)
				}
			})
		}
	}
}

// TestAChallengedCallNamesItsTargets checks that the record of a call that is challenged says what
// it was about, as that of any other call.
func TestAChallengedCallNamesItsTargets(t *testing.T) {
	const target = "11111111-0000-4000-8000-000000000001"
	r := callOf(legacy, "whoami")
	r.body = strings.Replace(r.body, `{}`, `{"organization_id":"`+target+`"}`, 1)
	res, logs := sendOnce(t, signInWith(), r)
	if res.status != http.StatusForbidden ||
		!strings.Contains(logs.String(), `"target_ids":["`+target+`"]`) {
		t.Errorf("status %d: %s", res.status, logs)
	}
}
