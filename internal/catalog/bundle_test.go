package catalog

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
)

// catalogOf returns the catalog of file with an entry for each operation that exposes nothing.
func catalogOf(t *testing.T, file File) *Catalog {
	t.Helper()
	entries := map[string]Entry{}
	for _, definition := range file.Operations {
		entries[definition.ID] = Entry{Tier: TierAdmin, Reason: "a test"}
	}
	c, err := New(file, entries)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func pdpFile(t *testing.T) File {
	t.Helper()
	data, err := os.ReadFile("pdp.json")
	if err != nil {
		t.Fatal(err)
	}
	var file File
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	return file
}

// reference finds the references in the text of a schema of a generated catalog.
var reference = regexp.MustCompile(`"\$ref":"#/\$defs/([^"]+)"`)

// reachable returns the names that schema reaches, by its text alone.
func reachable(schema json.RawMessage, schemas map[string]json.RawMessage) []string {
	found := map[string]bool{}
	left := []json.RawMessage{schema}
	for len(left) > 0 {
		next := left[0]
		left = left[1:]
		for _, match := range reference.FindAllSubmatch(next, -1) {
			if name := string(match[1]); !found[name] {
				found[name] = true
				left = append(left, schemas[name])
			}
		}
	}
	return slices.Sorted(maps.Keys(found))
}

// checkBundle bundles schema and checks that the result is a whole schema with the right $defs.
func checkBundle(t *testing.T, c *Catalog, file File, what string, schema json.RawMessage) {
	t.Helper()
	bundle, err := c.Bundle(schema)
	if err != nil {
		t.Errorf("%s: %v", what, err)
		return
	}
	var parsed jsonschema.Schema
	if err := json.Unmarshal(bundle, &parsed); err != nil {
		t.Errorf("%s is not read as a schema: %v", what, err)
		return
	}
	if _, err := parsed.Resolve(nil); err != nil {
		t.Errorf("%s does not resolve: %v", what, err)
	}
	var got struct {
		Defs map[string]json.RawMessage `json:"$defs"`
	}
	if err := json.Unmarshal(bundle, &got); err != nil {
		t.Errorf("%s: %v", what, err)
		return
	}
	names, want := slices.Sorted(maps.Keys(got.Defs)), reachable(schema, file.Schemas)
	if !slices.Equal(names, want) {
		t.Errorf("%s has the $defs %q, want %q", what, names, want)
	}
	for name, def := range got.Defs {
		if !bytes.Equal(def, file.Schemas[name]) {
			t.Errorf("%s has another schema %q than the catalog: %s", what, name, def)
		}
	}
}

func TestEverySchemaOfTheCatalogsBundles(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		load       func(*testing.T) File
		operations int
	}{
		"Permit API": {load: func(t *testing.T) File {
			t.Helper()
			file, err := PermitAPI()
			if err != nil {
				t.Fatal(err)
			}
			return file
		}, operations: 264},
		"PDP": {load: pdpFile, operations: 4},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file := test.load(t)
			c := catalogOf(t, file)
			operations := c.Operations()
			if len(operations) != test.operations {
				t.Fatalf("there are %d operations, want %d", len(operations), test.operations)
			}
			for _, operation := range operations {
				for _, parameter := range operation.Parameters {
					what := operation.ID + ", the parameter " + parameter.Name
					checkBundle(t, c, file, what, parameter.Schema)
				}
				if operation.Body != nil {
					checkBundle(t, c, file, operation.ID+", the body", operation.Body.Schema)
				}
				if len(operation.Response) > 0 {
					checkBundle(t, c, file, operation.ID+", the response", operation.Response)
				}
			}
			if again := test.load(t); !maps.EqualFunc(file.Schemas, again.Schemas, equalRaw) {
				t.Error("bundling changed the schemas of the catalog")
			}
		})
	}
}

func equalRaw(a, b json.RawMessage) bool {
	return bytes.Equal(a, b)
}

// The schemas of testSchemas, as they are written.
const (
	leaf = `{"type":"string"}`
	pair = `{"properties":{"left":{"$ref":"#/$defs/Leaf"}},"type":"object"}`
	tree = `{"items":{"$ref":"#/$defs/Tree"},"type":"array"}`
	ping = `{"properties":{"pong":{"$ref":"#/$defs/Pong"}},"type":"object"}`
	pong = `{"anyOf":[{"$ref":"#/$defs/Ping"},{"type":"null"}]}`
	big  = `{"maximum":9007199254740993,"type":"integer"}`
)

func testSchemas() map[string]json.RawMessage {
	return map[string]json.RawMessage{
		"Leaf": json.RawMessage(leaf), "Pair": json.RawMessage(pair),
		"Tree": json.RawMessage(tree), "Ping": json.RawMessage(ping),
		"Pong": json.RawMessage(pong), "Big": json.RawMessage(big),
		"Broken": json.RawMessage(`{"$ref":"#/$defs/Gone"}`),
		"Unused": json.RawMessage(`{"type":"null"}`),
	}
}

func TestBundle(t *testing.T) {
	t.Parallel()
	c := catalogOf(t, File{Schemas: testSchemas()})
	for name, test := range map[string]struct{ schema, want string }{
		"no references": {
			schema: `{"type": "string", "description": "<a & b>"}`,
			want:   `{"description":"<a & b>","type":"string"}`,
		},
		"true":  {schema: ` true `, want: `true`},
		"false": {schema: `false`, want: `false`},
		"a reference through another": {
			schema: `{"$ref":"#/$defs/Pair"}`,
			want:   `{"$defs":{"Leaf":` + leaf + `,"Pair":` + pair + `},"$ref":"#/$defs/Pair"}`,
		},
		"recursion": {
			schema: `{"$ref":"#/$defs/Tree"}`,
			want:   `{"$defs":{"Tree":` + tree + `},"$ref":"#/$defs/Tree"}`,
		},
		"mutual recursion": {
			schema: `{"$ref":"#/$defs/Ping"}`,
			want:   `{"$defs":{"Ping":` + ping + `,"Pong":` + pong + `},"$ref":"#/$defs/Ping"}`,
		},
		"a $ref in data": {
			schema: `{"const":{"$ref":1},"default":{"$ref":"#/$defs/Gone"},` +
				`"enum":[{"$ref":"#/$defs/Leaf"}],"example":{"$ref":"elsewhere"},` +
				`"examples":[{"$ref":"#/$defs/Gone"}]}`,
			want: `{"const":{"$ref":1},"default":{"$ref":"#/$defs/Gone"},` +
				`"enum":[{"$ref":"#/$defs/Leaf"}],"example":{"$ref":"elsewhere"},` +
				`"examples":[{"$ref":"#/$defs/Gone"}]}`,
		},
		"a property called default": {
			schema: `{"properties":{"default":{"$ref":"#/$defs/Leaf"}}}`,
			want: `{"$defs":{"Leaf":` + leaf + `},` +
				`"properties":{"default":{"$ref":"#/$defs/Leaf"}}}`,
		},
		"a property called $ref": {
			schema: `{"properties":{"$ref":{"type":"string"}}}`,
			want:   `{"properties":{"$ref":{"type":"string"}}}`,
		},
		"other names that look like keywords": {
			schema: `{"dependentSchemas":{"enum":{"$ref":"#/$defs/Leaf"}},` +
				`"items":{"$defs":{"const":{"$ref":"#/$defs/Tree"}}},` +
				`"patternProperties":{"examples":{"$ref":"#/$defs/Big"}}}`,
			want: `{"$defs":{"Big":` + big + `,"Leaf":` + leaf + `,"Tree":` + tree + `},` +
				`"dependentSchemas":{"enum":{"$ref":"#/$defs/Leaf"}},` +
				`"items":{"$defs":{"const":{"$ref":"#/$defs/Tree"}}},` +
				`"patternProperties":{"examples":{"$ref":"#/$defs/Big"}}}`,
		},
		"its own $defs, not reached": {
			schema: `{"$defs":{"Old":{"$ref":"#/$defs/Gone"}},"type":"string"}`,
			want:   `{"type":"string"}`,
		},
		"its own $defs, replaced": {
			schema: `{"$defs":{"Leaf":{"type":"number"}},"$ref":"#/$defs/Leaf"}`,
			want:   `{"$defs":{"Leaf":` + leaf + `},"$ref":"#/$defs/Leaf"}`,
		},
		"large numbers": {
			schema: `{"const":12345678901234567890123,` +
				`"properties":{"n":{"minimum":-9007199254740993}}}`,
			want: `{"const":12345678901234567890123,` +
				`"properties":{"n":{"minimum":-9007199254740993}}}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := c.Bundle(json.RawMessage(test.schema))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != test.want {
				t.Errorf("the bundle is\n%s\nwant\n%s", got, test.want)
			}
		})
	}
}

func TestBundleRefuses(t *testing.T) {
	t.Parallel()
	c := catalogOf(t, File{Schemas: testSchemas()})
	for name, test := range map[string]struct{ schema, want string }{
		"an unknown name":         {`{"items":{"$ref":"#/$defs/Gone"}}`, `"Gone"`},
		"an unknown name behind":  {`{"$ref":"#/$defs/Broken"}`, `"Gone"`},
		"a reference elsewhere":   {`{"$ref":"#/components/schemas/Leaf"}`, `#/components/`},
		"a reference to a file":   {`{"anyOf":[{"$ref":"other.json"}]}`, `other.json`},
		"a reference of no text":  {`{"not":{"$ref":5}}`, `reference 5`},
		"invalid JSON":            {`{"type":`, `JSON`},
		"two values":              {`{} {}`, `JSON`},
		"nothing":                 {``, `JSON`},
		"null":                    {`null`, `an object or a boolean`},
		"a number":                {`1`, `an object or a boolean`},
		"a string":                {`"string"`, `an object or a boolean`},
		"a list":                  {`[]`, `an object or a boolean`},
		"properties that are not": {`{"properties":[{"$ref":"x"}]}`, `"properties"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := c.Bundle(json.RawMessage(test.schema))
			if err == nil {
				t.Fatalf("no error, and the bundle %s", got)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Errorf("the error does not say %s: %v", test.want, err)
			}
		})
	}
}

func TestBundleIsTheSameEachTimeAndChangesNothing(t *testing.T) {
	t.Parallel()
	schemas := testSchemas()
	c := catalogOf(t, File{Schemas: schemas})
	for _, written := range []string{
		`true`,
		`{ "type": "object", "$defs": {"a": true}, "properties": ` +
			`{"z": {"$ref": "#/$defs/Pair"}, "a": {"$ref": "#/$defs/Ping"}} }`,
	} {
		input := json.RawMessage(written)
		first, err := c.Bundle(input)
		if err != nil {
			t.Fatal(err)
		}
		want := string(first)
		// What is returned belongs to the caller, who may write over it.
		for i := range first {
			first[i] = 'x'
		}
		for range 20 {
			again, err := c.Bundle(input)
			if err != nil {
				t.Fatal(err)
			}
			if string(again) != want {
				t.Fatalf("the bundle is\n%s\nand before it was\n%s", again, want)
			}
		}
		if string(input) != written {
			t.Errorf("the input is now %s", input)
		}
	}
	if !maps.EqualFunc(schemas, testSchemas(), equalRaw) {
		t.Errorf("the schemas of the catalog are now %s", schemas)
	}
}
