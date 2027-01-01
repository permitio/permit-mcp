package tools

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/change"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
	"github.com/permitio/permit-mcp/v2/internal/plan"
)

// planSigner returns a signer that all tests share.
func planSigner() *plan.Signer {
	signer, err := plan.NewSigner(logging.NewSecret("permit_key_FAKE_that_signs_the_plans"))
	if err != nil {
		panic(err)
	}
	return signer
}

// defaultCatalog reads the catalog once for all tests, because that takes most of the time of one.
var defaultCatalog = sync.OnceValues(catalog.Default)

// ticketOf returns what a plan id holds, when it is for binding and these arguments.
func ticketOf(id string, arguments []byte, binding plan.Binding) (plan.Ticket, error) {
	return ticketFor(plan.PurposePlan, id, arguments, binding)
}

// ticketFor is ticketOf for a token of any purpose.
func ticketFor(
	purpose plan.Purpose, token string, arguments []byte, binding plan.Binding,
) (plan.Ticket, error) {
	value, err := decodeExact(arguments)
	if err != nil {
		return plan.Ticket{}, err
	}
	if binding.Arguments, err = plan.DigestOf(value); err != nil {
		return plan.Ticket{}, err
	}
	return planSigner().Verify(purpose, binding, token, time.Now())
}

// allScopes are those that the operations of the tests need.
var allScopes = []string{
	oauth.ScopeRead, oauth.ScopeDataWrite, oauth.ScopePolicyWrite, oauth.ScopeDelete,
	oauth.ScopeAdmin,
}

// planned is a stand-in for the Permit API with one answer for each path with its query, or else
// for each path, whatever the query is.
// An answer that starts with a digit is a status. There is nothing at any other path.
type planned map[string]string

const (
	schemaAt = "/v2/schema/shop/prod"
	factsAt  = "/v2/facts/shop/prod"

	projectAt = "/v2/projects/shop"
	// environmentAt is there unless a test says otherwise.
	environmentAt = projectAt + "/envs/prod"
	guardAt       = "/v2/policy_guards/scopes/guard"

	// shopID, prodID and guardID are the ids of this project, this environment and this scope of a
	// policy guard.
	shopID  = "99999999-0000-4000-8000-000000000002"
	prodID  = "99999999-0000-4000-8000-000000000003"
	guardID = "99999999-0000-4000-8000-000000000004"
	// aProject and anEnvironment are the project and the environment as Permit shows them.
	aProject = `{"id": "` + shopID + `", "organization_id": "` + orgA + `", "key": "shop",
		"name": "The shop"}`
	anEnvironment = `{"id": "` + prodID + `", "project_id": "` + shopID + `",
		"organization_id": "` + orgA + `", "key": "prod", "name": "Production"}`
)

// byIDs has the ids of the project, the environment and the scope in a path where it has their
// keys, and byKeys the other way round. Permit takes either.
var (
	byIDs = strings.NewReplacer("/projects/shop", "/projects/"+shopID,
		"/envs/prod", "/envs/"+prodID, "/shop/prod", "/"+shopID+"/"+prodID,
		"/scopes/guard", "/scopes/"+guardID)
	byKeys = strings.NewReplacer("/projects/"+shopID, "/projects/shop",
		"/envs/"+prodID, "/envs/prod", "/"+shopID+"/"+prodID, "/shop/prod",
		"/scopes/"+guardID, "/scopes/guard", "/scopes/"+asPermit(guardID), "/scopes/guard")
)

// planBench returns a bench with the tools of a server that writes, over the real catalog, and a
// function that returns the requests that came after the session was opened.
func planBench(t *testing.T, apiKey bool, answers planned) (*bench, func() []string) {
	t.Helper()
	// The reads about many items come at once, and one that the plan no longer waits for can still
	// come after its answer.
	var (
		mu    sync.Mutex
		asked []string
	)
	b := writeBench(t, apiKey, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("a plan sent %s %s", r.Method, r.RequestURI)
		}
		answer, found := answers[r.RequestURI]
		if !found {
			answer, found = answers[r.URL.EscapedPath()]
		}
		switch {
		case !found:
			switch r.URL.Path {
			case "/v2/members/me", "/v2/api-key/scope", "/v2/orgs/active/org":
				api(w, r)
				return
			case environmentAt:
				answer = anEnvironment
			default:
				answer = "404"
			}
		case strings.HasPrefix(r.URL.Path, "/v2/members/"):
			_, _ = io.WriteString(w, answer)
			return
		}
		mu.Lock()
		asked = append(asked, r.RequestURI)
		mu.Unlock()
		var status int
		if _, err := fmt.Sscanf(answer, "%d", &status); err == nil {
			w.WriteHeader(status)
			answer = "{}"
		}
		_, _ = io.WriteString(w, answer)
	})
	return b, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(asked)
	}
}

// writeBench returns a bench with the tools of a server that writes, over the real catalog.
func writeBench(t *testing.T, apiKey bool, permit http.HandlerFunc) *bench {
	t.Helper()
	b := newBench(t, apiKey, permit)
	c, err := defaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	b.registry.deps.Catalog, b.registry.deps.Changes = c, &Changes{Plans: planSigner()}
	b.caller = member("dana", allScopes...)
	add(b.registry, read())
	add(b.registry, describeOperation())
	add(b.registry, planChange(c))
	return b
}

// planIn has the arguments as the text that a client sends, with the environment added to them.
func planIn(operation, arguments string) map[string]any {
	at := `{"proj_id":"shop","env_id":"prod"`
	if rest := strings.TrimPrefix(arguments, "{"); rest != "}" {
		at += "," + rest
	} else {
		at += rest
	}
	return map[string]any{
		"operation": operation, "organization_id": orgA, "arguments": json.RawMessage(at),
	}
}

// plan plans an operation and returns the result.
func (b *bench) plan(operation, arguments string) planOutput {
	b.t.Helper()
	text, failed := b.call(toolPlan, planIn(operation, arguments))
	var out planOutput
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	if err := decoder.Decode(&out); failed || err != nil {
		b.t.Fatalf("%s %s answers %s", operation, arguments, text)
	}
	return out
}

// binding returns what the tokens for the plan of a result are valid for, without its arguments.
func (b *bench) binding(out planOutput) plan.Binding {
	binding := plan.Binding{
		Organization: uuid.MustParse(orgA), Operation: out.Operation, Scope: out.Scope,
	}
	if !b.registry.deps.APIKey {
		binding.Caller = b.caller.Key()
	}
	return binding
}

// ticket returns what the plan id of a result holds, when it is for the caller of the bench.
func (b *bench) ticket(out planOutput, arguments string) plan.Ticket {
	b.t.Helper()
	in, _ := planIn(out.Operation, arguments)["arguments"].(json.RawMessage)
	ticket, err := ticketOf(out.PlanID, in, b.binding(out))
	if err != nil {
		b.t.Fatalf("the plan id of %s: %v", out.Operation, err)
	}
	return ticket
}

const (
	roleID = "10600000-0000-4000-8000-000000000001"
	// aRole is a role as Permit shows it.
	aRole = `{"id": "` + roleID + `", "key": "editor", "name": "Editor",
		"permissions": ["doc:read", "doc:edit"], "extends": ["viewer"],
		"attributes": {"level": 9007199254740993}, "v1compat_settings": {"planted": 1}}`
	noItems = `{"data": [], "total_count": 0, "page_count": 0}`
)

// roleAnswers has a role that nobody has.
func roleAnswers(role string) planned {
	return planned{
		schemaAt + "/roles/editor":             role,
		schemaAt + "/resources":                `[]`,
		factsAt + "/role_assignments/detailed": noItems,
		factsAt + "/user_invites":              noItems,
	}
}

func TestPlanRefuses(t *testing.T) {
	t.Parallel()
	assignments := func(items ...string) planned {
		return planned{factsAt + "/role_assignments/detailed": fmt.Sprintf(
			`{"data": [%s], "total_count": %d, "page_count": 1}`,
			strings.Join(items, ","), len(items))}
	}
	const (
		inTenant   = `{"id": "1", "resource_instance": null}`
		onInstance = `{"id": "2", "resource_instance": {"id": "3"}}`
	)
	assign := `{"body": {"user": "dana", "role": "editor", "tenant": "acme"}}`
	for name, tt := range map[string]struct {
		answers              planned
		operation, arguments string
		want                 string
		// asks says that the plan asks Permit about the state before it is refused.
		asks bool
	}{
		"an operation that does not exist": {
			operation: "planted", arguments: `{}`, want: "There is no operation with this id.",
		},
		"an operation that reads": {
			operation: "get_role", arguments: `{"role_id": "editor"}`,
			want: "This operation only reads. Call the tool read for it.",
		},
		"a copy into an environment that is there": {
			operation: "copy_environment_async",
			arguments: `{"proj_id": "shop", "env_id": "prod",
				"body": {"target_env": {"existing": "planted"}}}`,
			want: "The arguments do not fit the operation. The value does not fit: body.",
		},
		"a copy that overwrites": {
			operation: "copy_environment_async",
			arguments: `{"proj_id": "shop", "env_id": "prod", "body": {"conflict_strategy":
				"overwrite", "target_env": {"new": {"key": "a", "name": "A"}}}}`,
			want: "The arguments do not fit the operation. The value does not fit: body.",
		},
		"a copy that deletes condition sets": {
			operation: "copy_environment_async",
			arguments: `{"proj_id": "shop", "env_id": "prod", "body": {
				"delete_target_only_condition_sets": true,
				"target_env": {"new": {"key": "a", "name": "A"}}}}`,
			want: "The arguments do not fit the operation. The value does not fit: body.",
		},
		"a copy that does not say into which new environment": {
			operation: "copy_environment_async",
			arguments: `{"proj_id": "shop", "env_id": "prod", "body": {"target_env": {}}}`,
			want:      "The arguments need body.target_env.new.key.",
		},
		"a copy into null": {
			operation: "copy_environment_async",
			arguments: `{"proj_id": "shop", "env_id": "prod",
				"body": {"target_env": {"new": null}}}`,
			want: "The arguments need body.target_env.new.key.",
		},
		"arguments that do not fit": {
			operation: "update_role", arguments: `{"body": {"planted": 1}}`,
			want: "The arguments do not fit the operation. Missing: role_id. The value does not" +
				" fit: body.",
		},
		"a create of what is there": {
			answers: roleAnswers(aRole), operation: "create_role",
			arguments: `{"body": {"key": "editor", "name": "Editor"}}`,
			want:      string(errExists), asks: true,
		},
		"an update of nothing": {
			operation: "update_role", arguments: `{"role_id": "editor", "body": {"name": "E"}}`,
			want: string(errGone), asks: true,
		},
		"a delete of nothing": {
			operation: "delete_role", arguments: `{"role_id": "editor"}`,
			want: string(errGone), asks: true,
		},
		"an addition to nothing": {
			operation: "assign_permissions_to_role",
			arguments: `{"role_id": "editor", "body": {"permissions": ["doc:read"]}}`,
			want:      string(errGone), asks: true,
		},
		"a delete of an assignment that is only on an instance": {
			answers: assignments(onInstance), operation: "unassign_role", arguments: assign,
			want: string(errGone), asks: true,
		},
		"a key that fits two objects": {
			answers: assignments(inTenant, inTenant), operation: "unassign_role",
			arguments: assign, want: string(errAmbiguous), asks: true,
		},
		"an object that can be on another page": {
			answers: planned{factsAt + "/role_assignments/detailed": `{"data": [` + inTenant +
				`], "total_count": 101, "page_count": 2}`},
			operation: "unassign_role", arguments: assign, want: string(errAmbiguous), asks: true,
		},
		"an assignment that is nowhere": {
			answers: assignments(inTenant), operation: "assign_role",
			arguments: `{"body": {"user": "dana", "role": "editor", "tenant": null}}`,
			want:      "One of these needs a value: tenant, resource_instance.",
		},
		"an empty filter": {
			answers: assignments(inTenant), operation: "unassign_role",
			arguments: `{"body": {"user": "", "role": "editor", "tenant": "acme"}}`,
			want:      string(errEmptyValue),
		},
		"a role of nobody has to have an id": {
			answers: roleAnswers(`{"key": "editor"}`), operation: "delete_role",
			arguments: `{"role_id": "editor"}`,
			want:      "Permit cannot be reached at the moment. Try again in a minute.", asks: true,
		}, "the role has no key": {
			answers: roleAnswers(`{"id": "` + roleID + `"}`), operation: "delete_role",
			arguments: `{"role_id": "editor"}`,
			want:      "Permit cannot be reached at the moment. Try again in a minute.", asks: true,
		},
		"a list that is none": {
			answers:   planned{factsAt + "/role_assignments/detailed": `{"planted": 1}`},
			operation: "unassign_role", arguments: assign,
			want: "Permit cannot be reached at the moment. Try again in a minute.", asks: true,
		},
		"a list that is too long to be read": {
			answers: planned{
				factsAt + "/role_assignments/detailed": "[" + strings.Repeat(" ", 4<<20) + "]",
			},
			operation: "unassign_role", arguments: assign, want: string(errLongAnswer), asks: true,
		},
		"an object that is none": {
			answers: roleAnswers(`"planted"`), operation: "delete_role",
			arguments: `{"role_id": "editor"}`,
			want:      "Permit cannot be reached at the moment. Try again in a minute.", asks: true,
		},
		"no access": {
			answers: roleAnswers("403"), operation: "delete_role",
			arguments: `{"role_id": "editor"}`,
			want: "You have no access to this at Permit. Ask an administrator of the" +
				" organization for it.", asks: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				b, asked := planBench(t, false, tt.answers)
				text, failed := b.call(toolPlan, planIn(tt.operation, tt.arguments))
				if !failed || !strings.HasPrefix(text, tt.want) {
					t.Errorf("the answer is %q (an error: %t), want %q", text, failed, tt.want)
				}
				if (len(asked()) > 0) != tt.asks {
					t.Errorf("the plan asked for %q", asked())
				}
				if all := text + b.logs.String(); strings.Contains(all, "planted\"") ||
					strings.Contains(text, "planted") {
					t.Errorf("the answer or the log repeats what came from outside: %s", all)
				}
			})
		})
	}
}

// TestPlanFindsARoleAmongThoseOnInstances has somebody with the role on so many instances that the
// one in the tenant is on the second page.
func TestPlanFindsARoleAmongThoseOnInstances(t *testing.T) {
	t.Parallel()
	const (
		at        = factsAt + "/role_assignments/detailed?"
		filters   = "per_page=100&role=editor&tenant=acme&user=dana"
		arguments = `{"body": {"user": "dana", "role": "editor", "tenant": "acme"}}`
	)
	first := make([]string, maxPageSize)
	for i := range first {
		first[i] = fmt.Sprintf(`{"id": "i%d", "resource_instance": {"id": "3"}}`, i)
	}
	page := func(items ...string) string {
		return `{"data": [` + strings.Join(items, ",") + `], "total_count": 101}`
	}
	answers := planned{
		at + filters: page(first...), at + "page=1&" + filters: page(first...),
		at + "page=2&" + filters: page(`{"id": "1", "resource_instance": null,
			"user": {"id": "u1", "key": "dana"}, "role": {"key": "editor"},
			"tenant": {"id": "t1", "key": "acme"}}`),
		at + "per_page=100&tenant=t1&user=u1": noItems,
	}
	b, _ := planBench(t, false, answers)
	if got := b.plan("unassign_role", arguments); got.Outcome != outcomeRemoved {
		t.Errorf("the plan to take it away is %+v", got)
	}
	if got := b.plan("assign_role", arguments); got.Outcome != outcomeUnchanged {
		t.Errorf("the plan to give it again is %+v", got)
	}
}

// TestPlanRefusesAKeyThatCannotBeLookedUp has the two keys that the pattern of Permit lets through
// and that a path cannot have.
func TestPlanRefusesAKeyThatCannotBeLookedUp(t *testing.T) {
	t.Parallel()
	b, asked := planBench(t, false, nil)
	for _, key := range []string{".", ".."} {
		text, failed := b.call(toolPlan, planIn("create_user", `{"body": {"key": "`+key+`"}}`))
		if !failed || text != string(errNewKey) || len(asked()) > 0 {
			t.Errorf("a user %q: %q, after asking for %q", key, text, asked())
		}
	}
	// Then it is not the new key, and the text must not say so.
	in := planIn("create_role", `{}`)
	in["arguments"] = map[string]any{
		"proj_id": "shop", "env_id": "shop/prod", "body": map[string]any{"key": "k", "name": "K"},
	}
	if text, failed := b.call(toolPlan, in); !failed || !strings.Contains(text, "slash") {
		t.Errorf("an environment with a slash: %q", text)
	}
}

func TestPlanOfNothing(t *testing.T) {
	t.Parallel()
	assigned := planned{factsAt + "/role_assignments/detailed": `{"data": [
		{"id": "1", "resource_instance": null}], "total_count": 1, "page_count": 1}`}
	for name, tt := range map[string]struct {
		answers              planned
		operation, arguments string
	}{
		"an assignment that is there": {
			assigned, "assign_role",
			`{"body": {"user": "dana", "role": "editor", "tenant": "acme"}}`,
		},
		"a relationship that is there": {
			planned{factsAt + "/relationship_tuples": `[{"id": "1"}]`},
			"create_relationship_tuple",
			`{"body": {"subject": "team:a", "relation": "parent", "object": "doc:b"}}`,
		},
		"the same values": {
			roleAnswers(aRole), "update_role",
			`{"role_id": "editor", "body": {"name": "Editor",
				"attributes": {"level": 9007199254740993}}}`,
		},
		"the same list in another order": {
			roleAnswers(aRole), "update_role",
			`{"role_id": "editor", "body": {"permissions": ["doc:edit", "doc:read"]}}`,
		},
		"a null that clears nothing": {
			roleAnswers(aRole), "update_role", `{"role_id": "editor", "body": {"extends": null}}`,
		},
		"no field": {roleAnswers(aRole), "update_role", `{"role_id": "editor", "body": {}}`},
		"a permission that the role has": {
			roleAnswers(aRole), "assign_permissions_to_role",
			`{"role_id": "editor", "body": {"permissions": ["doc:read"]}}`,
		},
		"a permission that the role does not have": {
			roleAnswers(aRole), "remove_permissions_from_role",
			`{"role_id": "editor", "body": {"permissions": ["doc:share"]}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b, _ := planBench(t, false, tt.answers)
			got := b.plan(tt.operation, tt.arguments)
			want := planOutput{
				Operation: tt.operation, OrganizationID: orgA, Outcome: outcomeUnchanged,
				Changes: []change.Difference{}, GoesAlong: []planAlong{}, Scope: got.Scope,
				Note: noteNothing,
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("the plan is %+v", got)
			}
		})
	}
}

// TestPlanOfAReplacement sees the plan say whether there is something to replace.
func TestPlanOfAReplacement(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		answers planned
		body    string
		outcome outcome
		changes []change.Difference
	}{
		"nobody is there": {
			nil, `{"key": "lee", "email": "lee@example.com"}`, outcomeCreated,
			[]change.Difference{
				{Path: "email", After: "lee@example.com"}, {Path: "key", After: "lee"},
			},
		},
		"somebody is there": {
			planned{factsAt + "/users/lee": `{"key": "lee", "email": "l@example.com",
				"first_name": "Lee", "attributes": {"level": 1}}`},
			`{"key": "lee", "email": "lee@example.com", "attributes": {}}`, outcomeChanged,
			[]change.Difference{
				{Path: "attributes.level", Before: json.Number("1")},
				{Path: "email", Before: "l@example.com", After: "lee@example.com"},
			},
		},
		"the same is there": {
			planned{factsAt + "/users/lee": `{"key": "lee", "email": "l@example.com"}`},
			`{"key": "lee"}`, outcomeUnchanged,
			[]change.Difference{},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b, _ := planBench(t, false, tt.answers)
			got := b.plan("replace_user", `{"user_id": "lee", "body": `+tt.body+`}`)
			if got.Outcome != tt.outcome || !reflect.DeepEqual(got.Changes, tt.changes) ||
				(got.PlanID == "") != (tt.outcome == outcomeUnchanged) {
				t.Errorf("the plan is %+v", got)
			}
		})
	}
}

// TestPlanSaysWhatIsAdded sends roles to a user who can have others: those stay, so the plan does
// not say that they are replaced.
func TestPlanSaysWhatIsAdded(t *testing.T) {
	t.Parallel()
	b, _ := planBench(t, false, planned{factsAt + "/users/lee": `{"key": "lee"}`})
	got := b.plan("replace_user", `{"user_id": "lee", "body": {"key": "lee",
		"role_assignments": [{"role": "editor", "tenant": "acme"}]}}`)
	want := []change.Difference{{Path: "role_assignments", After: []any{
		map[string]any{"role": "editor", "tenant": "acme"},
	}}}
	if !reflect.DeepEqual(got.Changes, want) || got.NotCompared != nil || got.Note != "" {
		t.Errorf("the plan is %+v", got)
	}
}

// TestPlanKeepsTheRulesThatAreThere sends a derived role rule that the role has. Permit does not
// change its when, so the plan must not say so.
func TestPlanKeepsTheRulesThatAreThere(t *testing.T) {
	t.Parallel()
	const (
		rule   = `{"role": "editor", "on_resource": "folder", "linked_by_relation": "parent"`
		strict = rule + `, "when": {"no_direct_roles_on_object": true}}`
		loose  = rule + `, "when": {"no_direct_roles_on_object": false}}`
		other  = `{"role": "owner", "on_resource": "folder", "linked_by_relation": "parent"}`
		role   = `{"id": "r1", "key": "viewer", "name": "V", "granted_to": {
			"users_with_role": [` + strict + `]}}`
	)
	answers := planned{
		schemaAt + "/roles/viewer": role, typeAt + "/roles/viewer": role,
		typeAt: `{"id": "` + docID + `", "key": "doc", "roles": {"viewer": ` + role + `}}`,
	}
	for operation, arguments := range map[string]string{
		"update_role":          `{"role_id": "viewer", "body": %s}`,
		"update_resource_role": `{"resource_id": "doc", "role_id": "viewer", "body": %s}`,
		"update_resource":      `{"resource_id": "doc", "body": {"roles": {"viewer": %s}}}`,
	} {
		for _, sent := range []string{rule + `}`, loose} {
			b, _ := planBench(t, false, answers)
			got := b.plan(operation, fmt.Sprintf(arguments,
				`{"name": "V", "granted_to": {"users_with_role": [`+sent+`]}}`))
			if got.Outcome != outcomeUnchanged || len(got.Changes) > 0 {
				t.Errorf("%s with %s changes %s", operation, sent, encoded(t, got.Changes))
			}
		}
		// A rule that is new comes with what it is sent with.
		b, _ := planBench(t, false, answers)
		got := b.plan(operation, fmt.Sprintf(arguments,
			`{"name": "V", "granted_to": {"users_with_role": [`+other+`, `+loose+`]}}`))
		if len(got.Changes) != 1 {
			t.Fatalf("%s with one more rule changes %s", operation, encoded(t, got.Changes))
		}
		sameJSON(t, encoded(t, got.Changes[0].After), `[`+other+`, `+strict+`]`)
	}
}

// TestPlanKeepsNumbers has integers that a float64 has no room for.
func TestPlanKeepsNumbers(t *testing.T) {
	t.Parallel()
	b, _ := planBench(t, false, roleAnswers(aRole))
	arguments := `{"role_id": "editor", "body": {"attributes": {"level": 9007199254740992}}}`
	got := b.plan("update_role", arguments)
	want := []change.Difference{{
		Path: "attributes.level", Before: json.Number("9007199254740993"),
		After: json.Number("9007199254740992"),
	}}
	if !reflect.DeepEqual(got.Changes, want) {
		t.Errorf("the changes are %+v", got.Changes)
	}
	// The plan is for exactly these arguments.
	b.ticket(got, arguments)
}

// TestPlanSaysWhatItCannotCompare sends a field that no read shows, even to clear it.
func TestPlanSaysWhatItCannotCompare(t *testing.T) {
	t.Parallel()
	b, _ := planBench(t, false, typeAnswers())
	for value, changes := range map[string]int{`null`: 0, `{"a": 1}`: 1} {
		got := b.plan("update_resource", `{"resource_id": "doc", "body": {"actions": {
			"read": {"attributes": `+value+`}, "print": {}}}}`)
		if !slices.Equal(got.NotCompared, []string{"actions.read.attributes"}) ||
			got.PlanID == "" || got.Note != noteUnseen || len(got.Changes) != changes {
			t.Errorf("the plan for %s is %+v", value, got)
		}
	}
}

func TestPlanNeedsTheScopeOfTheTier(t *testing.T) {
	t.Parallel()
	for operation, scope := range map[string]string{
		"assign_role": oauth.ScopeDataWrite, "create_role": oauth.ScopePolicyWrite,
		"delete_role": oauth.ScopeDelete,
	} {
		b, asked := planBench(t, false, nil)
		b.caller = member("dana", slices.DeleteFunc(slices.Clone(allScopes),
			func(granted string) bool { return granted == scope })...)
		text, failed := b.call(toolPlan, planIn(operation, `{}`))
		records := b.records()
		if !failed || !strings.Contains(text, scope) || len(asked()) > 0 ||
			len(records) != 1 || records[0]["outcome"] != string(audit.MissingScope) {
			t.Errorf("%s without %s answers %q, and is recorded as %v",
				operation, scope, text, records)
		}
	}
}

// TestPlanForASuperuser sees a superuser refused with the text that a write of theirs gets, before
// the plan asks Permit for anything.
func TestPlanForASuperuser(t *testing.T) {
	t.Parallel()
	answers := roleAnswers(aRole)
	answers["/v2/members/me"] = `{"id": "` + memberID + `", "is_superuser": true, "grants": [` +
		grantOf("org", "admin", orgA, "", "") + `]}`
	answers["/v2/projects"] = `[]`
	b, asked := planBench(t, false, answers)
	text, failed := b.call(toolPlan, planIn("delete_role", `{"role_id": "editor"}`))
	_, want := explain(permitapi.ErrSuperuser, false)
	// The list of projects is what opens the session of a superuser.
	if !failed || text != want || !slices.Equal(asked(), []string{"/v2/projects"}) {
		t.Errorf("the answer is %q after asking for %q", text, asked())
	}
}

// TestPlanAsksForTheScopeOfItsOperation checks what the HTTP server asks a client that shows forms
// for, before the tool runs: the scope of an operation that can be planned, and the usual one for
// any other.
func TestPlanAsksForTheScopeOfItsOperation(t *testing.T) {
	t.Parallel()
	c, err := defaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	for operation, want := range map[string]string{
		"create_user": oauth.ScopeDataWrite, "create_role": oauth.ScopePolicyWrite,
		"delete_role": oauth.ScopeDelete, "get_role": oauth.ScopeRead, "no_such": oauth.ScopeRead,
	} {
		got, _ := planChange(c).needs([]byte(`{"operation":"`+operation+`"}`), true)
		if got != want {
			t.Errorf("a plan of %s asks for %s, want %s", operation, got, want)
		}
	}
}

// TestPlanWithAnAPIKey needs no scope, and is for no caller.
func TestPlanWithAnAPIKey(t *testing.T) {
	t.Parallel()
	b, _ := planBench(t, true, roleAnswers(aRole))
	const arguments = `{"role_id": "editor"}`
	b.ticket(b.plan("delete_role", arguments), arguments)
}

// TestPlanIsForOneState changes what Permit answers and compares the states of the plans.
func TestPlanIsForOneState(t *testing.T) {
	t.Parallel()
	const (
		list  = factsAt + "/role_assignments/detailed"
		role  = schemaAt + "/roles/editor"
		item  = `{"id": "1", "user": {"key": "dana", "attributes": {"a": %d}}}`
		items = `{"data": [%s], "total_count": %d, "page_count": 1}`
		del   = `{"role_id": "editor"}`
		sets  = schemaAt + "/condition_sets/"
		setID = "10d00000-0000-4000-8000-000000000001"
		below = sets + setID + "/descendants"
		rules = factsAt + "/set_rules"
		types = schemaAt + "/resources"
		rule  = `"granted_to": {"users_with_role": [{"role": "editor", "on_resource": "__tenant",
			"linked_by_relation": "shop"}]}`
	)
	state := func(t *testing.T, path, answer string) plan.Digest {
		t.Helper()
		answers := roleAnswers(aRole)
		answers[list] = fmt.Sprintf(items, fmt.Sprintf(item, 1), 1)
		answers[sets+"__autogen_editor"] = `{"id": "` + setID + `", "type": "userset"}`
		answers[below], answers[rules] = `[]`, `[]`
		if path != "" {
			answers[path] = answer
		}
		b, _ := planBench(t, false, answers)
		return b.ticket(b.plan("delete_role", del), del).State
	}
	first := state(t, "", "")
	for name, tt := range map[string]struct {
		path, answer string
		same         bool
	}{
		"nothing is different": {"", "", true},
		"the permissions come in another order": {
			role, strings.Replace(aRole, `"doc:read", "doc:edit"`, `"doc:edit", "doc:read"`, 1),
			true,
		},
		"a user who has the role has other attributes": {
			list, fmt.Sprintf(items, fmt.Sprintf(item, 2), 1), true,
		},
		"the role has one more permission": {
			role, strings.Replace(aRole, `"doc:read"`, `"doc:read", "doc:share"`, 1), false,
		},
		"a field that is not shown is different": {
			role, strings.Replace(aRole, `"planted": 1`, `"planted": 2`, 1), false,
		},
		"another role has the key": {role, strings.Replace(aRole, "0001", "0002", 1), false},
		"another user has the role": {
			list, fmt.Sprintf(items, strings.Replace(fmt.Sprintf(item, 1), "dana", "lee", 1), 1),
			false,
		},
		"one more has the role": {
			list, fmt.Sprintf(items, fmt.Sprintf(item, 1), 2), false,
		},
		"somebody is invited with it": {
			factsAt + "/user_invites", fmt.Sprintf(items, `{"id": "2"}`, 1), false,
		},
		"a rule names the user set of the role": {rules, `[{"id": "3"}]`, false},
		"a set is below the user set of the role": {
			below, `[{"id": "` + roleID + `", "type": "userset"}]`, false,
		},
		"a derived role rule starts from the role": {
			types, `[{"id": "4", "key": "doc", "roles": {"viewer": {` + rule + `}}}]`, false,
		},
		"another role extends it": {
			types, `[{"id": "5", "key": "__tenant", "roles": {"admin": {"extends": ["editor"]}}}]`,
			false,
		},
		"a role of a resource type has its key": {
			types, `[{"id": "4", "key": "doc", "roles": {"editor": {"extends": []}, "admin":
				{"extends": ["editor"], ` + strings.Replace(rule, "__tenant", "doc", 1) + `}}}]`,
			true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := state(t, tt.path, tt.answer); (got == first) != tt.same {
				t.Errorf("the state is the same: %t", got == first)
			}
		})
	}
}

// TestPlanOfAConditionSetIsForOneState has a set, of which only what is shown matters, and whose
// conditions are data with an order.
func TestPlanOfAConditionSetIsForOneState(t *testing.T) {
	t.Parallel()
	const (
		at        = schemaAt + "/condition_sets/drafts"
		arguments = `{"condition_set_id": "drafts", "body": {"name": "B"}}`
		set       = `{"id": "c1", "key": "drafts", "name": "A", "type": "resourceset",
			"updated_at": "1", "render_issue": null, "resource": {"key": "r", "updated_at": "1"},
			"conditions": {"allOf": [{"a": 1}, {"b": 2}]}}`
	)
	state := func(set string) plan.Digest {
		b, _ := planBench(t, false, planned{at: set, at + "/descendants": `[]`})
		return b.ticket(b.plan("update_condition_set", arguments), arguments).State
	}
	first := state(set)
	if first != state(strings.ReplaceAll(set, `"updated_at": "1"`, `"updated_at": "2"`)) ||
		first != state(strings.Replace(set, `null`, `{"code": "x"}`, 1)) {
		t.Error("what moves by itself changes the state")
	}
	if first == state(strings.Replace(set, `{"a": 1}, {"b": 2}`, `{"b": 2}, {"a": 1}`, 1)) {
		t.Error("the state is the same with another order in data")
	}
}

func TestPlanSaysHowMuchGoesAlong(t *testing.T) {
	t.Parallel()
	list := func(n int, total string) string {
		var items []string
		for i := range n {
			items = append(items, fmt.Sprintf(`{"id": "%d", "planted": 1}`, i))
		}
		return `{"data": [` + strings.Join(items, ",") + `]` + total + `}`
	}
	for name, tt := range map[string]struct {
		answer string
		shown  int
		total  any
		more   bool
	}{
		"none":                      {list(0, `, "total_count": 0`), 0, 0, false},
		"all of them":               {list(20, `, "total_count": 20`), 20, 20, false},
		"more than are shown":       {list(21, `, "total_count": 21`), 20, 21, true},
		"more than one page":        {list(100, `, "total_count": 101`), 20, 101, true},
		"nobody says how many":      {list(3, ``), 3, nil, false},
		"a full page and no number": {list(100, ``), 20, nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			answers := roleAnswers(aRole)
			answers[factsAt+"/user_invites"] = tt.answer
			b, _ := planBench(t, false, answers)
			got := b.plan("delete_role", `{"role_id": "editor"}`).GoesAlong
			if len(got) != 5 {
				t.Fatalf("what goes along is %+v", got)
			}
			invites := got[1]
			var total any
			if invites.TotalCount != nil {
				total = *invites.TotalCount
			}
			if invites.What != "invites with the role" || len(invites.Items) != tt.shown ||
				total != tt.total || invites.More != tt.more ||
				strings.Contains(fmt.Sprint(invites.Items), "planted") {
				t.Errorf("%d of %v are shown, more: %t", len(invites.Items), total, invites.More)
			}
		})
	}
}

// TestPlanCountsAWholeList has a list that Permit sends as a whole for any page, with as many items
// as a page has: there are no more than these.
func TestPlanCountsAWholeList(t *testing.T) {
	t.Parallel()
	const at = schemaAt + "/condition_sets/staff"
	below := strings.Repeat(`{"id": "1"},`, maxPageSize)
	b, _ := planBench(t, false, planned{
		at:                  `{"id": "2", "key": "staff", "type": "userset"}`,
		at + "/descendants": "[" + strings.TrimSuffix(below, ",") + "]",
	})
	got := b.plan("update_condition_set",
		`{"condition_set_id": "staff", "body": {"name": "Staff"}}`).GoesAlong
	if len(got) != 1 || got[0].TotalCount == nil || *got[0].TotalCount != maxPageSize {
		t.Errorf("what goes along is %+v", got)
	}
}

// TestPlanLimitsItsAnswersTogether has answers that a plan can take one of, and not two. Decoded,
// each takes many times its size, and the lists of a plan come at once. The clock is a fake one, so
// no plan runs out of time however slow the machine is.
func TestPlanLimitsItsAnswersTogether(t *testing.T) {
	t.Parallel()
	const invites = factsAt + "/user_invites"
	long := `"planted": [` + strings.Repeat("{},", 200_000) + `{}]`
	p := &permit{
		t:   t,
		now: roleAnswers(`{"id": "` + roleID + `", "key": "editor", ` + long + `}`),
	}
	p.now[invites] = `{"data": [{"id": "1", ` + long + `}], "total_count": 1}`
	b, _ := applyBench(t, p)
	synctest.Test(t, func(t *testing.T) {
		b.t = t
		b.through(subjects{}, inProcess{p})
		deleteRole := planIn("delete_role", `{"role_id": "editor"}`)
		if text, failed := b.call(toolPlan, deleteRole); !failed || text != string(errLongAnswer) {
			t.Errorf("a plan with two long answers ends with %.200q", text)
		}
		// The next plan has room of its own.
		p.now[invites] = noItems
		if text, failed := b.call(toolPlan, deleteRole); failed {
			t.Errorf("a plan with one long answer ends with %q", text)
		}
	})
}

// TestPlanRefusesPolicyByItsID names parts of the policy by an id, which would be in the plan as it
// is, or hide what goes: Permit shows their keys.
func TestPlanRefusesPolicyByItsID(t *testing.T) {
	t.Parallel()
	const id = "ac710000-0000-4000-8000-000000000001"
	for operation, bodies := range map[string][]string{
		"create_role": {
			`{"body": {"key": "k", "name": "K", "permissions": ["doc:read", "ID"]}}`,
			`{"body": {"key": "k", "name": "K", "permissions": ["doc:read", "ID:read"]}}`,
			`{"body": {"key": "k", "name": "K", "permissions": ["doc:read", "doc:ID"]}}`,
			`{"body": {"key": "k", "name": "K", "extends": ["viewer", "ID"]}}`,
		},
		"update_role": {
			`{"role_id": "editor", "body": {"permissions": ["ID"]}}`,
			`{"role_id": "editor", "body": {"permissions": ["ID:read"]}}`,
			`{"role_id": "editor", "body": {"extends": ["ID"]}}`,
			`{"role_id": "editor", "body": {"granted_to": {"users_with_role": [
				{"role": "a", "on_resource": "b", "linked_by_relation": "c"},
				{"role": "ID", "on_resource": "b", "linked_by_relation": "c"}]}}}`,
			`{"role_id": "editor", "body": {"granted_to": {"users_with_role": [
				{"role": "a", "on_resource": "ID", "linked_by_relation": "c"}]}}}`,
			`{"role_id": "editor", "body": {"granted_to": {"users_with_role": [
				{"role": "a", "on_resource": "b", "linked_by_relation": "ID"}]}}}`,
		},
		"assign_permissions_to_role": {
			`{"role_id": "editor", "body": {"permissions": ["doc:read", "ID"]}}`,
		},
		"remove_permissions_from_role": {
			`{"role_id": "editor", "body": {"permissions": ["doc:read", "ID"]}}`,
		},
		"assign_role": {`{"body": {"user": "dana", "role": "ID", "tenant": "acme"}}`},
		"create_relationship_tuple": {
			`{"body": {"subject": "team:a", "relation": "ID", "object": "doc:b"}}`,
		},
		"create_user": {
			`{"body": {"key": "kim", "role_assignments": [
				{"role": "viewer", "tenant": "acme"}, {"role": "ID", "tenant": "acme"}]}}`,
		},
		"update_resource": {
			`{"resource_id": "doc", "body": {"relations": {"parent": "ID"}}}`,
			`{"resource_id": "doc", "body": {"roles": {"a": {"name": "A",
				"permissions": ["ID"]}}}}`,
			`{"resource_id": "doc", "body": {"roles": {"a": {"name": "A", "extends": ["ID"]}}}}`,
			`{"resource_id": "doc", "body": {"roles": {"a": {"name": "A", "granted_to": {
				"users_with_role": [
					{"role": "a", "on_resource": "b", "linked_by_relation": "ID"}]}}}}}`,
		},
		"replace_resource": {
			`{"resource_id": "doc", "body": {"name": "D", "actions": {},
				"relations": {"parent": "ID"}}}`,
		},
		"create_resource_role": {
			`{"resource_id": "doc", "body": {"key": "k", "name": "K", "permissions": ["ID"]}}`,
			`{"resource_id": "doc", "body": {"key": "k", "name": "K", "extends": ["ID"]}}`,
		},
		"create_resource_action_group": {
			`{"resource_id": "doc", "body": {"key": "k", "name": "K", "actions": ["ID"]}}`,
		},
		"assign_permissions_to_resource_role": {
			`{"resource_id": "doc", "role_id": "viewer", "body": {"permissions": ["ID"]}}`,
		},
		"assign_set_permissions": {
			`{"body": {"user_set": "staff", "permission": "doc:ID", "resource_set": "reports"}}`,
			`{"body": {"user_set": "staff", "permission": "doc:read", "resource_set": "ID"}}`,
		},
		"assign_role_to_user": {
			`{"user_id": "dana", "body": {"role": "ID", "tenant": "acme"}}`,
		},
		"assign_role_to_group": {
			`{"group_instance_key": "team:a", "body": {"role": "ID", "resource": "doc",
				"resource_instance": "b", "tenant": "acme"}}`,
			`{"group_instance_key": "team:a", "body": {"role": "viewer", "resource": "ID",
				"resource_instance": "b", "tenant": "acme"}}`,
		},
		"replace_user": {
			`{"user_id": "kim", "body": {"key": "kim", "role_assignments": [
				{"role": "ID", "tenant": "acme"}]}}`,
		},
		"bulk_assign_role": {
			`{"body": [{"user": "dana", "role": "ID", "tenant": "acme"}]}`,
		},
		"bulk_create_relationship_tuples": {
			`{"body": {"operations": [
				{"subject": "team:a", "relation": "ID", "object": "doc:b"}]}}`,
		},
	} {
		for _, body := range bodies {
			b, asked := planBench(t, false, roleAnswers(aRole))
			text, failed := b.call(toolPlan,
				planIn(operation, strings.ReplaceAll(body, "ID", id)))
			// Before it, a write on many objects says which one it is about.
			if !failed || !strings.HasSuffix(text, string(errPolicyID)) || len(asked()) > 0 {
				t.Errorf(
					"%s with %s answers %s after asking for %q",
					operation,
					body,
					text,
					asked(),
				)
			}
		}
	}
}

// TestPlanRefusesTheRoleOfAllMembers has the role that Permit gives to every member of a tenant. It
// lists none of them, so a plan would say that nobody has the role.
func TestPlanRefusesTheRoleOfAllMembers(t *testing.T) {
	t.Parallel()
	const role = `{"id": "10600000-0000-4000-8000-000000000009", "key": "tenant-association"}`
	answers := roleAnswers(aRole)
	answers[schemaAt+"/roles/members"] = role
	answers[schemaAt+"/resources/__tenant"] = `{"id": "n1", "key": "__tenant", "roles": {}}`
	answers[schemaAt+"/resources/doc"] = `{"id": "n2", "key": "doc", "roles": {}}`
	answers[factsAt+"/role_assignments/detailed"] = noItems
	const (
		grant  = `{"role_id": "members", "body": {"permissions": ["doc:read"]}}`
		assign = `{"body": {"user": "dana", "role": "tenant-association", "tenant": "acme"}}`
		others = `{"resource_id": "__tenant", "body": {"roles": {"admin": {"name": "A"}}}}`
	)
	for arguments, operation := range map[string]string{
		`{"role_id": "members"}`: "delete_role", grant: "update_role", assign: "assign_role",
		others: "update_resource",
	} {
		b, _ := planBench(t, false, answers)
		if text, failed := b.call(toolPlan, planIn(operation, arguments)); !failed ||
			text != string(errMembership) {
			t.Errorf("%s with %s answers %s", operation, arguments, text)
		}
	}
	b, _ := planBench(t, false, answers)
	b.plan("update_resource", `{"resource_id": "doc", "body": {"roles": {"a": {"name": "A"}}}}`)
	b.plan("update_resource", `{"resource_id": "__tenant", "body": {"roles": {
		"tenant-association": {"name": "Members"}}}}`)
}

// TestPlanRefusesARoleOnATenant has a role on the resource instance that stands for a tenant, and
// one on an instance whose type has its id.
func TestPlanRefusesARoleOnATenant(t *testing.T) {
	t.Parallel()
	const (
		assignedAt = factsAt + "/role_assignments/detailed"
		item       = "Item 0 of the list, counted from 0: "
		there      = `{"id": "1", "user": {"id": "2", "key": "dana"}, "tenant": {"id": "3"},
			"resource_instance": {"id": "4", "key": "globex", "resource": "__tenant"}}`
	)
	for object, want := range map[string]inputError{
		"__tenant:globex": errOnTenant, docID + ":globex": errPolicyID,
	} {
		role := `{"role": "admin", "tenant": "acme", "resource_instance": "` + object + `"`
		b, _ := planBench(t, false, planned{assignedAt: noItems})
		b.refuses("assign_role", `{"body": `+role+`, "user": "dana"}}`, want)
		b.refuses("assign_role_to_user", `{"user_id": "dana", "body": `+role+`}}`, want)
		b.refuses("bulk_assign_role", `{"body": [`+role+`, "user": "dana"}]}`, item+want)
		user := `{"key": "kim", "role_assignments": [
			{"role": "viewer", "tenant": "acme"}, ` + role + `}]}`
		b.refuses("create_user", `{"body": `+user+`}`, want)
		b.refuses("replace_user", `{"user_id": "kim", "body": `+user+`}`, want)
		b.refuses("add_user_to_tenant", `{"tenant_id": "acme", "body": `+user+`}`, want)
		for _, bulk := range []string{"bulk_create_users", "bulk_replace_users"} {
			b.refuses(bulk, `{"body": {"operations": [`+user+`]}}`, item+want)
		}
	}
	// One that is there can go, and another instance can have the key of a tenant.
	const assigned = `{"body": {"user": "dana", "role": "admin", "tenant": "acme",
		"resource_instance": "TYPE:globex"}}`
	b, _ := planBench(t, false, planned{
		assignedAt: `{"data": [` + there + `], "total_count": 1, "page_count": 1}`,
	})
	b.plan("unassign_role", strings.Replace(assigned, "TYPE", "__tenant", 1))
	b, _ = planBench(t, false, planned{assignedAt: noItems})
	b.plan("assign_role", strings.Replace(assigned, "TYPE", "doc", 1))
}

// TestPlanTakesIDsAsKeys has a user, a tenant and an instance whose keys look like an id.
func TestPlanTakesIDsAsKeys(t *testing.T) {
	t.Parallel()
	const id = "ac710000-0000-4000-8000-000000000001"
	answers := planned{
		factsAt + "/role_assignments/detailed": noItems,
		factsAt + "/relationship_tuples":       `[]`,
	}
	for operation, body := range map[string]string{
		"assign_role": `{"user": "ID", "role": "viewer", "tenant": "ID",
			"resource_instance": "ID"}`,
		"create_user": `{"key": "ID", "role_assignments": [{"role": "viewer", "tenant": "ID"}]}`,
		"create_relationship_tuple": `{"subject": "ID", "relation": "parent", "object": "ID",
			"tenant": "ID"}`,
	} {
		b, _ := planBench(t, false, answers)
		b.plan(operation, `{"body": `+strings.ReplaceAll(body, "ID", id)+`}`)
	}
}

// TestIsID has the ways to write an id that Permit reads, and keys that are none.
func TestIsID(t *testing.T) {
	t.Parallel()
	const id = "ac710000-0000-4000-8000-000000000001"
	for text, want := range map[string]bool{
		id: true, "{" + id + "}": true, "urn:uuid:" + id: true, "uuid:" + id: true,
		strings.ToUpper(id): true, strings.ReplaceAll(id, "-", ""): true,
		"0xac7_00-0000-4000-8000-000000000001":      true,
		" c710000-0000-4000-8000-00000000000\u0661": true,
		"":       false,
		"viewer": false, id + "0": false, "doc:" + id: false,
		"ac710000:00004000800000000000001": false, "a_key_that_has_32_characters_too": false,
	} {
		if isID(text) != want {
			t.Errorf("%q is an id: %t", text, !want)
		}
	}
}

// TestHasIDFollowsAnyKey has a path as the catalog can have it, which no entry has yet.
func TestHasIDFollowsAnyKey(t *testing.T) {
	t.Parallel()
	const id = "ac710000-0000-4000-8000-000000000001"
	body := map[string]any{"roles": map[string]any{
		id: map[string]any{"name": id}, "b": map[string]any{"extends": []any{"viewer", id}},
	}}
	for path, want := range map[string]bool{
		"roles.*.extends": true, "roles.b.extends": true, "roles.*.permissions": false,
		"roles": false, "roles.*": false,
	} {
		if hasID(body, strings.Split(path, ".")) != want {
			t.Errorf("there is an id at %s: %t", path, !want)
		}
	}
}

// TestPlanSaysWhetherItIsTheLastRole takes away a role that is the only one, and one that is not.
func TestPlanSaysWhetherItIsTheLastRole(t *testing.T) {
	t.Parallel()
	const (
		at        = factsAt + "/role_assignments/detailed?per_page=100&"
		arguments = `{"body": {"user": "dana", "role": "editor", "tenant": "acme"}}`
		editor    = `{"id": "1", "user": {"id": "u1"}, "tenant": {"id": "t1"}}`
		viewer    = `{"id": "2", "user": {"id": "u1"}, "tenant": {"id": "t1"}}`
		page      = `{"data": [%s], "total_count": %d}`
	)
	states := map[plan.Digest]bool{}
	for total, all := range map[int]string{1: editor, 2: editor + "," + viewer} {
		b, _ := planBench(t, false, planned{
			at + "role=editor&tenant=acme&user=dana": fmt.Sprintf(page, editor, 1),
			at + "tenant=t1&user=u1":                 fmt.Sprintf(page, all, total),
		})
		out := b.plan("unassign_role", arguments)
		if got := out.GoesAlong[0]; *got.TotalCount != total || len(got.Items) != total {
			t.Errorf("of %d roles the plan shows %+v", total, got)
		}
		states[b.ticket(out, arguments).State] = true
	}
	if len(states) != 2 {
		t.Error("the state is the same whether or not it is the last role")
	}
}

// TestPlanHidesNoAccess has so many attributes that what gives access has no room. JSON writes six
// bytes for each "<", so the arguments are short.
func TestPlanHidesNoAccess(t *testing.T) {
	t.Parallel()
	b, _ := planBench(t, false, nil)
	got := b.plan("create_user", `{"body": {"key": "kim", "attributes": {"a": "`+
		strings.Repeat("<", (maxDataBytes-40)/6)+`"},
		"role_assignments": [{"role": "admin", "tenant": "acme"}]}}`)
	// The key and the role are missing.
	if got.Note != fmt.Sprintf(noteCutChanges, 2)+" "+noteNoPlan ||
		got.PlanID != "" || got.ApplyWith != "" || got.ExpiresAt != "" {
		t.Errorf("the note is %q, the plan id %q", got.Note, got.PlanID)
	}
}

// TestPlanHasASize has more to say than fits into a result, and says so.
func TestPlanHasASize(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", maxDataBytes)
	b, _ := planBench(t, false, roleAnswers(aRole))
	got := b.plan("update_role", `{"role_id": "editor", "body": {"name": "E",
		"attributes": {"a": "`+long+`", "level": 1}}}`)
	want := []change.Difference{
		{Path: "attributes.a"},
		{
			Path:   "attributes.level",
			Before: json.Number("9007199254740993"),
			After:  json.Number("1"),
		},
		{Path: "name", Before: "Editor", After: "E"},
	}
	if !reflect.DeepEqual(got.Changes, want) || got.PlanID != "" ||
		got.Note != fmt.Sprintf(noteLongValues, 1)+" "+noteNoPlan {
		t.Errorf("the changes are %+v, and the note %q", got.Changes, got.Note)
	}

	attributes := map[string]int{}
	for i := range 3000 {
		attributes[fmt.Sprintf("an_attribute_with_a_long_name_%d", i)] = i
	}
	text, err := json.Marshal(attributes)
	if err != nil {
		t.Fatal(err)
	}
	b, _ = planBench(t, false, roleAnswers(aRole))
	got = b.plan("update_role", `{"role_id": "editor", "body": {"attributes": `+string(text)+`}}`)
	encoded, err := json.Marshal(got.Changes)
	if err != nil {
		t.Fatal(err)
	}
	// One attribute of the role goes away.
	cut := 3001 - len(got.Changes)
	if len(encoded) > maxDataBytes+1 || cut <= 0 ||
		!strings.HasSuffix(got.Note, fmt.Sprintf(noteCutChanges, cut)+" "+noteNoPlan) {
		t.Errorf("%d changes with %d bytes are shown, and the note is %q",
			len(got.Changes), len(encoded), got.Note)
	}

	// The lists get what the changes leave.
	answers := roleAnswers(
		strings.Replace(aRole, "9007199254740993", `"`+long[:maxDataBytes-2000]+`"`, 1),
	)
	answers[factsAt+"/user_invites"] = `{"data": [{"id": "1"}, {"id": "` + long[:2000] +
		`"}, {"id": "3"}], "total_count": 3, "page_count": 1}`
	b, _ = planBench(t, false, answers)
	got = b.plan("delete_role", `{"role_id": "editor"}`)
	invites := got.GoesAlong[1]
	if len(invites.Items) != 1 || !invites.More || *invites.TotalCount != 3 {
		t.Errorf("%d of %d invites are shown", len(invites.Items), *invites.TotalCount)
	}
}

func TestPlanIsRecorded(t *testing.T) {
	t.Parallel()
	b, _ := planBench(t, false, planned{schemaAt + "/roles/" + roleID: aRole})
	b.plan("assign_permissions_to_role",
		`{"role_id": "`+roleID+`", "body": {"permissions": ["doc:planted"]}}`)
	records := b.records()
	if len(records) != 1 {
		t.Fatalf("there are %d records", len(records))
	}
	got := records[0]
	if got["tool"] != toolPlan || got["operation"] != "assign_permissions_to_role" ||
		got["tier"] != "read" || got["outcome"] != string(audit.OK) ||
		got["organization"] != orgA ||
		!strings.Contains(fmt.Sprint(got["target_ids"]), roleID) {
		t.Errorf("the record is %v", got)
	}
	if strings.Contains(b.logs.String(), "planted") {
		t.Errorf("the log holds an argument: %s", b.logs)
	}
}

// TestToolsForAnOperation asks a server that only reads and one that writes.
func TestToolsForAnOperation(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		changes *Changes
		// tools are the ones to call for a read and for a write.
		tools   [2]any
		refusal string
	}{
		"a server that reads": {nil, [2]any{"read", nil}, noteCannotRun},
		"a server that writes": {
			&Changes{Plans: planSigner()},
			[2]any{"read", "plan_change"},
			"This operation changes something. Call the tool plan_change for it.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b, _ := planBench(t, false, nil)
			b.registry.deps.Changes = tt.changes
			for i, operation := range []string{"get_role", "delete_role"} {
				got := describeText(t, b, operation)
				if _, noted := got["note"]; got["run_with"] != tt.tools[i] ||
					noted != (tt.tools[i] == nil) {
					t.Errorf("%s runs with %v, and the note is %v",
						operation, got["run_with"], got["note"])
				}
			}
			text, failed := b.call(toolRead, planIn("delete_role", `{"role_id": "editor"}`))
			if !failed || text != tt.refusal {
				t.Errorf("read answers %q to a write", text)
			}
		})
	}
}

// TestToolsThatChangeAreThereToWriteOnly compares the tools of the two kinds of servers.
func TestToolsThatChangeAreThereToWriteOnly(t *testing.T) {
	t.Parallel()
	names := func(changes *Changes) []string {
		var found []string
		for _, info := range Register(newBench(t, false, nil).server, Deps{Changes: changes}) {
			found = append(found, info.Name)
		}
		return found
	}
	reads := names(nil)
	writes := names(&Changes{Plans: planSigner()})
	slices.Sort(reads)
	slices.Sort(writes)
	only := slices.DeleteFunc(slices.Clone(writes),
		func(name string) bool { return slices.Contains(reads, name) })
	want := []string{
		"apply_admin_change", "apply_data_change", "apply_delete", "apply_policy_change", toolPlan,
	}
	if !slices.Equal(only, want) || len(writes) != len(reads)+len(want) {
		t.Errorf("a server that reads has %q, and one that writes %q", reads, writes)
	}
}

// TestEveryChangeIsPlannedWithoutAWrite sees that each operation with a Change has a case, whose
// requests are all reads. TestWireCases sees that a plan sends these and no others.
func TestEveryChangeIsPlannedWithoutAWrite(t *testing.T) {
	t.Parallel()
	c, err := defaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	cases, err := loadPlanCases()
	if err != nil {
		t.Fatal(err)
	}
	planned := map[string]bool{}
	for _, one := range cases {
		for _, request := range one.Requests {
			if request.Method != http.MethodGet || request.Body != nil {
				t.Errorf("%s sends %s", one.title(), request)
			}
		}
		var result struct {
			ApplyWith string `json:"apply_with"`
		}
		if err := json.Unmarshal(one.Result, &result); err != nil {
			t.Fatal(err)
		}
		planned[one.Operation] = planned[one.Operation] || result.ApplyWith != ""
	}
	for _, operation := range c.Operations() {
		if operation.Change != nil && !planned[operation.ID] {
			t.Errorf("no case has a plan of %s", operation.ID)
		}
	}
}

// TestEveryChangeIsApplied sees that each operation with a Change has a case of its apply too.
func TestEveryChangeIsApplied(t *testing.T) {
	t.Parallel()
	c, err := defaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	cases, err := loadApplyCases()
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range c.Operations() {
		if operation.Change != nil && !slices.ContainsFunc(cases,
			func(one wireCase) bool { return one.Operation == operation.ID }) {
			t.Errorf("no case applies a plan of %s", operation.ID)
		}
	}
}

// TestPlanTakesNoLongerThanAnApply has an update that takes 24 roles away at a Permit that is slow.
// An apply has stateTime for the same reads, so a plan that needs more could never be applied.
func TestPlanTakesNoLongerThanAnApply(t *testing.T) {
	t.Parallel()
	roles := make([]string, 24)
	for i := range roles {
		roles[i] = fmt.Sprintf(`"r%d": {"id": "r%d", "key": "r%d"}`, i, i, i)
	}
	answers := typeAnswers()
	answers[typeAt] = `{"id": "` + docID + `", "key": "doc", "roles": {` +
		strings.Join(roles, ",") + `}}`
	p := &permit{t: t, now: answers}
	b, _ := applyBench(t, p)
	synctest.Test(t, func(t *testing.T) {
		b.t = t
		b.through(subjects{}, hooked{inProcess{p}, func(r *http.Request) *http.Response {
			if strings.HasPrefix(r.URL.Path, factsAt) || strings.HasPrefix(r.URL.Path, schemaAt) {
				select {
				case <-time.After(2 * time.Second):
				case <-r.Context().Done():
				}
			}
			return nil
		}})
		start := time.Now()
		text, failed := b.call(toolPlan, planIn("update_resource",
			`{"resource_id": "doc", "body": {"roles": {}}}`))
		// Permit answered each read, so nobody hears that it cannot be reached.
		if !failed || text != textSlow {
			t.Errorf("the answer is %q", text)
		}
		if outcome := b.lastRecord()["outcome"]; outcome != string(audit.Unavailable) {
			t.Errorf("the outcome is %v", outcome)
		}
		if took := time.Since(start); took != stateTime {
			t.Errorf("it took %s", took)
		}
	})
}
