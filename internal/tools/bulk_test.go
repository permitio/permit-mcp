package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/permitio/permit-mcp/v2/internal/plan"
)

const (
	// aUser and anInstance are what Permit shows of them.
	aUser = `{"id": "10a00000-0000-4000-8000-000000000001", "key": "dana",
		"email": "dana@example.com", "first_name": "Dana", "attributes": {"a": 1, "b": 2}}`
	anInstance = `{"data": [{"id": "10b00000-0000-4000-8000-000000000001", "key": "report",
		"resource": "doc", "tenant": "acme", "attributes": {"a": 1}}], "total_count": 1,
		"page_count": 1}`

	usersAt     = factsAt + "/users/"
	tenantsAt   = factsAt + "/tenants"
	instancesAt = factsAt + "/resource_instances/detailed"
	assignedAt  = factsAt + "/role_assignments/detailed"
	tuplesAt    = factsAt + "/relationship_tuples"
)

// tenantAcme has one tenant, which the cache of Permit and the list of tenants both have.
var tenantAcme = planned{
	tenantsAt + "/acme": `{"id": "1", "key": "acme"}`, tenantsAt: `[{"id": "1", "key": "acme"}]`,
}

// one returns the page with one item that has the id.
func one(id string) string {
	return `{"data": [{"id": "` + id + `"}], "total_count": 1, "page_count": 1}`
}

// editorOfDana is the path of the read of one role assignment.
const editorOfDana = assignedAt + "?per_page=100&role=editor&tenant=acme&user=dana"

// tupleOf returns the path of the read of a relationship.
func tupleOf(subject, object string) string {
	return tuplesAt + "?object=doc%3A" + object + "&per_page=100&relation=parent&subject=doc%3A" +
		subject
}

// wantItems compares the items of a plan with a JSON text.
func wantItems(t *testing.T, got planOutput, want string) {
	t.Helper()
	encoded, err := json.Marshal(got.Items)
	if err != nil {
		t.Fatal(err)
	}
	items, err := decodeExact(encoded)
	if err != nil {
		t.Fatal(err)
	}
	wanted, err := decodeExact([]byte(want))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(items, wanted) {
		t.Errorf("the items are %s", encoded)
	}
}

// TestPlanOfItems has the rule of each bulk write for what a call does to what is there.
func TestPlanOfItems(t *testing.T) {
	t.Parallel()
	const (
		editor  = `{"index": 0, "item": {"key": "editor"}, "outcome": "changed", "changes": [`
		dana    = `{"index": 0, "item": {"key": "dana"}, "outcome": "changed", "changes": [`
		report  = `{"index": 0, "item": {"key": "report", "resource": "doc"}, `
		cleared = `{"path": "attributes.level", "before": 9007199254740993},
			{"path": "permissions", "removed": ["doc:edit", "doc:read"]}`
	)
	role := func(fields string) string {
		return `{"operations": [{"key": "editor", "name": "Editor"` + fields + `}]}`
	}
	roles := roleAnswers(aRole)
	users := planned{usersAt + "dana": aUser}
	instances := planned{instancesAt + "?per_page=100&resource=doc&search=report": anInstance}
	for name, tt := range map[string]struct {
		answers         planned
		operation, body string
		outcome         outcome
		want            string
	}{
		"a role without permissions loses all": {
			roles, "bulk_create_or_replace_roles", role(``), outcomeChanged,
			`[` + editor + cleared + `]}]`,
		},
		"null permissions are none": {
			roles, "bulk_create_or_replace_roles", role(`, "permissions": null`), outcomeChanged,
			`[` + editor + cleared + `]}]`,
		},
		"a role without a description loses it": {
			planned{schemaAt + "/roles/editor": `{"key": "editor", "name": "Editor",
				"description": "Edits", "permissions": ["doc:read"]}`},
			"bulk_create_or_replace_roles", role(`, "permissions": ["doc:read"]`), outcomeChanged,
			`[` + editor + `{"path": "description", "before": "Edits"}]}]`,
		},
		"null extends stays": {
			roles, "bulk_create_or_replace_roles", role(`, "extends": null`), outcomeChanged,
			`[` + editor + cleared + `]}]`,
		},
		"no extends clears": {
			roles, "bulk_create_or_replace_roles", role(`, "extends": [], "resource": null,
				"permissions": ["doc:read", "doc:edit"],
				"attributes": {"level": 9007199254740993}`),
			outcomeChanged, `[` + editor + `{"path": "extends", "removed": ["viewer"]}]}]`,
		},
		"a role of a resource type and one of tenants": {
			planned{
				schemaAt + "/resources/doc/roles/editor": `{"id": "1", "key": "editor",
					"resource": "doc", "name": "Editor", "permissions": ["read"]}`,
				schemaAt + "/roles/editor": `{"id": "2", "key": "editor", "name": "Editor",
					"permissions": ["doc:edit"]}`,
			},
			"bulk_create_or_replace_roles", `{"operations": [
				{"key": "editor", "name": "Editor", "resource": "doc"},
				{"key": "editor", "name": "Editor"}, {"key": "viewer", "name": "Viewer"}]}`,
			outcomeChanged, `[
				{"index": 0, "item": {"key": "editor", "resource": "doc"}, "outcome": "changed",
					"changes": [{"path": "permissions", "removed": ["read"]}]},
				{"index": 1, "item": {"key": "editor"}, "outcome": "changed",
					"changes": [{"path": "permissions", "removed": ["doc:edit"]}]},
				{"index": 2, "item": {"key": "viewer"}, "outcome": "created", "changes": [
					{"path": "key", "after": "viewer"}, {"path": "name", "after": "Viewer"}]}]`,
		},
		"a user keeps what is left out, and null clears": {
			users, "bulk_replace_users", `{"operations": [{"key": "dana", "first_name": null}]}`,
			outcomeChanged, `[` + dana + `{"path": "first_name", "before": "Dana"}]}]`,
		},
		"the attributes of a user are replaced": {
			users, "bulk_replace_users",
			`{"operations": [{"key": "dana", "attributes": {"a": 1}}]}`,
			outcomeChanged, `[` + dana + `{"path": "attributes.b", "before": 2}]}]`,
		},
		"the roles of a user are added": {
			users, "bulk_replace_users", `{"operations": [
				{"key": "dana", "role_assignments": [{"role": "editor", "tenant": "acme"}]}]}`,
			outcomeChanged, `[` + dana + `{"path": "role_assignments", "after": [
				{"role": "editor", "tenant": "acme"}]}]}]`,
		},
		"an instance without attributes loses all": {
			instances, "bulk_replace_resource_instances",
			`{"operations": [{"key": "report", "resource": "doc", "tenant": "acme"}]}`,
			outcomeChanged, `[` + report + `"outcome": "changed", "changes": [
				{"path": "attributes.a", "before": 1}]}]`,
		},
		"an instance that never had attributes": {
			planned{instancesAt: strings.Replace(anInstance, `{"a": 1}`, `{}`, 1)},
			"bulk_replace_resource_instances",
			`{"operations": [{"key": "report", "resource": "doc", "tenant": "acme"}]}`,
			outcomeUnchanged, `[` + report + `"outcome": "unchanged", "changes": []}]`,
		},
		"assignments that exist are skipped": {
			planned{
				editorOfDana: one("1"), assignedAt: noItems,
				usersAt + "dana": aUser,
			},
			"bulk_assign_role", `[{"user": "dana", "role": "editor", "tenant": "acme"},
				{"user": "dana", "role": "viewer", "tenant": "acme"}]`,
			outcomeCreated, `[
				{"index": 0, "item": {"user": "dana", "role": "editor", "tenant": "acme"},
					"outcome": "unchanged", "changes": []},
				{"index": 1, "item": {"user": "dana", "role": "viewer", "tenant": "acme"},
					"outcome": "created", "changes": [{"path": "role", "after": "viewer"},
						{"path": "tenant", "after": "acme"}, {"path": "user", "after": "dana"}]}]`,
		},
		"assignments that do not exist are skipped": {
			planned{editorOfDana: one("1"), assignedAt: noItems},
			"bulk_unassign_role", `[{"user": "dana", "role": "editor", "tenant": "acme"},
				{"user": "dana", "role": "viewer", "tenant": "acme"}]`,
			outcomeRemoved, `[
				{"index": 0, "item": {"user": "dana", "role": "editor", "tenant": "acme"},
					"outcome": "removed", "changes": [{"path": "id", "before": "1"}]},
				{"index": 1, "item": {"user": "dana", "role": "viewer", "tenant": "acme"},
					"outcome": "not_there", "changes": []}]`,
		},
		"relationships that exist are skipped": {
			planned{tupleOf("a", "b"): `[{"id": "1"}]`, tuplesAt: `[]`},
			"bulk_create_relationship_tuples", `{"operations": [
				{"subject": "doc:a", "relation": "parent", "object": "doc:b"},
				{"subject": "doc:a", "relation": "parent", "object": "doc:c"}]}`,
			outcomeCreated, `[
				{"index": 0, "item": {"subject": "doc:a", "relation": "parent",
					"object": "doc:b"}, "outcome": "unchanged", "changes": []},
				{"index": 1, "item": {"subject": "doc:a", "relation": "parent",
					"object": "doc:c"}, "outcome": "created", "changes": [
						{"path": "object", "after": "doc:c"},
						{"path": "relation", "after": "parent"},
						{"path": "subject", "after": "doc:a"}]}]`,
		},
		"relationships that do not exist are skipped": {
			planned{
				tupleOf("a", "b"): `[{"id": "1"}]`, tuplesAt: `[]`,
				factsAt + "/resource_instances/doc:a": `{"id": "i1"}`,
				factsAt + "/resource_instances/doc:c": `{"id": "i3"}`,
			},
			"bulk_delete_relationship_tuples", `{"idents": [
				{"subject": "doc:a", "relation": "parent", "object": "doc:b"},
				{"subject": "doc:a", "relation": "parent", "object": "doc:c"}]}`,
			outcomeRemoved, `[
				{"index": 0, "item": {"subject": "doc:a", "relation": "parent",
					"object": "doc:b"}, "outcome": "removed",
					"changes": [{"path": "id", "before": "1"}]},
				{"index": 1, "item": {"subject": "doc:a", "relation": "parent",
					"object": "doc:c"}, "outcome": "not_there", "changes": []}]`,
		},
		"a relationship that has another name than its instances": {
			planned{
				tupleOf("a", "b"): `[]`, factsAt + "/resource_instances/doc:a": `{"id": "i1"}`,
				factsAt + "/resource_instances/doc:b":                           `{"id": "i2"}`,
				tuplesAt + "?object=i2&per_page=100&relation=parent&subject=i1": `[{"id": "1"}]`,
			},
			"bulk_delete_relationship_tuples", `{"idents": [
				{"subject": "doc:a", "relation": "parent", "object": "doc:b"}]}`,
			outcomeRemoved, `[
				{"index": 0, "item": {"subject": "doc:a", "relation": "parent",
					"object": "doc:b"}, "outcome": "removed",
					"changes": [{"path": "id", "before": "1"}]}]`,
		},
		"users that do not exist are skipped": {
			planned{usersAt + "lee": `{"key": "lee"}`},
			"bulk_delete_users",
			`{"idents": ["nobody", "lee"]}`, outcomeRemoved, `[
				{"index": 0, "item": {"ident": "nobody"}, "outcome": "not_there", "changes": []},
				{"index": 1, "item": {"ident": "lee"}, "outcome": "removed", "changes": [
					{"path": "key", "before": "lee"}]}]`,
		},
		"instances that do not exist are skipped": {
			planned{factsAt + "/resource_instances/doc:a": `{"id": "1", "key": "a"}`},
			"bulk_delete_resource_instances", `{"idents": ["doc:a", "doc:b"]}`,
			outcomeRemoved, `[
				{"index": 0, "item": {"ident": "doc:a"}, "outcome": "removed", "changes": [
					{"path": "id", "before": "1"}, {"path": "key", "before": "a"}]},
				{"index": 1, "item": {"ident": "doc:b"}, "outcome": "not_there", "changes": []}]`,
		},
		"tenants": {
			tenantAcme,
			"bulk_delete_tenants", `{"idents": ["acme"]}`, outcomeRemoved, `[
				{"index": 0, "item": {"ident": "acme"}, "outcome": "removed", "changes": [
					{"path": "id", "before": "1"}, {"path": "key", "before": "acme"}]}]`,
		},
		"a tenant that only the cache still has": {
			planned{tenantsAt + "/acme": `{"id": "1", "key": "acme"}`, tenantsAt: `[]`},
			"bulk_create_tenants", `{"operations": [{"key": "acme", "name": "Acme"}]}`,
			outcomeCreated, `[
				{"index": 0, "item": {"key": "acme"}, "outcome": "created", "changes": [
					{"path": "key", "after": "acme"}, {"path": "name", "after": "Acme"}]}]`,
		},
		"nothing of it is there": {
			nil, "bulk_delete_users", `{"idents": ["nobody"]}`, outcomeUnchanged,
			`[{"index": 0, "item": {"ident": "nobody"}, "outcome": "not_there", "changes": []}]`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b, _ := planBench(t, false, tt.answers)
			got := b.plan(tt.operation, `{"body": `+tt.body+`}`)
			wantItems(t, got, tt.want)
			// What is about one object says nothing about many.
			if got.Outcome != tt.outcome || len(got.Changes) > 0 || got.GoesAlong != nil ||
				(got.PlanID == "") != (tt.outcome == outcomeUnchanged) {
				t.Errorf("the plan is %+v", got)
			}
		})
	}
}

// TestPlanOfItemsSaysWhatItLeavesOut sees the plan of a bulk delete say that it did not look for
// what goes along, and that of roles that some of what it shows as removed stays.
func TestPlanOfItemsSaysWhatItLeavesOut(t *testing.T) {
	t.Parallel()
	b, _ := planBench(t, false, planned{
		usersAt + "dana": aUser, assignedAt: one("1"), schemaAt + "/roles/editor": aRole,
	})
	for operation, body := range map[string]string{
		"bulk_delete_users":  `{"idents": ["dana"]}`,
		"bulk_unassign_role": `[{"user": "dana", "role": "editor", "tenant": "acme"}]`,
	} {
		got := b.plan(operation, `{"body": `+body+`}`)
		if got.Note != noteNotLooked || got.GoesAlong != nil || got.Effects == "" {
			t.Errorf("%s: the note is %q, and what goes along %v", operation, got.Note,
				got.GoesAlong)
		}
	}
	got := b.plan("bulk_unassign_role",
		`{"body": [{"user": "dana", "role": "editor", "tenant": "acme"}]}`)
	if !strings.Contains(got.Effects, "Ends the membership") {
		t.Errorf("the effects are %q", got.Effects)
	}
	got = b.plan("bulk_delete_users", `{"body": {"idents": ["dana"]}}`)
	if !strings.Contains(got.Effects, "deletes both") {
		t.Errorf("the effects are %q", got.Effects)
	}
	got = b.plan("bulk_create_or_replace_roles",
		`{"body": {"operations": [{"key": "editor", "name": "Editor"}]}}`)
	if !strings.Contains(got.Effects, "Permissions through action groups stay") ||
		!strings.Contains(got.Effects, "as removed") ||
		!strings.Contains(got.Effects, "when of granted_to") {
		t.Errorf("the effects are %q", got.Effects)
	}
}

// TestPlanForMissingUsers has a role for somebody who exists and two for one who does not.
func TestPlanForMissingUsers(t *testing.T) {
	t.Parallel()
	const (
		body = `"body": [{"user": "dana", "role": "editor", "tenant": "acme"},
			{"user": "lee", "role": "editor", "tenant": "acme"},
			{"user": "lee", "role": "viewer", "tenant": "acme"}]`
		item = `{"index": %d, "item": {"user": "%s", "role": "%s", "tenant": "acme"},
			"outcome": "%s", "changes": [%s]%s}`
		changes = `{"path": "role", "after": "%s"}, {"path": "tenant", "after": "acme"},
			{"path": "user", "after": "%s"}`
	)
	first := fmt.Sprintf(item, 0, "dana", "editor", "created",
		fmt.Sprintf(changes, "editor", "dana"), "")
	for policy, tt := range map[string]struct {
		outcome, note string
		changes       bool
		reads         int
	}{
		"create": {"created", noteNewUser, true, 5},
		// One more is for the environment.
		"ignore": {"not_there", noteNoUser, false, 6},
	} {
		b, asked := planBench(t, false, planned{usersAt + "dana": aUser, assignedAt: noItems})
		items := []string{first}
		for i, role := range []string{"editor", "viewer"} {
			var changed string
			if tt.changes {
				changed = fmt.Sprintf(changes, role, "lee")
			}
			items = append(items, fmt.Sprintf(item, i+1, "lee", role, tt.outcome, changed,
				`, "note": "`+tt.note+`"`))
		}
		got := b.plan("bulk_assign_role", `{"missing_user_policy": "`+policy+`", `+body+`}`)
		wantItems(t, got, `[`+strings.Join(items, ",")+`]`)
		// Each user is looked up once.
		if len(asked()) != tt.reads {
			t.Errorf("%s asks for %q", policy, asked())
		}
	}
	b, _ := planBench(t, false, planned{usersAt + "dana": aUser, assignedAt: noItems})
	got := b.plan("bulk_assign_role", `{"missing_user_policy": "ignore", "body": [
		{"user": "dana", "role": "editor", "tenant": "acme"},
		{"user": "lee", "role": "editor", "tenant": "acme", "resource_instance": "doc:new"}]}`)
	if len(got.Items) != 2 || got.Items[1].Outcome != outcomeNotThere ||
		got.Items[1].Note != noteNoUserOnInstance {
		t.Errorf("a role on an instance is %+v", got.Items)
	}
	for _, policy := range []string{``, `"missing_user_policy": "fail", `} {
		text, failed := b.call(toolPlan, planIn("bulk_assign_role", `{`+policy+body+`}`))
		if !failed || !strings.HasSuffix(text, string(errNoUser)) {
			t.Errorf("with {%s} the answer is %q", policy, text)
		}
	}
}

// TestPlanRefusesItems has the calls that Permit does not take, or would take as something else.
func TestPlanRefusesItems(t *testing.T) {
	t.Parallel()
	list := func(n int) string {
		idents := make([]string, n)
		for i := range idents {
			idents[i] = fmt.Sprintf(`"u%d"`, i)
		}
		return `{"idents": [` + strings.Join(idents, ",") + `]}`
	}
	const danaID = "10a00000-0000-4000-8000-000000000001"
	users := planned{usersAt + "dana": aUser, usersAt + danaID: aUser}
	for name, tt := range map[string]struct {
		answers         planned
		operation, body string
		want            inputError
		// before says that no request is sent, not even to open the session.
		before bool
	}{
		"none":         {nil, "bulk_delete_users", `{"idents": []}`, errNoItems, true},
		"none at all":  {nil, "bulk_assign_role", `[]`, errNoItems, true},
		"one too many": {nil, "bulk_delete_users", list(maxItems + 1), errManyItems, true},
		"the same twice": {
			users, "bulk_delete_users", `{"idents": ["lee", "dana", "lee"]}`, errSameItem, true,
		},
		"a new one twice": {
			nil, "bulk_create_users", `{"operations": [{"key": "lee"}, {"key": "lee",
				"email": "lee@example.com"}]}`, errSameItem, true,
		},
		"the same by its key and by its id": {
			users, "bulk_delete_users", `{"idents": ["dana", "` + danaID + `"]}`, errSameItem,
			false,
		},
		"a new assignment by the key and by the id of the user": {
			planned{usersAt + "dana": aUser, usersAt + danaID: aUser, assignedAt: noItems},
			"bulk_assign_role", `[{"user": "dana", "role": "editor", "tenant": "acme"},
				{"user": "` + danaID + `", "role": "editor", "tenant": "acme"}]`,
			errSameItem, false,
		},
		"a create of one that exists": {
			users, "bulk_create_users", `{"operations": [{"key": "lee"}, {"key": "dana"}]}`,
			"Item 1 of the list, counted from 0: " + errExists, false,
		},
		"a tenant that exists": {
			tenantAcme,
			"bulk_create_tenants",
			`{"operations": [{"key": "acme", "name": "Acme"}]}`,
			"Item 0 of the list, counted from 0: " + errExists, false,
		},
		"a delete of a tenant that does not exist": {
			tenantAcme,
			"bulk_delete_tenants",
			`{"idents": ["acme", "nobody"]}`,
			"Item 1 of the list, counted from 0: " + errGone, false,
		},
		"a delete of a tenant that only the cache still has": {
			planned{tenantsAt + "/acme": `{"id": "1", "key": "acme"}`, tenantsAt: `[]`},
			"bulk_delete_tenants", `{"idents": ["acme"]}`,
			"Item 0 of the list, counted from 0: " + errGone, false,
		},
		"a role of the type of tenants": {
			nil, "bulk_create_or_replace_roles", `{"operations": [{"key": "admin", "name": "Admin",
				"resource": "__tenant", "permissions": ["read"]}]}`,
			"Item 0 of the list, counted from 0: " + errTenantRole, false,
		},
		"a role by its id in an assignment that goes": {
			nil, "bulk_unassign_role", `[{"user": "dana", "role": "` + roleID +
				`", "tenant": "acme"}]`,
			"Item 0 of the list, counted from 0: " + errPolicyID, false,
		},
		"a relationship of an instance that does not exist": {
			planned{tuplesAt: `[]`},
			"bulk_delete_relationship_tuples", `{"idents": [
				{"subject": "doc:a", "relation": "parent", "object": "doc:b"}]}`,
			"Item 0 of the list, counted from 0: " + errNoInstance, false,
		},
		"a role on an instance that does not exist": {
			planned{assignedAt: "404"},
			"bulk_unassign_role", `[{"user": "dana", "role": "editor", "tenant": "acme",
				"resource_instance": "doc:gone"}]`,
			"Item 0 of the list, counted from 0: " + errNoSuchInstance, false,
		},
		"the role of all members": {
			nil, "bulk_unassign_role",
			`[{"user": "dana", "role": "tenant-association", "tenant": "acme"}]`,
			"Item 0 of the list, counted from 0: " + errMembership, false,
		},
		"a user by the id of another one": {
			users, "bulk_replace_users", `{"operations": [{"key": "` + danaID + `"}]}`,
			"Item 0 of the list, counted from 0: " + errNotSame, false,
		},
		"an instance in another tenant": {
			planned{instancesAt: anInstance},
			"bulk_replace_resource_instances",
			`{"operations": [{"key": "report", "resource": "doc", "tenant": "globex"}]}`,
			"Item 0 of the list, counted from 0: " + errNotSame, false,
		},
		"a role by its id": {
			nil, "bulk_create_users", `{"operations": [{"key": "lee",
				"role_assignments": [{"role": "` + roleID + `", "tenant": "acme"}]}]}`,
			"Item 0 of the list, counted from 0: " + errPolicyID, false,
		},
		"an instance by its id": {
			nil, "bulk_delete_resource_instances", `{"idents": ["` + danaID + `"]}`,
			"Item 0 of the list, counted from 0: " + errInstanceID, false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b, _ := planBench(t, false, tt.answers)
			if tt.before {
				b = writeBench(t, false, func(_ http.ResponseWriter, r *http.Request) {
					t.Errorf("it sends %s", r.RequestURI)
				})
			}
			text, failed := b.call(toolPlan, planIn(tt.operation, `{"body": `+tt.body+`}`))
			if !failed || text != string(tt.want) {
				t.Errorf("the answer is %q (an error: %t), want %q", text, failed, tt.want)
			}
		})
	}
}

// TestPlanOfItemsInNoEnvironment has an environment that is not there, or that the caller cannot
// see. Permit answers every read in it as it does for an object that is not there.
func TestPlanOfItemsInNoEnvironment(t *testing.T) {
	t.Parallel()
	const role = `{"user": "dana", "role": "editor", "tenant": "acme"`
	for name, tt := range map[string][2]string{
		"users":     {"bulk_delete_users", `{"body": {"idents": ["dana"]}}`},
		"instances": {"bulk_delete_resource_instances", `{"body": {"idents": ["doc:a"]}}`},
		"relationships": {"bulk_delete_relationship_tuples", `{"body": {"idents": [
			{"subject": "doc:a", "relation": "parent", "object": "doc:b"}]}}`},
		"roles": {"bulk_unassign_role", `{"body": [` + role + `}]}`},
		"roles on instances": {
			"bulk_unassign_role", `{"body": [` + role + `, "resource_instance": "doc:a"}]}`,
		},
		"roles for users who can be missing": {
			"bulk_assign_role", `{"missing_user_policy": "ignore", "body": [` + role + `}]}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b, _ := planBench(t, false, planned{environmentAt: "404"})
			text, failed := b.call(toolPlan, planIn(tt[0], tt[1]))
			if !failed || !strings.HasPrefix(text, "Permit has nothing there that you can see.") {
				t.Errorf("the answer is %q (an error: %t)", text, failed)
			}
		})
	}
}

// userNamed answers the read of any user with one that has the key that it asks for and the
// attribute a.
func userNamed(w http.ResponseWriter, r *http.Request, a string) {
	key, isUser := strings.CutPrefix(r.URL.Path, usersAt)
	if !isUser {
		api(w, r)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id": "id of " + key, "key": key, "attributes": map[string]any{"a": a},
	})
}

// idents returns the arguments of a delete of n users, whose keys end in end.
func idents(n int, end string) string {
	keys := make([]string, n)
	for i := range keys {
		keys[i] = fmt.Sprintf("u%d%s", i, end)
	}
	return `{"body": {"idents": ["` + strings.Join(keys, `","`) + `"]}}`
}

func TestPlanOfAsManyItemsAsFit(t *testing.T) {
	t.Parallel()
	b := writeBench(t, false, func(w http.ResponseWriter, r *http.Request) {
		userNamed(w, r, "")
	})
	got := b.plan("bulk_delete_users", idents(maxItems, ""))
	if len(got.Items) != maxItems || got.PlanID == "" || got.Note != noteNotLooked {
		t.Fatalf("%d items are shown, and the note is %q", len(got.Items), got.Note)
	}
	for i, item := range got.Items {
		if key := fmt.Sprintf("u%d", i); item.Index != i || item.Item["ident"] != key ||
			item.Changes[2].Before != key {
			t.Errorf("item %d is %+v", i, item)
		}
	}
}

// TestPlanOfItemsIsForOneState answers the reads of three users one after the other, in each order
// that there is. They have all come before the first answer.
func TestPlanOfItemsIsForOneState(t *testing.T) {
	t.Parallel()
	const body = `{"body": {"operations": [{"key": "a"}, {"key": "b", "email": "b@example.com"},
		{"key": "c"}]}}`
	state := func(t *testing.T, order []string, a string) plan.Digest {
		t.Helper()
		turns := map[string]chan struct{}{}
		for _, key := range append(order, "") {
			turns[key] = make(chan struct{})
		}
		var came sync.WaitGroup
		came.Add(len(order))
		b := writeBench(t, false, func(w http.ResponseWriter, r *http.Request) {
			key, isUser := strings.CutPrefix(r.URL.Path, usersAt)
			if isUser {
				came.Done()
				came.Wait()
				at := slices.Index(order, key)
				if at > 0 {
					<-turns[key]
				}
				defer close(turns[append(order, "")[at+1]])
			}
			userNamed(w, r, a)
		})
		got := b.plan("bulk_replace_users", body)
		return b.ticket(got, body).State
	}
	synctest.Test(t, func(t *testing.T) {
		first := state(t, []string{"a", "b", "c"}, "1")
		for _, order := range [][]string{
			{"a", "c", "b"}, {"b", "a", "c"}, {"b", "c", "a"}, {"c", "a", "b"}, {"c", "b", "a"},
		} {
			if state(t, order, "1") != first {
				t.Errorf("the state is another one when the answers come as %q", order)
			}
		}
		if state(t, []string{"a", "b", "c"}, "2") == first {
			t.Error("the state is the same when the users are not")
		}
	})
}

// TestPlanOfItemsSeesEachState changes one of the reads that a plan is made from.
func TestPlanOfItemsSeesEachState(t *testing.T) {
	t.Parallel()
	const body = `{"missing_user_policy": "create", "body": [
		{"user": "dana", "role": "editor", "tenant": "acme"},
		{"user": "lee", "role": "editor", "tenant": "acme"}]}`
	state := func(path, answer string) plan.Digest {
		answers := planned{
			editorOfDana: one("1"), assignedAt: noItems,
			usersAt + "lee": `{"id": "2", "key": "lee"}`,
		}
		answers[path] = answer
		b, _ := planBench(t, false, answers)
		return b.ticket(b.plan("bulk_assign_role", body), body).State
	}
	first := state(assignedAt, noItems)
	for name, tt := range map[string]struct {
		path, answer string
		same         bool
	}{
		"nothing is different":      {assignedAt, noItems, true},
		"another assignment":        {editorOfDana, one("3"), false},
		"the user is not there":     {usersAt + "lee", "404", false},
		"the user is another one":   {usersAt + "lee", `{"id": "3", "key": "lee"}`, false},
		"the user has another name": {usersAt + "lee", `{"id": "2", "first_name": "L"}`, true},
	} {
		if got := state(tt.path, tt.answer); (got == first) != tt.same {
			t.Errorf("%s: the state is the same: %t", name, got == first)
		}
	}
}

// TestPlanOfItemsEndsWithTheFirstError refuses one read while the others wait for an answer that
// does not come. They have to be given up, and the reads of all other items never sent.
func TestPlanOfItemsEndsWithTheFirstError(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var came, waiting sync.WaitGroup
		came.Add(maxReads)
		var sent atomic.Int32
		b := writeBench(t, false, func(w http.ResponseWriter, r *http.Request) {
			key, isUser := strings.CutPrefix(r.URL.Path, usersAt)
			if !isUser {
				api(w, r)
				return
			}
			sent.Add(1)
			waiting.Add(1)
			defer waiting.Done()
			came.Done()
			came.Wait()
			if key == "u3" {
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, "{}")
				return
			}
			<-r.Context().Done()
		})
		begun := time.Now()
		text, failed := b.call(toolPlan, planIn("bulk_delete_users", idents(maxItems, "")))
		if !failed || !strings.HasPrefix(text, "You have no access to this at Permit.") {
			t.Errorf("the answer is %q", text)
		}
		waiting.Wait()
		if took := time.Since(begun); took != 0 {
			t.Errorf("the reads that wait were given up after %s, want at once", took)
		}
		if sent.Load() != maxReads {
			t.Errorf("%d reads were sent, want %d", sent.Load(), maxReads)
		}
	})
}

// TestPlanOfItemsHasASize has more than a result has room for: a delete keeps its plan and says how
// much is missing, and a replacement has none.
func TestPlanOfItemsHasASize(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		size                 int
		operation, arguments string
		items                int
		note                 string
		planned              bool
	}{
		"a delete with long values": {
			maxDataBytes, "bulk_delete_users", idents(3, ""), 3,
			fmt.Sprintf(noteLongValues, 3) + " " + noteNotLooked, true,
		},
		"a delete of long names": {
			0, "bulk_delete_users", idents(maxItems, strings.Repeat("y", 2000)), 31,
			fmt.Sprintf(noteCutItems, 19) + " " + noteNotLooked, true,
		},
		"a replacement with long values": {
			maxDataBytes, "bulk_replace_users", `{"body": {"operations": [
				{"key": "a", "attributes": {}}, {"key": "b", "attributes": {}}]}}`, 2,
			fmt.Sprintf(noteLongValues, 2) + " " + noteNoPlan, false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := writeBench(t, false, func(w http.ResponseWriter, r *http.Request) {
				userNamed(w, r, strings.Repeat("x", tt.size))
			})
			got := b.plan(tt.operation, tt.arguments)
			encoded, err := json.Marshal(got.Items)
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Items) != tt.items || (got.PlanID != "") != tt.planned ||
				!strings.HasSuffix(got.Note, tt.note) || len(encoded) > maxDataBytes+1 {
				t.Errorf("%d items with %d bytes are shown, and the note is %q",
					len(got.Items), len(encoded), got.Note)
			}
		})
	}
}

func TestAtOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		done := make([]atomic.Int32, 3*maxReads+1)
		var running, most atomic.Int32
		err := atOnce(t.Context(), len(done), func(_ context.Context, i int) error {
			most.Store(max(most.Load(), running.Add(1)))
			defer running.Add(-1)
			time.Sleep(time.Second)
			done[i].Add(1)
			return nil
		})
		if err != nil || most.Load() != maxReads {
			t.Errorf("%v, with %d at once", err, most.Load())
		}
		for i := range done {
			if done[i].Load() != 1 {
				t.Errorf("%d ran %d times", i, done[i].Load())
			}
		}
	})
	if err := atOnce(t.Context(), 0, nil); err != nil {
		t.Error(err)
	}
}

// TestAtOnceEnds sees that no goroutine is left when it returns, whether one of them fails, panics
// or finds the time of the call over.
func TestAtOnceEnds(t *testing.T) {
	t.Parallel()
	first := errors.New("the first")
	for name, tt := range map[string]struct {
		fail     func() error
		want     error
		panicked bool
	}{
		"an error": {func() error { return first }, first, false},
		"a panic":  {func() error { panic("it") }, nil, true},
		"the time is over": {
			func() error { time.Sleep(callTimeout); return nil }, context.DeadlineExceeded, false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
				defer cancel()
				var running atomic.Int32
				defer func() {
					if with := recover(); (with != nil) != tt.panicked {
						t.Errorf("it panics with %v", with)
					}
					if running.Load() != 0 {
						t.Errorf("%d still run", running.Load())
					}
				}()
				err := atOnce(ctx, 100, func(ctx context.Context, i int) error {
					running.Add(1)
					defer running.Add(-1)
					if i == 2 {
						time.Sleep(time.Second)
						return tt.fail()
					}
					<-ctx.Done()
					time.Sleep(time.Second)
					return ctx.Err()
				})
				if !errors.Is(err, tt.want) {
					t.Errorf("the error is %v, want %v", err, tt.want)
				}
			})
		})
	}
}

// TestAtOnceSaysWhereItPanicked has a bug in one of two calls, alone and after the other one has
// failed. Only the stack of its goroutine leads to it.
func TestAtOnceSaysWhereItPanicked(t *testing.T) {
	t.Parallel()
	for name, other := range map[string]error{
		"alone": nil, "after an error": errors.New("the first"),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				defer func() {
					with, _ := recover().(interface{ Stack() []byte })
					if with == nil || !strings.Contains(string(with.Stack()), "aBug") {
						t.Error("nothing says where it panicked")
					}
				}()
				err := atOnce(t.Context(), 2, func(_ context.Context, i int) error {
					// Both have begun before one of them ends.
					time.Sleep(time.Duration(i+1) * time.Second)
					if i == 1 {
						aBug()
					}
					return other
				})
				t.Errorf("it returns %v", err)
			})
		})
	}
}

func aBug() { panic("it") }
