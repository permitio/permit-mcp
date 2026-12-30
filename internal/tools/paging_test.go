package tools

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
)

// TestPlansReadWholePages sees that each list that a plan can read lets it ask for as many items as
// it takes for a whole page. TestWireCases sees that a plan does ask for them.
func TestPlansReadWholePages(t *testing.T) {
	t.Parallel()
	c, err := defaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, write := range c.Operations() {
		if write.Change == nil {
			continue
		}
		lookups := []catalog.Lookup{write.Change.Before}
		for _, along := range write.Change.Along {
			lookups = append(lookups, along.Lookup)
		}
		for _, lookup := range lookups {
			read, _ := c.Operation(lookup.Read)
			if read.List == catalog.ListNone {
				continue
			}
			i := slices.IndexFunc(read.Parameters, func(p catalog.Parameter) bool {
				return p.Name == pageSizeParameter
			})
			if i < 0 {
				t.Errorf("%s reads %s, which has no pages", write.ID, read.ID)
				continue
			}
			var size struct{ Maximum int }
			if err := json.Unmarshal(read.Parameters[i].Schema, &size); err != nil ||
				size.Maximum < maxPageSize {
				t.Errorf("%s reads %s, which has at most %d on a page", write.ID, read.ID,
					size.Maximum)
			}
		}
	}
}

// TestPlansTakeNoPageForAll makes each plan of the wire cases again, once for each list that it
// reads, with more items in the list than are on the page.
func TestPlansTakeNoPageForAll(t *testing.T) {
	t.Parallel()
	cases, err := loadPlanCases()
	if err != nil {
		t.Fatal(err)
	}
	lists := 0
	for _, one := range cases {
		for i, request := range one.Requests {
			longer, isList := withMore(t, request.Answer)
			if !isList {
				continue
			}
			lists++
			if size := request.Query.Get(pageSizeParameter); size != strconv.Itoa(maxPageSize) {
				t.Errorf("%s: %s asks for %q items", one.title(), request, size)
			}
			if one.Operation == "delete_tenant_user" && request.Query.Has("search") {
				// The user is found by their id, whoever else is in the list.
				continue
			}
			answers := planned{}
			for j, other := range one.Requests {
				answer := string(other.Answer)
				if j == i {
					answer = longer
				} else if other.Status != 0 {
					answer = strconv.Itoa(other.Status)
				}
				uri := other.Path
				if len(other.Query) > 0 {
					uri += "?" + other.Query.Encode()
				}
				answers[uri] = answer
			}
			t.Run(one.title()+"/"+strconv.Itoa(i), func(t *testing.T) {
				t.Parallel()
				b, asked := planBench(t, false, answers)
				text, failed := b.call(toolPlan, map[string]any{
					"operation": one.Operation, "organization_id": orgA,
					"arguments": one.Arguments,
				})
				if len(asked()) == 0 {
					t.Fatalf("the plan reads nothing and answers %s", text)
				}
				if !failed && !strings.Contains(text, `"more":true`) {
					t.Errorf("the plan takes a page for all: %s", text)
				}
			})
		}
	}
	if lists == 0 {
		t.Error("no case has a list")
	}
}

// withMore returns the answer to a read of a list when there are more items than it has, and
// whether it is one.
func withMore(t *testing.T, answer json.RawMessage) (longer string, isList bool) {
	t.Helper()
	if bytes.HasPrefix(answer, []byte("[")) {
		var items []json.RawMessage
		if err := json.Unmarshal(answer, &items); err != nil {
			t.Fatal(err)
		}
		// Nothing says how many there are, so a full page can be the first of several.
		for len(items) < maxPageSize {
			items = append(items, json.RawMessage(`{}`))
		}
		return encoded(t, items), true
	}
	var page map[string]json.RawMessage
	if json.Unmarshal(answer, &page) != nil || !bytes.HasPrefix(page["data"], []byte("[")) {
		return "", false
	}
	page["total_count"] = json.RawMessage(strconv.Itoa(maxPageSize + 1))
	return encoded(t, page), true
}
