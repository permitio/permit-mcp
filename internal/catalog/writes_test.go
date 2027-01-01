package catalog

import (
	"maps"
	"testing"
)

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

// withoutAccess are the writes of data that change nothing about what users may do, each with the
// reason. They are the only writes that no person is asked about.
var withoutAccess = map[string]string{
	"create_tenant":       "nobody and nothing is in a new tenant",
	"bulk_create_tenants": "nobody and nothing is in a new tenant",
}

// TestEveryDataWriteChangesAccess sees that each planned write of data says that it can change what
// users may do, or has a reason not to. Nothing else notices when one stops saying so, and then it
// is made without a question.
func TestEveryDataWriteChangesAccess(t *testing.T) {
	t.Parallel()
	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	reasons := maps.Clone(withoutAccess)
	for _, operation := range c.Operations() {
		if operation.Change == nil || operation.Tier != TierDataWrite {
			continue
		}
		reason := reasons[operation.ID]
		delete(reasons, operation.ID)
		switch {
		case !operation.Change.Access && reason == "":
			t.Errorf("%q writes data without Access, and withoutAccess has no reason for that",
				operation.ID)
		case operation.Change.Access && reason != "":
			t.Errorf("%q has Access, so take it out of withoutAccess", operation.ID)
		}
	}
	for id := range reasons {
		t.Errorf("withoutAccess has %q, which is no planned write of data", id)
	}
}
