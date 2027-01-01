package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

var (
	// closed are the routes whose changes are not offered, see PER-22070.
	closed = regexp.MustCompile(`^/v2/(auth|pdps)/|^/v2/projects/[^/]+/repos(/|$)`)
	// mcpSwitch is the route that turns MCP on and off for an organization. It is not offered at
	// all: an app that is connected in one organization could turn MCP on in another one.
	mcpSwitch = regexp.MustCompile(`^/v2/orgs/[^/]+/mcp(/|$)`)
	// secretName matches a name that a secret has. The code of an invite is one: its holder joins.
	// Headers and the bodies of recorded requests can hold one.
	secretName = regexp.MustCompile(
		`(?i)secret|passw(or)?d|passphrase|token|credential|invite_?code|` +
			`(private|api|access|signing)_?key|headers|(request|response)_body`)
	// shownWhole matches the maps without a schema that a field may show whole: what customers
	// store about their own users and resources, and the conditions of their sets.
	shownWhole = regexp.MustCompile(`(^|\.)(attributes|type_attributes|conditions)\.\*$`)
)

// notSecret are the fields that secretName matches although they hold no secret.
var notSecret = []string{
	// How the server of a policy repository is signed in to, such as "ssh".
	"credentials.auth_type",
}

// check returns what is wrong with the entry of definition, whose schemas refer to schemas.
func check(
	definition Definition, entry Entry, schemas map[string]json.RawMessage,
) (problems []error) {
	refuse := func(format string, arguments ...any) {
		problems = append(problems,
			fmt.Errorf("catalog: %q"+format, append([]any{definition.ID}, arguments...)...))
	}
	switch {
	case entry.Tier.Scope() == "":
		refuse(": there is no tier %q", entry.Tier)
	case entry.Tier == TierDecide:
		refuse(": the tier decide is for the PDP, whose operations have no entries")
	case definition.Method == "DELETE" && entry.Tier != TierDelete && entry.Tier != TierAdmin:
		refuse(": a DELETE needs the tier delete or admin, not %s", entry.Tier)
	case definition.Method != "GET" && entry.Tier == TierRead:
		refuse(": the tier read is for GET only, not for %s", definition.Method)
	}
	if !entry.Exposed {
		if entry.Reason == "" {
			refuse(" is not exposed without a reason")
		}
		if len(entry.Fields) > 0 {
			refuse(" is not exposed but has fields")
		}
		return problems
	}
	if entry.Description == "" {
		refuse(" is exposed without a description")
	}
	if definition.Deprecated {
		refuse(" is exposed, but the specification calls it deprecated")
	}
	if entry.Reason != "" {
		refuse(" is exposed with a reason not to be")
	}
	if entry.Tier == TierRead && len(entry.Fields) == 0 {
		refuse(" is an exposed read without fields")
	}
	if definition.Method != "GET" && closed.MatchString(definition.Path) {
		refuse(": changes on this route are not offered, see PER-22070")
	}
	if mcpSwitch.MatchString(definition.Path) {
		refuse(": the switch of MCP is only for an owner at Permit, see PER-22935")
	}
	for _, field := range entry.Fields {
		if err := checkField(definition, field, entry.Fields, schemas); err != nil {
			refuse(": the field %q: %w", field, err)
		}
	}
	return problems
}

// checkField returns what is wrong with a field of an exposed operation, whose entry has fields.
func checkField(
	definition Definition, field string, fields []string, schemas map[string]json.RawMessage,
) error {
	if secretName.MatchString(field) && !slices.Contains(notSecret, field) {
		return errors.New("it is named like a secret")
	}
	at := answer(definition, schemas)
	names := strings.Split(field, ".")
	for _, name := range names {
		var below []schema
		for _, s := range at {
			if name == "*" && s["properties"] != nil {
				return errors.New(`"*" stands for an object with fields of its own`)
			}
			below = append(below, s.at(name, schemas)...)
		}
		if len(below) == 0 {
			return fmt.Errorf("the answer has no field %q", name)
		}
		at = below
	}
	everything := names[len(names)-1] == "*"
	// What is a value in one answer can be an object in another. The entry then names the fields of
	// that too, and no others are shown of it.
	either := slices.ContainsFunc(at, func(s schema) bool { return !s.isObject() }) &&
		slices.ContainsFunc(fields, func(other string) bool {
			return strings.HasPrefix(other, field+".")
		})
	for _, s := range at {
		switch {
		case !s.isObject(), either:
		case !everything || !s.isFree():
			return errors.New("it ends at an object, whose fields have to be named")
		case !shownWhole.MatchString(field):
			return errors.New("it shows a map without a schema, which can hold anything")
		}
	}
	return nil
}

// schema is a JSON Schema.
type schema map[string]any

// answer returns the schemas of an answer, or of one item of it when it is a list.
func answer(definition Definition, schemas map[string]json.RawMessage) []schema {
	var items []schema
	for _, s := range parse(definition.Response, schemas) {
		properties, _ := s["properties"].(map[string]any)
		if _, counted := properties["total_count"]; counted && definition.List != ListNone {
			items = append(items, s.at("data", schemas)...)
			continue
		}
		items = append(items, s)
	}
	return items
}

// parse returns the schemas in raw. One that cannot be read has none, and so has no fields.
func parse(raw json.RawMessage, schemas map[string]json.RawMessage) []schema {
	var source any
	if json.Unmarshal(raw, &source) != nil {
		return nil
	}
	return variants(source, schemas)
}

// variants returns the schemas that a value of source can have: it follows references, takes each
// of several alternatives, and the items in place of an array. Null is left out.
func variants(source any, schemas map[string]json.RawMessage) []schema {
	s, ok := source.(map[string]any)
	if !ok {
		// The schema true takes any value.
		return []schema{{}}
	}
	if target, ok := s["$ref"].(string); ok {
		return parse(schemas[strings.TrimPrefix(target, "#/$defs/")], schemas)
	}
	var all []schema
	for _, keyword := range []string{"anyOf", "oneOf", "allOf"} {
		alternatives, _ := s[keyword].([]any)
		for _, alternative := range alternatives {
			all = append(all, variants(alternative, schemas)...)
		}
	}
	switch {
	case all != nil:
		return all
	case s["type"] == "array":
		return variants(s["items"], schemas)
	case s["type"] == "null":
		return nil
	}
	return []schema{s}
}

// at returns the schemas of the field name of an object, or of every field when name is "*".
func (s schema) at(name string, schemas map[string]json.RawMessage) []schema {
	if name != "*" {
		properties, _ := s["properties"].(map[string]any)
		if field, ok := properties[name]; ok {
			return variants(field, schemas)
		}
		return nil
	}
	if !s.isObject() {
		return nil
	}
	var values []schema
	patterns, _ := s["patternProperties"].(map[string]any)
	for _, value := range patterns {
		values = append(values, variants(value, schemas)...)
	}
	if value, ok := s["additionalProperties"]; ok && value != false || patterns == nil {
		values = append(values, variants(value, schemas)...)
	}
	return values
}

// isObject reports whether a value of the schema can be an object, as one without a type can.
func (s schema) isObject() bool {
	if types, several := s["type"].([]any); several {
		return slices.Contains(types, any("object"))
	}
	return s["type"] == nil || s["type"] == "object"
}

// isFree reports whether the schema says nothing about the fields of an object.
func (s schema) isFree() bool {
	for _, keyword := range []string{"properties", "patternProperties", "additionalProperties"} {
		if value, ok := s[keyword]; ok && value != true {
			return false
		}
	}
	return true
}
