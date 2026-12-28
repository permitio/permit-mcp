package tools

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
)

// permitAPI returns the operations of the real catalog. It says nothing of which are exposed.
func permitAPI(t *testing.T) []catalog.Definition {
	t.Helper()
	file, err := catalog.PermitAPI()
	if err != nil {
		t.Fatal(err)
	}
	return file.Operations
}

// TestOperationHidesWhatIsNotExposed compares the answer for an operation that is not exposed with
// that for one that does not exist.
func TestOperationHidesWhatIsNotExposed(t *testing.T) {
	c, err := catalog.New(
		catalog.File{Operations: []catalog.Definition{
			{ID: "hidden", Method: "GET"}, {ID: "shown", Method: "POST"},
		}},
		map[string]catalog.Entry{
			"hidden": {Tier: catalog.TierRead, Reason: "It returns a secret."},
			"shown":  {Exposed: true, Tier: catalog.TierDataWrite, Description: "Adds one."},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	r := &registry{deps: Deps{Catalog: c}}
	if found, err := r.operation("shown"); err != nil || found.ID != "shown" {
		t.Errorf("got %+v, %v", found, err)
	}
	_, hidden := r.operation("hidden")
	_, missing := r.operation("missing")
	if _, ok := errors.AsType[inputError](missing); !ok || !errors.Is(hidden, missing) {
		t.Errorf("a hidden operation gives %v, and a missing one %v", hidden, missing)
	}
}

func TestReadable(t *testing.T) {
	for _, tt := range []struct {
		tier   catalog.Tier
		method string
		want   bool
	}{
		{catalog.TierRead, "GET", true},
		{catalog.TierRead, "POST", false},
		{catalog.TierDecide, "GET", false},
		{catalog.TierDataWrite, "GET", false},
		{catalog.TierAdmin, "GET", false},
		{catalog.TierDelete, "DELETE", false},
		{"", "GET", false},
	} {
		operation := catalog.Operation{Method: tt.method, Tier: tt.tier}
		if readable(operation) != tt.want {
			t.Errorf("a %s of the tier %q: want %v", tt.method, tt.tier, tt.want)
		}
	}
}

func TestInputSchema(t *testing.T) {
	c, err := catalog.New(catalog.File{
		Schemas: map[string]json.RawMessage{
			"Kind": json.RawMessage(`{"type": "string", "enum": ["a", "b"]}`),
			"New":  json.RawMessage(`{"type": "object"}`),
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	text := json.RawMessage(`{"type": "string"}`)
	schema, err := inputSchema(c, catalog.Operation{
		ID: "create", Method: "POST", Path: "/v2/{org_id}/{key}",
		Parameters: []catalog.Parameter{
			{Name: "org_id", In: "path", Required: true, Schema: text},
			{Name: "key", In: "path", Required: true, Schema: text},
			{Name: "kind", In: "query", Schema: json.RawMessage(`{"$ref": "#/$defs/Kind"}`)},
			{Name: "resource_id", In: "query", Schema: text},
			{Name: "wait", In: "query", Schema: text},
		},
		Body: &catalog.Body{Required: true, Schema: json.RawMessage(`{"$ref": "#/$defs/New"}`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if err := json.Unmarshal(schema, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{
		"type": "object", "additionalProperties": false, "required": ["key", "body"],
		"properties": {
			"key": {"type": "string"},
			"kind": {"$ref": "#/$defs/Kind"},
			"body": {"$ref": "#/$defs/New"}
		},
		"$defs": {"Kind": {"type": "string", "enum": ["a", "b"]}, "New": {"type": "object"}}
	}`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the schema is %s", schema)
	}
}

// TestParametersHaveNamesOfTheirOwn checks what inputSchema relies on: a name stands for one input.
func TestParametersHaveNamesOfTheirOwn(t *testing.T) {
	for _, operation := range permitAPI(t) {
		names := map[string]bool{bodyInput: true}
		for _, parameter := range operation.Parameters {
			if names[parameter.Name] {
				t.Errorf("%s has two inputs named %s", operation.ID, parameter.Name)
			}
			names[parameter.Name] = true
		}
	}
}
