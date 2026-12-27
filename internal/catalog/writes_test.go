package catalog

import (
	"maps"
	"testing"
)

const (
	adminTier = "comes with PER-21800, which plans the changes of administrators"
)

// withoutChange are the exposed writes that cannot be planned, each with the reason.
var withoutChange = map[string]string{
	"associate_policy_guard_scope": adminTier, "copy_environment": adminTier,
	"copy_environment_async": adminTier, "create_environment": adminTier,
	"create_policy_guard_rule": adminTier, "create_policy_guard_scope": adminTier,
	"create_project": adminTier, "delete_environment": adminTier,
	"delete_organization_member": adminTier, "delete_organization_permissions": adminTier,
	"delete_policy_guard_rule": adminTier, "delete_policy_guard_scope": adminTier,
	"delete_project": adminTier, "disassociate_policy_guard_scope": adminTier,
	"update_project": adminTier,
}

// TestEveryWriteHasAChange sees that each exposed write can be planned or says why not, and that
// no reason stays when it is not needed. The gate sees that each has a tier, and the tests of the
// wire cases that each Change has a case of a plan and one of an apply.
func TestEveryWriteHasAChange(t *testing.T) {
	t.Parallel()
	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	reasons := maps.Clone(withoutChange)
	for _, operation := range c.Operations() {
		if !operation.Exposed || operation.Tier == TierRead {
			continue
		}
		reason := reasons[operation.ID]
		delete(reasons, operation.ID)
		switch {
		case operation.Change == nil && reason == "":
			t.Errorf("%q writes without a Change, and withoutChange has no reason for that",
				operation.ID)
		case operation.Change != nil && reason != "":
			t.Errorf("%q has a Change, so take it out of withoutChange", operation.ID)
		}
	}
	for id := range reasons {
		t.Errorf("withoutChange has %q, which is no exposed write", id)
	}
}
