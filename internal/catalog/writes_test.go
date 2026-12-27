package catalog

import "testing"

// TestEveryWriteHasAChange sees that each exposed write can be planned. The gate sees that each has
// a tier, and the tests of the wire cases that each Change has a case of a plan and one of an
// apply.
func TestEveryWriteHasAChange(t *testing.T) {
	t.Parallel()
	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range c.Operations() {
		if operation.Exposed && operation.Tier != TierRead && operation.Change == nil {
			t.Errorf("%q writes without a Change", operation.ID)
		}
	}
}
