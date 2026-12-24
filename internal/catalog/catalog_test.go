package catalog

import (
	"slices"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

func TestNewJoinsOperationsAndEntries(t *testing.T) {
	t.Parallel()
	file := File{Operations: []Definition{{ID: "list_b"}, {ID: "get_a", Method: "POST"}}}
	c, err := New(file, map[string]Entry{
		"get_a":  {Exposed: true, Tier: TierDataWrite, Description: "Adds an a."},
		"list_b": {Reason: "a test", Tier: TierAdmin},
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, operation := range c.Operations() {
		got = append(got, operation.ID)
	}
	if want := []string{"get_a", "list_b"}; !slices.Equal(got, want) {
		t.Errorf("the operations are %q, want %q", got, want)
	}
	if b, ok := c.Operation("list_b"); !ok || b.ID != "list_b" || b.Tier != TierAdmin || b.Exposed {
		t.Errorf("the operation is %+v, %t", b, ok)
	}
	if _, ok := c.Operation("get_c"); ok {
		t.Error("found an operation that does not exist")
	}
}

func TestNewNamesWhatDoesNotMatch(t *testing.T) {
	t.Parallel()
	file := File{Operations: []Definition{{ID: "known"}, {ID: "twice"}, {ID: "twice"}, {ID: "new"}}}
	entry := Entry{Reason: "a test", Tier: TierAdmin}
	_, err := New(file, map[string]Entry{"known": entry, "twice": entry, "gone": entry})
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{
		`"twice" has no entry of its own`, `"new" has no entry`, `no operation "gone"`,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not say %s: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "known") {
		t.Errorf("the error names an operation that is in order: %v", err)
	}
}

func TestScopeOfTier(t *testing.T) {
	t.Parallel()
	for tier, want := range map[Tier]string{
		TierDecide: oauth.ScopeRead, TierRead: oauth.ScopeRead,
		TierDataWrite: oauth.ScopeDataWrite, TierPolicyWrite: oauth.ScopePolicyWrite,
		TierDelete: oauth.ScopeDelete, TierAdmin: oauth.ScopeAdmin, "": "", "write": "",
	} {
		if got := tier.Scope(); got != want {
			t.Errorf("the scope of %q is %q, want %q", tier, got, want)
		}
	}
}
