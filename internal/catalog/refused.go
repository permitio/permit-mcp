package catalog

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// withoutRefused returns definition without the arguments that entry refuses, so that no one who
// asks what the operation takes hears of them. definition and schemas stay as they are.
func withoutRefused(
	definition Definition, entry Entry, schemas map[string]json.RawMessage,
) (Definition, []error) {
	var problems []error
	if len(entry.Refused) > 0 && !entry.Exposed {
		return definition, []error{fmt.Errorf(
			"catalog: %q is not exposed but has refused arguments", definition.ID)}
	}
	for _, path := range entry.Refused {
		var err error
		if definition, err = without(definition, path, schemas); err != nil {
			problems = append(problems,
				fmt.Errorf("catalog: %q: Refused: %w", definition.ID, err))
		}
	}
	return definition, problems
}

// without is withoutRefused for one argument.
func without(
	definition Definition, path string, schemas map[string]json.RawMessage,
) (Definition, error) {
	missing := fmt.Errorf("there is no %q", path)
	source, names := From(path).Split()
	if source != FromBody {
		i := slices.IndexFunc(definition.Parameters,
			func(p Parameter) bool { return p.Name == path })
		switch {
		case i < 0:
			return definition, missing
		case definition.Parameters[i].Required:
			return definition, fmt.Errorf("%q is required", path)
		}
		definition.Parameters = slices.Delete(slices.Clone(definition.Parameters), i, i+1)
		return definition, nil
	}
	if definition.Body == nil || len(names) == 0 {
		return definition, missing
	}
	cut := cutter{path: path, schemas: schemas}
	schema, err := cut.from(definition.Body.Schema, names)
	if err != nil {
		return definition, err
	}
	if !cut.found {
		return definition, missing
	}
	body := *definition.Body
	if body.Schema, err = encode(schema); err != nil {
		return definition, err
	}
	definition.Body = &body
	return definition, nil
}

// cutter takes a field out of a schema.
type cutter struct {
	path    string
	schemas map[string]json.RawMessage
	// found says that the field was there.
	found bool
}

// from is in for a schema that is not read yet. Its numbers stay as they are written.
func (c *cutter) from(raw json.RawMessage, names []string) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var source any
	if err := decoder.Decode(&source); err != nil {
		return nil, fmt.Errorf("a schema cannot be read as JSON: %w", err)
	}
	return c.in(source, names)
}

// in returns source without the field at names. A schema that others refer to stays as it is, and
// the result has a copy of it in place of the reference.
func (c *cutter) in(source any, names []string) (any, error) {
	s, ok := source.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%q is in a value that can be anything", c.path)
	}
	if target, isRef := s["$ref"].(string); isRef {
		next, err := c.from(c.schemas[strings.TrimPrefix(target, "#/$defs/")], names)
		if err != nil {
			return nil, err
		}
		copied, _ := next.(map[string]any)
		delete(s, "$ref")
		// What stands beside a reference, such as a description, is about this place.
		maps.Copy(copied, s)
		return copied, nil
	}
	alternatives := false
	for _, keyword := range []string{"anyOf", "oneOf", "allOf"} {
		list, _ := s[keyword].([]any)
		for i := range list {
			alternatives = true
			var err error
			if list[i], err = c.in(list[i], names); err != nil {
				return nil, err
			}
		}
	}
	switch {
	case alternatives:
		return s, nil
	case s["type"] == "array":
		items, err := c.in(s["items"], names)
		if err != nil {
			return nil, err
		}
		s["items"] = items
		return s, nil
	case !schema(s).isObject():
		return s, nil
	case s["additionalProperties"] != false || s["patternProperties"] != nil:
		return nil, fmt.Errorf("%q is in an object that takes any field", c.path)
	}
	return s, c.field(s, names)
}

// field is in for an object, which it changes.
func (c *cutter) field(object map[string]any, names []string) error {
	properties, _ := object["properties"].(map[string]any)
	value, ok := properties[names[0]]
	if !ok {
		// Another alternative can have it.
		return nil
	}
	if len(names) > 1 {
		below, err := c.in(value, names[1:])
		properties[names[0]] = below
		return err
	}
	if required, _ := object["required"].([]any); slices.Contains(required, any(names[0])) {
		return fmt.Errorf("%q is required", c.path)
	}
	c.found = true
	delete(properties, names[0])
	return nil
}
