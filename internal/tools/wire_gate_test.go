package tools

// Every operation needs a wire case. The gate says which one has none, and which cases no longer
// say what they should about the operations that there are.

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
)

// wireGaps returns what cases leave out of operations, or have that they should not, a line for
// each. A case with a refusal is a line of refused.json, and every other one is a request case.
func wireGaps(operations []catalog.Operation, cases []wireCase) []string {
	var gaps []string
	if len(cases) == 0 {
		gaps = append(gaps, "there are no cases")
	}
	known := map[string]bool{}
	for _, operation := range operations {
		known[operation.ID] = true
	}
	// The data of the results of each operation that has a request case.
	results, refused := map[string][]any{}, map[string]bool{}
	// Whether each of them has an answer that is an array, and one that is not.
	arrays, objects := map[string]bool{}, map[string]bool{}
	for _, one := range cases {
		if !known[one.Operation] {
			gaps = append(gaps, "a case names "+one.Operation+", which is no operation")
		}
		if one.refusal != "" {
			refused[one.Operation] = true
			continue
		}
		var result struct {
			Data any `json:"data"`
		}
		if err := json.Unmarshal(one.Result, &result); err != nil {
			gaps = append(gaps, "a result of "+one.Operation+" cannot be read: "+err.Error())
		}
		results[one.Operation] = append(results[one.Operation], result.Data)
		if bytes.HasPrefix(one.Answer, []byte("[")) {
			arrays[one.Operation] = true
		} else {
			objects[one.Operation] = true
		}
	}
	for _, operation := range operations {
		data, requested := results[operation.ID]
		switch {
		case !requested && !refused[operation.ID]:
			gaps = append(gaps, operation.ID+" has no case")
		case requested && refused[operation.ID]:
			gaps = append(gaps, operation.ID+" has both a request case and a refusal")
		}
		if !operation.Exposed || operation.Tier != catalog.TierRead {
			continue
		}
		for _, field := range operation.Fields {
			if !shows(data, strings.Split(field, ".")) {
				gaps = append(gaps, operation.ID+" shows "+field+" in no case")
			}
		}
		if operation.List != catalog.ListEither {
			continue
		}
		if !arrays[operation.ID] {
			gaps = append(gaps, operation.ID+" has no case that answers with an array")
		}
		if !objects[operation.ID] {
			gaps = append(gaps, operation.ID+" has no case that answers with a page")
		}
	}
	return gaps
}

// shows reports whether data has a value at a path of the Fields of an entry: a "*" is every key
// of a map, and an array stands for each of its items.
func shows(data any, path []string) bool {
	if items, ok := data.([]any); ok {
		return slices.ContainsFunc(items, func(item any) bool { return shows(item, path) })
	}
	if len(path) == 0 {
		return data != nil
	}
	object, _ := data.(map[string]any)
	if path[0] == "*" {
		return shows(slices.Collect(maps.Values(object)), path[1:])
	}
	value, ok := object[path[0]]
	return ok && shows(value, path[1:])
}

// gateFixture returns a read whose two cases show all its fields between them, an operation that
// is refused and one of the PDP.
func gateFixture() ([]catalog.Operation, []wireCase) {
	operations := []catalog.Operation{{
		ID: "get_thing", Exposed: true, Tier: catalog.TierRead,
		Fields: []string{"key", "roles.name", "actions.*.title", "attributes.*"},
		List:   catalog.ListEither,
	}, {
		ID: "delete_thing", Tier: catalog.TierDelete,
	}, {
		ID: "ask_pdp",
	}}
	cases := []wireCase{{
		Operation: "get_thing",
		Answer:    json.RawMessage(`{}`),
		Result:    json.RawMessage(`{"data":{"key":"a","roles":[{},{"name":"b"}]}}`),
	}, {
		Operation: "get_thing",
		Answer:    json.RawMessage(`[]`),
		Result: json.RawMessage(
			`{"data":[{"actions":{"read":{"title":"c"}},"attributes":{"d":1}}]}`),
	}, {
		Operation: "delete_thing", refusal: "refused",
	}, {
		Operation: "ask_pdp", Tool: "check", Result: json.RawMessage(`{"allowed":true}`),
	}}
	return operations, cases
}

// TestWireGate sees the gate find each kind of gap, and name the operation.
func TestWireGate(t *testing.T) {
	t.Parallel()
	result := func(i int, text string) func([]wireCase) []wireCase {
		return func(cases []wireCase) []wireCase {
			cases[i].Result = json.RawMessage(text)
			return cases
		}
	}
	for name, tt := range map[string]struct {
		change func([]wireCase) []wireCase
		want   []string
	}{
		"nothing is missing": {
			change: func(cases []wireCase) []wireCase { return cases },
		},
		"a refusal is taken away": {
			change: func(cases []wireCase) []wireCase { return slices.Delete(cases, 2, 3) },
			want:   []string{"delete_thing has no case"},
		},
		"a request case is taken away": {
			change: func(cases []wireCase) []wireCase { return cases[:3] },
			want:   []string{"ask_pdp has no case"},
		},
		"a case names no operation": {
			change: func(cases []wireCase) []wireCase {
				return append(cases, wireCase{Operation: "get_nothing", refusal: "refused"})
			},
			want: []string{"a case names get_nothing, which is no operation"},
		},
		"there are no cases": {
			change: func([]wireCase) []wireCase { return nil },
			want: []string{
				"there are no cases",
				"get_thing has no case",
				"get_thing shows key in no case",
				"get_thing shows roles.name in no case",
				"get_thing shows actions.*.title in no case",
				"get_thing shows attributes.* in no case",
				"get_thing has no case that answers with an array",
				"get_thing has no case that answers with a page",
				"delete_thing has no case",
				"ask_pdp has no case",
			},
		},
		"an operation is run and refused": {
			change: func(cases []wireCase) []wireCase {
				return append(cases, wireCase{Operation: "delete_thing", Result: cases[3].Result})
			},
			want: []string{"delete_thing has both a request case and a refusal"},
		},
		"no answer is an array": {
			change: func(cases []wireCase) []wireCase {
				cases[1].Answer = json.RawMessage(`{}`)
				return cases
			},
			want: []string{"get_thing has no case that answers with an array"},
		},
		"no answer is a page": {
			change: func(cases []wireCase) []wireCase {
				cases[0].Answer = json.RawMessage(`[]`)
				return cases
			},
			want: []string{"get_thing has no case that answers with a page"},
		},
		"a field is only null": {
			change: result(0, `{"data":{"key":null,"roles":[{"name":"b"}]}}`),
			want:   []string{"get_thing shows key in no case"},
		},
		"no result has a field": {
			change: result(0, `{"data":{"roles":[{"name":"b"}]}}`),
			want:   []string{"get_thing shows key in no case"},
		},
		"no item of an array has a field": {
			change: result(0, `{"data":{"key":"a","roles":[{},{}]}}`),
			want:   []string{"get_thing shows roles.name in no case"},
		},
		"no key of a map has a field": {
			change: result(1, `{"data":[{"actions":{"read":{}},"attributes":{"d":1}}]}`),
			want:   []string{"get_thing shows actions.*.title in no case"},
		},
		"nothing is below a field": {
			change: result(1, `{"data":[{"actions":{"read":{"title":"c"}},"attributes":{}}]}`),
			want:   []string{"get_thing shows attributes.* in no case"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			operations, cases := gateFixture()
			if got := wireGaps(operations, tt.change(cases)); !slices.Equal(got, tt.want) {
				t.Errorf("the gaps are %q, want %q", got, tt.want)
			}
		})
	}
}

// TestWireCasesCoverEveryOperation runs the gate on the operations of the Permit API and of the PDP
// and on the cases that there are.
func TestWireCasesCoverEveryOperation(t *testing.T) {
	t.Parallel()
	permitAPI, err := catalog.Default()
	if err != nil {
		t.Fatal(err)
	}
	text, err := os.ReadFile(filepath.Join("..", "catalog", "pdp.json"))
	if err != nil {
		t.Fatal(err)
	}
	var pdp catalog.File
	if err = json.Unmarshal(text, &pdp); err != nil {
		t.Fatal(err)
	}
	operations := permitAPI.Operations()
	for _, definition := range pdp.Operations {
		operations = append(operations, catalog.Operation{Definition: definition})
	}
	var cases []wireCase
	for _, load := range []func() ([]wireCase, error){
		loadReadCases, loadPlanCases, loadDecisionCases, loadRefusedCases,
	} {
		loaded, err := load()
		if err != nil {
			t.Fatal(err)
		}
		cases = append(cases, loaded...)
	}
	for _, gap := range wireGaps(operations, cases) {
		t.Error(gap)
	}
}

// TestWireCasesSeeAChangedPath changes the path of one operation in a copy of the catalog: the
// cases of that operation fail, and no others.
func TestWireCasesSeeAChangedPath(t *testing.T) {
	t.Parallel()
	const changed = "get_project"
	original, err := catalog.Default()
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string]catalog.Entry{}
	for _, operation := range original.Operations() {
		entries[operation.ID] = operation.Entry
	}
	file, err := catalog.PermitAPI()
	if err != nil {
		t.Fatal(err)
	}
	at := slices.IndexFunc(file.Operations, func(d catalog.Definition) bool {
		return d.ID == changed
	})
	if at < 0 {
		t.Fatalf("there is no operation %s", changed)
	}
	path := &file.Operations[at].Path
	*path = strings.Replace(*path, "/projects/", "/project/", 1)
	broken, err := catalog.New(file, entries)
	if err != nil {
		t.Fatal(err)
	}
	cases, err := loadReadCases()
	if err != nil {
		t.Fatal(err)
	}
	decisions, err := loadDecisionCases()
	if err != nil {
		t.Fatal(err)
	}
	cases = append(cases, decisions...)
	failed := make([]error, len(cases))
	// A few at a time: each has servers of its own, and their requests have deadlines.
	err = atOnce(t.Context(), len(cases), func(ctx context.Context, i int) error {
		failed[i] = runCase(ctx, broken, cases[i])
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for i, one := range cases {
		if (failed[i] != nil) != (one.Operation == changed) {
			t.Errorf("a case of %s ends with %v, want only those of %s to fail", one.title(),
				failed[i], changed)
		}
	}
}

// TestWireCasesOfItemsSeeEachRequest changes the requests of a case whose reads are sent at once:
// their order is free, and nothing else is.
func TestWireCasesOfItemsSeeEachRequest(t *testing.T) {
	t.Parallel()
	c, err := catalog.Default()
	if err != nil {
		t.Fatal(err)
	}
	cases, err := loadPlanCases()
	if err != nil {
		t.Fatal(err)
	}
	at := slices.IndexFunc(cases, func(w wireCase) bool { return w.Operation == bulkAssign })
	for name, tt := range map[string]struct {
		change func(requests []wireRequest) []wireRequest
		passes bool
	}{
		"another order": {func(r []wireRequest) []wireRequest {
			slices.Reverse(r)
			return r
		}, true},
		"one missing": {func(r []wireRequest) []wireRequest { return r[1:] }, false},
		"one more":    {func(r []wireRequest) []wireRequest { return append(r, r[0]) }, false},
		"another path": {func(r []wireRequest) []wireRequest {
			r[len(r)-1].Path += "s"
			return r
		}, false},
		"another query": {func(r []wireRequest) []wireRequest {
			r[0].Query = url.Values{"user": {"dana"}}
			return r
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			one := cases[at]
			one.Requests = tt.change(slices.Clone(one.Requests))
			if err := runCase(t.Context(), c, one); (err == nil) != tt.passes {
				t.Errorf("the case ends with %v", err)
			}
		})
	}
}
