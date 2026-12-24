package tools

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
)

// opensOnce is a stand-in for the Permit API that lets one session open, and gives every other
// request the same answer. Two operations ask for what a session opens with, so only the first
// request for each of those is of the session.
type opensOnce struct {
	answer []byte

	mu     sync.Mutex
	opened map[string]bool
	asked  []*http.Request
}

func (a *opensOnce) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	opens := r.URL.Path == "/v2/members/me" || r.URL.Path == "/v2/orgs/active/org"
	if opens && !a.opened[r.URL.Path] {
		a.opened[r.URL.Path] = true
		api(w, r)
		return
	}
	a.asked = append(a.asked, r)
	_, _ = w.Write(a.answer)
}

// TestReadRunsTheExposedReadsAndNothingElse calls read with every operation of the Permit API. An
// exposed one of the tier read gets all of its arguments, and an answer that fits its schema and
// has more than that. Every other one is refused before a request is sent.
func TestReadRunsTheExposedReadsAndNothingElse(t *testing.T) {
	t.Parallel()
	c, err := catalog.Default()
	if err != nil {
		t.Fatal(err)
	}
	file, err := catalog.PermitAPI()
	if err != nil {
		t.Fatal(err)
	}
	works := 0
	for _, operation := range c.Operations() {
		answer, err := json.Marshal(sample(t, file.Schemas, operation.Response, 0))
		if err != nil {
			t.Fatal(err)
		}
		a := &opensOnce{answer: answer, opened: map[string]bool{}}
		b := newBench(t, false, a.ServeHTTP)
		b.registry.deps.Catalog = c
		add(b.registry, read())

		arguments, path, inQuery := map[string]any{}, operation.Path, []string{}
		for _, parameter := range operation.Parameters {
			value := any(orgA)
			if isInput(parameter) {
				value = sample(t, file.Schemas, parameter.Schema, 0)
				arguments[parameter.Name] = value
			}
			if text, ok := value.(string); ok && parameter.In == "path" {
				path = strings.ReplaceAll(path, "{"+parameter.Name+"}", text)
			} else if isInput(parameter) {
				inQuery = append(inQuery, parameter.Name)
			}
		}
		text, failed := b.call("read", readInput{
			Operation: operation.ID, OrganizationID: orgA, Arguments: arguments,
		})
		if !operation.Exposed || operation.Tier != catalog.TierRead {
			if !failed || len(a.opened)+len(a.asked) > 0 {
				t.Errorf("%s is no exposed read and answers %s", operation.ID, text)
			}
			continue
		}
		works++
		if failed || len(a.asked) != 1 {
			t.Errorf("%s answers %s after %d requests", operation.ID, text, len(a.asked))
			continue
		}
		asked := a.asked[0]
		slices.Sort(inQuery)
		if got := slices.Sorted(maps.Keys(asked.URL.Query())); asked.Method != http.MethodGet ||
			asked.URL.Path != path || !slices.Equal(got, inQuery) ||
			asked.Header.Get("X-Permit-Active-Org-Id") != orgA {
			t.Errorf("%s sends %s %s, want %s with %v",
				operation.ID, asked.Method, asked.RequestURI, path, inQuery)
		}
		var out readOutput
		if err := json.Unmarshal([]byte(text), &out); err != nil {
			t.Fatal(err)
		}
		for _, field := range operation.Fields {
			if !holds(out.Data, strings.Split(field, ".")) {
				t.Errorf("%s does not show %s: %s", operation.ID, field, text)
			}
		}
		if strings.Contains(text, "planted") {
			t.Errorf("%s shows a field that its entry does not have: %s", operation.ID, text)
		}
	}
	if works == 0 {
		t.Error("no read is exposed")
	}
}

// sample returns a value that fits a schema. It has every property of an object, one that the
// schema does not know, and one item or key where there can be any number. Of several schemas it
// fits the first, and has the properties of all when they are objects.
func sample(t *testing.T, schemas map[string]json.RawMessage, raw json.RawMessage, depth int) any {
	t.Helper()
	var schema struct {
		Ref                  string `json:"$ref"`
		Type                 any
		Enum                 []any
		AnyOf, OneOf, AllOf  []json.RawMessage
		Items                json.RawMessage
		Properties           map[string]json.RawMessage
		PatternProperties    map[string]json.RawMessage
		AdditionalProperties json.RawMessage
	}
	// Some schemas have themselves below, and no field is that deep.
	if depth > 8 || json.Unmarshal(raw, &schema) != nil {
		return "text"
	}
	if name, ok := strings.CutPrefix(schema.Ref, "#/$defs/"); ok {
		return sample(t, schemas, schemas[name], depth)
	}
	var found any
	for _, variant := range slices.Concat(schema.AnyOf, schema.OneOf, schema.AllOf) {
		value := sample(t, schemas, variant, depth)
		object, isObject := value.(map[string]any)
		if all, ok := found.(map[string]any); ok && isObject {
			maps.Copy(all, object)
		} else if found == nil {
			found = value
		}
	}
	switch {
	case found != nil:
		return found
	case len(schema.Enum) > 0:
		return schema.Enum[0]
	case schema.Properties != nil:
		object := map[string]any{"planted": "planted"}
		for name, property := range schema.Properties {
			object[name] = sample(t, schemas, property, depth+1)
		}
		return object
	}
	switch schema.Type {
	case "null":
		return nil
	case "integer", "number":
		return 1
	case "boolean":
		return true
	case "array":
		return []any{sample(t, schemas, schema.Items, depth+1)}
	case "object":
		object := map[string]any{}
		for _, property := range schema.PatternProperties {
			object["key"] = sample(t, schemas, property, depth+1)
		}
		if len(object) == 0 {
			object["key"] = sample(t, schemas, schema.AdditionalProperties, depth+1)
		}
		return object
	}
	return "text"
}

// holds reports whether data has a value at a path of the Fields of an entry.
func holds(data any, path []string) bool {
	if items, ok := data.([]any); ok {
		return len(items) > 0 && holds(items[0], path)
	}
	if len(path) == 0 {
		return true
	}
	object, _ := data.(map[string]any)
	if path[0] == "*" {
		return slices.ContainsFunc(slices.Collect(maps.Values(object)), func(value any) bool {
			return holds(value, path[1:])
		})
	}
	value, ok := object[path[0]]
	return ok && holds(value, path[1:])
}
