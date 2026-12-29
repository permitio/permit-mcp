package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/credentials/httpcall"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

const serverKey = "permit_key_FAKE_server"

// sent is a request that the PDP got.
type sent struct {
	path, key, body string
}

// decisions is a server with the decision tools, a Permit API that gives the keys of the
// environments of the project shop, and a PDP.
type decisions struct {
	*bench

	spans *tracetest.SpanRecorder
	pdp   *httptest.Server

	mu sync.Mutex
	// keyStatus is what the Permit API answers to a request for a key. It gives no answer when it
	// is 0.
	keyStatus int
	// keyOf is the key that the Permit API gives to a member for an environment.
	keyOf func(member, environment string) string
	// decide answers a question. When it is nil everything is allowed.
	decide func(sent) (status int, header http.Header, body string)
	// fetched are the requests for a key or an environment, and asked those that the PDP got.
	fetched []string
	asked   []sent
	// requests are all that the Permit API got.
	requests int
}

// serverSource has a credential for each caller and a key for the server.
type serverSource struct{ subjects }

func (s serverSource) Token(
	ctx context.Context, caller *oauth.Caller,
) (logging.Secret, error) {
	if caller == nil {
		return logging.NewSecret(serverKey), nil
	}
	return s.subjects.Token(ctx, caller)
}

// newDecisions returns a server whose stand-ins are in memory, so that a test can run it in a
// synctest bubble.
func newDecisions(t *testing.T, apiKey bool) *decisions {
	t.Helper()
	d := &decisions{
		bench: newBench(t, apiKey, nil), spans: tracetest.NewSpanRecorder(),
		keyStatus: http.StatusOK,
		keyOf:     func(_, environment string) string { return "permit_key_FAKE_" + environment },
	}
	if apiKey {
		d.caller = nil
	}
	permit := httptest.NewTestServer(t, http.HandlerFunc(d.servePermit))
	d.pdp = httptest.NewTestServer(t, http.HandlerFunc(d.servePDP))

	client, err := permitapi.New("http://api.permit.test", serverSource{}, permit.Client())
	if err != nil {
		t.Fatal(err)
	}
	pdp, err := permitapi.NewPDP("http://pdp.permit.test", d.pdp.Client())
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewJSONHandler(d.logs, nil))
	d.registry.deps.API, d.registry.deps.PDP = client, pdp
	d.registry.deps.Audit = audit.New(logger,
		sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(d.spans)))
	add(d.registry, checkTool())
	add(d.registry, checkBulkTool())
	add(d.registry, whoCanTool())
	add(d.registry, whatCanTool())
	return d
}

func (d *decisions) servePermit(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.requests++
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	path := strings.Split(strings.TrimPrefix(r.URL.Path, "/v2/"), "/")
	switch {
	case r.URL.Path == "/v2/members/me":
		_, _ = io.WriteString(w, meWith(grantOf("org", "write", orgA, "", "")))
	case r.URL.Path == "/v2/api-key/scope":
		_, _ = fmt.Fprintf(w, `{"organization_id": %q, "project_id": %q, "environment_id": %q}`,
			orgA, projectA, envA)
	case r.URL.Path == "/v2/orgs/active/org":
		//nolint:gosec // G705: a test reads it, not a browser.
		_, _ = fmt.Fprintf(w, `{"id": %q}`, r.Header.Get("X-Permit-Active-Org-Id"))
	case path[0] == "projects" && len(path) == 4:
		d.fetched = append(d.fetched, token+" "+r.URL.Path)
		_, _ = fmt.Fprintf(w, `{"id": %q, "project_id": %q, "organization_id": %q}`,
			envA, projectA, orgA)
	case path[0] == "api-key" && len(path) == 3:
		d.fetched = append(d.fetched, token+" "+r.URL.Path)
		if d.keyStatus == 0 { // It does not answer at all, until the client gives up.
			d.mu.Unlock()
			<-r.Context().Done()
			d.mu.Lock()
			return
		}
		if d.keyStatus != http.StatusOK {
			http.Error(w, "planted", d.keyStatus)
			return
		}
		_, _ = fmt.Fprintf(w, `{"organization_id": %q, "secret": %q}`,
			orgA, d.keyOf(token, path[2]))
	default:
		http.NotFound(w, r)
	}
}

// besides is what the PDP says besides what a tool may show.
const besides = `"debug": {"key": "permit_key_FAKE_planted"}, "query": {"x": "planted"}`

// allowAll answers each question with an allow.
func allowAll(got sent) (int, http.Header, string) {
	allow := `{"allow": true, ` + besides + `}`
	switch got.path {
	case "/allowed":
		return http.StatusOK, nil, allow
	case "/allowed/bulk":
		var queries []any
		_ = json.Unmarshal([]byte(got.body), &queries)
		list := strings.Repeat(allow+",", len(queries))
		return http.StatusOK, nil, `{"allow": [` + strings.TrimSuffix(list, ",") + `]}`
	case "/authorized_users":
		return http.StatusOK, nil, `{` + besides + `, "users": {"asked-user": [{` + besides +
			`, "role": "viewer", "resource": "asked-doc:asked-1"}]}}`
	}
	return http.StatusOK, nil, `{"__tenant:asked-tenant": {` + besides + `,
		"tenant": {"key": "asked-tenant", "attributes": {"x": "planted"}},
		"permissions": ["asked-doc:asked-read"], "roles": ["viewer"]}}`
}

func (d *decisions) servePDP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	got := sent{
		r.URL.Path, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "),
		string(body),
	}
	d.mu.Lock()
	d.asked = append(d.asked, got)
	decide := d.decide
	d.mu.Unlock()
	if decide == nil {
		decide = allowAll
	}
	status, header, answer := decide(got)
	if status == 0 { // It does not answer at all, until the client gives up.
		<-r.Context().Done()
		return
	}
	maps.Copy(w.Header(), header)
	w.WriteHeader(status)
	_, _ = io.WriteString(w, answer)
}

func (d *decisions) answer(body string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.decide = func(sent) (int, http.Header, string) { return http.StatusOK, nil, body }
}

// use calls a tool. It returns the result of a success, or the text of an error, and checks that
// nothing shows what it should not.
func (d *decisions) use(name string, arguments any) (result map[string]any, text string) {
	d.t.Helper()
	got, err := d.session().CallTool(d.t.Context(),
		&mcp.CallToolParams{Name: name, Arguments: arguments})
	if err != nil {
		d.t.Fatal(err)
	}
	var content strings.Builder
	for _, one := range got.Content {
		if part, ok := one.(*mcp.TextContent); ok {
			content.WriteString(part.Text)
		}
	}
	text = content.String()
	structured, err := json.Marshal(got.StructuredContent)
	if err != nil {
		d.t.Fatal(err)
	}
	d.quiet(text + string(structured))
	if got.IsError {
		if got.StructuredContent != nil || strings.Contains(text, `"allowed"`) {
			d.t.Errorf("a failure of %s has a result: %s %s", name, text, structured)
		}
		return nil, text
	}
	if err := json.Unmarshal(structured, &result); err != nil {
		d.t.Fatal(err)
	}
	return result, text
}

// quiet checks that neither the answer of a call, the log nor a span has a key or anything that
// the PDP says besides its answer.
func (d *decisions) quiet(answer string) {
	d.t.Helper()
	var spans strings.Builder
	for _, span := range d.spans.Ended() {
		_, _ = fmt.Fprint(&spans, span.Name(), span.Attributes(), span.Events(), span.Status())
	}
	for where, text := range map[string]string{
		"the answer": answer, "the log": d.logs.String(), "a span": spans.String(),
	} {
		for _, secret := range []string{"permit_key_FAKE", "planted"} {
			if strings.Contains(text, secret) {
				d.t.Errorf("%s has %q: %s", where, secret, text)
			}
		}
	}
}

func (d *decisions) sent() []sent {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.asked)
}

// count returns how many requests the Permit API and the PDP got.
func (d *decisions) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.requests + len(d.asked)
}

func (d *decisions) outcome() any {
	d.t.Helper()
	records := d.records()
	return records[len(records)-1]["outcome"]
}

// in returns the input of a call about the environment prod of the project shop, with fields.
func in(fields map[string]any) map[string]any {
	input := map[string]any{"project": "shop", "environment": "prod"}
	maps.Copy(input, fields)
	return input
}

func aQuestion() map[string]any {
	return map[string]any{
		"user": "asked-user", "action": "asked-read", "resource_type": "asked-doc",
		"resource_key": "asked-1", "tenant": "asked-tenant",
	}
}

const (
	questionJSON = `"user": "asked-user", "action": "asked-read", "resource_type": "asked-doc",
		"resource_key": "asked-1", "tenant": "asked-tenant"`
	queryJSON = `{"user": {"key": "asked-user"}, "action": "asked-read",
		"resource": {"type": "asked-doc", "key": "asked-1", "tenant": "asked-tenant"}}`
)

// decisionTools are the tools with an input that each of them serves.
func decisionTools() map[string]map[string]any {
	return map[string]map[string]any{
		"check":      in(aQuestion()),
		"check_bulk": in(map[string]any{"questions": []any{aQuestion()}}),
		"who_can": in(map[string]any{
			"action": "asked-read", "resource_type": "asked-doc", "resource_key": "asked-1",
			"tenant": "asked-tenant",
		}),
		"what_can": in(map[string]any{"user": "asked-user"}),
	}
}

func sameJSON(t *testing.T, got, want string) {
	t.Helper()
	var a, b any
	if err := json.Unmarshal([]byte(got), &a); err != nil {
		t.Fatalf("%v: %s", err, got)
	}
	if err := json.Unmarshal([]byte(want), &b); err != nil {
		t.Fatalf("%v: %s", err, want)
	}
	if !reflect.DeepEqual(a, b) {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestDecisionTools(t *testing.T) {
	for name, tt := range map[string]struct{ operation, path, query, result string }{
		"check": {
			"decision.check", "/allowed", queryJSON,
			`{"allowed": true, ` + questionJSON + `, "note": ` + quoted(noteCloudPDP) + `}`,
		},
		"check_bulk": {
			"decision.check_bulk", "/allowed/bulk", "[" + queryJSON + "]",
			`{"answers": [{"allowed": true, ` + questionJSON + `}],
				"note": ` + quoted(noteCloudPDP) + `}`,
		},
		"who_can": {
			"decision.who_can", "/authorized_users",
			`{"action": "asked-read",
				"resource": {"type": "asked-doc", "key": "asked-1", "tenant": "asked-tenant"}}`,
			`{"action": "asked-read", "resource_type": "asked-doc", "resource_key": "asked-1",
				"tenant": "asked-tenant", "total_users": 1, "cut": false,
				"users": [{"user": "asked-user",
					"granted_by": [{"role": "viewer", "resource": "asked-doc:asked-1"}]}],
				"note": ` + quoted(noteLeftOut) + `}`,
		},
		"what_can": {
			"decision.what_can", "/user-permissions", `{"user": {"key": "asked-user"}}`,
			`{"user": "asked-user", "total_objects": 1, "cut": false,
				"objects": [{"object": "__tenant:asked-tenant", "tenant": "asked-tenant",
					"permissions": ["asked-doc:asked-read"], "roles": ["viewer"]}],
				"note": ` + quoted(noteLeftOut) + `}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			modes := map[string]bool{"a member": false, "the key of the server": true}
			for mode, apiKey := range modes {
				d := newDecisions(t, apiKey)
				result, text := d.use(name, decisionTools()[name])
				if result == nil {
					t.Fatalf("%s: %s", mode, text)
				}
				encoded, _ := json.Marshal(result)
				sameJSON(t, string(encoded), tt.result)
				asked := d.sent()
				if len(asked) != 1 || asked[0].path != tt.path {
					t.Fatalf("%s: the PDP got %+v", mode, asked)
				}
				sameJSON(t, asked[0].body, tt.query)
				key, fetched := "permit_key_FAKE_prod", []string{"dana /v2/api-key/shop/prod"}
				if apiKey {
					// Which environment the slugs are is all that is asked, and no key.
					key, fetched = serverKey, []string{serverKey + " /v2/projects/shop/envs/prod"}
				}
				if asked[0].key != key || !slices.Equal(d.fetched, fetched) {
					t.Errorf("%s: the PDP got the key %q after %q", mode, asked[0].key, d.fetched)
				}
				record := d.records()[0]
				if record["operation"] != tt.operation || record["outcome"] != "ok" ||
					record["organization"] != orgA || record["tier"] != "decide" {
					t.Errorf("%s: the record is %v", mode, record)
				}
				if strings.Contains(d.logs.String(), "asked-") {
					t.Errorf("%s: the log has what was asked: %s", mode, d.logs)
				}
			}
		})
	}
}

func quoted(text string) string {
	encoded, _ := json.Marshal(text)
	return string(encoded)
}

// TestTheServerKeyWithIds has ids, which the server compares without asking.
func TestTheServerKeyWithIds(t *testing.T) {
	d := newDecisions(t, true)
	input := decisionTools()["check"]
	input["project"], input["environment"], input["organization_id"] = projectA, envA, orgA
	if result, text := d.use("check", input); result == nil {
		t.Fatal(text)
	}
	if asked := d.sent(); len(d.fetched) != 0 || asked[0].key != serverKey {
		t.Errorf("the PDP got %q after %q", asked[0].key, d.fetched)
	}
	want := fmt.Sprint([]any{orgA, projectA, envA})
	if got := d.records()[0]["target_ids"]; fmt.Sprint(got) != want {
		t.Errorf("target_ids is %v, want %s", got, want)
	}
}

func TestCheckDenied(t *testing.T) {
	d := newDecisions(t, false)
	d.answer(`{"allow": false}`)
	result, _ := d.use("check", decisionTools()["check"])
	expect(t, result, map[string]string{
		"allowed": `false`, "note": quoted(noteCloudPDP + " " + noteDenied),
	})
	if d.outcome() != "ok" {
		t.Errorf("a denial has the outcome %v", d.outcome())
	}
}

// TestNoResourceKey asks about a type. Roles on single resources do not count then, which a denial
// and a list have to say.
func TestNoResourceKey(t *testing.T) {
	aboutType := aQuestion()
	delete(aboutType, "resource_key")
	for name, tt := range map[string]struct {
		tool, answer string
		fields       map[string]any
		note         string
	}{
		"an allow": {"check", `{"allow": true}`, aboutType, noteCloudPDP},
		"a denial": {
			"check", `{"allow": false}`, aboutType,
			noteCloudPDP + " " + noteDenied + " " + noteNoKey,
		},
		"a denial with a key beside an allow without": {
			"check_bulk", `{"allow": [{"allow": false}, {"allow": true}]}`,
			map[string]any{"questions": []any{aQuestion(), aboutType}},
			noteCloudPDP + " " + noteDenied,
		},
		"a list": {
			"who_can", `{"users": {"u": []}}`,
			map[string]any{"action": "read", "resource_type": "doc", "tenant": "default"},
			noteLeftOut + " " + noteNoKey,
		},
	} {
		d := newDecisions(t, false)
		d.answer(tt.answer)
		result, text := d.use(tt.tool, in(tt.fields))
		if result == nil {
			t.Fatalf("%s: %s", name, text)
		}
		expect(t, result, map[string]string{"note": quoted(tt.note)})
	}
}

// TestCheckBulk has as many questions as fit, of which some are denied.
func TestCheckBulk(t *testing.T) {
	for _, count := range []int{1, maxQuestions} {
		for name, denies := range map[string]func(int) bool{
			"all allowed": func(int) bool { return false },
			"some denied": func(i int) bool { return i%3 == 0 },
		} {
			d := newDecisions(t, false)
			var questions []any
			var answers, want []string
			denied := false
			for i := range count {
				question := aQuestion()
				question["user"] = fmt.Sprintf("asked-%03d", i)
				delete(question, "resource_key")
				questions = append(questions, question)
				answers = append(answers, fmt.Sprintf(`{"allow": %t}`, !denies(i)))
				want = append(want, fmt.Sprintf(`{"allowed": %t, "user": "asked-%03d",
					"action": "asked-read", "resource_type": "asked-doc",
					"tenant": "asked-tenant"}`, !denies(i), i))
				denied = denied || denies(i)
			}
			d.answer(`{"allow": [` + strings.Join(answers, ",") + `]}`)
			result, text := d.use("check_bulk", in(map[string]any{"questions": questions}))
			if result == nil {
				t.Fatal(text)
			}
			note := noteCloudPDP
			if denied {
				note += " " + noteDenied + " " + noteNoKey
			}
			expect(t, result, map[string]string{
				"answers": "[" + strings.Join(want, ",") + "]", "note": quoted(note),
			})
			var queries []struct{ User struct{ Key string } }
			if err := json.Unmarshal([]byte(d.sent()[0].body), &queries); err != nil {
				t.Fatal(err)
			}
			if len(queries) != count || queries[count-1].User.Key !=
				fmt.Sprintf("asked-%03d", count-1) {
				t.Errorf("%s: the PDP got %d questions", name, len(queries))
			}
		}
	}
}

// TestDecisionInput has input that no request is made for.
func TestDecisionInput(t *testing.T) {
	type input struct {
		tool      string
		arguments map[string]any
		want      string
	}
	inputs := map[string]input{}
	required := map[string][]string{
		"check":      {"project", "environment", "user", "action", "resource_type", "tenant"},
		"check_bulk": {"project", "environment", "questions"},
		"who_can":    {"project", "environment", "action", "resource_type", "tenant"},
		"what_can":   {"project", "environment", "user"},
	}
	for tool, fields := range required {
		for _, field := range fields {
			missing, empty := decisionTools()[tool], decisionTools()[tool]
			delete(missing, field)
			empty[field] = ""
			if field == "questions" {
				empty[field] = []any{}
			}
			inputs[tool+" without "+field] = input{tool, missing, field}
			inputs[tool+" with an empty "+field] = input{tool, empty, field}
		}
	}
	for _, field := range []string{"user", "action", "resource_type", "tenant"} {
		missing, empty := aQuestion(), aQuestion()
		delete(missing, field)
		empty[field] = ""
		inputs["a question without "+field] = input{
			"check_bulk", in(map[string]any{"questions": []any{aQuestion(), missing}}), field,
		}
		inputs["a question with an empty "+field] = input{
			"check_bulk", in(map[string]any{"questions": []any{aQuestion(), empty}}),
			"questions[1]." + field,
		}
	}
	for field, what := range map[string]string{
		"project": "a project", "environment": "an environment",
	} {
		for _, value := range []string{".", "..", "asked/other", "/"} {
			for tool := range required {
				arguments := decisionTools()[tool]
				arguments[field] = value
				inputs[tool+" with the "+field+" "+value] = input{
					tool, arguments, field + " has to be the id or the key of " + what +
						", as whoami shows them",
				}
			}
		}
	}
	// This is how other tools show a resource.
	const typed, alone = "asked-doc:asked-1", "resource_key has to be the key alone"
	for _, tool := range []string{"check", "who_can"} {
		arguments := decisionTools()[tool]
		arguments["resource_key"] = typed
		inputs[tool+" with a type in resource_key"] = input{tool, arguments, alone}
	}
	question := aQuestion()
	question["resource_key"] = typed
	inputs["a question with a type in resource_key"] = input{
		"check_bulk", in(map[string]any{"questions": []any{aQuestion(), question}}),
		"questions[1]." + alone,
	}
	many := slices.Repeat([]any{aQuestion()}, maxQuestions+1)
	inputs["101 questions"] = input{
		"check_bulk", in(map[string]any{"questions": many}), "questions has to hold 1 to 100",
	}
	inputs["null questions"] = input{
		"check_bulk", in(map[string]any{"questions": nil}), "questions has to hold 1 to 100",
	}
	inputs["an empty tenant of what_can"] = input{
		"what_can", in(map[string]any{"user": "u", "tenants": []any{"default", ""}}), "tenants",
	}
	for name, tt := range inputs {
		t.Run(name, func(t *testing.T) {
			d := newDecisions(t, false)
			result, text := d.use(tt.tool, tt.arguments)
			if result != nil || !strings.Contains(text, tt.want) {
				t.Errorf("got %q, want %q", text, tt.want)
			}
			if strings.Contains(text, "asked/other") {
				t.Errorf("the text repeats the value: %q", text)
			}
			if d.outcome() != "invalid_input" || d.count() != 0 {
				t.Errorf("the outcome is %v after %d requests", d.outcome(), d.count())
			}
		})
	}
}

// TestNoDecision has a PDP that gives none, which no tool may show as a denial. It runs on the
// clock of synctest, which jumps to the deadline when the PDP is slow.
func TestNoDecision(t *testing.T) {
	const unknown = "nothing is known"
	status := func(code int, header http.Header) func(sent) (int, http.Header, string) {
		return func(sent) (int, http.Header, string) {
			return code, header, `{"allow": false, ` + besides + `}`
		}
	}
	body := func(text string) func(sent) (int, http.Header, string) {
		return func(sent) (int, http.Header, string) { return http.StatusOK, nil, text }
	}
	type failure struct {
		decide  func(sent) (int, http.Header, string)
		outcome string
		text    string
	}
	failures := map[string]failure{
		"down":      {nil, "unavailable", unknown},
		"slow":      {status(0, nil), "unavailable", unknown},
		"malformed": {body(`{"allow": fal planted`), "unavailable", unknown},
		"another":   {body(`{"detail": "planted"}`), "unavailable", unknown},
		"a redirect": {
			status(302, http.Header{"Location": {"/planted"}}), "unavailable", unknown,
		},
		"401": {status(401, nil), "unavailable", "only the key that it was started with"},
		"403": {status(403, nil), "unavailable", "only the key that it was started with"},
		"429 with a time": {
			status(429, http.Header{"Retry-After": {"7"}}), "limited", "Try again in 7 seconds",
		},
		"429 without one": {status(429, nil), "limited", "Try again in a minute"},
		"500":             {status(500, nil), "unavailable", unknown},
		"too long":        {body(strings.Repeat(" ", 4<<20+1)), "invalid_input", "too long"},
	}
	for name, tt := range failures {
		for tool, arguments := range decisionTools() {
			t.Run(tool+"/"+name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					d := newDecisions(t, false)
					d.decide = tt.decide
					if name == "down" {
						// A connection in memory would wait. The loopback interface refuses it.
						gone := httptest.NewServer(nil)
						gone.Close()
						pdp, err := permitapi.NewPDP(gone.URL, gone.Client())
						if err != nil {
							t.Fatal(err)
						}
						d.registry.deps.PDP = pdp
					}
					begun := time.Now()
					result, text := d.use(tool, arguments)
					if took := time.Since(begun); name == "down" && took != 0 {
						t.Errorf("the PDP refused no connection: the call took %s", took)
					}
					if result != nil || !strings.Contains(text, tt.text) ||
						strings.Count(text, "this is not a denial") != 1 {
						t.Errorf("got %q, %v", text, result)
					}
					if d.outcome() != tt.outcome {
						t.Errorf("the outcome is %v, want %s", d.outcome(), tt.outcome)
					}
				})
			})
		}
	}
	for name, answer := range map[string]string{
		"too few":     `{"allow": [{"allow": true}]}`,
		"too many":    `{"allow": [{"allow": true}, {"allow": true}, {"allow": true}]}`,
		"one without": `{"allow": [{"allow": true}, {}]}`,
	} {
		d := newDecisions(t, false)
		d.answer(answer)
		result, text := d.use("check_bulk",
			in(map[string]any{"questions": []any{aQuestion(), aQuestion()}}))
		if result != nil || strings.Count(text, "this is not a denial") != 1 {
			t.Errorf("%s answers gave %q, %v", name, text, result)
		}
	}
}

// TestNoKey has a Permit API that does not give the key, so the PDP is never asked. It runs on the
// clock of synctest, as some requests are made again after a while, and one is never answered.
func TestNoKey(t *testing.T) {
	for status, tt := range map[int]struct{ outcome, text string }{
		0:                              {"unavailable", "Permit took too long to answer"},
		http.StatusUnauthorized:        {"refused", "Sign in again"},
		http.StatusForbidden:           {"refused", "write access"},
		http.StatusNotFound:            {"refused", "Call whoami"},
		http.StatusTooManyRequests:     {"limited", "The Permit API allows no more requests now"},
		http.StatusInternalServerError: {"unavailable", "Permit cannot be reached"},
	} {
		for tool, arguments := range decisionTools() {
			t.Run(fmt.Sprintf("%s/%d", tool, status), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					d := newDecisions(t, false)
					d.keyStatus = status
					result, text := d.use(tool, arguments)
					// Only read has a per_page.
					if result != nil || !strings.Contains(text, tt.text) ||
						strings.Count(text, "this is not a denial") != 1 ||
						strings.Contains(text, "per_page") {
						t.Errorf("got %q, %v", text, result)
					}
					if d.outcome() != tt.outcome || len(d.sent()) != 0 {
						t.Errorf("the outcome is %v, and the PDP got %q", d.outcome(), d.sent())
					}
				})
			})
		}
	}
}

// TestAFailureIsNoDenial has a decision tool fail for reasons that every tool can have. What those
// say would read like the answer to its question.
func TestAFailureIsNoDenial(t *testing.T) {
	const noDecision = "There is no decision, and this is not a denial. "
	for name, tt := range map[string]struct {
		fail func(context.Context) error
		want string
	}{
		"no access to the organization": {
			func(context.Context) error { return permitapi.ErrOrganizationNotGranted },
			noDecision + "You have no access to this organization.",
		},
		"a limit of the server": {
			func(context.Context) error { return &limitError{"You make", time.Second} },
			noDecision + "You make too many calls.",
		},
		"the deadline of the call": {
			func(ctx context.Context) error {
				<-ctx.Done()
				return fmt.Errorf("%w: %w", permitapi.ErrUnavailable, ctx.Err())
			},
			noDecision + "The call took too long and was given up.",
		},
		"the input": {
			func(context.Context) error { return inputError("Say what to look for.") },
			"Say what to look for.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				tool := planted(func(ctx context.Context, _ *call, _ input) (output, error) {
					return output{}, tt.fail(ctx)
				})
				b := newBench(t, false, nil)
				add(b.registry, tool)
				tool.name, tool.tier = "planted_decision", catalog.TierDecide
				add(b.registry, tool)
				if text, failed := b.call("planted_decision", input{}); !failed ||
					!strings.HasPrefix(text, tt.want) {
					t.Errorf("a decision tool says %q, want %q", text, tt.want)
				}
				if text, _ := b.call("planted", input{}); strings.Contains(text, "decision") {
					t.Errorf("another tool says %q", text)
				}
			})
		})
	}
}

// TestARevokedKey is fetched again by the call after the one that the PDP refused.
func TestARevokedKey(t *testing.T) {
	d := newDecisions(t, false)
	current := "permit_key_FAKE_old"
	d.keyOf = func(string, string) string { return current }
	d.decide = func(got sent) (int, http.Header, string) {
		if got.key != current {
			return http.StatusUnauthorized, nil, "planted"
		}
		return allowAll(got)
	}
	arguments := decisionTools()["check"]
	if result, text := d.use("check", arguments); result == nil {
		t.Fatal(text)
	}
	d.mu.Lock()
	current = "permit_key_FAKE_new"
	d.mu.Unlock()
	if result, text := d.use("check", arguments); result != nil {
		t.Fatalf("the revoked key gave %s", text)
	}
	if result, text := d.use("check", arguments); result == nil {
		t.Fatal(text)
	}
	if len(d.fetched) != 2 {
		t.Errorf("the key was fetched %d times: %q", len(d.fetched), d.fetched)
	}
}

// TestMembersAndEnvironments checks that each question goes with the key that its caller got for
// its environment.
func TestMembersAndEnvironments(t *testing.T) {
	d := newDecisions(t, false)
	d.keyOf = func(member, environment string) string {
		return "permit_key_FAKE_" + member + "_" + environment
	}
	var want []string
	for range 2 {
		for _, subject := range []string{"dana", "eve"} {
			for _, environment := range []string{"prod", "staging"} {
				d.caller = member(subject)
				arguments := decisionTools()["check"]
				arguments["environment"] = environment
				if result, text := d.use("check", arguments); result == nil {
					t.Fatal(text)
				}
				want = append(want, "permit_key_FAKE_"+subject+"_"+environment)
			}
		}
	}
	var used []string
	for _, got := range d.sent() {
		used = append(used, got.key)
	}
	if !slices.Equal(used, want) {
		t.Errorf("the PDP got the keys %q, want %q", used, want)
	}
	if len(d.fetched) != 4 {
		t.Errorf("the keys were fetched by %q", d.fetched)
	}
}

// numbered returns count names in the reverse of their order, each of them twice.
func numbered(prefix string, count int) []string {
	var names []string
	for i := count - 1; i >= 0; i-- {
		name := fmt.Sprintf("%s%03d", prefix, i)
		names = append(names, name, name)
	}
	return names
}

// sortedFirst returns the first count names, sorted and without duplicates.
func sortedFirst(names []string, count int) []string {
	sorted := slices.Compact(slices.Sorted(slices.Values(names)))
	return sorted[:min(count, len(sorted))]
}

func TestWhoCanIsBounded(t *testing.T) {
	for name, tt := range map[string]struct {
		users, grants int
		cut           bool
	}{
		"at the limits":   {maxUsers, maxGrants, false},
		"too many users":  {maxUsers + 1, maxGrants, true},
		"too many grants": {1, maxGrants + 1, true},
	} {
		t.Run(name, func(t *testing.T) {
			users := map[string]any{}
			// Each role is on two resources, and each grant comes twice, out of order.
			var grants []permitapi.RoleGrant
			for i := tt.grants - 1; i >= 0; i-- {
				grant := permitapi.RoleGrant{
					Role: fmt.Sprintf("role%03d", i/2), Resource: fmt.Sprintf("doc:%d", i%2),
				}
				grants = append(grants, grant, grant)
			}
			for _, user := range numbered("user", tt.users) {
				users[user] = grants
			}
			answer, _ := json.Marshal(map[string]any{"users": users})
			d := newDecisions(t, false)
			d.answer(string(answer))
			result, text := d.use("who_can", decisionTools()["who_can"])
			if result == nil {
				t.Fatal(text)
			}
			var got whoCanOutput
			if err := json.Unmarshal([]byte(text), &got); err != nil {
				t.Fatal(err)
			}
			var shown []string
			for _, user := range got.Users {
				shown = append(shown, user.User)
				sorted := slices.Clone(grants)
				slices.SortFunc(sorted, func(a, b permitapi.RoleGrant) int {
					return cmp.Or(cmp.Compare(a.Role, b.Role), cmp.Compare(a.Resource, b.Resource))
				})
				sorted = slices.Compact(sorted)
				if !slices.Equal(user.GrantedBy, sorted[:min(maxGrants, len(sorted))]) {
					t.Errorf("the grants are %v", user.GrantedBy)
				}
			}
			if !slices.Equal(shown, sortedFirst(numbered("user", tt.users), maxUsers)) ||
				got.TotalUsers != tt.users || got.Cut != tt.cut ||
				strings.Contains(got.Note, noteCutUsers) != tt.cut {
				t.Errorf(
					"%d users of %d, cut %v: %q",
					len(shown),
					got.TotalUsers,
					got.Cut,
					got.Note,
				)
			}
		})
	}
}

func TestWhatCanIsBounded(t *testing.T) {
	for name, tt := range map[string]struct {
		objects, permissions, roles int
		cut                         bool
	}{
		"the most objects":     {maxObjects, 1, 1, false},
		"the most in one":      {1, maxPermissions, maxRoles, false},
		"too many objects":     {maxObjects + 1, 1, 1, true},
		"too many permissions": {1, maxPermissions + 1, 1, true},
		"too many roles":       {1, 1, maxRoles + 1, true},
	} {
		t.Run(name, func(t *testing.T) {
			objects := map[string]any{}
			permissions, roles := numbered("doc:p", tt.permissions), numbered("role", tt.roles)
			for _, object := range numbered("doc:", tt.objects) {
				objects[object] = map[string]any{"permissions": permissions, "roles": roles}
			}
			answer, _ := json.Marshal(objects)
			d := newDecisions(t, false)
			d.answer(string(answer))
			result, text := d.use("what_can", decisionTools()["what_can"])
			if result == nil {
				t.Fatal(text)
			}
			var got whatCanOutput
			if err := json.Unmarshal([]byte(text), &got); err != nil {
				t.Fatal(err)
			}
			var shown []string
			for _, object := range got.Objects {
				shown = append(shown, object.Object)
				if !slices.Equal(object.Permissions, sortedFirst(permissions, maxPermissions)) ||
					!slices.Equal(object.Roles, sortedFirst(roles, maxRoles)) {
					t.Errorf("%s has %q and %q", object.Object, object.Permissions, object.Roles)
				}
			}
			if !slices.Equal(shown, sortedFirst(numbered("doc:", tt.objects), maxObjects)) ||
				got.TotalObjects != tt.objects || got.Cut != tt.cut ||
				strings.Contains(got.Note, noteCutObjects) != tt.cut {
				t.Errorf("%d objects of %d, cut %v: %q", len(shown), got.TotalObjects, got.Cut,
					got.Note)
			}
		})
	}
}

// TestLongListsAreCut has lists within the other bounds whose names make them too long to read.
func TestLongListsAreCut(t *testing.T) {
	long := strings.Repeat("x", 200)
	users, objects := map[string]any{}, map[string]any{}
	for _, name := range numbered("user", maxUsers) {
		var grants []permitapi.RoleGrant
		for _, role := range numbered(long, maxGrants) {
			grants = append(grants, permitapi.RoleGrant{Role: role, Resource: "doc:1"})
		}
		users[name] = grants
	}
	for _, name := range numbered("doc:", maxObjects) {
		objects[name] = map[string]any{"permissions": numbered("doc:"+long, 10)}
	}
	for tool, tt := range map[string]struct {
		answer      any
		list, total string
		all         int
		note        string
	}{
		"who_can": {
			map[string]any{"users": users}, "users", "total_users", maxUsers, noteCutUsers,
		},
		"what_can": {objects, "objects", "total_objects", maxObjects, noteCutObjects},
	} {
		answer, _ := json.Marshal(tt.answer)
		d := newDecisions(t, false)
		d.answer(string(answer))
		result, text := d.use(tool, decisionTools()[tool])
		if result == nil {
			t.Fatal(text)
		}
		list, _ := result[tt.list].([]any)
		encoded, _ := json.Marshal(list)
		// Each entry is as long as the others, so one more would not have fitted.
		size, one := len(encoded), len(encoded)/max(len(list), 1)
		if size > maxDataBytes || size+one <= maxDataBytes {
			t.Errorf("%s lists %d of %d entries in %d bytes", tool, len(list), tt.all, size)
		}
		note, _ := result["note"].(string)
		if result["cut"] != true || result[tt.total] != float64(tt.all) ||
			!strings.Contains(note, tt.note) {
			t.Errorf("%s: cut %v, total %v, %q", tool, result["cut"], result[tt.total], note)
		}
	}
}

// TestEmptyLists has lists that are [] and never null, and a note that they are not certain.
func TestEmptyLists(t *testing.T) {
	for name, tt := range map[string]struct{ tool, answer, field, want, note string }{
		"no users": {
			"who_can", `{"users": {}}`, "users", `[]`, noteLeftOut + " " + noteNoUsers,
		},
		"no objects": {
			"what_can", `{}`, "objects", `[]`, noteLeftOut + " " + noteNoObjects,
		},
		"no grants": {
			"who_can", `{"users": {"u": []}}`, "users", `[{"user": "u", "granted_by": []}]`,
			noteLeftOut,
		},
		"no tenant, permissions or roles": {
			"what_can", `{"doc:1": {"permissions": []}}`, "objects",
			`[{"object": "doc:1", "permissions": [], "roles": []}]`, noteLeftOut,
		},
	} {
		d := newDecisions(t, false)
		d.answer(tt.answer)
		result, text := d.use(tt.tool, decisionTools()[tt.tool])
		if result == nil || strings.Contains(text, "null") {
			t.Fatalf("%s: %s", name, text)
		}
		expect(t, result, map[string]string{tt.field: tt.want, "note": quoted(tt.note)})
	}
}

// TestWhatCanInTenants asks about the tenants that are given.
func TestWhatCanInTenants(t *testing.T) {
	d := newDecisions(t, false)
	d.use("what_can", in(map[string]any{"user": "asked-user", "tenants": []any{"a", "b"}}))
	sameJSON(t, d.sent()[0].body, `{"user": {"key": "asked-user"}, "tenants": ["a", "b"]}`)
}

func TestExplainDecision(t *testing.T) {
	// TestNoDecision has the errors of the PDP. These come before it is asked.
	for name, tt := range map[string]struct {
		err     error
		apiKey  bool
		outcome audit.Outcome
		text    string
	}{
		"no key": {
			permitapi.ErrNoKeyAccess, false, audit.Refused, "Ask an administrator",
		},
		// Nobody can give the API key of the server more access.
		"no key for an API key": {
			permitapi.ErrNoKeyAccess, true, audit.Refused, "set PERMIT_API_KEY to an API key of it",
		},
		"no environment": {permitapi.ErrEnvironmentNotFound, false, audit.Refused, "whoami"},
		// The PDP is not the only one that can give an answer that is too long.
		"a long answer of the Permit API": {
			fmt.Errorf("%w: %w", permitapi.ErrTooLong, httpcall.ErrTooLong), false,
			audit.InvalidInput, "fewer items with per_page",
		},
		"a long answer to the token exchange": {
			fmt.Errorf("%w: %w", permitapi.ErrUnavailable, httpcall.ErrTooLong), false,
			audit.Unavailable, "Permit cannot be reached",
		},
	} {
		outcome, text := explain(fmt.Errorf("wrapped: %w", tt.err), tt.apiKey)
		if outcome != tt.outcome || !strings.Contains(text, tt.text) {
			t.Errorf("%s: got %s, %q", name, outcome, text)
		}
	}
	if _, _, ok := explainDecision(errors.New("another"), false); ok {
		t.Error("another error is taken for one of the decisions")
	}
}
