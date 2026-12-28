package tools

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

const (
	roleAt = schemaAt + "/resources/doc/roles/viewer"

	// The rules of a role as a plan shows them. Permit answers with the ids as well.
	editorsRule = `{"role": "editor", "on_resource": "folder", "linked_by_relation": "parent",
		"when": {"no_direct_roles_on_object": false}}`
	ownersRule = `{"role": "owner", "on_resource": "folder", "linked_by_relation": "parent",
		"when": {"no_direct_roles_on_object": true}}`
	// newRule names what no rule of the role does together.
	newRule = `{"role": "owner", "on_resource": "folder", "linked_by_relation": "archive"}`
)

// aViewer is the role "viewer" of the type "doc" in an answer, with what gives it to others.
func aViewer(grantedTo string) planned {
	return planned{roleAt: `{"id": "r1", "key": "viewer", "name": "Viewer", "resource": "doc",
		"resource_id": "` + docID + `", "permissions": ["read"], "granted_to": ` + grantedTo + `}`}
}

// granted is what gives a role to others, in an answer.
func granted(skips bool, rules ...string) string {
	for i, rule := range rules {
		rules[i] = `{"role_id": "i1", "resource_id": "i2", "relation_id": "i3", ` + rule[1:]
	}
	return fmt.Sprintf(`{"id": "g1", "when": {"no_direct_roles_on_object": %t},
		"users_with_role": [%s]}`, skips, strings.Join(rules, ","))
}

// ofRole returns the arguments of a write about the role with a body.
func ofRole(body string) string {
	return `{"resource_id": "doc", "role_id": "viewer", "body": ` + body + `}`
}

// TestPlanOfARuleIsThatOfTheRole changes a part of what gives a role to others, and updates the
// role with a body that has all of it. Permit does the same, so the plans show the same.
func TestPlanOfARuleIsThatOfTheRole(t *testing.T) {
	t.Parallel()
	rules := func(rules ...string) string {
		return `{"users_with_role": [` + strings.Join(rules, ",") + `]}`
	}
	when := func(skips bool) string {
		return fmt.Sprintf(`{"when": {"no_direct_roles_on_object": %t}}`, skips)
	}
	both := func() string { return granted(true, editorsRule, ownersRule) }
	for name, tt := range map[string]struct {
		operation, body string
		// before is what the role has, and after the body of the update.
		before, after string
	}{
		"a new rule": {
			"create_implicit_grant", newRule, both(), rules(editorsRule, ownersRule, newRule),
		},
		// Permit does not use it: every new rule has the setting off.
		"a new rule with a condition": {
			"create_implicit_grant",
			strings.TrimSuffix(newRule, "}") + `, "when": {"no_direct_roles_on_object": true}}`,
			both(), rules(editorsRule, ownersRule, newRule),
		},
		"the first rule": {
			"create_implicit_grant", newRule, granted(false), rules(newRule),
		},
		"the first rule of a role without any": {
			"create_implicit_grant", newRule, "null", rules(newRule),
		},
		// Every member of a tenant has this role, and a rule can start from it as from any other.
		"a rule for the members of a tenant": {
			"create_implicit_grant", `{"role": "tenant-association", "on_resource": "__tenant",
				"linked_by_relation": "home"}`,
			granted(false), rules(`{"role": "tenant-association", "on_resource": "__tenant",
				"linked_by_relation": "home"}`),
		},
		"a rule less": {"delete_implicit_grant", editorsRule, both(), rules(ownersRule)},
		"a rule less, with another condition": {
			"delete_implicit_grant", strings.Replace(ownersRule, "true", "false", 1), both(),
			rules(editorsRule),
		},
		"the last rule": {
			"delete_implicit_grant", ownersRule, granted(true, ownersRule), rules(),
		},
		"the condition": {
			"update_implicit_grants_conditions", `{"no_direct_roles_on_object": false}`, both(),
			when(false),
		},
		"the condition left out": {
			"update_implicit_grants_conditions", `{}`, both(), when(false),
		},
		"the condition that it has": {
			"update_implicit_grants_conditions", `{"no_direct_roles_on_object": true}`, both(),
			when(true),
		},
		"the condition of a role without rules": {
			"update_implicit_grants_conditions", `{"no_direct_roles_on_object": true}`, "null",
			when(true),
		},
		"the condition of a role without rules, left out": {
			"update_implicit_grants_conditions", `{}`, "null", when(false),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b, asked := planBench(t, false, aViewer(tt.before))
			want := b.plan("update_resource_role", ofRole(`{"granted_to": `+tt.after+`}`))
			got := b.plan(tt.operation, ofRole(tt.body))
			sameJSON(t, encoded(t, got.Changes), encoded(t, want.Changes))
			sameJSON(t, encoded(t, got.GoesAlong), encoded(t, want.GoesAlong))
			if got.Outcome != want.Outcome || (got.PlanID == "") != (want.PlanID == "") ||
				got.NotCompared != nil || want.NotCompared != nil || len(asked()) != 2 {
				t.Errorf("the plan is %+v, want %+v", got, want)
			}
			changes := name != "the condition that it has"
			if changes != (got.Outcome == outcomeChanged) || changes == (len(got.Changes) == 0) {
				t.Errorf("the plan is %+v", got)
			}
		})
	}
}

// TestPlanOfARuleThatPermitRefuses creates a rule that is there and deletes one that is not.
func TestPlanOfARuleThatPermitRefuses(t *testing.T) {
	t.Parallel()
	b, _ := planBench(t, false, aViewer(granted(false, editorsRule, ownersRule)))
	b.refuses("create_implicit_grant", ofRole(ownersRule), errExists)
	b.refuses("create_implicit_grant",
		ofRole(strings.Replace(ownersRule, "true", "false", 1)), errExists)
	b.refuses("delete_implicit_grant", ofRole(newRule), errGone)

	b, _ = planBench(t, false, aViewer("null"))
	b.refuses("delete_implicit_grant", ofRole(newRule), errGone)
	b, _ = planBench(t, false, planned{})
	for operation, body := range map[string]string{
		"create_implicit_grant": newRule, "delete_implicit_grant": newRule,
		"update_implicit_grants_conditions": `{}`,
	} {
		b.refuses(operation, ofRole(body), errGone)
	}
}

// TestPlanOfARuleByIDs has the id of each part of a rule, which nobody can read in a plan.
func TestPlanOfARuleByIDs(t *testing.T) {
	t.Parallel()
	b, asked := planBench(t, false, aViewer(granted(false, editorsRule)))
	for _, operation := range []string{"create_implicit_grant", "delete_implicit_grant"} {
		for _, name := range []string{"owner", "folder", "archive"} {
			b.refuses(operation, ofRole(strings.Replace(newRule, name, docID, 1)), errPolicyID)
		}
	}
	if got := asked(); len(got) != 0 {
		t.Errorf("the plans asked for %q", got)
	}
}

// TestApplyOfARuleThatIsNotMade has Permit answer the write, and the role stays as it is.
func TestApplyOfARuleThatIsNotMade(t *testing.T) {
	t.Parallel()
	for operation, body := range map[string]string{
		"create_implicit_grant": newRule, "delete_implicit_grant": editorsRule,
		"update_implicit_grants_conditions": `{"no_direct_roles_on_object": true}`,
	} {
		role := aViewer(granted(false, editorsRule))
		b, _ := applyBench(t, &permit{now: role, then: role})
		out := b.apply(b.plan(operation, ofRole(body)), ofRole(body))
		want := []string{"granted_to.users_with_role"}
		if operation == "update_implicit_grants_conditions" {
			want = []string{"granted_to.when.no_direct_roles_on_object"}
		}
		if len(out.Changes) > 0 || !slices.Equal(out.NotConfirmed, want) || out.NotCompared != nil {
			t.Errorf("%s: the result is %+v, want %q not confirmed", operation, out, want)
		}
	}
}

// TestApplyOfTheConditionLeftOut sends an empty body, which turns the setting off.
func TestApplyOfTheConditionLeftOut(t *testing.T) {
	t.Parallel()
	p := &permit{
		now:  aViewer(granted(true, editorsRule)),
		then: aViewer(granted(false, editorsRule)),
	}
	b, _ := applyBench(t, p)
	out := b.apply(b.plan("update_implicit_grants_conditions", ofRole(`{}`)), ofRole(`{}`))
	sameJSON(t, encoded(t, out.Changes),
		`[{"path": "granted_to.when.no_direct_roles_on_object", "before": true, "after": false}]`)
	if _, writes := p.sent(); out.NotConfirmed != nil || out.NotCompared != nil ||
		!slices.Equal(writes, []string{
			"PUT " + byIDs.Replace(roleAt) + "/implicit_grants/conditions {}",
		}) {
		t.Errorf("after %q the result is %+v", writes, out)
	}
}
