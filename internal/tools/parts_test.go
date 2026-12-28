package tools

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
)

// usedType has a derived role rule over the type "doc", and typeOfTenants the environment roles.
const (
	usedType = `{"id": "f1", "key": "folder", "name": "Folder",
		"relations": {"source": {"resource_id": "` + docID + `", "resource": "doc"},
			"parent": {"resource_id": "f1", "resource": "folder"}},
		"roles": {
			"owner": {"id": "r3", "key": "owner", "permissions": ["print"], "granted_to": {
				"users_with_role": [
					{"role": "guest", "on_resource": "doc", "linked_by_relation": "source"},
					{"role": "owner", "on_resource": "folder", "linked_by_relation": "parent"}]}},
			"reader": {"id": "r4", "key": "reader", "permissions": ["print"]}}}`
	typeOfTenants = `{"id": "n1", "key": "__tenant", "roles": {
		"admin": {"id": "e1", "key": "admin", "permissions": ["print"]}}}`
)

// usedAnswers has a resource type whose parts are used everywhere.
func usedAnswers() planned {
	answers := typeAnswers()
	maps.Copy(answers, planned{
		schemaAt + "/roles": `[
			{"id": "e1", "key": "admin", "permissions": ["doc:print", "doc:all", "folder:print"],
				"granted_to": {"users_with_role": [
					{"role": "guest", "on_resource": "doc", "linked_by_relation": "home"}]}},
			{"id": "e2", "key": "clerk", "permissions": ["folder:print", "folder:all"]}]`,
		schemaAt + "/resources": `[` + aType + `,` + usedType + `]`,
		setsAt: `[
			{"id": "c1", "key": "secrets", "type": "resourceset", "resource_id": "` + docID + `",
				"conditions": {"resource.secret": {"equals": true}}},
			{"id": "c2", "key": "below", "type": "resourceset", "resource_id": "` + docID + `",
				"parent_id": "c1", "conditions": {}},
			{"id": "c3", "key": "mine", "type": "resourceset", "resource_id": "` + docID + `",
				"conditions": {"resource.owner": {"equals": "me"}}},
			{"id": "c4", "key": "folders", "type": "resourceset", "resource_id": "f1",
				"conditions": {"resource.secret": {"equals": true}}},
			{"id": "c5", "key": "all", "type": "resourceset", "resource_id": "` + docID + `",
				"conditions": {}}]`,
		setRulesAt:                             `[{"id": "s1", "permission": "doc:print"}]`,
		factsAt + "/role_assignments/detailed": `{"data": [{"id": "g1"}], "total_count": 1}`,
		factsAt + "/user_invites":              `{"data": [{"id": "i1"}], "total_count": 1}`,
		factsAt + "/relationship_tuples":       `{"data": [{"id": "p1"}], "total_count": 1}`,
		factsAt + "/resource_instances":        `{"data": [{"id": "d1"}], "total_count": 1}`,
	})
	return answers
}

// TestPlanOfAPartIsThatOfTheType deletes one part of a resource type, and updates and replaces the
// type with a body that leaves the part out. Permit does the same, so the plans show the same.
func TestPlanOfAPartIsThatOfTheType(t *testing.T) {
	t.Parallel()
	const name = `"name": "Document"`
	const actions = `, "actions": {"read": {}, "print": {}}`
	// rest is what only a replacement needs: it takes away what it does not name.
	for operation, tt := range map[string]struct{ arguments, body, rest string }{
		"delete_resource_action": {
			`"action_id": "print"`, `"actions": {"read": {}}`, name,
		},
		"delete_resource_attribute": {
			`"attribute_id": "secret"`, `"attributes": {"owner": {"type": "string"}}`,
			name + actions,
		},
		"delete_resource_relation": {
			`"relation_id": "twin"`, `"relations": {"parent": "folder"}`, name + actions,
		},
		"delete_resource_role": {
			`"role_id": "guest"`, `"roles": {"viewer": {"name": "Viewer"}}`, name + actions,
		},
	} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			b, asked := planBench(t, false, usedAnswers())
			update := b.plan("update_resource", `{"resource_id": "doc", "body": {`+tt.body+`}}`)
			reads := len(asked())
			b, _ = planBench(t, false, usedAnswers())
			replacement := b.plan("replace_resource",
				`{"resource_id": "doc", "body": {`+tt.body+`, `+tt.rest+`}}`)
			sameJSON(t, encoded(t, replacement.Changes), encoded(t, update.Changes))
			sameJSON(t, encoded(t, replacement.GoesAlong), encoded(t, update.GoesAlong))
			b, asked = planBench(t, false, usedAnswers())
			got := b.plan(operation, `{"resource_id": "doc", `+tt.arguments+`}`)
			sameJSON(t, encoded(t, got.Changes), encoded(t, update.Changes))
			sameJSON(t, encoded(t, got.GoesAlong), encoded(t, update.GoesAlong))
			if got.Outcome != outcomeRemoved || got.ApplyWith != "apply_delete" ||
				got.PlanID == "" || got.NotCompared != nil || len(asked()) != reads {
				t.Errorf("the plan asked for %q and is %+v", asked(), got)
			}
		})
	}
}

// TestPlanOfAnActionGroup deletes a group that roles have next to single actions. No update of the
// type does that.
func TestPlanOfAnActionGroup(t *testing.T) {
	t.Parallel()
	answers := usedAnswers()
	answers[typeAt] = `{"id": "` + docID + `", "key": "doc",
		"actions": {"read": {"id": "a1"}, "print": {"id": "a2"}},
		"action_groups": {"all": ["print", "read"], "some": ["read"]},
		"roles": {
			"viewer": {"permissions": ["read", "all"]}, "guest": {"permissions": ["some"]}}}`
	b, _ := planBench(t, false, answers)
	got := b.plan(
		"delete_resource_action_group",
		`{"resource_id": "doc", "action_group_id": "all"}`,
	)
	sameJSON(t, encoded(t, got.Changes), `[
		{"path": "action_groups.all", "before": ["print", "read"]},
		{"path": "roles.viewer.permissions", "removed": ["all"]}]`)
	lists := goesAlong(t, got.GoesAlong)
	sameJSON(t, encoded(t, lists["environment roles, with the permissions that they lose"].Items),
		`[{"id": "e1", "key": "admin", "permissions": ["doc:all"]}]`)
	if len(lists) != 1 || got.Outcome != outcomeRemoved || got.PlanID == "" {
		t.Errorf("the plan is %+v", got)
	}
}

// TestPlanOfAUserAttribute has no type in the arguments: users have only one. Permit shows a user
// set without a resource, and deletes only the sets that are on the type of the attribute.
func TestPlanOfAUserAttribute(t *testing.T) {
	t.Parallel()
	b, _ := planBench(t, false, planned{
		schemaAt + "/resources/__user": `{"id": "u1", "key": "__user", "attributes": {
			"age": {"id": "t1", "key": "age", "type": "number"}, "plan": {"type": "string"}}}`,
		setsAt: `[
			{"id": "c1", "key": "adults", "type": "userset", "resource_id": null,
				"conditions": {"allOf": [{"allOf": [{"user.age": {"greater-than": 17}}]}]}},
			{"id": "c2", "key": "payers", "type": "userset", "resource_id": null,
				"conditions": {"user.plan": {"equals": "gold"}}},
			{"id": "c3", "key": "old_docs", "type": "resourceset", "resource_id": "` + docID + `",
				"conditions": {"resource.age": {"greater-than": 17}}},
			{"id": "c4", "key": "for_all", "type": "resourceset", "resource_id": "` + docID + `",
				"conditions": {"resource.from_age": {"less-than": {"ref": "user.age"}}}},
			{"id": "c5", "key": "old_users", "type": "resourceset", "resource_id": "u1",
				"conditions": {"resource.age": {"greater-than": 70}}}]`,
		setRulesAt + "?per_page=100&resource_set=c5": `[{"id": "s1"}]`,
	})
	got := b.plan("delete_user_attribute", `{"attribute_id": "age"}`)
	sameJSON(t, encoded(t, got.Changes), `[{"path": "attributes.age.id", "before": "t1"},
		{"path": "attributes.age.key", "before": "age"},
		{"path": "attributes.age.type", "before": "number"}]`)
	lists := goesAlong(t, got.GoesAlong)
	sameJSON(t, encoded(t, lists[setsGone].Items),
		`[{"id": "c5", "key": "old_users", "type": "resourceset"}]`)
	sameJSON(t, encoded(t, lists[rulesOfSets].Items), `[{"id": "s1"}]`)
	sameJSON(t, encoded(t, lists[setsLeft].Items), `[
		{"id": "c1", "key": "adults", "type": "userset"},
		{"id": "c4", "key": "for_all", "type": "resourceset"}]`)
	if len(lists) != 3 {
		t.Errorf("the plan is %+v", got)
	}
}

// TestPlanNamesAPartByItsKey has names that lead to no part. Permit takes the id of one too, and
// the type does not show the ids of all its parts.
func TestPlanNamesAPartByItsKey(t *testing.T) {
	t.Parallel()
	const id = "a2000000-0000-4000-8000-000000000001"
	for _, part := range []string{"action", "action_group", "attribute", "relation", "role"} {
		b, _ := planBench(t, false, usedAnswers())
		for name, want := range map[string]inputError{"nothing": errGone, id: errPolicyID} {
			for _, resource := range []string{"doc", "gone"} {
				b.refuses("delete_resource_"+part, fmt.Sprintf(
					`{"resource_id": "%s", "%s_id": "%s"}`, resource, part, name), want)
			}
		}
	}
}

// TestPlanAboutAPartNamesTheType has the id of a type, which could be that of __tenant as well.
// Nothing that a plan shows of a part says which type that is.
func TestPlanAboutAPartNamesTheType(t *testing.T) {
	t.Parallel()
	const (
		named = `"body": {"key": "new", "name": "New"}`
		rule  = `"role_id": "viewer", "body": {"role": "owner", "on_resource": "folder",
			"linked_by_relation": "parent"}`
		permissions = `"role_id": "viewer", "body": {"permissions": ["read"]}`
	)
	writes := map[string]string{
		"create_resource_action": named, "create_resource_action_group": named,
		"create_resource_role":      named,
		"create_resource_attribute": `"body": {"key": "new", "type": "string"}`,
		"create_resource_relation": `"body": {"key": "new", "name": "New",
			"subject_resource": "folder"}`,

		"update_resource_action":       `"action_id": "read", "body": {"name": "New"}`,
		"update_resource_action_group": `"action_group_id": "all", "body": {"name": "New"}`,
		"update_resource_attribute":    `"attribute_id": "size", "body": {"description": "New"}`,
		"update_resource_role":         `"role_id": "viewer", "body": {"name": "New"}`,

		"delete_resource_action":       `"action_id": "read"`,
		"delete_resource_action_group": `"action_group_id": "all"`,
		"delete_resource_attribute":    `"attribute_id": "size"`,
		"delete_resource_relation":     `"relation_id": "parent"`,
		"delete_resource_role":         `"role_id": "viewer"`,

		"assign_permissions_to_resource_role":   permissions,
		"remove_permissions_from_resource_role": permissions,
		"create_implicit_grant":                 rule,
		"delete_implicit_grant":                 rule,
		"update_implicit_grants_conditions":     `"role_id": "viewer", "body": {}`,
	}
	inPath := regexp.MustCompile(`_id": "[a-z]+"`)
	for operation, rest := range writes {
		b, asked := planBench(t, false, usedAnswers())
		b.refuses(operation, `{"resource_id": "`+docID+`", `+rest+`}`, errPolicyID)
		// The part could be found by its id in another type than the one that is named.
		if part := inPath.ReplaceAllString(rest, `_id": "`+docID+`"`); part != rest {
			b.refuses(operation, `{"resource_id": "doc", `+part+`}`, errPolicyID)
		}
		if got := asked(); len(got) != 0 {
			t.Errorf("a plan of %s asked for %q", operation, got)
		}
	}
	c, err := defaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range c.Operations() {
		inType := slices.ContainsFunc(operation.Parameters, func(p catalog.Parameter) bool {
			return p.In == "path" && p.Name == "resource_id"
		})
		_, listed := writes[operation.ID]
		// These are about the type itself, whose key the plan shows.
		whole := []string{"update_resource", "replace_resource", "delete_resource"}
		if operation.Change != nil && inType && !listed && !slices.Contains(whole, operation.ID) {
			t.Errorf("%s is not among the writes about a part", operation.ID)
		}
	}
}

// TestPlanOfAPartWhoseKeyIsAnID deletes an action whose key is the id of another one. Permit takes
// both in the path, and nobody can say which of the two it deletes.
func TestPlanOfAPartWhoseKeyIsAnID(t *testing.T) {
	t.Parallel()
	const id = "a2000000-0000-4000-8000-000000000001"
	answers := usedAnswers()
	answers[typeAt] = `{"id": "` + docID + `", "key": "doc", "actions": {
		"read": {"id": "` + id + `", "name": "Read"}, "` + id + `": {"id": "a9", "name": "Junk"}}}`
	b, _ := planBench(t, false, answers)
	b.refuses("delete_resource_action", `{"resource_id": "doc", "action_id": "`+id+`"}`,
		errPolicyID)
}

// TestPlanOfAUserAttributeWhoseKeyIsAnID does so for users, whose type no argument names.
func TestPlanOfAUserAttributeWhoseKeyIsAnID(t *testing.T) {
	t.Parallel()
	const id = "a3000000-0000-4000-8000-000000000001"
	b, _ := planBench(t, false, planned{
		schemaAt + "/resources/__user": `{"id": "u1", "key": "__user", "attributes": {
			"level": {"id": "` + id + `", "type": "number"},
			"` + id + `": {"id": "a9", "type": "string"}}}`,
		setsAt: `[]`,
	})
	b.refuses("delete_user_attribute", `{"attribute_id": "`+id+`"}`, errPolicyID)
}

// TestPlanOfAWholeType deletes a resource type with all that it has.
func TestPlanOfAWholeType(t *testing.T) {
	t.Parallel()
	const rule = `{"role": "guest", "on_resource": "doc", "linked_by_relation": `
	answers := usedAnswers()
	// What is not asked for by the id of the type or of a part is an answer about something else.
	for _, list := range []string{
		"/role_assignments/detailed", "/user_invites", "/relationship_tuples",
		"/resource_instances", "/set_rules",
	} {
		answers[factsAt+list] = "500"
	}
	for query, items := range map[string]string{
		"/resource_instances?include_total_count=true&per_page=100&resource=" +
			docID: `{"id": "d1", "key": "a", "tenant": "acme", "attributes": {"planted": 1}}`,
		"/role_assignments/detailed?per_page=100&resource=" + docID: `{"id": "g1"}`,
		"/user_invites?per_page=100&role=r1":                        `{"id": "i1"}`,
		"/user_invites?per_page=100&role=r2":                        `{"id": "i2"}`,
		"/relationship_tuples?include_total_count=true&object_type=" +
			docID + "&per_page=100": `{"id": "p1"}`,
		"/relationship_tuples?include_total_count=true&per_page=100&subject_type=" +
			docID: `{"id": "p2"}`,
	} {
		answers[factsAt+query] = `{"data": [` + items + `], "total_count": 1}`
	}
	answers[setRulesAt+"?per_page=100&permission=a1"] = `[]`
	answers[setRulesAt+"?per_page=100&permission=a2"] = `[{"id": "s1"}]`
	b, asked := planBench(t, false, answers)
	got := b.plan("delete_resource", `{"resource_id": "doc"}`)
	if got.Outcome != outcomeRemoved || got.PlanID == "" || len(asked()) != 12 {
		t.Errorf("the plan asked for %q and is %+v", asked(), got)
	}
	lists := goesAlong(t, got.GoesAlong)
	for what, want := range map[string]string{
		"instances of the type": `[
			{"id": "d1", "key": "a", "tenant": "acme"}]`,
		"role assignments on these instances": `[{"id": "g1"}]`,
		"invites with a role of the type": `[
			{"id": "i2"}, {"id": "i1"}]`,
		"relationships that have one of these instances as the object":  `[{"id": "p1"}]`,
		"relationships that have one of these instances as the subject": `[{"id": "p2"}]`,
		"condition set rules that allow an action of the type":          `[{"id": "s1"}]`,
		"resource sets on the type. Permit does not list the one that it makes itself, whose key" +
			" starts with __autogen_": `[
			{"id": "c1", "key": "secrets", "type": "resourceset"},
			{"id": "c2", "key": "below", "type": "resourceset"},
			{"id": "c3", "key": "mine", "type": "resourceset"},
			{"id": "c5", "key": "all", "type": "resourceset"}]`,
		"environment roles, with the permissions and derived role rules that they lose": `[
			{"id": "e1", "key": "admin", "permissions": ["doc:print", "doc:all"],
				"granted_to": {"users_with_role": [` + rule + `"home"}]}}]`,
		"other resource types, with the relations and derived role rules that they lose." +
			" __tenant has the environment roles": `[
			{"id": "f1", "key": "folder", "name": "Folder",
				"relations": {"source": {"resource": "doc"}},
				"roles": {"owner": {"granted_to": {"users_with_role": [` + rule + `"source"}]}}}}]`,
	} {
		if _, there := lists[what]; !there {
			t.Errorf("there is no list %q", what)
		}
		sameJSON(t, encoded(t, lists[what].Items), want)
	}
	if len(lists) != 9 {
		t.Errorf("there are %d lists", len(lists))
	}
}

// TestPlanOfATypeThatIsRelatedToOnly has other types with a relation to the one that goes, which
// none of their roles uses. The type of tenants can have one too, and Permit lists it on request.
func TestPlanOfATypeThatIsRelatedToOnly(t *testing.T) {
	t.Parallel()
	answers := typeAnswers()
	answers[factsAt+"/resource_instances"] = noItems
	const others = `{"id": "f1", "key": "folder", "relations": {"source": {"resource": "doc"}}},
		{"id": "f2", "key": "drive", "relations": {"source": {"resource": "folder"}}}`
	answers[schemaAt+"/resources"] = `[` + aType + `, ` + others + `]`
	answers[schemaAt+"/resources?include_built_in=true&page=1&per_page=100"] = `[
		{"id": "n1", "key": "__tenant", "relations": {"files": {"resource": "doc"}}},
		` + aType + `, ` + others + `]`
	b, _ := planBench(t, false, answers)
	lists := b.plan("delete_resource", `{"resource_id": "doc"}`).GoesAlong
	sameJSON(t, encoded(t, lists[len(lists)-1].Items), `[
		{"id": "n1", "key": "__tenant", "relations": {"files": {"resource": "doc"}}},
		{"id": "f1", "key": "folder", "relations": {"source": {"resource": "doc"}}}]`)
}

// TestPlanRefusesTheRolesOfTenants has the type of tenants, whose roles are the environment roles:
// Permit takes other permissions for these than it shows there, and deletes more along with them.
func TestPlanRefusesTheRolesOfTenants(t *testing.T) {
	t.Parallel()
	b, _ := planBench(t, false, planned{
		schemaAt + "/resources/__tenant": typeOfTenants,
		schemaAt + "/resources/__tenant/roles/admin": `{"id": "e1", "key": "admin",
			"permissions": ["print"], "resource": "__tenant"}`,
	})
	for operation, body := range map[string]string{
		"update_resource_role": `{"name": "Boss"}`, "delete_resource_role": "",
		"assign_permissions_to_resource_role":   `{"permissions": ["doc:print"]}`,
		"remove_permissions_from_resource_role": `{"permissions": ["print"]}`,
		"create_implicit_grant":                 newRule, "delete_implicit_grant": newRule,
		"update_implicit_grants_conditions": `{}`,
	} {
		arguments := `{"resource_id": "__tenant", "role_id": "admin"`
		if body != "" {
			arguments += `, "body": ` + body
		}
		b.refuses(operation, arguments+`}`, errTenantType)
	}
	b.refuses("create_resource_role",
		`{"resource_id": "__tenant", "body": {"key": "new", "name": "New"}}`, errTenantType)
}
