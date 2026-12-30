package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Bundle returns schema as a JSON Schema that needs nothing else. Its $defs has the schemas of the
// catalog that it refers to, directly or through others, and no more. That takes the place of a
// $defs that schema has. Neither schema nor the catalog changes.
func (c *Catalog) Bundle(schema json.RawMessage) (json.RawMessage, error) {
	var tree any
	if err := json.Unmarshal(schema, &tree); err != nil {
		return nil, fmt.Errorf("catalog: a schema cannot be read as JSON: %w", err)
	}
	switch tree := tree.(type) {
	case bool:
		return bytes.Clone(bytes.TrimSpace(schema)), nil
	case map[string]any:
		delete(tree, "$defs")
	default:
		return nil, errors.New("catalog: a schema is an object or a boolean")
	}
	reached := map[string]json.RawMessage{}
	if err := c.reach(tree, reached); err != nil {
		return nil, err
	}
	// The values stay as they are written, so that no number changes on the way.
	var keywords map[string]json.RawMessage
	if err := json.Unmarshal(schema, &keywords); err != nil {
		return nil, fmt.Errorf("catalog: a schema cannot be read as JSON: %w", err)
	}
	delete(keywords, "$defs")
	if len(reached) > 0 {
		defs, err := encode(reached)
		if err != nil {
			return nil, err
		}
		keywords["$defs"] = defs
	}
	return encode(keywords)
}

// reach adds to reached the schemas of the catalog that value, a schema or a part of one, refers
// to, directly or through others.
func (c *Catalog) reach(value any, reached map[string]json.RawMessage) error {
	switch value := value.(type) {
	case []any:
		for _, item := range value {
			if err := c.reach(item, reached); err != nil {
				return err
			}
		}
	case map[string]any:
		// In order, so that of two faults it is always the same one that is reported.
		for _, keyword := range slices.Sorted(maps.Keys(value)) {
			if err := c.reachUnder(keyword, value[keyword], reached); err != nil {
				return err
			}
		}
	}
	return nil
}

// reachUnder is reach for the value of a keyword.
func (c *Catalog) reachUnder(keyword string, value any, reached map[string]json.RawMessage) error {
	switch keyword {
	case "$ref":
		return c.follow(value, reached)
	case "default", "const", "enum", "example", "examples":
		// These hold data, in which a "$ref" is no reference.
		return nil
	case "properties", "patternProperties", "$defs", "dependentSchemas":
		// These hold a schema for each name, and a name such as "default" is no keyword.
		named, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("catalog: %q does not hold schemas by name", keyword)
		}
		for _, name := range slices.Sorted(maps.Keys(named)) {
			if err := c.reach(named[name], reached); err != nil {
				return err
			}
		}
		return nil
	}
	return c.reach(value, reached)
}

// follow adds to reached the schema that ref names, and those that it reaches.
func (c *Catalog) follow(ref any, reached map[string]json.RawMessage) error {
	text, _ := ref.(string)
	name, ok := strings.CutPrefix(text, "#/$defs/")
	if !ok {
		return fmt.Errorf(`catalog: the reference %v is not "#/$defs/" and a name`, ref)
	}
	if _, done := reached[name]; done {
		return nil
	}
	schema, known := c.schemas[name]
	if !known {
		return fmt.Errorf("catalog: there is no schema %q", name)
	}
	// It is there before it is read, as it can refer to itself.
	reached[name] = schema
	var tree any
	if err := json.Unmarshal(schema, &tree); err != nil {
		return fmt.Errorf("catalog: the schema %q cannot be read as JSON: %w", name, err)
	}
	return c.reach(tree, reached)
}

// encode returns value as JSON on one line, with the keys of a map in order and with <, > and & as
// they are.
func encode(value any) (json.RawMessage, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, fmt.Errorf("catalog: a schema cannot be written: %w", err)
	}
	return bytes.TrimSpace(out.Bytes()), nil
}
