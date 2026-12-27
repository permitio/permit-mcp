package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Kind says how a write changes the state of an object.
type Kind string

// The kinds.
const (
	// KindCreate makes an object of the body.
	KindCreate Kind = "create"
	// KindUpdate replaces the fields of an object that the body has.
	KindUpdate Kind = "update"
	// KindDelete removes an object.
	KindDelete Kind = "delete"
	// KindAdd adds the texts of a list in the body to a list of an object, and KindRemove takes
	// them out of it. Change.List names it.
	KindAdd    Kind = "add"
	KindRemove Kind = "remove"
)

// Change says what a write does to the state that reads show. A plan comes from it, without a
// request that writes. An exposed write without one can be described and not planned.
type Change struct {
	Kind Kind
	// Before gets the object that the write is about.
	Before Lookup
	// List is the field that KindAdd and KindRemove change, in the object and in the body.
	List string
	// Merge and NullKeeps are for KindUpdate, which replaces the whole value of each field that is
	// sent. Merge are the paths of the objects in the body whose fields it replaces one by one, and
	// NullKeeps those of the fields that null does not clear. A "*" in a path stands for every key.
	Merge, NullKeeps []string
	// Keys are the paths in the body of what names a part of the policy, such as a role, a relation
	// or a permission, or a list of them. Permit takes an id there too, and a plan does not, since
	// nobody can read in one what it is. A "*" in a path stands for every key. Users, tenants and
	// instances do not belong here, because customers have keys for them that look like an id.
	Keys []string
	// Idempotent says that a create of what exists changes nothing. Without it, Permit refuses one.
	Idempotent bool
	// Along are the lists of what changes along with the object, as far as reads show it. Effects
	// says the rest.
	Along []Along
	// Access says that a data write gives or takes access, so that a person has to confirm it, as
	// they do every write of the other tiers.
	Access bool
}

// Lookup is a read that a plan sends.
type Lookup struct {
	// Read is the id of an exposed operation of the tier read.
	Read string
	// With has the values of its parameters: a From, or true or false. A parameter that is not
	// here has the value of the argument of the write with the same name, if there is one.
	With map[string]any
	// Exact are the parameters that an item must not have a value for when they have none. For
	// Permit, a filter that is left out matches everything.
	Exact []string
	// OneOf are parameters of which one at least needs a value, because Permit does not take the
	// write without it, and the read would match too much.
	OneOf []string
	// Show are the Fields of the read that matter to a plan, when the others are of objects that
	// the write leaves alone, such as the user of a role assignment. Without it all matter.
	Show []string
}

// Along is a list of what changes along with an object, or of what decides whether more does.
type Along struct {
	Lookup

	// What says what the items are, such as "role assignments".
	What string
}

// From is the path to a value: "body.role" is in the arguments of the write, and "before.id" in the
// object that Change.Before got. Only what is in Along can use that one.
type From string

// The first names of a From.
const (
	FromBody   = "body"
	FromBefore = "before"
)

// Split returns where the value is, and the path to it from there.
func (f From) Split() (source string, path []string) {
	names := strings.Split(string(f), ".")
	return names[0], names[1:]
}

// checkChange returns what is wrong with the Change of a write.
func (c *Catalog) checkChange(write Operation) (problems []error) {
	change := write.Change
	refuse := func(format string, arguments ...any) {
		problems = append(problems, fmt.Errorf("catalog: the change of %q"+format,
			append([]any{write.ID}, arguments...)...))
	}
	if !write.Exposed {
		refuse(" is there, but the operation is not exposed")
	}
	switch write.Tier {
	case TierDataWrite, TierPolicyWrite, TierDelete:
	default:
		refuse(": no tool applies a change of the tier %s", write.Tier)
	}
	if change.Access && write.Tier != TierDataWrite {
		refuse(" has Access, which only a data write needs")
	}
	body := bodyOf(write, c.schemas)
	switch change.Kind {
	case KindCreate, KindUpdate, KindAdd, KindRemove:
		if body == nil {
			refuse(" is of the kind %s, but the operation has no body", change.Kind)
		}
	case KindDelete:
	default:
		refuse(": there is no kind %q", change.Kind)
	}
	if change.Idempotent && change.Kind != KindCreate {
		refuse(" has Idempotent, which is for a create")
	}
	rules := slices.Concat(change.Merge, change.NullKeeps)
	if len(rules) > 0 && change.Kind != KindUpdate {
		refuse(" has Merge or NullKeeps, which are for an update")
	}
	for _, path := range rules {
		if len(c.schemasAt(body, strings.Split(path, "."))) == 0 {
			refuse(": the body has no %q", path)
		}
	}
	for _, path := range change.Keys {
		found := c.schemasAt(body, strings.Split(path, "."))
		if len(found) == 0 || slices.ContainsFunc(found, schema.isObject) {
			refuse(": Keys: the body has no text at %q", path)
		}
	}
	if err := c.checkLookup(write, change.Before, nil); err != nil {
		refuse(": Before: %w", err)
		// Nothing below can be checked without the object.
		return problems
	}
	before, _ := c.Operation(change.Before.Read)
	state := answer(before.Definition, c.schemas)
	isList := change.Kind == KindAdd || change.Kind == KindRemove
	switch {
	case !isList && change.List != "":
		refuse(" has a List, which is for the kinds add and remove")
	case isList && (len(c.schemasAt(body, []string{change.List})) == 0 ||
		len(c.schemasAt(state, []string{change.List})) == 0):
		refuse(": the body and the object do not both have the list %q", change.List)
	}
	if len(change.Along) > 0 && change.Kind == KindCreate {
		refuse(" has Along, and nothing goes along with an object that is not there yet")
	}
	for _, along := range change.Along {
		if along.What == "" {
			refuse(": Along: %s does not say what it lists", along.Read)
		}
		if err := c.checkLookup(write, along.Lookup, state); err != nil {
			refuse(": Along: %w", err)
		} else if read, _ := c.Operation(along.Read); read.List == ListNone {
			// A plan would say that there is nothing.
			refuse(": Along: %s does not answer with a list", along.Read)
		}
	}
	return problems
}

// checkLookup returns what is wrong with a read that the plan of a write sends. before are the
// schemas of the object that the plan got first, or nil when there is none yet.
func (c *Catalog) checkLookup(write Operation, lookup Lookup, before []schema) error {
	read, ok := c.Operation(lookup.Read)
	if !ok || !read.Exposed || read.Tier != TierRead {
		return fmt.Errorf("%q is no exposed read", lookup.Read)
	}
	takes := func(operation Operation, name string) bool {
		return slices.ContainsFunc(operation.Parameters,
			func(p Parameter) bool { return p.Name == name })
	}
	for name, value := range lookup.With {
		if !takes(read, name) {
			return fmt.Errorf("%s takes no %q", read.ID, name)
		}
		switch value := value.(type) {
		case bool:
		case From:
			source, path := value.Split()
			at := map[string][]schema{
				FromBody: bodyOf(write, c.schemas), FromBefore: before,
			}[source]
			found := c.schemasAt(at, path)
			if len(found) == 0 || slices.ContainsFunc(found, schema.isObject) {
				return fmt.Errorf("%s: there is no value at %q", name, value)
			}
		default:
			return fmt.Errorf("%s is a %T, and not a From, true or false", name, value)
		}
	}
	for _, parameter := range read.Parameters {
		_, given := lookup.With[parameter.Name]
		if parameter.Required && !given && !takes(write, parameter.Name) {
			return fmt.Errorf("%s needs %q", read.ID, parameter.Name)
		}
	}
	for _, field := range lookup.Show {
		if !slices.Contains(read.Fields, field) {
			return fmt.Errorf("%s shows no %q", read.ID, field)
		}
	}
	for _, name := range lookup.OneOf {
		if !takes(read, name) {
			return fmt.Errorf("%s takes no %q", read.ID, name)
		}
	}
	for _, name := range lookup.Exact {
		if !takes(read, name) || len(c.schemasAt(answer(read.Definition, c.schemas),
			[]string{name})) == 0 {
			return errors.New("Exact has " + name + ", which is not both a parameter and a field")
		}
	}
	return nil
}

// bodyOf returns the schemas of the body of an operation, or nil when it takes none.
func bodyOf(operation Operation, schemas map[string]json.RawMessage) []schema {
	if operation.Body == nil {
		return nil
	}
	return parse(operation.Body.Schema, schemas)
}

// schemasAt returns the schemas of what is at path below at.
func (c *Catalog) schemasAt(at []schema, path []string) []schema {
	for _, name := range path {
		var below []schema
		for _, s := range at {
			below = append(below, s.at(name, c.schemas)...)
		}
		at = below
	}
	return at
}
