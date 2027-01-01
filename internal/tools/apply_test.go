package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/credentials"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
	"github.com/permitio/permit-mcp/v2/internal/plan"
	"github.com/permitio/permit-mcp/v2/internal/valkey"
)

// permit stands in for the Permit API of a test that writes. A read gets what now has for its path,
// with its query or without it, and with the keys of the project and the environment. There is
// nothing at any other path.
type permit struct {
	t *testing.T
	// write answers the write, after which a read gets what then has. Without it, that is a 200.
	write http.HandlerFunc
	then  planned

	mu    sync.Mutex
	now   planned
	reads []string
	// writes are the method, the path with the query and the body of each, as they were sent.
	writes []string
}

// ServeHTTP implements http.Handler.
func (p *permit) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			p.t.Errorf("the body of the write: %v", err)
		}
		p.mu.Lock()
		p.writes = append(p.writes, strings.TrimSpace(r.Method+" "+r.RequestURI+" "+string(body)))
		if p.then != nil {
			p.now = p.then
		}
		p.mu.Unlock()
		if p.write != nil {
			p.write(w, r)
			return
		}
		_, _ = io.WriteString(w, `{}`)
		return
	}
	uri, path := byKeys.Replace(r.RequestURI), byKeys.Replace(r.URL.EscapedPath())
	p.mu.Lock()
	answer, found := p.now[uri]
	if !found {
		answer, found = p.now[path]
	}
	// Permit takes an id with dashes and without them.
	for at, other := range p.now {
		if !found && asPermit(at) == asPermit(path) {
			answer, found = other, true
		}
	}
	session := path == "/v2/members/me" || path == "/v2/api-key/scope" ||
		path == "/v2/orgs/active/org"
	if !session {
		p.reads = append(p.reads, r.RequestURI)
	}
	p.mu.Unlock()
	switch status := 0; {
	case !found && session:
		api(w, r)
	case !found && path == environmentAt:
		_, _ = io.WriteString(w, anEnvironment)
	case !found:
		http.NotFound(w, r)
	default:
		// An answer of digits alone is a status.
		if _, err := fmt.Sscanf(answer, "%d", &status); err == nil {
			w.WriteHeader(status)
			return
		}
		_, _ = io.WriteString(w, answer)
	}
}

// change sets what a path answers from now on.
func (p *permit) change(path, answer string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.now = maps.Clone(p.now)
	p.now[path] = answer
}

// sent returns the reads since the last call, without those that open a session, and all writes.
func (p *permit) sent() (reads, writes []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	reads, p.reads = p.reads, nil
	return reads, slices.Clone(p.writes)
}

// claims counts the claims that a test makes.
type claims struct {
	Claims
	// first runs before each claim, and an error of it is that of the claim. then runs after it.
	first func(context.Context) error
	then  func(context.Context)

	mu   sync.Mutex
	made int
}

// Claim implements Claims.
func (c *claims) Claim(ctx context.Context, id uuid.UUID, until time.Time) (bool, error) {
	if c.first != nil {
		if err := c.first(ctx); err != nil {
			return false, err
		}
	}
	claimed, err := c.Claims.Claim(ctx, id, until)
	if claimed {
		c.mu.Lock()
		c.made++
		c.mu.Unlock()
	}
	if c.then != nil {
		c.then(ctx)
	}
	return claimed, err
}

// count returns how many claims were made.
func (c *claims) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.made
}

// applyBench returns a bench with the tools that change something, over the real catalog.
func applyBench(t *testing.T, p *permit) (*bench, *claims) {
	t.Helper()
	p.t = t
	b := newBench(t, false, p.ServeHTTP)
	c, err := defaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	made := &claims{Claims: valkey.NewMemory()}
	b.registry.deps.Catalog = c
	b.registry.deps.Changes = &Changes{Plans: planSigner(), Claims: made}
	b.caller = member("dana", allScopes...)
	add(b.registry, planChange(c))
	add(b.registry, apply(catalog.TierDataWrite))
	add(b.registry, apply(catalog.TierPolicyWrite))
	add(b.registry, apply(catalog.TierDelete))
	add(b.registry, apply(catalog.TierAdmin))
	return b, made
}

// applyIn is the input that applies the plan of a result.
func applyIn(planned planOutput, arguments string) map[string]any {
	in := planIn(planned.Operation, arguments)
	in["plan_id"] = planned.PlanID
	return in
}

// apply applies the plan of a result and returns what that shows.
func (b *bench) apply(planned planOutput, arguments string) applyOutput {
	b.t.Helper()
	text, failed := b.call(planned.ApplyWith, applyIn(planned, arguments))
	var out applyOutput
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	if err := decoder.Decode(&out); failed || err != nil {
		b.t.Fatalf("%s with %s answers %s", planned.ApplyWith, planned.Operation, text)
	}
	return out
}

// lastRecord returns the audit record of the last call.
func (b *bench) lastRecord() map[string]any {
	b.t.Helper()
	records := b.records()
	if len(records) == 0 {
		b.t.Fatal("there is no record")
	}
	return records[len(records)-1]
}

const (
	// rename is the change that most of these tests make: an update of the role editor.
	rename = `{"role_id": "editor", "body": {"name": "Writer"}}`
	// renamed is the write that it is.
	renamed = `PATCH ` + writeAt + `/roles/editor {"name":"Writer"}`
	// share gives that role one more permission. It takes nothing away, so it is a change of the
	// policy, and goes on without a question when the client cannot ask.
	share = `{"role_id": "editor", "body": {"permissions": ["doc:share"]}}`
	// shared is the write that it is.
	shared = `POST ` + writeAt + `/roles/editor/permissions {"permissions":["doc:share"]}`
	// writeAt is where a write of the schema goes. It has the ids whatever the arguments have.
	writeAt = `/v2/schema/` + shopID + `/` + prodID
	// newTenant is what create_tenant takes. Nobody has to confirm it, so one call does all of it.
	// With a question in between, the call with the answer would check first what the test spoils.
	newTenant = `{"body": {"key": "acme", "name": "Acme"}}`
)

// aRenamedRole is aRole after that change.
var aRenamedRole = strings.Replace(aRole, "Editor", "Writer", 1)

// refusal is how a call has to be refused.
type refusal struct {
	text    string
	outcome audit.Outcome
}

// wantRefusal calls a tool and checks that it is refused, before anything is written or claimed.
// reads says whether it may read the state before.
func wantRefusal(
	t *testing.T, b *bench, p *permit, made *claims, tool string, in any, want refusal, reads bool,
) {
	t.Helper()
	p.sent()
	text, failed := b.call(tool, in)
	if !failed || !strings.Contains(text, want.text) {
		t.Errorf("the answer is %q (an error: %t), want %q", text, failed, want.text)
	}
	if got := b.lastRecord(); got["outcome"] != string(want.outcome) {
		t.Errorf("the outcome is %v, want %s", got["outcome"], want.outcome)
	}
	read, written := p.sent()
	if len(read) > 0 != reads {
		t.Errorf("it read %q", read)
	}
	if len(written) > 0 || made.count() > 0 {
		t.Errorf("it wrote %q and claimed %d plans", written, made.count())
	}
	if all := text + b.logs.String(); strings.Contains(all, "planted\"") {
		t.Errorf("the answer or the log repeats what came from outside: %s", all)
	}
}

// TestApplyRefusesAPlanThatIsNotForTheCall has nothing read before the plan id is known to be good.
func TestApplyRefusesAPlanThatIsNotForTheCall(t *testing.T) {
	t.Parallel()
	const permissions = `{"role_id": "editor", "body": {"permissions": ["doc:read", "doc:share"]}}`
	invalid := refusal{string(errPlanInvalid), audit.InvalidInput}
	for name, tt := range map[string]struct {
		arguments string
		spoil     func(b *bench, in map[string]any)
		want      refusal
	}{
		"no plan id": {
			rename, func(_ *bench, in map[string]any) { delete(in, "plan_id") },
			refusal{"plan_id", audit.InvalidInput},
		},
		"an empty one": {
			rename, func(_ *bench, in map[string]any) { in["plan_id"] = "" }, invalid,
		},
		"garbage": {
			rename, func(_ *bench, in map[string]any) { in["plan_id"] = "planted" }, invalid,
		},
		"the plan of another caller": {
			rename, func(b *bench, _ map[string]any) { b.caller = member("lee", allScopes...) },
			invalid,
		},
		"a plan for another organization": {
			rename, func(_ *bench, in map[string]any) { in["organization_id"] = orgB }, invalid,
		},
		"a plan for another operation": {
			permissions, func(_ *bench, in map[string]any) {
				in["operation"] = "remove_permissions_from_role"
			}, invalid,
		},
		"a plan for other arguments": {
			rename, func(_ *bench, in map[string]any) {
				in["arguments"] = planIn("update_role",
					`{"role_id": "editor", "body": {"name": "Admin"}}`)["arguments"]
			}, invalid,
		},
		"a plan for a number that is written in another way": {
			`{"role_id": "editor", "body": {"attributes": {"level": 1.50}}}`,
			func(_ *bench, in map[string]any) {
				in["arguments"] = planIn("update_role",
					`{"role_id": "editor", "body": {"attributes": {"level": 1.5}}}`)["arguments"]
			}, invalid,
		},
		"an expired plan": {
			rename, func(b *bench, in map[string]any) {
				in["plan_id"] = b.sign(in, plan.Ticket{Expires: time.Now()})
			},
			refusal{string(errPlanExpired), audit.InvalidInput},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &permit{now: roleAnswers(aRole)}
			b, made := applyBench(t, p)
			planned := b.plan("update_role", tt.arguments)
			in := applyIn(planned, tt.arguments)
			tt.spoil(b, in)
			wantRefusal(t, b, p, made, planned.ApplyWith, in, tt.want, false)
		})
	}
}

// sign returns a plan id for a call of the caller of the bench that holds ticket.
func (b *bench) sign(in map[string]any, ticket plan.Ticket) string {
	b.t.Helper()
	arguments, _ := in["arguments"].(json.RawMessage)
	value, err := decodeExact(arguments)
	if err != nil {
		b.t.Fatal(err)
	}
	digest, err := plan.DigestOf(value)
	if err != nil {
		b.t.Fatal(err)
	}
	id, _ := in["operation"].(string)
	operation, _ := b.registry.deps.Catalog.Operation(id)
	return planSigner().Sign(plan.PurposePlan, plan.Binding{
		Caller: b.caller.Key(), Organization: uuid.MustParse(orgA), Operation: id,
		Scope: operation.Tier.Scope(), Arguments: digest,
	}, ticket)
}

// TestApplyRunsItsOwnTier names the right tool for an operation that this one does not apply.
func TestApplyRunsItsOwnTier(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ tool, operation, arguments, want string }{
		{
			"apply_delete", "assign_permissions_to_role", share,
			"Call the tool apply_policy_change",
		},
		{"apply_policy_change", "update_role", rename, "Call the tool apply_delete"},
		{
			"apply_policy_change", "delete_role", `{"role_id": "editor"}`,
			"Call the tool apply_delete",
		},
		{
			"apply_policy_change", "create_user", `{"body": {"key": "dana"}}`,
			"Call the tool apply_data_change",
		},
		{"apply_data_change", "get_role", `{"role_id": "editor"}`, "Call the tool read for it."},
		{
			"apply_admin_change", "delete_role", `{"role_id": "editor"}`,
			"Call the tool apply_delete",
		},
		{"apply_delete", "planted", `{}`, "There is no operation with this id."},
		{
			"apply_delete", "update_role", `{"body": {"planted": 1}}`,
			"The arguments do not fit the operation. Missing: role_id." +
				" The value does not fit: body.",
		},
	} {
		t.Run(tt.tool+" "+tt.operation, func(t *testing.T) {
			t.Parallel()
			p := &permit{now: roleAnswers(aRole)}
			b, made := applyBench(t, p)
			in := planIn(tt.operation, tt.arguments)
			in["plan_id"] = "planted"
			wantRefusal(t, b, p, made, tt.tool, in, refusal{tt.want, audit.InvalidInput}, false)
		})
	}
}

func TestApplyNeedsTheScopeOfItsTier(t *testing.T) {
	t.Parallel()
	for tool, scope := range map[string]string{
		"apply_data_change": oauth.ScopeDataWrite, "apply_policy_change": oauth.ScopePolicyWrite,
		"apply_delete": oauth.ScopeDelete, "apply_admin_change": oauth.ScopeAdmin,
	} {
		p := &permit{}
		b, made := applyBench(t, p)
		b.caller = member("dana", slices.DeleteFunc(slices.Clone(allScopes),
			func(granted string) bool { return granted == scope })...)
		in := planIn("update_role", rename)
		in["plan_id"] = "planted"
		wantRefusal(t, b, p, made, tool, in, refusal{scope, audit.MissingScope}, false)
	}
}

// TestApplyForASuperuser has a plan that is good, as the superuser had it before they became one.
// Nobody is asked about a change that is refused.
func TestApplyForASuperuser(t *testing.T) {
	t.Parallel()
	p := &permit{now: roleAnswers(aRole)}
	b, made := applyBench(t, p)
	questions := b.asked(agrees)
	planned := b.plan("update_role", rename)
	p.change("/v2/members/me", `{"id": "`+memberID+`", "is_superuser": true, "grants": [`+
		grantOf("org", "admin", orgA, "", "")+`]}`)
	p.change("/v2/projects", `[]`)
	_, want := explain(permitapi.ErrSuperuser, false)
	// The list of projects is what opens the session of a superuser.
	wantRefusal(t, b, p, made, planned.ApplyWith, applyIn(planned, rename),
		refusal{want, audit.Refused}, true)
	if len(*questions) > 0 {
		t.Errorf("a person was asked %d times", len(*questions))
	}
}

// TestApplyRefusesAnotherState changes what Permit has between the plan and its apply.
func TestApplyRefusesAnotherState(t *testing.T) {
	t.Parallel()
	const (
		create = `{"body": {"key": "auditor", "name": "Auditor"}}`
		tuple  = `{"body": {"subject": "team:a", "relation": "parent", "object": "doc:b"}}`
		remove = `{"role_id": "editor"}`
		role   = schemaAt + "/roles/editor"
	)
	for name, tt := range map[string]struct{ operation, arguments, path, answer string }{
		"what the plan changes is something else": {
			"update_role", rename, role, strings.Replace(aRole, "Editor", "Owner", 1),
		},
		"a field that the plan leaves alone is something else": {
			"update_role", rename, role, strings.Replace(aRole, `"doc:edit"`, `"doc:own"`, 1),
		},
		"the change is there already": {"update_role", rename, role, aRenamedRole},
		"the object is gone":          {"update_role", rename, role, "404"},
		"more goes along": {
			"delete_role", remove, factsAt + "/user_invites",
			`{"data": [{"id": "1"}], "total_count": 1, "page_count": 1}`,
		},
		"the object is there now": {"create_role", create, schemaAt + "/roles/auditor", aRole},
		"what can be created twice is there now": {
			"create_relationship_tuple", tuple, factsAt + "/relationship_tuples", `[{"id": "1"}]`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &permit{now: roleAnswers(aRole)}
			p.change(factsAt+"/relationship_tuples", `[]`)
			b, made := applyBench(t, p)
			planned := b.plan(tt.operation, tt.arguments)
			p.change(tt.path, tt.answer)
			wantRefusal(t, b, p, made, planned.ApplyWith, applyIn(planned, tt.arguments),
				refusal{string(errPlanOutdated), audit.InvalidInput}, true)
		})
	}
}

// TestApplyThatCannotReadTheState has Permit refuse the second read, which says nothing of the
// state.
func TestApplyThatCannotReadTheState(t *testing.T) {
	t.Parallel()
	p := &permit{now: roleAnswers(aRole)}
	b, made := applyBench(t, p)
	planned := b.plan("update_role", rename)
	p.change(schemaAt+"/roles/editor", "403")
	wantRefusal(t, b, p, made, planned.ApplyWith, applyIn(planned, rename),
		refusal{"You have no access to this at Permit.", audit.Refused}, true)
}

func TestApplyWithoutAClaim(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		p := &permit{now: roleAnswers(aRole)}
		b, made := applyBench(t, p)
		made.first = func(context.Context) error { return errors.New("no answer from the store") }
		planned := b.plan("update_role", rename)
		wantRefusal(t, b, p, made, planned.ApplyWith, applyIn(planned, rename),
			refusal{textNoClaim, audit.Unavailable}, true)
		if !strings.Contains(b.logs.String(), "the claim of a plan: no answer from the store") {
			t.Errorf("the log does not say why: %s", b.logs)
		}
	})
}

// TestApplyCanceledBeforeTheClaim has a client that gives up at the last moment at which nothing is
// written yet.
func TestApplyCanceledBeforeTheClaim(t *testing.T) {
	t.Parallel()
	p := &permit{now: roleAnswers(aRole)}
	b, made := applyBench(t, p)
	planned := b.plan("update_role", rename)
	ctx, cancel := context.WithCancel(t.Context())
	made.first = func(call context.Context) error {
		cancel()
		<-call.Done()
		return nil
	}
	_, err := b.session().CallTool(ctx, &mcp.CallToolParams{
		Name: planned.ApplyWith, Arguments: applyIn(planned, rename),
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("the error is %v", err)
	}
	b.wantRecords(3)
	if _, written := p.sent(); len(written) > 0 || made.count() > 0 ||
		b.lastRecord()["outcome"] != string(audit.Canceled) {
		t.Errorf("it wrote %q, claimed %d plans, and is recorded as %v",
			written, made.count(), b.lastRecord())
	}
}

// answering answers with a status and a text.
func answering(status int, text string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "/v2/planted")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, text)
	}
}

// TestApplyThatPermitDoesNotMake has a write that ends in any way but a success.
func TestApplyThatPermitDoesNotMake(t *testing.T) {
	t.Parallel()
	const planted = `{"message": "planted"}`
	unknown := refusal{textUnknown, audit.Unknown}
	for name, tt := range map[string]struct {
		write http.HandlerFunc
		want  refusal
	}{
		"400": {
			answering(400, planted),
			refusal{"Permit does not accept the arguments.", audit.InvalidInput},
		},
		"401": {
			answering(401, planted),
			refusal{"Permit does not accept your sign-in.", audit.Refused},
		},
		"403": {
			answering(403, planted),
			refusal{"You have no access to this at Permit.", audit.Refused},
		},
		"403 of a policy guard": {
			answering(403, `{"error_code": "POLICY_GUARD_PROTECTED", "message": "planted"}`),
			refusal{"A policy guard protects this environment", audit.Refused},
		},
		"404": {
			answering(404, planted),
			refusal{"Permit has nothing there that you can see.", audit.InvalidInput},
		},
		"405": {answering(405, planted), refusal{textRefused, audit.Failed}},
		"409": {answering(409, planted), refusal{textConflict, audit.InvalidInput}},
		"422": {
			answering(422, planted),
			refusal{"Permit does not accept the arguments.", audit.InvalidInput},
		},
		// Its own text would say to try again, which a used plan does not allow.
		"429": {answering(429, planted), refusal{textRefused, audit.Limited}},
		"503 of the Permit API": {
			answering(503, `{"error_code": "BUSY", "message": "planted"}`),
			refusal{textUndone, audit.Unavailable},
		},
		"503 of something before it":     {answering(503, "planted"), unknown},
		"500":                            {answering(500, planted), unknown},
		"504":                            {answering(504, planted), unknown},
		"a redirect":                     {answering(307, ""), unknown},
		"a success that nobody can read": {answering(200, "planted"), unknown},
		"a success in another organization": {
			answering(200, `{"organization_id": "`+orgB+`", "message": "planted"}`),
			refusal{textElsewhere, audit.Unknown},
		},
		"a connection that ends after it": {hangUp, unknown},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &permit{now: roleAnswers(aRole), write: tt.write}
			b, made := applyBench(t, p)
			planned := b.plan("update_role", rename)
			p.sent()
			text, failed := b.call(planned.ApplyWith, applyIn(planned, rename))
			checkEnded(t, b, text, failed, tt.want)
			read, written := p.sent()
			// It reads the environment and the role before it asks a person and after their answer.
			// Only a success is read back.
			if len(read) != 4 || !slices.Equal(written, []string{renamed}) || made.count() != 1 {
				t.Errorf("it read %q, wrote %q and claimed %d plans", read, written, made.count())
			}
		})
	}
}

// hangUp ends the connection without an answer.
func hangUp(w http.ResponseWriter, _ *http.Request) {
	if conn, _, err := http.NewResponseController(w).Hijack(); err == nil {
		_ = conn.Close()
	}
}

// checkEnded checks the answer to an apply without a success, what the client is told to do next,
// its record and its log.
func checkEnded(t *testing.T, b *bench, text string, failed bool, want refusal) {
	t.Helper()
	if !failed || !strings.HasPrefix(text, want.text) {
		t.Errorf("the answer is %q (an error: %t), want %q", text, failed, want.text)
	}
	if want.outcome != audit.Unknown && !strings.HasSuffix(text, planAgain) {
		t.Errorf("the answer does not end in %q: %q", planAgain, text)
	}
	if got := b.lastRecord(); got["outcome"] != string(want.outcome) ||
		got["operation"] != "update_role" {
		t.Errorf("the record is %v, want the outcome %s", got, want.outcome)
	}
	logs := b.logs.String()
	forOperator := want.outcome == audit.Unknown || want.outcome == audit.Unavailable
	if forOperator && !strings.Contains(logs, `"msg":"a tool call failed","reason":"`) {
		t.Errorf("the log does not say why: %s", logs)
	}
	if strings.Contains(text+logs, "planted\"") || strings.Contains(text+logs, "Writer") {
		t.Errorf("the answer or the log repeats what came from outside: %s %s", text, logs)
	}
}

// failingSource gives credentials until it is told to fail.
type failingSource struct {
	subjects

	failing atomic.Bool
}

func (s *failingSource) Token(
	ctx context.Context, caller *oauth.Caller,
) (logging.Secret, error) {
	if s.failing.Load() {
		return logging.Secret{}, permitapi.ErrUnavailable
	}
	return s.subjects.Token(ctx, caller)
}

// TestApplyThatIsNotSent has no credential for the write.
func TestApplyThatIsNotSent(t *testing.T) {
	t.Parallel()
	p := &permit{now: roleAnswers(aRole)}
	b, made := applyBench(t, p)
	source := new(failingSource)
	b.through(source, inProcess{p})
	made.then = func(context.Context) { source.failing.Store(true) }
	planned := b.plan("update_role", rename)
	text, failed := b.call(planned.ApplyWith, applyIn(planned, rename))
	checkEnded(t, b, text, failed, refusal{textNotSent, audit.Unavailable})
	if _, written := p.sent(); len(written) > 0 {
		t.Errorf("it wrote %q", written)
	}
}

// through has the requests to the Permit API go through another transport.
func (b *bench) through(source credentials.Source, transport http.RoundTripper) {
	b.t.Helper()
	client, err := permitapi.New(
		"http://permit.test", source, &http.Client{Transport: transport})
	if err != nil {
		b.t.Fatal(err)
	}
	b.registry.deps.API = client
}

// inProcess is a transport that calls the stand-in itself. A synctest bubble has no network.
type inProcess struct{ *permit }

// RoundTrip implements http.RoundTripper.
func (h inProcess) RoundTrip(r *http.Request) (*http.Response, error) {
	arrived := r.Clone(r.Context())
	arrived.RequestURI = r.URL.RequestURI()
	if arrived.Body == nil {
		arrived.Body = http.NoBody
	}
	answer := httptest.NewRecorder()
	h.ServeHTTP(answer, arrived)
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	return answer.Result(), nil
}

// TestApplyThatTimesOut has a Permit API that takes the write and never answers.
func TestApplyThatTimesOut(t *testing.T) {
	t.Parallel()
	p := &permit{
		now:   roleAnswers(aRole),
		write: func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
	}
	b, made := applyBench(t, p)
	synctest.Test(t, func(t *testing.T) {
		b.t = t
		b.through(subjects{}, inProcess{p})
		planned := b.plan("update_role", rename)
		text, failed := b.call(planned.ApplyWith, applyIn(planned, rename))
		checkEnded(t, b, text, failed, refusal{textUnknown, audit.Unknown})
		// It does not stop when its client is gone, so one look right now does not settle it.
		if !strings.Contains(text, "may still be working on it") {
			t.Errorf("the answer does not say that the change can come later: %q", text)
		}
	})
	if _, written := p.sent(); !slices.Equal(written, []string{renamed}) || made.count() != 1 {
		t.Errorf("it wrote %q and claimed %d plans", written, made.count())
	}
}

// hooked is a transport that asks answer first, and passes on what that does not answer.
type hooked struct {
	inProcess

	answer func(*http.Request) *http.Response
}

// RoundTrip implements http.RoundTripper.
func (h hooked) RoundTrip(r *http.Request) (*http.Response, error) {
	if answer := h.answer(r); answer != nil {
		return answer, nil
	}
	return h.inProcess.RoundTrip(r)
}

// answered returns an answer to a request. wait is what its Retry-After says.
func answered(status int, wait, text string) *http.Response {
	return &http.Response{
		StatusCode: status, Header: http.Header{"Retry-After": {wait}},
		Body: io.NopCloser(strings.NewReader(text)),
	}
}

// TestApplyWhilePermitIsBusy has a read before the write that is told to wait. A plan can expire
// while it does, and what was read before it can be old by then.
func TestApplyWhilePermitIsBusy(t *testing.T) {
	t.Parallel()
	const remove = `{"role_id": "editor"}`
	busy := refusal{"The Permit API allows no more requests now.", audit.Limited}
	for name, tt := range map[string]struct {
		// wait is how many seconds Permit asks to wait. It is less than a whole call has, so that
		// only the limit in question ends the wait.
		operation, arguments, busy, wait string
		// before is how many requests to busy are answered first.
		before int
		left   time.Duration
		want   refusal
	}{
		"the plan expires": {
			"create_tenant", newTenant, "/tenants/acme", "5", 0, time.Second,
			refusal{string(errPlanExpired), audit.InvalidInput},
		},
		"the state gets old": {
			"delete_role", remove, "/role_assignments/detailed", "20", 0, plan.Lifetime, busy,
		},
		// The first one opens the session, and this one comes after the state.
		"the state gets old after it was read": {
			"create_tenant", newTenant, "/orgs/active/org", "20", 1, plan.Lifetime, busy,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &permit{now: roleAnswers(aRole)}
			b, made := applyBench(t, p)
			synctest.Test(t, func(t *testing.T) {
				b.t = t
				var applying bool
				before := tt.before
				b.through(subjects{}, hooked{inProcess{p}, func(r *http.Request) *http.Response {
					if !applying || !strings.HasSuffix(r.URL.Path, tt.busy) {
						return nil
					}
					if before--; before >= 0 {
						return nil
					}
					applying = false
					return answered(http.StatusTooManyRequests, tt.wait, `{}`)
				}})
				planned := b.plan(tt.operation, tt.arguments)
				time.Sleep(plan.Lifetime - tt.left)
				applying = true
				wantRefusal(t, b, p, made, planned.ApplyWith, applyIn(planned, tt.arguments),
					tt.want, true)
			})
		})
	}
}

// TestApplyAfterTheMemberLeft has a member who loses the grant in the organization of the plan once
// the session is open. The Permit API then uses their other organization and does not say so, or
// has none to use. What the plan creates is not there either, so the state is the same.
func TestApplyAfterTheMemberLeft(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		status int
		answer string
	}{
		"with another one": {http.StatusOK, `{"id": "` + orgB + `", "key": "k", "name": "n"}`},
		"with none":        {http.StatusNotFound, `{}`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &permit{}
			b, made := applyBench(t, p)
			var applying, left bool
			b.through(subjects{}, hooked{inProcess{p}, func(r *http.Request) *http.Response {
				if r.URL.Path != "/v2/orgs/active/org" || !left {
					left = left || applying && r.URL.Path == "/v2/orgs/active/org"
					return nil
				}
				return answered(tt.status, "", tt.answer)
			}})
			planned := b.plan("create_tenant", newTenant)
			applying = true
			wantRefusal(t, b, p, made, planned.ApplyWith, applyIn(planned, newTenant), refusal{
				"Permit lists a grant of yours in the organization, but does not let you use it",
				audit.Refused,
			}, true)
		})
	}
}

// TestApplyInAnotherOrganization has a member who loses the grant after the last look at the
// organization. The Permit API then runs the write in their other one, which has a role with the
// same key in an environment with the same key.
func TestApplyInAnotherOrganization(t *testing.T) {
	t.Parallel()
	p := &permit{now: roleAnswers(aRole)}
	p.write = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == schemaAt+"/roles/editor" {
			t.Error("the role of the other organization has another name now")
			answering(http.StatusOK, `{}`)(w, r)
			return
		}
		answering(http.StatusNotFound, `{"message": "planted"}`)(w, r)
	}
	b, _ := applyBench(t, p)
	planned := b.plan("update_role", rename)
	text, failed := b.call(planned.ApplyWith, applyIn(planned, rename))
	checkEnded(t, b, text, failed, refusal{
		"Permit has nothing there that you can see.", audit.InvalidInput,
	})
}

// TestApplyWithoutItsEnvironment has an environment that is gone since the plan, and answers that
// do not say which one it is. Its keys alone are not enough to write.
func TestApplyWithoutItsEnvironment(t *testing.T) {
	t.Parallel()
	bad := refusal{"Permit cannot be reached at the moment.", audit.Unavailable}
	for name, tt := range map[string]struct {
		answer string
		want   refusal
	}{
		"it is gone": {
			"404", refusal{"Permit has nothing there that you can see.", audit.InvalidInput},
		},
		"it has no id":            {`{"project_id": "` + shopID + `", "key": "prod"}`, bad},
		"its project has no id":   {`{"id": "` + prodID + `", "key": "prod"}`, bad},
		"it has keys and no ids":  {`{"id": "prod", "project_id": "shop"}`, bad},
		"it is of somewhere else": {strings.Replace(anEnvironment, orgA, orgB, 1), bad},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &permit{now: roleAnswers(aRole)}
			b, made := applyBench(t, p)
			planned := b.plan("create_tenant", newTenant)
			p.change(environmentAt, tt.answer)
			wantRefusal(t, b, p, made, planned.ApplyWith, applyIn(planned, newTenant), tt.want,
				true)
		})
	}
}

// TestApplyRecordsWhatItChanges has keys in the call. The record has none of them, and the ids of
// what they name, once each.
func TestApplyRecordsWhatItChanges(t *testing.T) {
	t.Parallel()
	const (
		danaID = "10a00000-0000-4000-8000-000000000001"
		leeID  = "10a00000-0000-4000-8000-000000000002"
	)
	for name, tt := range map[string]struct {
		operation, arguments string
		want                 []string
	}{
		"by its key": {"update_role", rename, []string{roleID}},
		"by its id": {
			"update_role", strings.Replace(rename, "editor", roleID, 1), []string{roleID},
		},
		"many": {
			"bulk_delete_users", `{"body": {"idents": ["dana", "nobody", "lee"]}}`,
			[]string{danaID, leeID},
		},
		"nothing that is there": {"create_tenant", newTenant, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			answers := roleAnswers(aRole)
			answers[schemaAt+"/roles/"+roleID] = aRole
			answers[factsAt+"/users/dana"] = `{"id": "` + danaID + `", "key": "dana"}`
			answers[factsAt+"/users/lee"] = `{"id": "` + leeID + `", "key": "lee"}`
			b, _ := applyBench(t, &permit{now: answers})
			b.apply(b.plan(tt.operation, tt.arguments), tt.arguments)
			targets, _ := b.lastRecord()["target_ids"].([]any)
			var got []string
			for _, target := range targets {
				got = append(got, text(target))
			}
			want := append([]string{orgA, shopID, prodID}, tt.want...)
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("the targets are %q, want %q", got, want)
			}
		})
	}
}

// TestApplyAgain has a client that lost the answer to its apply and repeats the call. It must not
// hear that nothing changed.
func TestApplyAgain(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		then planned
		wait time.Duration
		fail error
		want string
	}{
		"the state is the new one": {
			then: roleAnswers(aRenamedRole), want: string(errPlanOutdated),
		},
		"the state is the same":    {want: string(errPlanUsed)},
		"the plan has expired":     {wait: plan.Lifetime, want: string(errPlanExpired)},
		"no answer from the store": {fail: errors.New("no answer"), want: textNoClaim},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &permit{now: roleAnswers(aRole), then: tt.then}
			b, made := applyBench(t, p)
			synctest.Test(t, func(t *testing.T) {
				b.t = t
				b.through(subjects{}, inProcess{p})
				planned := b.plan("update_role", rename)
				b.apply(planned, rename)
				time.Sleep(tt.wait)
				made.first = func(context.Context) error { return tt.fail }
				text, failed := b.call(planned.ApplyWith, applyIn(planned, rename))
				if !failed || text != tt.want || !strings.HasSuffix(text, earlierCall) {
					t.Errorf("the answer is %q, want %q", text, tt.want)
				}
			})
		})
	}
}

// TestApplyDoesNotWaitToReadBack has a Permit API that is slow with the write, and busy after it.
func TestApplyDoesNotWaitToReadBack(t *testing.T) {
	t.Parallel()
	p := &permit{now: roleAnswers(aRole)}
	b, _ := applyBench(t, p)
	synctest.Test(t, func(t *testing.T) {
		b.t = t
		var wrote bool
		b.through(subjects{}, hooked{inProcess{p}, func(r *http.Request) *http.Response {
			switch {
			case r.Method != http.MethodGet:
				time.Sleep(9 * time.Second)
				wrote = true
			case wrote:
				return answered(http.StatusTooManyRequests, "30", `{}`)
			}
			return nil
		}})
		planned := b.plan("update_role", rename)
		begun := time.Now()
		out := b.apply(planned, rename)
		if took := time.Since(begun); took > writeTime || !strings.Contains(
			out.Note, noteNotReadBack) {
			t.Errorf("it took %s and says %q", took, out.Note)
		}
	})
}

// TestApplyWithTooLittleTime has a call whose reads took all but the given time.
func TestApplyWithTooLittleTime(t *testing.T) {
	t.Parallel()
	for name, left := range map[string]time.Duration{
		"enough": applyTime, "too little": applyTime - time.Nanosecond,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &permit{now: roleAnswers(aRole)}
			b, made := applyBench(t, p)
			late := apply(catalog.TierDelete)
			run := late.run
			late.name = "apply_late"
			late.run = func(ctx context.Context, c *call, in applyInput) (applyOutput, error) {
				ctx, cancel := context.WithTimeout(ctx, left)
				defer cancel()
				return run(ctx, c, in)
			}
			add(b.registry, late)
			synctest.Test(t, func(t *testing.T) {
				b.t = t
				b.through(subjects{}, inProcess{p})
				planned := b.plan("update_role", rename)
				planned.ApplyWith = late.name
				if left == applyTime {
					b.apply(planned, rename)
					return
				}
				wantRefusal(t, b, p, made, late.name, applyIn(planned, rename),
					refusal{textLate, audit.Unavailable}, true)
			})
		})
	}
}

// TestApplyGoesOnWithoutItsClient has a client that gives up right after the claim. The write is
// sent and read back, and the record says how it ended and not that it was canceled.
func TestApplyGoesOnWithoutItsClient(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		status  int
		outcome audit.Outcome
		reads   int
	}{
		"a success": {200, audit.OK, 5}, "a refusal": {409, audit.InvalidInput, 4},
		"nobody knows": {500, audit.Unknown, 4},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &permit{now: roleAnswers(aRole), write: answering(tt.status, `{}`)}
			b, made := applyBench(t, p)
			synctest.Test(t, func(t *testing.T) {
				b.t = t
				b.through(subjects{}, inProcess{p})
				planned := b.plan("update_role", rename)
				p.sent()
				ctx, cancel := context.WithCancel(t.Context())
				made.then = func(call context.Context) {
					cancel()
					<-call.Done()
				}
				_, err := b.session().CallTool(ctx, &mcp.CallToolParams{
					Name: planned.ApplyWith, Arguments: applyIn(planned, rename),
				})
				if !errors.Is(err, context.Canceled) {
					t.Errorf("the error is %v", err)
				}
				b.wantRecords(3)
				read, written := p.sent()
				if len(read) != tt.reads || !slices.Equal(written, []string{renamed}) ||
					b.lastRecord()["outcome"] != string(tt.outcome) {
					t.Errorf("it read %q, wrote %q, and is recorded as %v",
						read, written, b.lastRecord())
				}
			})
		})
	}
}

// TestALateChangeIsNotGivenUp has the time of a call end while Permit works on its change. A client
// that reads that the call was given up would send the change again.
func TestALateChangeIsNotGivenUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBench(t, false, nil)
		add(b.registry, planted(func(ctx context.Context, c *call, _ input) (output, error) {
			c.record.Outcome = audit.Unknown // As runApply does before it sends the change.
			<-ctx.Done()
			return output{}, writeError(fmt.Errorf("planted: %w", ctx.Err()), false)
		}))
		text, failed := b.call("planted", input{})
		if got := b.lastRecord()["outcome"]; !failed || text != textUnknown ||
			got != string(audit.Unknown) {
			t.Errorf("the answer is %q, an error: %t, and the record says %v", text, failed, got)
		}
	})
}

// TestApplyWorksOnce has many calls with one plan at the same time, and one more after them. The
// state stays the same, so it is the claim alone that stops them.
func TestApplyWorksOnce(t *testing.T) {
	t.Parallel()
	p := &permit{now: roleAnswers(aRole)}
	b, made := applyBench(t, p)
	// The question and its answer are one call then, so that these are not too many.
	b.protocol = oldProtocol
	synctest.Test(t, func(t *testing.T) {
		b.t = t
		b.through(subjects{}, inProcess{p})
		planned := b.plan("update_role", rename)
		const calls = 20
		var succeeded, used atomic.Int32
		apply := func() {
			text, failed := b.call(planned.ApplyWith, applyIn(planned, rename))
			switch {
			case !failed:
				succeeded.Add(1)
			case text == string(errPlanUsed):
				used.Add(1)
			default:
				t.Errorf("the answer is %q", text)
			}
		}
		var running sync.WaitGroup
		for range calls {
			running.Go(apply)
		}
		running.Wait()
		apply()
		_, written := p.sent()
		if succeeded.Load() != 1 || used.Load() != calls || made.count() != 1 ||
			!slices.Equal(written, []string{renamed}) {
			t.Errorf("%d calls succeeded, %d had a used plan, %d plans were claimed; it wrote %q",
				succeeded.Load(), used.Load(), made.count(), written)
		}
		if got := b.lastRecord()["outcome"]; got != string(audit.InvalidInput) {
			t.Errorf("a used plan is recorded as %v", got)
		}
	})
}

// TestApplyWritesWhatWasPlanned compares the body with what the client sent, number by number. The
// SDK writes whole numbers in the shortest way before a tool sees them, in a plan too.
func TestApplyWritesWhatWasPlanned(t *testing.T) {
	t.Parallel()
	p := &permit{now: roleAnswers(aRole)}
	b, _ := applyBench(t, p)
	const arguments = `{"role_id": "` + roleID + `", "body": {"attributes": {
		"big": 9007199254740993, "huge": 123456789012345678901234567890,
		"tenth": 0.10, "whole": 1.0, "text": "<é>",
		"none": null}}}`
	p.change(schemaAt+"/roles/"+roleID, aRole)
	planned := b.plan("update_role", arguments)
	b.apply(planned, arguments)
	const want = `PATCH ` + writeAt + `/roles/` + roleID +
		` {"attributes":{"big":9007199254740993,` +
		`"huge":123456789012345678901234567890,"none":null,"tenth":0.10,` +
		`"text":"\u003cé\u003e","whole":1}}`
	if _, written := p.sent(); !slices.Equal(written, []string{want}) {
		t.Errorf("it wrote %q, want %q", written, want)
	}
	record := b.lastRecord()
	targets, _ := record["target_ids"].([]any)
	if record["outcome"] != string(audit.OK) || record["operation"] != "update_role" ||
		record["organization"] != orgA || !slices.Contains(targets, any(roleID)) {
		t.Errorf("the record is %v", record)
	}
}

// panicking is a transport that does not survive a write.
type panicking struct{ inProcess }

// RoundTrip implements http.RoundTripper.
func (p panicking) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodGet {
		panic("a write")
	}
	return p.inProcess.RoundTrip(r)
}

func TestApplyThatPanics(t *testing.T) {
	t.Parallel()
	p := &permit{now: roleAnswers(aRole)}
	b, _ := applyBench(t, p)
	b.through(subjects{}, panicking{inProcess{p}})
	planned := b.plan("update_role", rename)
	if _, failed := b.call(planned.ApplyWith, applyIn(planned, rename)); !failed {
		t.Error("it did not fail")
	}
	if got := b.lastRecord()["outcome"]; got != string(audit.Unknown) {
		t.Errorf("it is recorded as %v", got)
	}
}
