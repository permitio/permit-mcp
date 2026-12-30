// Command gen writes the catalogs of package catalog from the pinned specifications. Run it with
// go generate ./internal/catalog after a change to one of them. With the arguments drift PINNED
// PUBLISHED it writes no catalog and compares the specifications in those two directories, for
// .github/scripts/spec-drift.sh.
package main

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
)

// target is a catalog to write.
type target struct {
	// spec and out are files in the directory of package catalog.
	spec, out string
	// paths are the ones that the catalog has, or nil for all.
	paths []string
}

var targets = []target{
	{spec: "spec/permit-api.json", out: "permit-api.json"},
	{spec: "spec/pdp.json", out: "pdp.json", paths: []string{
		"/allowed", "/allowed/bulk", "/authorized_users", "/user-permissions",
	}},
}

func main() {
	if len(os.Args) > 1 {
		os.Exit(driftCommand(os.Args[1:], os.Stdout, os.Stderr))
	}
	if err := run("."); err != nil {
		fmt.Fprintln(os.Stderr, "gen:", err)
		os.Exit(1)
	}
}

// run writes the catalogs of the package in directory.
func run(directory string) error {
	for _, t := range targets {
		//nolint:gosec // G304: the names of the files are above.
		spec, err := os.ReadFile(filepath.Join(directory, t.spec))
		if err != nil {
			return err
		}
		generated, err := generate(spec, t.paths)
		if err != nil {
			return fmt.Errorf("%s: %w", t.spec, err)
		}
		//nolint:gosec // G306: the catalog is a source file that everyone may read.
		if err := os.WriteFile(filepath.Join(directory, t.out), generated, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// methods are the HTTP methods of the operations, by their name in a specification.
var methods = []string{"get", "post", "put", "patch", "delete"}

// document is what is read of an OpenAPI 3.1 specification.
type document struct {
	Paths      map[string]map[string]json.RawMessage `json:"paths"`
	Components struct {
		Schemas map[string]any `json:"schemas"`
	} `json:"components"`
}

type operation struct {
	ID         string `json:"operationId"`
	Summary    string `json:"summary"`
	Deprecated bool   `json:"deprecated"`
	Parameters []struct {
		Ref         string `json:"$ref"`
		Name        string `json:"name"`
		In          string `json:"in"`
		Required    bool   `json:"required"`
		Description string `json:"description"`
		Schema      any    `json:"schema"`
	} `json:"parameters"`
	Body *struct {
		Ref      string  `json:"$ref"`
		Required bool    `json:"required"`
		Content  content `json:"content"`
	} `json:"requestBody"`
	Responses map[string]struct {
		Ref     string  `json:"$ref"`
		Content content `json:"content"`
	} `json:"responses"`
}

// content has a schema for each media type.
type content map[string]struct {
	Schema any `json:"schema"`
}

// generate returns the catalog of the operations of spec at paths, or of all when paths is nil. The
// same spec gives the same bytes. What it does not know how to read is an error, so that nothing of
// a specification is lost without notice. It leaves out on purpose the tags and the security of an
// operation, the descriptions of it, its body and its answers, its errors, its optional headers and
// cookies, that a parameter is deprecated, and what convert leaves out of a schema.
func generate(spec []byte, paths []string) ([]byte, error) {
	var doc document
	if err := json.Unmarshal(spec, &doc); err != nil {
		return nil, err
	}
	if len(doc.Paths) == 0 {
		return nil, errors.New("the specification has no paths")
	}
	if paths == nil {
		paths = slices.Sorted(maps.Keys(doc.Paths))
	}
	g := generator{sources: doc.Components.Schemas, schemas: map[string]json.RawMessage{}}
	sum := sha256.Sum256(spec)
	file := catalog.File{SpecSHA256: hex.EncodeToString(sum[:]), Schemas: g.schemas}
	seen := map[string]bool{}
	for _, path := range paths {
		if len(doc.Paths[path]) == 0 {
			return nil, fmt.Errorf("the specification has no path %q", path)
		}
		for _, method := range slices.Sorted(maps.Keys(doc.Paths[path])) {
			if !slices.Contains(methods, method) {
				return nil, fmt.Errorf("%s has %q, which is not a known method", path, method)
			}
			definition, err := g.definition(method, path, doc.Paths[path][method])
			if err != nil {
				return nil, fmt.Errorf("%s %s: %w", method, path, err)
			}
			if definition.ID == "" || seen[definition.ID] {
				return nil, fmt.Errorf("%s %s: the operationId %q is empty or not unique",
					method, path, definition.ID)
			}
			seen[definition.ID] = true
			file.Operations = append(file.Operations, definition)
		}
	}
	slices.SortFunc(file.Operations, func(a, b catalog.Definition) int {
		return cmp.Compare(a.ID, b.ID)
	})
	return write(file)
}

// generator converts the schemas that the operations refer to.
type generator struct {
	sources map[string]any
	schemas map[string]json.RawMessage
}

func (g *generator) definition(method, path string, raw []byte) (catalog.Definition, error) {
	var from operation
	none := catalog.Definition{}
	if err := json.Unmarshal(raw, &from); err != nil {
		return none, err
	}
	to := catalog.Definition{
		ID: from.ID, Method: strings.ToUpper(method), Path: path,
		Summary: from.Summary, Deprecated: from.Deprecated,
	}
	for _, parameter := range from.Parameters {
		if parameter.Ref != "" {
			return none, fmt.Errorf("a parameter is the reference %s, which is not followed",
				parameter.Ref)
		}
		switch parameter.In {
		case "path", "query":
		case "header", "cookie":
			if parameter.Required {
				return none, fmt.Errorf("the %s %q is required, but the server does not send it",
					parameter.In, parameter.Name)
			}
			continue
		default:
			return none, fmt.Errorf("a parameter is in %q", parameter.In)
		}
		schema, err := g.schema(parameter.Schema)
		if err != nil {
			return none, fmt.Errorf("the parameter %q: %w", parameter.Name, err)
		}
		to.Parameters = append(to.Parameters, catalog.Parameter{
			Name: parameter.Name, In: parameter.In, Required: parameter.Required,
			Description: parameter.Description, Schema: schema,
		})
	}
	if from.Body != nil {
		if from.Body.Ref != "" {
			return none, fmt.Errorf("the body is the reference %s, which is not followed",
				from.Body.Ref)
		}
		schema, err := g.content(from.Body.Content)
		if err != nil {
			return none, fmt.Errorf("the body: %w", err)
		}
		to.Body = &catalog.Body{Required: from.Body.Required, Schema: schema}
	}
	// The catalog has one answer, so every successful one with content has to be the same.
	first := ""
	for _, status := range slices.Sorted(maps.Keys(from.Responses)) {
		if !strings.HasPrefix(status, "2") {
			continue
		}
		answer := from.Responses[status]
		if answer.Ref != "" {
			return none, fmt.Errorf("the answer %s is the reference %s, which is not followed",
				status, answer.Ref)
		}
		if len(answer.Content) == 0 {
			continue
		}
		schema, err := g.content(answer.Content)
		if err != nil {
			return none, fmt.Errorf("the answer %s: %w", status, err)
		}
		if first != "" && !bytes.Equal(schema, to.Response) {
			return none, fmt.Errorf("the answer %s is not the same as the answer %s", status, first)
		}
		first = status
		to.Response, to.List = schema, g.list(answer.Content["application/json"].Schema)
	}
	return to, nil
}

// content converts the one schema of a body or an answer, which has to be JSON.
func (g *generator) content(c content) (json.RawMessage, error) {
	body, ok := c["application/json"]
	if !ok || len(c) != 1 {
		return nil, errors.New("it is not only JSON")
	}
	return g.schema(body.Schema)
}

// schema converts a schema, and adds those that it refers to.
func (g *generator) schema(source any) (json.RawMessage, error) {
	if source == nil {
		return nil, errors.New("there is no schema")
	}
	converted, err := g.convert(source)
	if err != nil {
		return nil, err
	}
	return encode(converted)
}

const (
	fromReference = "#/components/schemas/"
	toReference   = "#/$defs/"
)

// The keywords of a schema by what their value holds. A value under any other keyword is data.
var (
	// dropped say nothing about a value to a client: titles repeat the name, a discriminator
	// repeats the enum of each variant in a mapping that leads nowhere in a catalog, and the rest
	// is examples or what the framework of the Permit API adds.
	dropped = []string{"title", "discriminator", "example", "examples", "lte"}
	// named hold a schema for each name.
	named = []string{"properties", "patternProperties", "$defs", "dependentSchemas"}
	// nested hold a schema or a list of them.
	nested = []string{
		"items", "prefixItems", "additionalItems", "unevaluatedItems", "contains",
		"additionalProperties", "unevaluatedProperties", "propertyNames", "contentSchema",
		"anyOf", "oneOf", "allOf", "not", "if", "then", "else",
	}
)

// convert returns schema with its references changed to those of the catalog, without the keywords
// that are dropped and the properties that are hidden.
func (g *generator) convert(source any) (any, error) {
	if list, ok := source.([]any); ok {
		converted := make([]any, len(list))
		for i, item := range list {
			var err error
			if converted[i], err = g.convert(item); err != nil {
				return nil, err
			}
		}
		return converted, nil
	}
	schema, ok := source.(map[string]any)
	if !ok {
		// A boolean is a schema too.
		return source, nil
	}
	converted := map[string]any{}
	for _, keyword := range slices.Sorted(maps.Keys(schema)) {
		value := schema[keyword]
		var err error
		switch {
		case slices.Contains(dropped, keyword):
			continue
		case keyword == "$ref":
			value, err = g.reference(value)
		case slices.Contains(nested, keyword):
			value, err = g.convert(value)
		case slices.Contains(named, keyword):
			value, err = g.convertNamed(value)
		}
		if err != nil {
			return nil, err
		}
		converted[keyword] = value
	}
	return converted, nil
}

func (g *generator) convertNamed(source any) (any, error) {
	schemas, ok := source.(map[string]any)
	if !ok {
		return nil, errors.New("a keyword that holds schemas by name holds something else")
	}
	converted := map[string]any{}
	for _, name := range slices.Sorted(maps.Keys(schemas)) {
		// The Permit API marks the properties that no client is meant to see.
		if schema, _ := schemas[name].(map[string]any); schema["hidden_from_schema"] == true {
			continue
		}
		var err error
		if converted[name], err = g.convert(schemas[name]); err != nil {
			return nil, err
		}
	}
	return converted, nil
}

// reference converts the target of a reference and adds the schema that it names.
func (g *generator) reference(target any) (string, error) {
	text, _ := target.(string)
	name, ok := strings.CutPrefix(text, fromReference)
	source, known := g.sources[name]
	if !ok || !known {
		return "", fmt.Errorf("the reference %v leads nowhere", target)
	}
	if _, done := g.schemas[name]; !done {
		// The entry is there before the schema is converted, as it can refer to itself.
		g.schemas[name] = nil
		schema, err := g.schema(source)
		if err != nil {
			return "", fmt.Errorf("the schema %q: %w", name, err)
		}
		g.schemas[name] = schema
	}
	return toReference + name, nil
}

// list returns the shape of the list that an answer with that schema is. Seen are the names of the
// schemas that source is a variant in, as a variant can lead back to one of them.
func (g *generator) list(source any, seen ...string) catalog.List {
	schema, seen := g.resolve(source, seen)
	if schema["type"] == "array" {
		return catalog.ListArray
	}
	if properties, ok := schema["properties"].(map[string]any); ok {
		_, counted := properties["total_count"]
		data, _ := g.resolve(properties["data"], nil)
		if counted && data["type"] == "array" {
			return catalog.ListPaged
		}
	}
	variants, _ := schema["anyOf"].([]any)
	shapes := make([]catalog.List, len(variants))
	for i, variant := range variants {
		shapes[i] = g.list(variant, seen...)
	}
	// ListNone sorts first.
	slices.Sort(shapes)
	switch shapes = slices.Compact(shapes); {
	case len(shapes) == 1:
		return shapes[0]
	case len(shapes) > 1 && shapes[0] != catalog.ListNone:
		return catalog.ListEither
	}
	return catalog.ListNone
}

// resolve returns the schema that source is or refers to, through every reference on the way, and
// seen with the names of those. It returns no schema when a reference leads to a name that is in
// seen, as the references go in a circle then.
func (g *generator) resolve(source any, seen []string) (map[string]any, []string) {
	schema, _ := source.(map[string]any)
	for {
		target, ok := schema["$ref"].(string)
		if !ok {
			return schema, seen
		}
		name := strings.TrimPrefix(target, fromReference)
		if slices.Contains(seen, name) {
			return nil, seen
		}
		seen = append(seen, name)
		schema, _ = g.sources[name].(map[string]any)
	}
}

// write returns file as JSON with a line for each operation and each schema, so that a change of
// one is a change of one line.
func write(file catalog.File) ([]byte, error) {
	var out bytes.Buffer
	fmt.Fprintf(&out, "{\n\"spec_sha256\": %q,\n\"operations\": [", file.SpecSHA256)
	for i, definition := range file.Operations {
		line, err := encode(definition)
		if err != nil {
			return nil, err
		}
		out.WriteString(separator(i))
		out.Write(line)
	}
	out.WriteString("\n],\n\"schemas\": {")
	for i, name := range slices.Sorted(maps.Keys(file.Schemas)) {
		// Not %q, which quotes as Go does and that is not always JSON.
		quoted, err := encode(name)
		if err != nil {
			return nil, err
		}
		out.WriteString(separator(i))
		fmt.Fprintf(&out, "%s: %s", quoted, file.Schemas[name])
	}
	out.WriteString("\n}\n}\n")
	return out.Bytes(), nil
}

func separator(i int) string {
	if i == 0 {
		return "\n"
	}
	return ",\n"
}

// encode returns value as JSON on one line, with the keys of objects in order.
func encode(value any) ([]byte, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(out.Bytes()), nil
}
