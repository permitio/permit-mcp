package tools

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	conditionSetsAt = schemaAt + "/condition_sets"

	parentID = "20100000-0000-4000-8000-000000000001"
	typeID   = "20200000-0000-4000-8000-000000000001"
)

// noDashes returns an id as Permit writes it.
func noDashes(id string) string { return strings.ReplaceAll(id, "-", "") }

// aSet is a user set in an answer. It has no resource, as every user set.
func aSet(id, key, parent string) string {
	return `{"id": "` + id + `", "key": "` + key + `", "name": "A set", "type": "userset",
		"conditions": {}, "parent_id": ` + parent + `, "resource_id": null}`
}

// TestPlanOfTheSameParent names the parent that a set has, in each form that Permit takes.
func TestPlanOfTheSameParent(t *testing.T) {
	t.Parallel()
	for _, form := range []string{
		parentID, noDashes(parentID), strings.ToUpper(parentID), "{" + parentID + "}",
	} {
		b, _ := planBench(t, false, planned{
			conditionSetsAt + "/berlin": aSet(
				"b",
				"berlin",
				`"`+noDashes(parentID)+`"`,
			),
			conditionSetsAt + "/berlin/descendants": `[]`,
		})
		out := b.plan("update_condition_set",
			`{"condition_set_id": "berlin", "body": {"parent_id": "`+form+`"}}`)
		if out.Outcome != outcomeUnchanged || out.PlanID != "" {
			t.Errorf("the parent %s: %+v", form, out)
		}
	}
}

// TestPlanOfASetTakesIDsOnly names a parent and a resource type in ways that a plan cannot compare
// with what Permit shows of a set.
func TestPlanOfASetTakesIDsOnly(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ operation, arguments string }{
		"a new parent by its key": {
			"update_condition_set",
			`{"condition_set_id": "berlin", "body": {"parent_id": "germany"}}`,
		},
		"a parent of a new set by its key": {
			"create_condition_set",
			`{"body": {"key": "new", "name": "New", "parent_id": "germany"}}`,
		},
		"a resource type by its key": {
			"create_condition_set",
			`{"body": {"key": "new", "name": "New", "type": "resourceset",
				"resource_id": "document"}}`,
		},
		// Permit takes the type of users for a user set, whatever the body says.
		"a resource type of a user set": {
			"create_condition_set",
			`{"body": {"key": "new", "name": "New", "resource_id": "` + typeID + `"}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b, _ := planBench(t, false, planned{
				conditionSetsAt + "/berlin":             aSet("b", "berlin", "null"),
				conditionSetsAt + "/berlin/descendants": `[]`,
			})
			text, failed := b.call(toolPlan, planIn(tt.operation, tt.arguments))
			if !failed || text != string(errSetID) {
				t.Errorf("the answer is %q, want %q", text, errSetID)
			}
		})
	}
}

// TestTheQuestionOfConditionsSaysWhenTheyDoNotCount has the writes of conditions. Permit stores
// some that it cannot make a policy from, and neither the plan nor the answer to the write tells.
func TestTheQuestionOfConditionsSaysWhenTheyDoNotCount(t *testing.T) {
	t.Parallel()
	for operation, want := range map[string]string{
		"create_condition_set": "Then the set has no effect,",
		"update_condition_set": "Then the policy that the set had before stays in force,",
	} {
		got := asks(t, operation, `{"condition_set_id": "berlin", "body": {"key": "berlin"}}`,
			prepared{})
		for _, part := range []string{
			"Permit also stores conditions that it cannot make a policy from. " + want,
			"render_issue",
		} {
			if !strings.Contains(got, part) {
				t.Errorf("the question of %s does not say %q:\n%s", operation, part, got)
			}
		}
	}
}

// TestPlanOfManySets deletes a set with so many below it that a plan cannot name all rules.
func TestPlanOfManySets(t *testing.T) {
	t.Parallel()
	below := make([]string, maxLookups)
	answers := planned{conditionSetsAt + "/berlin": aSet("b", "berlin", "null")}
	for i := range below {
		id := "below-" + strconv.Itoa(i)
		below[i] = aSet(id, id, `"b"`)
		answers[factsAt+"/set_rules?per_page=100&user_set="+id] = `[]`
	}
	answers[factsAt+"/set_rules?per_page=100&user_set=b"] = `[]`
	answers[conditionSetsAt+"/berlin/descendants?per_page=100"] = "[" + strings.Join(
		below,
		",",
	) + "]"
	b, _ := planBench(t, false, answers)
	arguments := `{"condition_set_id": "berlin"}`
	text, failed := b.call(toolPlan, planIn("delete_condition_set", arguments))
	if !failed || text != string(errManyRemoved) {
		t.Errorf("the answer is %q, want %q", text, errManyRemoved)
	}

	answers[conditionSetsAt+"/berlin/descendants?per_page=100"] = "[" + strings.Join(
		below[1:],
		",",
	) + "]"
	out := b.plan("delete_condition_set", arguments)
	if len(out.GoesAlong) != 2 || out.PlanID == "" {
		t.Errorf("the plan is %+v", out)
	}
}

// aGroupRole is a role that a group has, in an answer.
func aGroupRole(role, resource, instance string) string {
	return fmt.Sprintf(`{"key": %q, "resource": {"id": "r", "key": %q}, "resource_instance":`+
		` {"id": "i", "key": %q}}`, role, resource, instance)
}

// TestPlanFindsTheRoleOfAGroup has the roles of a group that Permit lists, without a filter.
func TestPlanFindsTheRoleOfAGroup(t *testing.T) {
	t.Parallel()
	one := aGroupRole("editor", "document", "budget")
	near := []string{
		aGroupRole("viewer", "document", "budget"), aGroupRole("editor", "folder", "budget"),
		aGroupRole("editor", "document", "plans"),
	}
	many := func(n int) []string { return slices.Repeat(near[:1], n) }
	for name, tt := range map[string]struct {
		roles []string
		// more is how many others Permit counts that are on no page.
		more int
		// group is how the arguments name it, and rnd when it is empty.
		group string
		found bool
		want  inputError
	}{
		"one of several":  {roles: append(near, one), found: true},
		"none":            {roles: near},
		"on another page": {roles: append(many(maxPageSize), one), found: true},
		"twice":           {roles: []string{one, one}, want: errManyMatch},
		"on a page too far": {
			roles: append(many(maxPages*maxPageSize), one), want: errLongList,
		},
		"on no page":    {roles: near, more: 1, want: errLongList},
		"no such group": {want: errGone},
		// The list of roles would be empty, although the group has some.
		"a group by its id": {
			roles: []string{one}, group: parentID, want: errGroupID,
		},
		"a group by its id without dashes": {
			roles: []string{one}, group: noDashes(parentID), want: errGroupID,
		},
		"a group by the id of its type": {
			roles: []string{one}, group: docID + ":rnd", want: errGroupID,
		},
		"a key that looks like an id": {
			roles: []string{one}, group: "group:" + parentID, found: true,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			group := tt.group
			if group == "" {
				group = "group:rnd"
			}
			answers := planned{}
			number := 0
			for page := range slices.Chunk(tt.roles, maxPageSize) {
				number++
				answers[fmt.Sprintf("%s/groups/%s/roles?page=%d&per_page=100", schemaAt, group,
					number)] = fmt.Sprintf(
					`{"data": [%s], "total_count": %d}`,
					strings.Join(page, ","),
					len(tt.roles)+tt.more,
				)
			}
			arguments := `{"group_instance_key": "` + group + `", "body": {"role": "editor",` +
				` "resource": "document", "resource_instance": "budget", "tenant": "acme"}}`
			for operation, outcomes := range map[string]map[bool]outcome{
				// Permit says nothing when the group has the role already.
				"assign_role_to_group":   {true: outcomeUnchanged, false: outcomeCreated},
				"remove_role_from_group": {true: outcomeRemoved},
			} {
				want := tt.want
				if want == "" && outcomes[tt.found] == "" {
					want = errGone
				}
				b, _ := planBench(t, false, answers)
				if want != "" {
					text, failed := b.call(toolPlan, planIn(operation, arguments))
					if !failed || text != string(want) {
						t.Errorf("%s answers %q, want %q", operation, text, want)
					}
					continue
				}
				if out := b.plan(operation, arguments); out.Outcome != outcomes[tt.found] {
					t.Errorf("%s: %+v", operation, out)
				}
			}
		})
	}
}

// TestApplyOfARoleThatAGroupDoesNotGet has Permit answer the write, and the role is not there.
func TestApplyOfARoleThatAGroupDoesNotGet(t *testing.T) {
	t.Parallel()
	without := planned{schemaAt + "/groups/group:rnd/roles": `{"data": [], "total_count": 0}`}
	b, _ := applyBench(t, &permit{now: without, then: without})
	const arguments = `{"group_instance_key": "group:rnd", "body": {"role": "editor",
		"resource": "document", "resource_instance": "budget", "tenant": "acme"}}`
	out := b.apply(b.plan("assign_role_to_group", arguments), arguments)
	if want := []string{"resource", "resource_instance", "role"}; len(out.Changes) > 0 ||
		!slices.Equal(
			out.NotConfirmed,
			want,
		) || !slices.Equal(out.NotCompared, []string{"tenant"}) {
		t.Errorf("the result is %+v, want %q not confirmed", out, want)
	}
}

// TestPlanOfTheMemberRoleOfAGroup is about a role that Permit leaves out of the roles of a group.
func TestPlanOfTheMemberRoleOfAGroup(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"assign_role_to_group", "remove_role_from_group"} {
		b, _ := planBench(t, false, planned{
			schemaAt + "/groups/group:rnd/roles": `{"data": [], "total_count": 0}`,
		})
		text, failed := b.call(toolPlan, planIn(operation, `{"group_instance_key": "group:rnd",
			"body": {"role": "member", "resource": "group", "resource_instance": "engineering",
				"tenant": "acme"}}`))
		if !failed || text != string(errGroupMember) {
			t.Errorf("%s answers %q, want %q", operation, text, errGroupMember)
		}
	}
}

// TestPlanOfAGroupWithoutAType creates a group and leaves its type out, which is group then. A
// group of another type can have the same key.
func TestPlanOfAGroupWithoutAType(t *testing.T) {
	t.Parallel()
	const arguments = `{"body": {"group_instance_key": "rnd", "group_tenant": "acme"}}`
	of := func(kind string) planned {
		return planned{schemaAt + "/groups/direct": `{"data": [{"group_instance_key": "rnd",
			"group_resource_type_key": "` + kind + `", "group_tenant": "acme", "id": "1"}],
			"total_count": 1, "page_count": 1}`}
	}
	b, _ := planBench(t, false, of("squad"))
	sameJSON(t, encoded(t, b.plan("create_group", arguments).Changes), `[
		{"path": "group_instance_key", "after": "rnd"},
		{"path": "group_resource_type_key", "after": "group"},
		{"path": "group_tenant", "after": "acme"}]`)
	b, _ = planBench(t, false, of("group"))
	b.refuses("create_group", arguments, errExists)
}

// TestPlanOfAConditionSetWithoutAType creates a set and leaves its type out. Permit makes one of
// users then.
func TestPlanOfAConditionSetWithoutAType(t *testing.T) {
	t.Parallel()
	b, _ := planBench(t, false, planned{})
	sameJSON(t, encoded(t, b.plan("create_condition_set", `{"body": {"key": "adults",
		"name": "Adults", "conditions": {"allOf": [{"user.age": {"equals": 18}}]}}}`).Changes), `[
		{"path": "conditions.allOf", "after": [{"user.age": {"equals": 18}}]},
		{"path": "key", "after": "adults"},
		{"path": "name", "after": "Adults"},
		{"path": "type", "after": "userset"}]`)
}

// TestPlanOfAGroupInAGroupByID has each write about what a group is in name the group by its id.
func TestPlanOfAGroupInAGroupByID(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"assign_group_to_group", "remove_group_from_group"} {
		b, asked := planBench(t, false, planned{})
		text, failed := b.call(toolPlan, planIn(operation, `{"group_instance_key": "`+parentID+
			`", "body": {"group_instance_key": "engineering"}}`))
		if !failed || text != string(errGroupID) || len(asked()) != 0 {
			t.Errorf("%s answers %q after %q, want %q", operation, text, asked(), errGroupID)
		}
	}
}

// TestTheQuestionOfAGroupInAGroupSaysWhoGetsTheRoles has two groups, and the members of only one of
// them get or lose roles. A person reads how each is named, and not where the arguments have it.
func TestTheQuestionOfAGroupInAGroupSaysWhoGetsTheRoles(t *testing.T) {
	t.Parallel()
	for operation, want := range map[string]string{
		"assign_group_to_group": "The members of the group that is named as type:key get the" +
			" roles of the group that is named by its key alone, and not the other way round.",
		"remove_group_from_group": "The members of the group that is named as type:key lose the" +
			" roles that they have only through the group that is named by its key alone.",
	} {
		got := asks(t, operation, `{"group_instance_key": "group:rnd",
			"body": {"group_instance_key": "admins", "tenant": "acme"}}`, prepared{})
		if !strings.Contains(got, `group_instance_key: "group:rnd"`) ||
			!strings.Contains(got, want) {
			t.Errorf("the question of %s does not say %q:\n%s", operation, want, got)
		}
	}
}

// usersOf is the list of the users of the group "group:rnd", and groupUser one of them.
const usersOf = schemaAt + "/groups/group:rnd/users"

func groupUser(id, key string) string { return fmt.Sprintf(`{"id": %q, "key": %q}`, id, key) }

// TestPlanFindsAUserOfAGroup names a user in each form that Permit takes. It shows a user by the id
// without dashes and by the key, and one who is not found there would count as no member.
func TestPlanFindsAUserOfAGroup(t *testing.T) {
	t.Parallel()
	// Customers have keys that look like an id.
	const likeAnID = "2A300000-0000-4000-8000-00000000000B"
	// Permit leaves the dashes out, and another form of the same id is still the same user.
	ann, bob := groupUser(parentID, "ann@acme.com"), groupUser(noDashes(docID), likeAnID)
	users := `{"data": [` + bob + `,` + ann + `], "total_count": 2}`
	for name, tt := range map[string]struct {
		user  string
		found string
		want  inputError
	}{
		"a key":                       {user: "ann@acme.com", found: ann},
		"a key in capitals":           {user: "Ann@acme.com"},
		"an id":                       {user: parentID, found: ann},
		"an id without dashes":        {user: noDashes(parentID), found: ann},
		"an id in capitals":           {user: strings.ToUpper(docID), found: bob},
		"an id in braces":             {user: "{" + parentID + "}", found: ann},
		"an id as a urn":              {user: "urn:uuid:" + parentID, found: ann},
		"an id with dashes elsewhere": {user: "2010-" + noDashes(parentID)[4:], found: ann},
		"another id":                  {user: typeID},
		"a key like an id":            {user: likeAnID, found: bob},
		"a key like an id in braces":  {user: "{" + likeAnID + "}", found: bob},
		"a key like an id in small":   {user: strings.ToLower(likeAnID)},
		// Permit takes this for an id as well, and only Python can say which.
		"an id with a line in it": {
			user: "2010_" + noDashes(parentID)[5:], want: errOddID,
		},
		"nothing": {want: errEmptyValue},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b, asked := planBench(t, false, planned{
				usersOf:                                users,
				schemaAt + "/groups/direct/group:rnd":  `{"id": "g", "group_instance_key": "rnd"}`,
				factsAt + "/users/" + tt.user:          groupUser("c", "cid@acme.com"),
				schemaAt + "/groups/group:rnd/roles":   noItems,
				factsAt + "/role_assignments/detailed": noItems,
			})
			arguments := `{"group_instance_key": "group:rnd", "user_id": "` + tt.user +
				`", "body": {"tenant": "acme"}}`
			if tt.want != "" {
				b.refuses("assign_user_to_group", arguments, tt.want)
				b.refuses("remove_user_from_group", arguments, tt.want)
				return
			}
			out := b.plan("assign_user_to_group", arguments)
			if tt.found == "" {
				sameJSON(t, encoded(t, out.Changes), `[{"path": "id", "after": "c"},
					{"path": "key", "after": "cid@acme.com"}]`)
				entry, _ := b.registry.deps.Catalog.Operation("assign_user_to_group")
				if out.Outcome != outcomeCreated || out.ApplyWith != "apply_data_change" ||
					!entry.Change.Access {
					t.Errorf("the plan is %+v, and access changes: %t", out, entry.Change.Access)
				}
				b.refuses("remove_user_from_group", arguments, errGone)
				return
			}
			if out.Outcome != outcomeUnchanged || out.PlanID != "" || len(asked()) != 1 {
				t.Errorf("the plan asked for %q and is %+v", asked(), out)
			}
			out = b.plan("remove_user_from_group", arguments)
			if out.Outcome != outcomeRemoved || len(out.Changes) != 2 ||
				!strings.Contains(tt.found, text(out.Changes[0].Before)) {
				t.Errorf("the plan is %+v, want %s removed", out, tt.found)
			}
		})
	}
}

// TestPlanOfAUserWithTwoNames has the id of one user as the key of another.
func TestPlanOfAUserWithTwoNames(t *testing.T) {
	t.Parallel()
	b, _ := planBench(t, false, planned{
		usersOf: `{"data": [` + groupUser(noDashes(parentID), "ann") + `,` +
			groupUser(noDashes(typeID), parentID) + `], "total_count": 2}`,
	})
	for _, operation := range []string{"assign_user_to_group", "remove_user_from_group"} {
		b.refuses(operation, `{"group_instance_key": "group:rnd", "user_id": "`+parentID+
			`", "body": {"tenant": "acme"}}`, errManyMatch)
	}
}

// TestPlanOfAUserForNothing has a group or a user that is not there. Permit lists nobody for such a
// group, as it does for an empty one.
func TestPlanOfAUserForNothing(t *testing.T) {
	t.Parallel()
	const group, user = schemaAt + "/groups/direct/group:rnd", factsAt + "/users/ann"
	for _, missing := range []string{group, user} {
		answers := planned{
			usersOf: noItems, user: groupUser("a", "ann"),
			group: `{"id": "g", "group_instance_key": "rnd"}`,
		}
		answers[missing] = "404"
		b, _ := planBench(t, false, answers)
		got, failed := b.call(toolPlan, planIn("assign_user_to_group",
			`{"group_instance_key": "group:rnd", "user_id": "ann", "body": {"tenant": "acme"}}`))
		if !failed || !strings.HasPrefix(got, "Permit has nothing there") {
			t.Errorf("without %s the answer is %q", missing, got)
		}
	}
}

// TestApplyToAnotherUser has the key in the path name another user than at the time of the plan.
func TestApplyToAnotherUser(t *testing.T) {
	t.Parallel()
	const arguments = `{"group_instance_key": "group:rnd", "user_id": "ann",
		"body": {"tenant": "acme"}}`
	p := &permit{now: planned{
		usersOf: noItems, factsAt + "/users/ann": groupUser("a", "ann"),
		schemaAt + "/groups/direct/group:rnd": `{"id": "g", "group_instance_key": "rnd"}`,
	}}
	b, _ := applyBench(t, p)
	plan := b.plan("assign_user_to_group", arguments)
	p.change(factsAt+"/users/ann", groupUser("b", "ann"))
	got, failed := b.call(plan.ApplyWith, applyIn(plan, arguments))
	if _, writes := p.sent(); !failed || got != string(errPlanOutdated) || len(writes) != 0 {
		t.Errorf("the answer is %q after %q, want %q", got, writes, errPlanOutdated)
	}
	// Without a key nobody could say who gets the access.
	p.change(factsAt+"/users/ann", `{"id": "a"}`)
	got, failed = b.call(toolPlan, planIn("assign_user_to_group", arguments))
	if !failed || !strings.HasPrefix(got, "Permit cannot be reached") {
		t.Errorf("a plan for a user without a key answers %q", got)
	}
}
