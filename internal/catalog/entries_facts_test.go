package catalog

import (
	"strings"
	"testing"
)

// TestEffectsSayWhatGivesAccess holds what a person has to know about a write of data and no plan
// shows: that attributes give access through the conditions of sets, and roles through derivations,
// and that a role can take the place of a derived one. A new user has none that could end.
func TestEffectsSayWhatGivesAccess(t *testing.T) {
	t.Parallel()
	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range c.Operations() {
		if operation.Change == nil || !strings.HasPrefix(operation.Path, "/v2/facts/") ||
			operation.Tier == TierDataWrite && !operation.Change.Access {
			continue
		}
		takes := func(field string) bool {
			return len(c.schemasAt(c.written(operation), []string{field})) > 0
		}
		if takes("attributes") && !strings.Contains(operation.Effects, "The conditions of ") {
			t.Errorf("%q takes attributes, and its effects do not say that conditions use them: %s",
				operation.ID, operation.Effects)
		}
		if (takes("role_assignments") ||
			operation.Change.Before.Read == "list_role_assignments_detailed") &&
			!strings.Contains(operation.Effects, "role derivations") {
			t.Errorf("%q is about roles, and its effects do not say that others come from them: %s",
				operation.ID, operation.Effects)
		}
		direct := ""
		switch {
		case operation.Change.Before.Read == "list_role_assignments_detailed":
			direct = factsDirectRole
			if operation.Change.Kind == KindDelete {
				direct = factsNoDirectRole
			}
		case operation.ID == "approve_user_invite",
			takes("role_assignments") && operation.Change.Kind == KindReplace:
			direct = factsDirectRole
		}
		if !strings.Contains(operation.Effects, direct) {
			t.Errorf("the effects of %q do not say %q: %s", operation.ID, direct, operation.Effects)
		}
	}
	const (
		tenant = "When both are there, the tenant that is named has no effect."
		keeps  = "A relation that gets another resource type keeps its relationships and derived " +
			"role rules, and the access that they give."
	)
	for id, want := range map[string]string{
		"create_relationship_tuple": tenant, "bulk_create_relationship_tuples": tenant,
		"update_resource": keeps, "replace_resource": keeps,
		"assign_user_to_group":  "The user gets the roles of the group and those of the groups",
		"assign_role_to_group":  "Permit adds none, and the members do not get the role by this.",
		"assign_group_to_group": "Permit adds none, and the members do not get the roles by this.",
		"delete_group": "the member role of the type, with its permissions and the derived role " +
			"rules that use it.",
		"delete_user_attribute": "These rules can go on giving access to users who have a value " +
			"for the attribute.",
	} {
		if operation, _ := c.Operation(id); !strings.Contains(operation.Effects, want) {
			t.Errorf("the effects of %s do not say %q: %s", id, want, operation.Effects)
		}
	}
}
