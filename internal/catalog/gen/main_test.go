package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
)

// TestTheCatalogsAreUpToDate generates the catalogs again. It is what fails in CI when a
// specification or this command changed and the catalogs did not.
func TestTheCatalogsAreUpToDate(t *testing.T) {
	t.Parallel()
	again := t.TempDir()
	if err := os.CopyFS(filepath.Join(again, "spec"), os.DirFS("../spec")); err != nil {
		t.Fatal(err)
	}
	if err := run(again); err != nil {
		t.Fatal(err)
	}
	for _, target := range targets {
		want, err := os.ReadFile(filepath.Join(again, target.out))
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join("..", target.out))
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s is not up to date: run go generate ./internal/catalog", target.out)
		}
	}
}

func TestTheShapesOfLists(t *testing.T) {
	t.Parallel()
	file, err := catalog.PermitAPI()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]catalog.List{}
	for _, operation := range file.Operations {
		got[operation.ID] = operation.List
	}
	for id, want := range map[string]catalog.List{
		"get_user": catalog.ListNone, "list_projects": catalog.ListArray,
		"list_users": catalog.ListPaged, "list_role_assignments": catalog.ListEither,
	} {
		if list, ok := got[id]; !ok || list != want {
			t.Errorf("%s answers with %q (it exists: %t), want %q", id, list, ok, want)
		}
	}
}

func TestSchemasThatReferToThemselves(t *testing.T) {
	t.Parallel()
	const spec = `{"paths": {"/a": {"get": {"operationId": "a", "responses": {"200": {"content":
		{"application/json": {"schema": {"$ref": "#/components/schemas/Tree"}}}}}}}},
		"components": {"schemas": {"Unused": {"type": "null"}, "Tree": {"title": "Tree",
		"type": "object", "properties": {"title": {"type": "string", "title": "T"},
		"children": {"type": "array", "items": {"$ref": "#/components/schemas/Tree"}}}}}}}`
	generated, err := generate([]byte(spec), nil)
	if err != nil {
		t.Fatal(err)
	}
	var file catalog.File
	if err := json.Unmarshal(generated, &file); err != nil {
		t.Fatal(err)
	}
	const want = `{"properties":{"children":{"items":{"$ref":"#/$defs/Tree"},"type":"array"},` +
		`"title":{"type":"string"}},"type":"object"}`
	if len(file.Schemas) != 1 || string(file.Schemas["Tree"]) != want {
		t.Errorf("the schemas are %s, want one: %s", file.Schemas, want)
	}
}

// specification returns one with the paths and the component schemas, each given as the inside of a
// JSON object.
func specification(paths, schemas string) []byte {
	return []byte(`{"paths": {` + paths + `}, "components": {"schemas": {` + schemas + `}}}`)
}

// get returns a path with a GET that has the operationId and the other fields.
func get(path, id, fields string) string {
	return `"` + path + `": {"get": {"operationId": "` + id + `"` + fields + `}}`
}

// jsonContent returns a body or an answer in JSON with the schema.
func jsonContent(schema string) string {
	return `{"content": {"application/json": {"schema": ` + schema + `}}}`
}

// answering returns the path /a with a GET that answers with the schema.
func answering(schema string) string {
	return get("/a", "a", `, "responses": {"200": `+jsonContent(schema)+`}`)
}

func ref(name string) string {
	return `{"$ref": "#/components/schemas/` + name + `"}`
}

func anyOf(variants ...string) string {
	return `{"anyOf": [` + strings.Join(variants, ", ") + `]}`
}

// generated returns the catalog of a specification, which has to have one.
func generated(t *testing.T, spec []byte) catalog.File {
	t.Helper()
	out, err := generate(spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	var file catalog.File
	if err := json.Unmarshal(out, &file); err != nil {
		t.Fatalf("the catalog is not JSON: %v\n%s", err, out)
	}
	return file
}

// TestWhatIsNotRead has what a specification can hold and the generator refuses, with what the
// error says of it.
func TestWhatIsNotRead(t *testing.T) {
	t.Parallel()
	const (
		a    = `"A": {"type": "string"}`
		text = `{"content": {"text/plain": {"schema": {"type": "string"}}}}`
		both = `{"content": {"application/json": {"schema": {}}, "text/csv": {"schema": {}}}}`
	)
	body := func(body string) string { return get("/a", "a", `, "requestBody": `+body) }
	answer := func(answer string) string {
		return get("/a", "a", `, "responses": {"200": `+answer+`}`)
	}
	for name, test := range map[string]struct{ paths, schemas, want string }{
		"a dangling reference": {
			paths: answering(ref("Gone")),
			want:  "get /a: the answer 200: the reference #/components/schemas/Gone leads nowhere",
		},
		"a dangling reference in a named schema": {
			paths: answering(ref("A")), schemas: `"A": {"items": ` + ref("Gone") + `}`,
			want: `the schema "A": the reference #/components/schemas/Gone leads nowhere`,
		},
		"a dangling reference in a list of schemas": {
			paths: answering(anyOf(ref("Gone"), `{"type": "null"}`)),
			want:  "the reference #/components/schemas/Gone leads nowhere",
		},
		"a reference to another file": {
			paths: answering(`{"$ref": "b.json#/components/schemas/A"}`), schemas: a,
			want: "b.json#/components/schemas/A leads nowhere",
		},
		"a reference to a URL": {
			paths: answering(`{"$ref": "https://x.test/b#/components/schemas/A"}`), schemas: a,
			want: "https://x.test/b#/components/schemas/A leads nowhere",
		},
		"a reference to another part of components": {
			paths: answering(`{"$ref": "#/components/responses/A"}`), schemas: a,
			want: "#/components/responses/A leads nowhere",
		},
		"a reference into a schema": {
			paths: answering(`{"$ref": "#/components/schemas/A/type"}`), schemas: a,
			want: "#/components/schemas/A/type leads nowhere",
		},
		"a reference that is no text": {
			paths: answering(`{"$ref": 1}`), want: "the reference 1 leads nowhere",
		},
		"a parameter that is a reference": {
			paths: get("/a", "a", `, "parameters": [{"$ref": "#/components/parameters/P"}]`),
			want:  "get /a: a parameter is the reference #/components/parameters/P",
		},
		"a required header": {
			paths: get("/a", "a", `, "parameters": [
				{"name": "X", "in": "header", "required": true, "schema": {}}]`),
			want: `get /a: the header "X" is required`,
		},
		"a body that is a reference": {
			paths: body(`{"$ref": "#/components/requestBodies/B"}`),
			want:  "get /a: the body is the reference #/components/requestBodies/B",
		},
		"an answer that is a reference": {
			paths: answer(`{"$ref": "#/components/responses/R"}`),
			want:  "get /a: the answer 200 is the reference #/components/responses/R",
		},
		"a path that is a reference": {
			paths: `"/a": {"$ref": "#/components/pathItems/A"}`, want: `/a has "$ref"`,
		},
		"an empty operationId": {
			paths: get("/a", "", ""), want: `get /a: the operationId "" is empty or not unique`,
		},
		"no operationId": {
			paths: `"/a": {"get": {}}`, want: `get /a: the operationId "" is empty or not unique`,
		},
		"a duplicate operationId": {
			paths: get("/a", "x", "") + ", " + get("/b", "x", ""),
			want:  `get /b: the operationId "x" is empty or not unique`,
		},
		"an unknown method": {
			paths: `"/a": {"head": {"operationId": "a"}}`, want: `/a has "head"`,
		},
		"parameters of a path": {
			paths: `"/a": {"parameters": []}`, want: `/a has "parameters"`,
		},
		"a summary of a path": {
			paths: `"/a": {"summary": "A"}`, want: `/a has "summary"`,
		},
		"a body that is not JSON": {
			paths: body(text), want: "get /a: the body: it is not only JSON",
		},
		"a body that is also something else": {
			paths: body(both), want: "get /a: the body: it is not only JSON",
		},
		"a body without content": {
			paths: body(`{"required": true}`), want: "get /a: the body: it is not only JSON",
		},
		"a body without a schema": {
			paths: body(`{"content": {"application/json": {}}}`),
			want:  "get /a: the body: there is no schema",
		},
		"an answer that is not JSON": {
			paths: answer(text), want: "get /a: the answer 200: it is not only JSON",
		},
		"two successful answers that differ": {
			paths: get("/a", "a", `, "responses": {"200": `+jsonContent(`{"type": "string"}`)+
				`, "201": `+jsonContent(`{"type": "integer"}`)+`}`),
			want: "get /a: the answer 201 is not the same as the answer 200",
		},
		"no paths": {want: "the specification has no paths"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err := generate(specification(test.paths, test.schemas), nil)
			if err == nil {
				t.Fatalf("no error, but %s", out)
			}
			if !strings.Contains(err.Error(), test.want) {
				t.Errorf("the error is %q, want it to say %q", err, test.want)
			}
		})
	}
}

func TestAPathThatTheSpecificationLacks(t *testing.T) {
	t.Parallel()
	_, err := generate(specification(get("/a", "a", ""), ""), []string{"/a", "/b"})
	if err == nil || !strings.Contains(err.Error(), `no path "/b"`) {
		t.Errorf("the error is %v", err)
	}
}

// TestTheShapeOfAnAnswer has answers that are a list, and some that only look like one.
func TestTheShapeOfAnAnswer(t *testing.T) {
	t.Parallel()
	const (
		array   = `{"type": "array", "items": {}}`
		null    = `{"type": "null"}`
		counted = `{"properties": {"total_count": {}, "data": `
		paged   = counted + array + `}}`
	)
	for name, test := range map[string]struct {
		answer, schemas string
		want            catalog.List
	}{
		"an array":           {answer: array, want: catalog.ListArray},
		"a page":             {answer: paged, want: catalog.ListPaged},
		"either":             {answer: anyOf(array, paged), want: catalog.ListEither},
		"either, other way":  {answer: anyOf(paged, array), want: catalog.ListEither},
		"one of two arrays":  {answer: anyOf(array, array), want: catalog.ListArray},
		"one of two pages":   {answer: anyOf(paged, paged), want: catalog.ListPaged},
		"either or an array": {answer: anyOf(anyOf(array, paged), array), want: catalog.ListEither},
		"an array or null":   {answer: anyOf(array, null)},
		"a list or null":     {answer: anyOf(array, paged, null)},
		"an object":          {answer: `{"type": "object"}`},
		"data but no count":  {answer: `{"properties": {"data": ` + array + `}}`},
		"a count of no list": {answer: counted + `{"type": "object"}}}`},
		"a named array":      {answer: ref("A"), schemas: `"A": ` + array, want: catalog.ListArray},
		"either of named": {
			answer: anyOf(ref("A"), ref("P")), schemas: `"A": ` + array + `, "P": ` + paged,
			want: catalog.ListEither,
		},
		"a name of a name of an array": {
			answer:  ref("A"),
			schemas: `"A": ` + ref("B") + `, "B": ` + ref("C") + `, "C": ` + array,
			want:    catalog.ListArray,
		},
		"a page whose data has a name of a name": {
			answer:  counted + ref("A") + `}}`,
			schemas: `"A": ` + ref("B") + `, "B": ` + array,
			want:    catalog.ListPaged,
		},
		"the same variant twice": {
			answer: anyOf(ref("A"), ref("A")), schemas: `"A": ` + array, want: catalog.ListArray,
		},
		"a name of itself": {answer: ref("A"), schemas: `"A": ` + ref("A")},
		"names in a circle": {
			answer: ref("A"), schemas: `"A": ` + ref("B") + `, "B": ` + ref("A"),
		},
		"a page whose data is in a circle": {
			answer: counted + ref("A") + `}}`, schemas: `"A": ` + ref("A"),
		},
		"a variant of itself": {answer: ref("A"), schemas: `"A": ` + anyOf(ref("A"), null)},
		"variants of each other": {
			answer:  ref("A"),
			schemas: `"A": ` + anyOf(ref("B"), null) + `, "B": ` + anyOf(ref("A"), array),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file := generated(t, specification(answering(test.answer), test.schemas))
			if got := file.Operations[0].List; got != test.want {
				t.Errorf("the list is %q, want %q", got, test.want)
			}
		})
	}
}

// TestHowASchemaIsConverted has schemas of answers and what the catalog has of them.
func TestHowASchemaIsConverted(t *testing.T) {
	t.Parallel()
	const (
		leaf      = `{"$ref": "#/components/schemas/Leaf"}`
		converted = `{"$ref":"#/$defs/Leaf"}`
	)
	for name, test := range map[string]struct{ schema, want string }{
		"dependentSchemas": {
			schema: `{"dependentSchemas": {"a": ` + leaf + `}}`,
			want:   `{"dependentSchemas":{"a":` + converted + `}}`,
		},
		"unevaluatedProperties": {
			schema: `{"unevaluatedProperties": ` + leaf + `}`,
			want:   `{"unevaluatedProperties":` + converted + `}`,
		},
		"unevaluatedItems": {
			schema: `{"unevaluatedItems": ` + leaf + `}`,
			want:   `{"unevaluatedItems":` + converted + `}`,
		},
		"additionalItems": {
			schema: `{"additionalItems": ` + leaf + `}`,
			want:   `{"additionalItems":` + converted + `}`,
		},
		"contentSchema": {
			schema: `{"contentSchema": ` + leaf + `}`,
			want:   `{"contentSchema":` + converted + `}`,
		},
		"a discriminator": {
			schema: `{"oneOf": [` + leaf + `], "discriminator": {"propertyName": "kind",
				"mapping": {"leaf": "#/components/schemas/Leaf"}}}`,
			want: `{"oneOf":[` + converted + `]}`,
		},
		"a hidden property": {
			schema: `{"properties": {"old": {"type": "string", "hidden_from_schema": true},
				"new": {"type": "string"}}}`,
			want: `{"properties":{"new":{"type":"string"}}}`,
		},
		"properties named like dropped keywords": {
			schema: `{"title": "T", "required": ["title"], "properties": {
				"title": {"type": "string", "title": "T"}, "discriminator": {"type": "string"},
				"example": {"type": "string", "example": "e"}}}`,
			want: `{"properties":{"discriminator":{"type":"string"},"example":{"type":"string"},` +
				`"title":{"type":"string"}},"required":["title"]}`,
		},
		"data that looks like a schema": {
			schema: `{"default": {"title": "t", "$ref": "#/components/schemas/Gone"}}`,
			want:   `{"default":{"$ref":"#/components/schemas/Gone","title":"t"}}`,
		},
		"booleans": {
			schema: `{"additionalProperties": false, "items": true}`,
			want:   `{"additionalProperties":false,"items":true}`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			spec := specification(answering(test.schema), `"Leaf": {"type": "string"}`)
			file := generated(t, spec)
			if got := string(file.Operations[0].Response); got != test.want {
				t.Errorf("the schema is %s, want %s", got, test.want)
			}
			_, has := file.Schemas["Leaf"]
			if want := strings.Contains(test.want, "$defs/Leaf"); has != want {
				t.Errorf("the catalog has the schema that is referred to: %t, want %t", has, want)
			}
		})
	}
}

// TestSchemasThatReachThemselves has each of them written once.
func TestSchemasThatReachThemselves(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		schemas string
		want    map[string]string
	}{
		"each other": {
			schemas: `"A": {"items": ` + ref("B") + `}, "B": {"items": ` + ref("A") + `}`,
			want: map[string]string{
				"A": `{"items":{"$ref":"#/$defs/B"}}`, "B": `{"items":{"$ref":"#/$defs/A"}}`,
			},
		},
		"by their names alone": {
			schemas: `"A": ` + ref("B") + `, "B": ` + ref("A"),
			want:    map[string]string{"A": `{"$ref":"#/$defs/B"}`, "B": `{"$ref":"#/$defs/A"}`},
		},
		"as their own variant": {
			schemas: `"A": ` + anyOf(ref("A"), `{"type": "null"}`),
			want:    map[string]string{"A": `{"anyOf":[{"$ref":"#/$defs/A"},{"type":"null"}]}`},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := map[string]string{}
			for name, schema := range generated(t,
				specification(answering(ref("A")), test.schemas)).Schemas {
				got[name] = string(schema)
			}
			if !maps.Equal(got, test.want) {
				t.Errorf("the schemas are %s, want %s", got, test.want)
			}
		})
	}
}

// TestWhatAnOperationHas goes through what an operation may leave out, and its successful answers.
func TestWhatAnOperationHas(t *testing.T) {
	t.Parallel()
	const schema = `{"type": "string"}`
	responses := func(responses string) string { return `, "responses": {` + responses + `}` }
	for name, test := range map[string]struct{ fields, want string }{
		"nothing but an id": {fields: "", want: ""},
		"no descriptions": {
			fields: `, "parameters": [{"name": "q", "in": "query", "schema": ` + schema + `}]`,
			want:   `,"parameters":[{"name":"q","in":"query","schema":{"type":"string"}}]`,
		},
		"deprecated": {fields: `, "deprecated": true`, want: `,"deprecated":true`},
		"not deprecated": {
			fields: `, "deprecated": false, "summary": "A"`, want: `,"summary":"A"`,
		},
		"the same answer twice": {
			fields: responses(`"200": ` + jsonContent(schema) + `, "201": ` + jsonContent(schema)),
			want:   `,"response":{"type":"string"}`,
		},
		"answers that differ in what is dropped": {
			fields: responses(`"200": ` + jsonContent(schema) +
				`, "201": ` + jsonContent(`{"type": "string", "title": "T"}`)),
			want: `,"response":{"type":"string"}`,
		},
		"an answer with content and one without": {
			fields: responses(`"200": ` + jsonContent(schema) + `, "204": {}`),
			want:   `,"response":{"type":"string"}`,
		},
		"a later answer with content": {
			fields: responses(`"200": {}, "202": ` + jsonContent(schema)),
			want:   `,"response":{"type":"string"}`,
		},
		"errors that are not JSON": {
			fields: responses(`"404": {"content": {"text/plain": {}}}, "default": {}`), want: "",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out, err := generate(specification(get("/a", "a", test.fields), ""), nil)
			if err != nil {
				t.Fatal(err)
			}
			want := "\n" + `{"id":"a","method":"GET","path":"/a"` + test.want + "}\n"
			if !strings.Contains(string(out), want) {
				t.Errorf("the catalog is %s, want the operation %s", out, want)
			}
		})
	}
}

func TestASchemaNameIsQuotedAsJSON(t *testing.T) {
	t.Parallel()
	// Go writes this character as \x7f, which JSON does not know.
	file := generated(t, specification(answering(ref(`A\u007f`)), `"A\u007f": {"type": "null"}`))
	if _, ok := file.Schemas["A\x7f"]; !ok {
		t.Errorf("the schemas are %s", file.Schemas)
	}
}

// TestTheSameSpecificationGivesTheSameBytes generates a catalog many times, as Go reads a map in
// another order each time.
func TestTheSameSpecificationGivesTheSameBytes(t *testing.T) {
	t.Parallel()
	spec := specification(
		`"/b": {"put": {"operationId": "d"}, "get": {"operationId": "c"}}, `+
			`"/a": {"post": {"operationId": "b"}, "delete": {"operationId": "a"}}, `+
			get("/c", "e", `, "responses": {"200": `+jsonContent(anyOf(ref("B"), ref("A")))+`}`),
		`"B": {"properties": {"y": {}, "x": `+ref("C")+`}}, "A": {}, "C": {}`)
	first, err := generate(spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	for range 20 {
		again, err := generate(spec, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(first, again) {
			t.Fatalf("got %s and then %s", first, again)
		}
	}
}

// TestTheSameProblemIsReportedFirst gives the generator several, of which it has to name the same
// one each time.
func TestTheSameProblemIsReportedFirst(t *testing.T) {
	t.Parallel()
	gone := ref("Gone")
	for name, test := range map[string]struct{ paths, want string }{
		"paths": {
			paths: `"/c": {"head": {}}, "/a": {"head": {}}, "/b": {"head": {}}`, want: `/a has`,
		},
		"methods": {
			paths: `"/a": {"trace": {}, "head": {}, "options": {}}`, want: `"head"`,
		},
		"keywords": {
			paths: answering(`{"not": {"$ref": "#/b"}, "items": {"$ref": "#/a"}}`),
			want:  "the reference #/a leads",
		},
		"names": {
			paths: answering(`{"properties": {"b": {"$ref": "#/b"}, "a": {"$ref": "#/a"}, "c": ` +
				gone + `}}`),
			want: "the reference #/a leads",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for range 50 {
				_, err := generate(specification(test.paths, ""), nil)
				if err == nil || !strings.Contains(err.Error(), test.want) {
					t.Fatalf("the error is %v, want it to say %q", err, test.want)
				}
			}
		})
	}
}

// TestTheCatalogsHoldNoReferenceToTheSpecification looks for what a client cannot follow.
func TestTheCatalogsHoldNoReferenceToTheSpecification(t *testing.T) {
	t.Parallel()
	for _, target := range targets {
		got, err := os.ReadFile(filepath.Join("..", target.out))
		if err != nil {
			t.Fatal(err)
		}
		if count := bytes.Count(got, []byte("#/components/")); count != 0 {
			t.Errorf("%s refers %d times to the components of its specification", target.out, count)
		}
	}
}
