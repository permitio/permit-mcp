package tools

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/permitio/permit-mcp/v2/internal/change"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

// refuses fails unless the plan is refused with the text want.
func (b *bench) refuses(operation, arguments string, want inputError) {
	b.t.Helper()
	text, failed := b.call(toolPlan, planIn(operation, arguments))
	if !failed || text != string(want) {
		b.t.Errorf("%s %s answers %q, want %q", operation, arguments, text, want)
	}
}

const (
	tenantListAt = factsAt + "/tenants"
	tenantID     = "7e000000-0000-4000-8000-000000000001"
	// cachedTenant is what Permit had a week ago.
	cachedTenant = `{"id": "` + tenantID + `", "key": "acme", "name": "Acme",
		"attributes": {"plan": "free", "seats": 5}}`
	// aTenant is what it has now.
	aTenant = `{"id": "` + tenantID + `", "key": "acme", "name": "Acme",
		"attributes": {"plan": "gold"}}`
	otherTenant = `{"id": "7e000000-0000-4000-8000-000000000002", "key": "acme-eu", "name": "acme"}`
)

// copies returns an item n times as a list without a total.
func copies(n int, item string) string {
	return "[" + strings.Join(slices.Repeat([]string{item}, n), ",") + "]"
}

// TestPlanGetsATenantFresh has a get_tenant that answers from a cache, as that of Permit does.
func TestPlanGetsATenantFresh(t *testing.T) {
	t.Parallel()
	const arguments = `{"tenant_id": "acme", "body": {"attributes": {"plan": "gold", "eu": true}}}`
	wide := `,` + strings.TrimSuffix(strings.TrimPrefix(copies(99, otherTenant), "["), "]") + `]`
	for name, tt := range map[string]struct {
		arguments string
		answers   planned
		asks      int
		refusal   inputError
	}{
		"it has changed since": {
			arguments, planned{tenantListAt + "?page=1&per_page=100&search=acme": `[` +
				otherTenant + `,` + aTenant + `]`}, 2, "",
		},
		"it is named by its id": {
			strings.Replace(arguments, "acme", tenantID, 1),
			planned{tenantListAt + "?page=1&per_page=100&search=acme": `[` + aTenant + `]`},
			2, "",
		},
		"it was deleted, and there is a new one with its key": {
			arguments,
			planned{tenantListAt: `[` + strings.Replace(aTenant, "0001", "0003", 1) + `]`},
			2, "",
		},
		"it is on the last page that a plan reads": {
			arguments, planned{
				tenantListAt: copies(100, otherTenant),
				fmt.Sprintf("%s?page=%d&per_page=100&search=acme", tenantListAt, maxPages): `[` +
					aTenant + wide,
			}, 1 + maxPages, "",
		},
		"it is not on any of them": {
			arguments, planned{
				tenantListAt: copies(100, otherTenant),
				fmt.Sprintf("%s?page=%d&per_page=100&search=acme", tenantListAt, maxPages+1): `[` +
					aTenant + `]`,
			}, 1 + maxPages, errManyTenants,
		},
		"it is gone": {arguments, planned{tenantListAt: `[` + otherTenant + `]`}, 2, errGone},
		"the cache knows that it is gone": {
			arguments,
			planned{tenantListAt + "/acme": "404", tenantListAt: `[` + aTenant + `]`},
			1, errGone,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, key := range []string{"acme", tenantID} {
				if at := tenantListAt + "/" + key; tt.answers[at] == "" {
					tt.answers[at] = cachedTenant
				}
			}
			b, asked := planBench(t, false, tt.answers)
			if tt.refusal != "" {
				b.refuses("update_tenant", tt.arguments, tt.refusal)
			} else {
				want := []change.Difference{{Path: "attributes.eu", After: true}}
				if got := b.plan("update_tenant", tt.arguments); got.PlanID == "" ||
					!reflect.DeepEqual(got.Changes, want) {
					t.Errorf("the plan is %+v", got)
				}
			}
			if len(asked()) != tt.asks {
				t.Errorf("the plan asked for %q", asked())
			}
		})
	}
}

// TestPlanReplacesAllAttributes has the two updates of data that remove what is not sent.
func TestPlanReplacesAllAttributes(t *testing.T) {
	t.Parallel()
	answers := planned{
		tenantListAt + "/acme": cachedTenant, tenantListAt: `[` + cachedTenant + `]`,
		factsAt + "/resource_instances/doc:a": `{"key": "a", "attributes": {"plan": "free",
			"seats": 5}}`,
	}
	want := []change.Difference{
		{Path: "attributes.plan", Before: "free", After: "gold"},
		{Path: "attributes.seats", Before: json.Number("5")},
	}
	for operation, name := range map[string]string{
		"update_tenant":            `"tenant_id": "acme"`,
		"update_resource_instance": `"instance_id": "doc:a"`,
	} {
		b, _ := planBench(t, false, answers)
		got := b.plan(operation, `{`+name+`, "body": {"attributes": {"plan": "gold"}}}`)
		if !reflect.DeepEqual(got.Changes, want) || got.Outcome != outcomeChanged {
			t.Errorf("the plan of %s is %+v", operation, got)
		}
		// Condition sets can use the attributes, so a person has to confirm it.
		if entry, _ := b.registry.deps.Catalog.Operation(operation); !entry.Change.Access {
			t.Errorf("%s does not say that access can change", operation)
		}
	}
}

// TestPlanReplacesOneUser has a key in the path and one in the body. Permit looks for the first and
// creates a user with the second.
func TestPlanReplacesOneUser(t *testing.T) {
	t.Parallel()
	const id = "05e00000-0000-4000-8000-000000000001"
	lee := `{"id": "` + id + `", "key": "lee", "email": "l@example.com"}`
	for name, tt := range map[string]struct {
		path, body string
		refused    bool
	}{
		"nobody is there":                      {"kim", "kim", false},
		"nobody is there, and the keys differ": {"kim", "lee", true},
		"the key of the user":                  {"lee", "lee", false},
		"another key":                          {"lee", "kim", true},
		"the id of the user":                   {id, "lee", false},
		"the id of the user, and another key":  {id, "kim", true},
		"the id of the user as their key":      {id, id, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b, _ := planBench(t, false, planned{
				factsAt + "/users/lee": lee, factsAt + "/users/" + id: lee,
			})
			arguments := `{"user_id": "` + tt.path + `", "body": {"key": "` + tt.body +
				`", "email": "new@example.com"}}`
			if tt.refused {
				b.refuses("replace_user", arguments, errOtherKey)
			} else if got := b.plan("replace_user", arguments); got.PlanID == "" {
				t.Errorf("the plan is %+v", got)
			}
		})
	}
}

const (
	docID  = "d0c00000-0000-4000-8000-000000000001"
	typeAt = schemaAt + "/resources/doc"
	// aType is a resource type as Permit shows it. Of each kind of part one goes in the tests.
	aType = `{"id": "` + docID + `", "key": "doc", "name": "Document", "urn": "prn:acme:shop:doc",
		"type_attributes": {"a": 1, "b": 2},
		"actions": {
			"read": {"id": "a1", "key": "read", "name": "Read", "attributes": {"planted": 1}},
			"print": {"id": "a2", "key": "print", "name": "Print"}},
		"action_groups": {"all": ["read", "print"]},
		"attributes": {
			"owner": {"id": "t1", "key": "owner", "type": "string", "description": "Whose"},
			"secret": {"id": "t2", "key": "secret", "type": "bool"}},
		"relations": {
			"parent": {"resource_id": "f1", "resource": "folder"},
			"twin": {"resource_id": "` + docID + `", "resource": "doc"}},
		"roles": {
			"viewer": {"id": "r1", "key": "viewer", "name": "Viewer",
				"permissions": ["read", "print"], "extends": ["guest"],
				"granted_to": {"when": {"no_direct_roles_on_object": true}, "users_with_role": [
					{"role": "guest", "on_resource": "doc", "linked_by_relation": "parent"},
					{"role": "guest", "on_resource": "folder", "linked_by_relation": "parent"},
					{"role": "viewer", "on_resource": "doc", "linked_by_relation": "twin"}]}},
			"guest": {"id": "r2", "key": "guest", "name": "Guest", "permissions": ["read"]}}}`
	setRulesAt = factsAt + "/set_rules"
	setsAt     = schemaAt + "/condition_sets"
)

// typeAnswers has a resource type that nothing else uses.
func typeAnswers() planned {
	return planned{
		typeAt: aType, schemaAt + "/roles": `[]`, schemaAt + "/resources": `[` + aType + `]`,
		setsAt: `[]`, setRulesAt: `[]`, factsAt + "/role_assignments/detailed": noItems,
		factsAt + "/user_invites": noItems, factsAt + "/relationship_tuples": noItems,
	}
}

// encoded returns a value as JSON.
func encoded(t *testing.T, value any) string {
	t.Helper()
	text, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// TestPlanOfAResourceType changes one thing at a time and sees what else changes in the type.
func TestPlanOfAResourceType(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ body, changes, unseen string }{
		"null and what is not sent change nothing": {
			`{"roles": null, "relations": null, "attributes": null, "urn": null}`, `[]`, `null`,
		},
		"the same parts": {
			`{"actions": {"read": {}, "print": {}}, "attributes": {"owner": {"type": "string"},
				"secret": {"type": "bool"}}, "relations": {"parent": "folder", "twin": "doc"},
				"roles": {"viewer": {"name": "Viewer", "permissions": null, "extends": null},
				"guest": {"name": "Guest"}}}`, `[]`, `null`,
		},
		"a field of a part": {
			`{"actions": {"read": {"description": "Opens"}, "print": {}}}`,
			`[{"path": "actions.read.description", "after": "Opens"}]`, `null`,
		},
		"null clears a field of a part": {
			`{"attributes": {"owner": {"type": "string", "description": null},
				"secret": {"type": "bool"}}}`,
			`[{"path": "attributes.owner.description", "before": "Whose"}]`, `null`,
		},
		"a new part": {
			`{"actions": {"read": {}, "print": {}, "share": {"name": "Share",
				"attributes": {"a": 1}}}}`,
			`[{"path": "actions.share.attributes.a", "after": 1},
				{"path": "actions.share.name", "after": "Share"}]`, `null`,
		},
		"a field that Permit does not show": {
			`{"actions": {"read": {"attributes": {"a": 1}}, "print": {}}}`,
			`[{"path": "actions.read.attributes.a", "after": 1}]`, `["actions.read.attributes"]`,
		},
		"the attributes of the type": {
			`{"type_attributes": {"a": 1}}`, `[{"path": "type_attributes.b", "before": 2}]`, `null`,
		},
		"another target of a relation": {
			`{"relations": {"parent": "drive", "twin": "doc"}}`,
			`[{"path": "relations.parent.resource", "before": "folder", "after": "drive"}]`, `null`,
		},
		"the permissions of a role that stays": {
			`{"roles": {"viewer": {"name": "Viewer", "permissions": ["read"]},
				"guest": {"name": "Guest"}}}`,
			`[{"path": "roles.viewer.permissions", "removed": ["print"]}]`, `null`,
		},
		"the setting of the derived role rules of a role that stays": {
			`{"roles": {"viewer": {"name": "Viewer", "granted_to": {
				"when": {"no_direct_roles_on_object": false}}}, "guest": {"name": "Guest"}}}`,
			`[{"path": "roles.viewer.granted_to.when.no_direct_roles_on_object",
				"before": true, "after": false}]`, `null`,
		},
		"an action that goes": {
			`{"actions": {"read": {}}}`,
			`[{"path": "action_groups.all", "before": ["read", "print"], "after": ["read"]},
				{"path": "actions.print.id", "before": "a2"},
				{"path": "actions.print.key", "before": "print"},
				{"path": "actions.print.name", "before": "Print"},
				{"path": "roles.viewer.permissions", "removed": ["print"]}]`, `null`,
		},
		"a relation that goes": {
			`{"relations": {"parent": "folder"}}`,
			`[{"path": "relations.twin.resource", "before": "doc"},
				{"path": "roles.viewer.granted_to.users_with_role", "before": [
					{"role": "guest", "on_resource": "doc", "linked_by_relation": "parent"},
					{"role": "guest", "on_resource": "folder", "linked_by_relation": "parent"},
					{"role": "viewer", "on_resource": "doc", "linked_by_relation": "twin"}],
				"after": [
					{"role": "guest", "on_resource": "doc", "linked_by_relation": "parent"},
					{"role": "guest", "on_resource": "folder", "linked_by_relation": "parent"}]}]`,
			`null`,
		},
		"a role that goes": {
			`{"roles": {"viewer": {"name": "Viewer"}}}`,
			`[{"path": "roles.guest.id", "before": "r2"},
				{"path": "roles.guest.key", "before": "guest"},
				{"path": "roles.guest.name", "before": "Guest"},
				{"path": "roles.guest.permissions", "removed": ["read"]},
				{"path": "roles.viewer.extends", "removed": ["guest"]},
				{"path": "roles.viewer.granted_to.users_with_role", "before": [
					{"role": "guest", "on_resource": "doc", "linked_by_relation": "parent"},
					{"role": "guest", "on_resource": "folder", "linked_by_relation": "parent"},
					{"role": "viewer", "on_resource": "doc", "linked_by_relation": "twin"}],
				"after": [
					{"role": "guest", "on_resource": "folder", "linked_by_relation": "parent"},
					{"role": "viewer", "on_resource": "doc", "linked_by_relation": "twin"}]}]`,
			`null`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b, asked := planBench(t, false, typeAnswers())
			got := b.plan("update_resource", `{"resource_id": "doc", "body": `+tt.body+`}`)
			sameJSON(t, encoded(t, got.Changes), tt.changes)
			sameJSON(t, encoded(t, got.NotCompared), tt.unseen)
			goes := strings.HasSuffix(name, "that goes")
			if (len(asked()) > 1) != goes || (len(got.GoesAlong) > 0) != goes {
				t.Errorf("the plan asked for %q and shows %+v", asked(), got.GoesAlong)
			}
		})
	}
}

// setsGone is what the catalog calls the condition sets that go with an attribute.
const setsGone = "resource sets of the type that use an attribute that goes, and the sets below" +
	" them. Permit does not list the sets that it makes itself, whose keys start with __autogen_"

// goesAlong returns the lists of a plan by what they are of.
func goesAlong(t *testing.T, lists []planAlong) map[string]planAlong {
	t.Helper()
	found := map[string]planAlong{}
	for _, list := range lists {
		found[list.What] = list
	}
	if len(found) != len(lists) {
		t.Fatalf("two lists have the same name: %+v", lists)
	}
	return found
}

// TestPlanShowsWhatGoesWithAPart has other parts of the policy that use a part that goes, and ones
// that use the same key of another type.
func TestPlanShowsWhatGoesWithAPart(t *testing.T) {
	t.Parallel()
	const (
		rule  = `{"role": "guest", "on_resource": "doc", "linked_by_relation": "staff"}`
		other = `{"role": "guest", "on_resource": "folder", "linked_by_relation": "staff"}`
	)
	for name, tt := range map[string]struct {
		body    string
		answers planned
		want    map[string]string
	}{
		"an action": {
			`{"actions": {"read": {}}}`, planned{
				setRulesAt + "?per_page=100&permission=a2": `[
					{"id": "s1", "permission": "doc:print"}]`,
				schemaAt + "/roles": `[
					{"id": "e1", "key": "admin", "name": "Admin", "description": "All",
						"permissions": ["doc:read", "doc:print", "folder:print"],
						"granted_to": {"users_with_role": [` + rule + `]}},
					{"id": "e2", "key": "clerk",
						"permissions": ["folder:print", "print", "doc:prints"]},
					{"id": "e3", "key": "nobody", "permissions": null}]`,
			}, map[string]string{
				"condition set rules that allow an action that goes": `[
					{"id": "s1", "permission": "doc:print"}]`,
				"environment roles, with the permissions that they lose": `[
					{"id": "e1", "key": "admin", "name": "Admin", "permissions": ["doc:print"]}]`,
			},
		},
		"a role": {
			`{"roles": {"viewer": {"name": "Viewer"}}}`, planned{
				factsAt + "/role_assignments/detailed?per_page=100&role=r2": `{"data": [
					{"id": "g1", "role": {"key": "guest"}}], "total_count": 1}`,
				factsAt + "/user_invites?per_page=100&role=r2": `{"data": [
					{"id": "i1", "email": "a@example.com"}], "total_count": 1}`,
				schemaAt + "/resources": "500",
				schemaAt + "/resources?include_built_in=true&page=1&per_page=100": `[` + aType + `,
					{"id": "n1", "key": "__tenant", "roles": {
						"admin": {"permissions": ["print"],
							"granted_to": {"users_with_role": [` + rule + `, ` + other + `]}},
						"clerk": {"granted_to": {"users_with_role": [` + other + `]}}}},
					{"id": "f1", "key": "folder", "name": "Folder", "actions": {}, "roles": {
						"owner": {"granted_to": {"users_with_role": [` + rule + `]}},
						"guest": {"extends": ["guest"],
							"granted_to": {"users_with_role": [` + other + `]}}}},
					{"id": "u1", "key": "drive"}]`,
			}, map[string]string{
				"assignments of a role that goes": `[{"id": "g1", "role": {"key": "guest"}}]`,
				"invites with a role that goes":   `[{"id": "i1", "email": "a@example.com"}]`,
				"other resource types, with the derived role rules that their roles lose." +
					" __tenant has the environment roles": `[
					{"id": "n1", "key": "__tenant", "roles": {"admin": {
						"granted_to": {"users_with_role": [` + rule + `]}}}},
					{"id": "f1", "key": "folder", "name": "Folder", "roles": {"owner": {
						"granted_to": {"users_with_role": [` + rule + `]}}}}]`,
			},
		},
		"a relation": {
			`{"relations": {"parent": "folder"}}`, planned{
				factsAt + "/relationship_tuples?include_total_count=true&object_type=" + docID +
					"&per_page=100&relation=twin": `{"data": [{"id": "p1"}], "total_count": 1}`,
			}, map[string]string{"relationships in a relation that goes": `[{"id": "p1"}]`},
		},
		"an attribute": {
			`{"attributes": {"owner": {"type": "string"}}}`, planned{
				setsAt: `[
					{"id": "c1", "key": "below", "type": "resourceset", "parent_id": "c2"},
					{"id": "c2", "key": "far_below", "type": "resourceset", "parent_id": "c3"},
					{"id": "c3", "key": "secrets", "name": "Secrets", "type": "resourceset",
						"resource_id": "` + docID + `",
						"conditions": {"allOf": [{"resource.secret": {"equals": true}}]}},
					{"id": "c4", "key": "of_folders", "type": "resourceset", "resource_id": "f1",
						"conditions": {"resource.secret": {"equals": true}}},
					{"id": "c5", "key": "owned", "type": "resourceset",
						"resource_id": "` + docID + `",
						"conditions": {"resource.owner": {"equals": "a"}}},
					{"id": "c6", "key": "open", "type": "resourceset",
						"resource_id": "` + docID + `",
						"conditions": {"not": {"resource.secret": {"equals": true}}}},
					{"id": "c7", "key": "open_secrets", "type": "resourceset", "parent_id": "c3",
						"resource_id": "` + docID + `",
						"conditions": {"not": {"resource.secret": {"equals": true}}}}]`,
				setRulesAt + "?per_page=100&resource_set=c7": `[]`,
				setRulesAt + "?per_page=100&resource_set=c1": `[]`,
				setRulesAt + "?per_page=100&resource_set=c2": `[{"id": "s2"}]`,
				setRulesAt + "?per_page=100&resource_set=c3": `[{"id": "s3"}]`,
				setRulesAt: "500",
			}, map[string]string{
				setsGone: `[
					{"id": "c1", "key": "below", "type": "resourceset"},
					{"id": "c2", "key": "far_below", "type": "resourceset"},
					{"id": "c3", "key": "secrets", "name": "Secrets", "type": "resourceset"},
					{"id": "c7", "key": "open_secrets", "type": "resourceset"}]`,
				rulesOfSets: `[{"id": "s2"}, {"id": "s3"}]`,
				setsLeft:    `[{"id": "c6", "key": "open", "type": "resourceset"}]`,
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			answers := typeAnswers()
			maps.Copy(answers, tt.answers)
			b, _ := planBench(t, false, answers)
			got := b.plan("update_resource", `{"resource_id": "doc", "body": `+tt.body+`}`)
			lists := goesAlong(t, got.GoesAlong)
			for what, items := range tt.want {
				if _, there := lists[what]; !there || lists[what].More {
					t.Errorf("the list %q is %+v", what, lists[what])
				}
				sameJSON(t, encoded(t, lists[what].Items), items)
			}
			if len(lists) != len(tt.want) || got.PlanID == "" {
				t.Errorf("the plan is %+v", got)
			}
		})
	}
}

// TestPlanFindsTheConditionsThatUseAnAttribute has the forms of a condition. Permit deletes the set
// when it sees that the condition uses the attribute "secret" of the type, which it does not see
// inside a "not".
func TestPlanFindsTheConditionsThatUseAnAttribute(t *testing.T) {
	t.Parallel()
	const goes, stays = setsGone, setsLeft
	for condition, want := range map[string]string{
		`{"resource.secret": {"equals": true}}`:                                      goes,
		`{"resource.secret.level": {"equals": 1}}`:                                   goes,
		`{"resource.secret[0]": {"equals": 1}}`:                                      goes,
		`{"resource.secrets": {"equals": true}}`:                                     "",
		`{"subject.secret": {"equals": true}}`:                                       "",
		`{"user.secret": {"equals": true}}`:                                          "",
		`{"tenant.secret": {"equals": true}}`:                                        "",
		`{"secret": {"equals": true}}`:                                               "",
		`{"user.level": {"equals": {"ref": "resource.secret"}}}`:                     goes,
		`{"user.level": {"in": [1, {"ref": "resource.secret"}]}}`:                    goes,
		`{"user.level": {"equals": {"ref": "user.secret"}}}`:                         "",
		`{"user.level": {"equals": "resource.secret"}}`:                              "",
		`{"allOf": [{"user.a": {"equals": 1}}, {"resource.secret": {"equals": 1}}]}`: goes,
		`{"anyOf": [{"allOf": [{"resource.secret": {"equals": 1}}]}]}`:               goes,
		`{"or": [{"and": [{"resource.secret": {"equals": 1}}]}]}`:                    goes,
		`{"not": {"resource.secret": {"equals": 1}}}`:                                stays,
		`{"allOf": [{"not": {"resource.secret": {"equals": 1}}}]}`:                   stays,
		`{"user.level": {"not": {"equals": {"ref": "resource.secret"}}}}`:            stays,
		`{"user.level": {"not": {"in": [1, {"ref": "resource.secret.a"}]}}}`:         stays,
		`{"not": {"user.level": {"equals": "resource.secret"}}}`:                     "",
		`{"not": {"user.secret": {"equals": {"ref": "tenant.secret"}}}}`:             "",
		`{}`:   "",
		`null`: "",
	} {
		answers := typeAnswers()
		answers[setsAt] = `[{"id": "c1", "key": "s", "resource_id": "` + docID +
			`", "conditions": ` + condition + `}]`
		b, _ := planBench(t, false, answers)
		got := b.plan("update_resource",
			`{"resource_id": "doc", "body": {"attributes": {"owner": {"type": "string"}}}}`)
		lists := goesAlong(t, got.GoesAlong)
		for _, what := range []string{goes, stays} {
			if found := len(lists[what].Items) == 1; found != (what == want) {
				t.Errorf("the set with %s is among the %s: %t", condition, what, found)
			}
		}
	}
}

// TestPlanOfTheTypeOfUsers has an attribute of users, which conditions call by two names. Permit
// shows a user set without a resource, and keeps it.
func TestPlanOfTheTypeOfUsers(t *testing.T) {
	t.Parallel()
	b, _ := planBench(t, false, planned{
		schemaAt + "/resources/__user": `{"id": "u1", "key": "__user", "attributes": {
			"age": {"type": "number"}, "plan": {"type": "string"}}}`,
		setsAt: `[
			{"id": "c1", "key": "adults", "type": "userset", "resource_id": null,
				"conditions": {"user.age": {"greater-than": 17}}},
			{"id": "c2", "key": "old", "type": "userset", "resource_id": null,
				"conditions": {"subject.age": {"greater-than": 70}}},
			{"id": "c3", "key": "payers", "type": "userset", "resource_id": null,
				"conditions": {"user.plan": {"equals": "gold"}}}]`,
	})
	got := b.plan("update_resource",
		`{"resource_id": "__user", "body": {"attributes": {"plan": {"type": "string"}}}}`)
	lists := goesAlong(t, got.GoesAlong)
	sameJSON(t, encoded(t, lists[setsGone].Items), `[]`)
	sameJSON(t, encoded(t, lists[rulesOfSets].Items), `[]`)
	sameJSON(t, encoded(t, lists[setsLeft].Items), `[{"id": "c1", "key": "adults",
		"type": "userset"}, {"id": "c2", "key": "old", "type": "userset"}]`)
}

// TestPlanOfTheTypeOfTenants deletes an action and a relation of tenants. The roles of this type
// are the environment roles, whose permissions it shows without the types that they are for.
func TestPlanOfTheTypeOfTenants(t *testing.T) {
	t.Parallel()
	const rule = `{"role": "owner", "on_resource": "team", "linked_by_relation": "parent"}`
	b, _ := planBench(t, false, planned{
		schemaAt + "/resources/__tenant": `{"id": "n1", "key": "__tenant",
			"actions": {"read": {"id": "a1"}, "bill": {"id": "a2"}},
			"relations": {"parent": {"resource": "team"}},
			"roles": {"admin": {"permissions": ["read"]}, "clerk": {"permissions": ["read"],
				"granted_to": {"users_with_role": [` + rule + `]}}}}`,
		schemaAt + "/roles": `[{"id": "e1", "key": "admin", "permissions": ["doc:read"]},
			{"id": "e2", "key": "clerk", "permissions": ["__tenant:read"]}]`,
		setRulesAt: `[]`, factsAt + "/relationship_tuples": noItems,
	})
	got := b.plan("update_resource", `{"resource_id": "__tenant", "body": {
		"actions": {"bill": {}}, "relations": {}}}`)
	sameJSON(t, encoded(t, got.Changes), `[{"path": "actions.read.id", "before": "a1"},
		{"path": "relations.parent.resource", "before": "team"},
		{"path": "roles.clerk.granted_to.users_with_role", "before": [`+rule+`], "after": []}]`)
	sameJSON(t, encoded(t, got.GoesAlong[1].Items),
		`[{"id": "e2", "key": "clerk", "permissions": ["__tenant:read"]}]`)
}

// TestPlanLooksThroughSomePages has a role on the last page that a plan reads, or after it.
func TestPlanLooksThroughSomePages(t *testing.T) {
	t.Parallel()
	const uses = `{"id": "e", "key": "admin", "permissions": ["doc:print"]}`
	// roles returns a page of other roles with their numbers in all pages.
	roles := func(page, n int) string {
		var items []string
		for i := range n {
			items = append(items, fmt.Sprintf(`{"id": "%d"}`, page*maxPageSize+i))
		}
		return strings.Join(items, ",")
	}
	for name, tt := range map[string]struct {
		pages int
		last  string
		items int
		more  bool
	}{
		"on the only page":        {1, uses, 1, false},
		"on the last one":         {maxPages, uses, 1, false},
		"after it":                {maxPages + 1, uses, 0, true},
		"nowhere":                 {maxPages, `{"id": "e"}`, 0, false},
		"the last page is full":   {maxPages, uses + `,` + roles(maxPages, maxPageSize-1), 1, true},
		"a role comes again":      {2, `{"id": "1"}`, 0, true},
		"a full page and no more": {2, ``, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			answers := typeAnswers()
			for page := range tt.pages {
				answer := roles(page, maxPageSize)
				if page == tt.pages-1 {
					answer = tt.last
				}
				answers[fmt.Sprintf("%s/roles?page=%d&per_page=100", schemaAt, page+1)] =
					`[` + answer + `]`
			}
			b, _ := planBench(t, false, answers)
			got := b.plan("update_resource",
				`{"resource_id": "doc", "body": {"actions": {"read": {}}}}`)
			list := got.GoesAlong[1]
			// A number says that all of them were looked at.
			if len(list.Items) != tt.items || list.More != tt.more ||
				(list.TotalCount == nil) != tt.more || got.PlanID == "" {
				t.Errorf("the list is %+v", list)
			}
		})
	}
}

// TestPlanAsksOnlySoMuch deletes as many parts as one plan can look up, and one more. A role takes
// two requests, and a relation one. When the relations are too many, none of them is looked up.
func TestPlanAsksOnlySoMuch(t *testing.T) {
	t.Parallel()
	const relationsThatFit = 2
	for more, refused := range map[int]bool{0: false, 1: true} {
		var roles, relations []string
		for i := range maxLookups/2 - 1 {
			roles = append(roles, fmt.Sprintf(`"r%d": {"id": "r%d"}`, i, i))
		}
		for i := range relationsThatFit + more {
			relations = append(relations, fmt.Sprintf(`"l%d": {"resource": "doc"}`, i))
		}
		answers := typeAnswers()
		answers[typeAt] = `{"id": "` + docID + `", "key": "doc", "roles": {` +
			strings.Join(roles, ",") + `}, "relations": {` + strings.Join(relations, ",") + `}}`
		b, asked := planBench(t, false, answers)
		const arguments = `{"resource_id": "doc", "body": {"roles": {}, "relations": {}}}`
		// The type and the list that a plan looks through for a role come on top.
		want := maxLookups + 2
		if refused {
			want -= relationsThatFit
			b.refuses("update_resource", arguments, errManyRemoved)
		} else if got := b.plan("update_resource", arguments); got.PlanID == "" {
			t.Errorf("the plan is %+v", got)
		}
		if len(asked()) != want {
			t.Errorf("the plan sent %d requests, want %d", len(asked()), want)
		}
	}
}

// TestPlanLooksUpPartsAtOnce deletes some roles, and has no answer for one before it was asked for
// all of them. One after the other, they could take longer than an apply has for its second look.
func TestPlanLooksUpPartsAtOnce(t *testing.T) {
	t.Parallel()
	var roles, want []string
	assigned := map[string]string{}
	for i := range maxReads {
		roles = append(roles, fmt.Sprintf(`"r%d": {"id": "r%d"}`, i, i))
		want = append(want, fmt.Sprintf(`{"id": "of r%d"}`, i))
		assigned[fmt.Sprintf("r%d", i)] = `{"data": [` + want[i] + `], "total_count": 1}`
	}
	answers := typeAnswers()
	answers[typeAt] = `{"id": "` + docID + `", "key": "doc", "roles": {` +
		strings.Join(roles, ",") + `}}`
	synctest.Test(t, func(t *testing.T) {
		var came atomic.Int32
		all := make(chan struct{})
		b := writeBench(t, false, func(w http.ResponseWriter, r *http.Request) {
			answer, found := answers[r.URL.EscapedPath()]
			switch {
			case r.URL.Path == factsAt+"/role_assignments/detailed":
				if came.Add(1) == maxReads {
					close(all)
				}
				select {
				case <-all:
				case <-r.Context().Done():
					return
				}
				_, _ = io.WriteString(w, assigned[r.URL.Query().Get("role")])
			case found:
				_, _ = io.WriteString(w, answer)
			default:
				api(w, r)
			}
		})
		list := b.plan("update_resource",
			`{"resource_id": "doc", "body": {"roles": {}}}`).GoesAlong[0]
		sameJSON(t, encoded(t, list.Items), `[`+strings.Join(want, ",")+`]`)
		if list.TotalCount == nil || *list.TotalCount != maxReads || list.More {
			t.Errorf("the list is %+v", list)
		}
	})
}

// TestPlanCountsTheSetsThatGo deletes one attribute that many condition sets use.
func TestPlanCountsTheSetsThatGo(t *testing.T) {
	t.Parallel()
	for count, refused := range map[int]bool{maxLookups: false, maxLookups + 1: true} {
		var sets []string
		for i := range count {
			sets = append(sets, fmt.Sprintf(`{"id": "c%d", "resource_id": "%s",
				"conditions": {"resource.secret": {"equals": true}}}`, i, docID))
		}
		answers := typeAnswers()
		answers[setsAt] = `[` + strings.Join(sets, ",") + `]`
		b, _ := planBench(t, false, answers)
		const arguments = `{"resource_id": "doc",
			"body": {"attributes": {"owner": {"type": "string"}}}}`
		if refused {
			b.refuses("update_resource", arguments, errManyRemoved)
			continue
		}
		if got := b.plan("update_resource", arguments); *got.GoesAlong[0].TotalCount != count {
			t.Errorf("the plan is %+v", got)
		}
	}
}

// TestPlanOfAResourceTypeIsForOneState changes what uses the parts that go.
func TestPlanOfAResourceTypeIsForOneState(t *testing.T) {
	t.Parallel()
	const arguments = `{"resource_id": "doc", "body": {"actions": {"read": {}},
		"attributes": {"owner": {"type": "string"}}, "relations": {"parent": "folder"},
		"roles": {"viewer": {"name": "Viewer"}}}}`
	state := func(t *testing.T, path, answer string) any {
		t.Helper()
		answers := typeAnswers()
		if path != "" {
			answers[path] = answer
		}
		b, _ := planBench(t, false, answers)
		return b.ticket(b.plan("update_resource", arguments), arguments).State
	}
	const (
		one  = `{"data": [{"id": "1"}], "total_count": 1}`
		rule = `"granted_to": {"users_with_role": [
			{"role": "guest", "on_resource": "doc", "linked_by_relation": "x"}]}`
	)
	first := state(t, "", "")
	for name, tt := range map[string]struct {
		path, answer string
		same         bool
	}{
		"nothing is different": {"", "", true},
		"a role that uses nothing of it": {
			schemaAt + "/roles", `[{"id": "e1", "permissions": ["folder:print"]}]`, true,
		},
		"a role with the action": {
			schemaAt + "/roles", `[{"id": "e1", "permissions": ["doc:print"]}]`, false,
		},
		"a type with a rule": {
			schemaAt + "/resources", `[{"id": "f1", "roles": {"a": {` + rule + `}}}]`, false,
		},
		"a rule of condition sets": {setRulesAt, `[{"id": "s1"}]`, false},
		"a condition set": {
			setsAt, `[{"id": "c1", "resource_id": "` + docID +
				`", "conditions": {"resource.secret": {"equals": 1}}}]`, false,
		},
		"an assignment":  {factsAt + "/role_assignments/detailed", one, false},
		"an invite":      {factsAt + "/user_invites", one, false},
		"a relationship": {factsAt + "/relationship_tuples", one, false},
		"a list that has no end": {
			schemaAt + "/roles", copies(maxPageSize, `{"id": "e1"}`), false,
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

// TestPlanReplacesAResourceType sees which urn the type gets. It keeps the one that it has when the
// body has none. For a null, and for a new type, Permit makes one from the project, the
// organization, whose key is "k" here, and the text in the path.
func TestPlanReplacesAResourceType(t *testing.T) {
	t.Parallel()
	const (
		projectAt = "/v2/projects/shop"
		project   = `{"id": "p1", "key": "store", "urn_namespace": null}`
	)
	named := func(urn string) planned {
		answers := typeAnswers()
		answers[typeAt] = strings.Replace(aType, "prn:acme:shop:doc", urn, 1)
		answers[schemaAt+"/resources/"+docID] = answers[typeAt]
		answers[projectAt] = project
		return answers
	}
	const (
		body  = `{"name": "Document", "actions": {"read": {}, "print": {}}}`
		noURN = `{"urn": null, "name": "Document", "actions": {"read": {}, "print": {}}}`
	)
	for name, tt := range map[string]struct {
		answers    planned
		path, body string
		outcome    outcome
		changes    string
	}{
		"a custom urn stays":   {named("urn:custom"), "doc", body, outcomeUnchanged, `[]`},
		"also by the id of it": {named("urn:custom"), docID, body, outcomeUnchanged, `[]`},
		"the urn that Permit makes": {
			named("prn:k:store:doc"), "doc", noURN, outcomeUnchanged, `[]`,
		},
		"in place of a custom urn": {
			named("urn:custom"), "doc", noURN, outcomeChanged,
			`[{"path": "urn", "before": "urn:custom", "after": "prn:k:store:doc"}]`,
		},
		"another urn": {
			named("urn:custom"), "doc", strings.Replace(noURN, "null", `"urn:other"`, 1),
			outcomeChanged, `[{"path": "urn", "before": "urn:custom", "after": "urn:other"}]`,
		},
		"the id in the path": {
			named("prn:k:store:doc"), docID, noURN, outcomeChanged,
			`[{"path": "urn", "before": "prn:k:store:doc", "after": "prn:k:store:` + docID + `"}]`,
		},
		"a namespace of the project": {
			planned{
				typeAt:    strings.Replace(aType, "prn:acme:shop:doc", "prn:a:b:doc", 1),
				projectAt: strings.Replace(project, "null", `":a:b:"`, 1),
			}, "doc", noURN, outcomeUnchanged, `[]`,
		},
		"no type": {
			planned{projectAt: project},
			"doc", `{"name": "Document", "actions": {"read": {}},
				"relations": {"parent": "folder"}, "type_attributes": null}`, outcomeCreated,
			`[{"path": "actions.read", "after": {}}, {"path": "key", "after": "doc"},
				{"path": "name", "after": "Document"},
				{"path": "relations.parent.resource", "after": "folder"},
				{"path": "urn", "after": "prn:k:store:doc"}]`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Nobody has told the server the key of the organization when it uses an API key.
			for _, apiKey := range []bool{false, true} {
				b, _ := planBench(t, apiKey, tt.answers)
				got := b.plan("replace_resource",
					`{"resource_id": "`+tt.path+`", "body": `+tt.body+`}`)
				sameJSON(t, encoded(t, got.Changes), tt.changes)
				if got.Outcome != tt.outcome || got.NotCompared != nil {
					t.Errorf("the plan is %+v", got)
				}
			}
		})
	}
}

// TestPlanOfAReplacementIsForOneURN changes what the urn of a type is made of.
func TestPlanOfAReplacementIsForOneURN(t *testing.T) {
	t.Parallel()
	const arguments = `{"resource_id": "doc", "body": {"name": "D", "actions": {}}}`
	states := map[any]bool{}
	for _, key := range []string{"shop", "store"} {
		b, _ := planBench(t, false, planned{"/v2/projects/shop": `{"key": "` + key + `"}`})
		states[b.ticket(b.plan("replace_resource", arguments), arguments).State] = true
	}
	if len(states) != 2 {
		t.Error("the state is the same for another urn")
	}
}

// TestPlanNeedsTheKeysOfAURN has a project without a key.
func TestPlanNeedsTheKeysOfAURN(t *testing.T) {
	t.Parallel()
	b, _ := planBench(t, false, planned{"/v2/projects/shop": `{"id": "planted"}`})
	text, failed := b.call(toolPlan, planIn("replace_resource",
		`{"resource_id": "doc", "body": {"name": "D", "actions": {}}}`))
	if _, want := explain(permitapi.ErrUnavailable, false); !failed || text != want {
		t.Errorf("the answer is %q", text)
	}
}

// TestPlanAddsUpWhatGoesWithEachPart deletes two parts of each kind, and Permit has more for the
// first than fits on a page.
func TestPlanAddsUpWhatGoesWithEachPart(t *testing.T) {
	t.Parallel()
	answers := typeAnswers()
	assignments := factsAt + "/role_assignments/detailed?per_page=100&role="
	answers[assignments+"r1"] = `{"data": [{"id": "g1"}], "total_count": 1}`
	answers[assignments+"r2"] = `{"data": [{"id": "g2"}], "total_count": 120}`
	b, _ := planBench(t, false, answers)
	list := b.plan("update_resource",
		`{"resource_id": "doc", "body": {"roles": {}}}`).GoesAlong[0]
	sameJSON(t, encoded(t, list.Items), `[{"id": "g2"}, {"id": "g1"}]`)
	if list.TotalCount == nil || *list.TotalCount != 121 || !list.More {
		t.Errorf("the list is %+v", list)
	}
	// Permit does not count rules, so there is no total to say of them.
	answers[setRulesAt+"?per_page=100&permission=a1"] = `[{"id": "s1"}]`
	answers[setRulesAt+"?per_page=100&permission=a2"] = `[{"id": "s2"}]`
	b, _ = planBench(t, false, answers)
	list = b.plan("update_resource",
		`{"resource_id": "doc", "body": {"actions": {}}}`).GoesAlong[0]
	if len(list.Items) != 2 || list.TotalCount != nil || list.More {
		t.Errorf("the rules are %+v", list)
	}
}

// TestPlanDoesNotKnowAllRules has more condition sets than a plan reads, so there can be more rules
// too.
func TestPlanDoesNotKnowAllRules(t *testing.T) {
	t.Parallel()
	answers := typeAnswers()
	answers[setsAt] = copies(maxPageSize, `{"id": "c1"}`)
	b, _ := planBench(t, false, answers)
	got := b.plan("update_resource",
		`{"resource_id": "doc", "body": {"attributes": {"owner": {"type": "string"}}}}`)
	for _, list := range got.GoesAlong {
		if !list.More || list.TotalCount != nil {
			t.Errorf("the list is %+v", list)
		}
	}
}

// TestPlanKeepsKindsOfPartsApart deletes an action and a role that one environment role uses both.
func TestPlanKeepsKindsOfPartsApart(t *testing.T) {
	t.Parallel()
	answers := typeAnswers()
	answers[schemaAt+"/roles"] = `[{"id": "e1", "permissions": ["doc:print"], "granted_to": {
		"users_with_role": [{"role": "guest", "on_resource": "doc", "linked_by_relation": "x"}]}}]`
	b, _ := planBench(t, false, answers)
	got := b.plan("update_resource", `{"resource_id": "doc", "body": {"actions": {"read": {}},
		"roles": {"viewer": {"name": "Viewer"}}}}`)
	sameJSON(t, encoded(t, got.GoesAlong[1].Items), `[{"id": "e1", "permissions": ["doc:print"]}]`)
}
