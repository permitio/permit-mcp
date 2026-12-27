package catalog

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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
	// KindReplace does what KindUpdate does, or creates the object when there is none.
	KindReplace Kind = "replace"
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
	// At is the path in the object to what the body is, when that is further down. For KindUpdate
	// the body takes the place of what is there. For KindAdd and KindRemove a list is there, and
	// the body is one object of it: Keys tell it from the others, and Permit uses nothing else of
	// it.
	At string
	// Merge and NullKeeps are for KindUpdate and KindReplace, which replace the whole value of each
	// field that is sent. Merge are the paths of the objects in the body whose fields they replace
	// one by one, and NullKeeps those of the fields that null does not clear. A "*" in a path
	// stands for every key.
	Merge, NullKeeps []string
	// Adds are the fields of the body of such a write whose items it adds to what is there. They
	// take nothing away, whether a read shows what is there or not.
	Adds []string
	// Nested are the paths of texts in the object that the body has one level higher: with
	// "relations.*.resource", the body has {"relations": {"parent": "folder"}} for what the object
	// has as {"relations": {"parent": {"resource": "folder"}}}.
	Nested []string
	// Keys are the paths in the body of what names a part of the policy, such as a role, a relation
	// or a permission, or a list of them. Permit takes an id there too, and a plan does not, since
	// nobody can read in one what it is. A "*" in a path stands for every key. Users, tenants and
	// instances do not belong here, because customers have keys for them that look like an id.
	Keys []string
	// Part is for a KindDelete of one part of the object that Before gets, such as an action of a
	// resource type. The rest of the object stays, without what in it uses the part.
	Part *Part
	// Idempotent says that a create of what exists changes nothing, and neither does a delete of
	// one of many Items that is not there. Without it, Permit refuses that.
	Idempotent bool
	// Along are the lists of what changes along with the object, as far as reads show it. Effects
	// says the rest.
	Along []Along
	// Access says that a data write gives or takes access, so that a person has to confirm it, as
	// they do every write of the other tiers.
	Access bool

	// Items is where a write has a list of what it is about: "body.operations", or "body" when the
	// body is the list. Everything else here then says what happens to one item, which takes the
	// place of the body: "body.key" is the key of the item, and "body" the item when it is a text.
	Items From
	// Same are the fields that an item of KindReplace must have as the object does. Permit finds
	// the object by them, or it keeps what is there without a word.
	Same []string
	// Resets are the fields that such an item changes also when it leaves them out, with what they
	// have then. So can the body of a KindUpdate with At.
	Resets map[string]any
}

// Part names a part of an object.
type Part struct {
	// Of is the field of the object that has such parts by their keys, and By the argument of the
	// write that names the part. A plan takes the key there, and an id only as far as it is a key.
	Of, By string
}

// Lookup is a read that a plan sends.
type Lookup struct {
	// Read is the id of an exposed operation of the tier read.
	Read string
	// With has the values of its parameters: a From, true or false, or the key of a resource type
	// that Permit makes itself, such as "__user". A parameter that is not here has the value of the
	// argument of the write with the same name, if there is one.
	With map[string]any
	// Exact are the parameters that an item must not have a value for when they have none. For
	// Permit, a filter that is left out matches everything.
	Exact []string
	// Match are the values of the fields by which Before finds the object among all items of a
	// list, up to a fixed number of pages, when Permit has no filter for them. One without a value
	// matches everything, unless it is in Exact too. One of the path always needs a value, and
	// matches the field or the id.
	Match map[string]From
	// OneOf are parameters of which one at least needs a value, because Permit does not take the
	// write without it, and the read would match too much.
	OneOf []string
	// Show are the Fields of the read that matter to a plan, when the others are of objects that
	// the write leaves alone, such as the user of a role assignment. Without it all matter.
	Show []string
}

// Along is a list of what changes along with an object, or of what decides whether more does. A
// read that answers with one object, such as counts, is a list of that object alone, without a
// total.
type Along struct {
	Lookup

	// What says what the items are, such as "role assignments".
	What string
	// Of is the field of an object that has parts by their keys, such as the roles of a resource
	// type. The list is then of what goes along with the parts that go: those that an update leaves
	// out, the Part of a delete, or else all parts of what is deleted. There is none when no part
	// goes. Permit is asked once for each part.
	Of string
	// Scan says that Permit has no filter for such a part. A plan then looks through the items of
	// the whole list, up to a fixed number of pages, for those that use one that goes. Without Of,
	// which is for a delete without a Part, these are the items that use the object or any part.
	Scan bool
}

// From is the path to a value: "body.role" is in the arguments of the write, and "before.id" in the
// object that Change.Before got. Only what is in Along can use that one. With Along.Of, "part.id"
// is in a part that goes, and "part.key" is its key. "path.user_id" is a parameter in the path of
// the write, for a read that has another name for it.
type From string

// The first names of a From.
const (
	FromBody   = "body"
	FromBefore = "before"
	FromPart   = "part"
	FromPath   = "path"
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
	if change.Items != "" {
		var whole any
		if write.Body != nil {
			_ = json.Unmarshal(write.Body.Schema, &whole)
		}
		source, path := change.Items.Split()
		if source != FromBody || !hasList(whole, path, c.schemas) {
			refuse(": the body has no list at %q", change.Items)
			// Nothing below can be checked without the items.
			return problems
		}
	}
	body := c.written(write)
	switch change.Kind {
	case KindCreate, KindUpdate, KindReplace, KindAdd, KindRemove:
		if body == nil {
			refuse(" is of the kind %s, but the operation has no body", change.Kind)
		}
	case KindDelete:
	default:
		refuse(": there is no kind %q", change.Kind)
	}
	if change.Idempotent && change.Kind != KindCreate &&
		(change.Kind != KindDelete || change.Items == "") {
		refuse(" has Idempotent, which is for a create, or for the Items of a delete")
	}
	rules := slices.Concat(change.Merge, change.NullKeeps, change.Adds)
	if len(rules) > 0 && change.Kind != KindUpdate && change.Kind != KindReplace {
		refuse(" has Merge, NullKeeps or Adds, which are for an update")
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
	if err := c.checkLookup(write, change.Before, nil, nil); err != nil {
		refuse(": Before: %w", err)
		// Nothing below can be checked without the object.
		return problems
	}
	before, _ := c.Operation(change.Before.Read)
	state := answer(before.Definition, c.schemas)
	for _, err := range c.checkItems(change, body, state) {
		refuse("%w", err)
	}
	if err := c.checkAt(change, body, state); err != nil {
		refuse("%w", err)
	}
	isList := (change.Kind == KindAdd || change.Kind == KindRemove) && change.At == ""
	switch {
	case change.At != "":
	case !isList && change.List != "":
		refuse(" has a List, which is for the kinds add and remove")
	case isList && (len(c.schemasAt(body, []string{change.List})) == 0 ||
		len(c.schemasAt(state, []string{change.List})) == 0):
		refuse(": the body and the object do not both have the list %q", change.List)
	}
	for _, path := range change.Nested {
		names := strings.Split(path, ".")
		text := c.schemasAt(body, names[:len(names)-1])
		if len(text) == 0 || slices.ContainsFunc(text, schema.isObject) ||
			len(c.schemasAt(state, names)) == 0 {
			refuse(": Nested: %q is not one level below a text of the body", path)
		}
	}
	if err := c.checkPart(write, state); err != nil {
		refuse("%w", err)
	}
	if len(change.Along) > 0 && change.Kind == KindCreate && change.Items == "" {
		refuse(" has Along, and nothing goes along with an object that is not there yet")
	}
	for _, along := range change.Along {
		if along.What == "" {
			refuse(": Along: %s does not say what it lists", along.Read)
		}
		part, err := c.partOf(change, along, body, state)
		if err == nil {
			err = c.checkLookup(write, along.Lookup, state, part)
		}
		if err != nil {
			refuse(": Along: %w", err)
		}
	}
	return problems
}

// checkAt returns what is wrong with the At of a Change. body are the schemas of the body, and
// state those of the object.
func (c *Catalog) checkAt(change *Change, body, state []schema) error {
	fields := change.Keys
	switch {
	case change.At == "":
		return nil
	case change.Items != "" || change.Kind != KindUpdate && change.Kind != KindAdd &&
		change.Kind != KindRemove:
		return errors.New(" has At, which is for an update, add or remove of one object")
	case change.List != "" ||
		len(change.Merge)+len(change.NullKeeps)+len(change.Adds)+len(change.Nested) > 0:
		return errors.New(
			" has At, which goes with none of List, Merge, NullKeeps, Adds and Nested")
	case change.Kind == KindUpdate:
		names := map[string]any{}
		for _, s := range body {
			properties, _ := s["properties"].(map[string]any)
			maps.Copy(names, properties)
		}
		fields = slices.Sorted(maps.Keys(names))
	case len(fields) == 0:
		return errors.New(": At: no Keys tell one of the list from another")
	}
	at := c.schemasAt(state, strings.Split(change.At, "."))
	for _, field := range fields {
		// A path in Keys is no field, so it is not there either.
		if len(c.schemasAt(at, []string{field})) == 0 {
			return fmt.Errorf(": At: the object has no %q of the body at %q", field, change.At)
		}
	}
	return nil
}

// checkPart returns what is wrong with the Part of a Change. state are the schemas of the object.
func (c *Catalog) checkPart(write Operation, state []schema) error {
	change := write.Change
	switch part := change.Part; {
	case part == nil:
	case change.Kind != KindDelete || change.Items != "":
		return errors.New(" has a Part, which is for a delete of one object")
	case len(c.schemasAt(state, []string{part.Of, "*"})) == 0:
		return fmt.Errorf(": Part: the object has no parts at %q", part.Of)
	case !slices.ContainsFunc(write.Parameters,
		func(p Parameter) bool { return p.Name == part.By }):
		return fmt.Errorf(": Part: the operation takes no %q", part.By)
	}
	return nil
}

// hasText reports whether there is a value at path that is no object.
func (c *Catalog) hasText(at []schema, path ...string) bool {
	found := c.schemasAt(at, path)
	return len(found) > 0 && !slices.ContainsFunc(found, schema.isObject)
}

// partOf returns the schemas of the parts that a list is about, or nil when it is about the whole
// object, and an error when there are no such parts, or when the read has nothing to do with them.
func (c *Catalog) partOf(change *Change, along Along, body, state []schema) ([]schema, error) {
	deletes := change.Kind == KindDelete
	if along.Of == "" {
		if along.Scan && (!deletes || change.Part != nil) {
			return nil, fmt.Errorf("%s has Scan without Of", along.Read)
		}
		return nil, nil
	}
	path := []string{along.Of, "*"}
	part := c.schemasAt(state, path)
	updates := (change.Kind == KindUpdate || change.Kind == KindReplace) &&
		len(c.schemasAt(body, path)) > 0
	if len(part) == 0 || !updates && !deletes ||
		change.Part != nil && change.Part.Of != along.Of {
		return nil, fmt.Errorf("no parts go at %q", along.Of)
	}
	named := false
	for _, value := range along.With {
		from, _ := value.(From)
		source, _ := from.Split()
		named = named || source == FromPart
	}
	if named == along.Scan {
		// Without either, the plan would list what goes along with no part.
		return nil, fmt.Errorf("%s needs a value of the part or Scan, and not both", along.Read)
	}
	// Every part has a key, also when it does not say so itself.
	return append(part, schema{"properties": map[string]any{
		"key": map[string]any{"type": "string"},
	}}), nil
}

// checkItems returns what is wrong with what a Change says of Items. body are the schemas of an
// item, and state those of the object that it is about.
func (c *Catalog) checkItems(change *Change, body, state []schema) (problems []error) {
	refuse := func(format string, arguments ...any) {
		problems = append(problems, fmt.Errorf(format, arguments...))
	}
	resets := len(change.Resets) > 0 && (change.At == "" || change.Kind != KindUpdate)
	if (len(change.Same) > 0 || resets) &&
		(change.Items == "" || change.Kind != KindReplace) {
		refuse(" has Same or Resets, which are for Items of the kind replace")
		return problems
	}
	for field := range change.Resets {
		if len(c.schemasAt(body, []string{field})) == 0 {
			refuse(": the body has no %q", field)
		}
	}
	if change.Items == "" {
		return problems
	}
	if !slices.ContainsFunc(slices.Collect(maps.Values(change.Before.With)), func(value any) bool {
		_, isFrom := value.(From)
		return isFrom
	}) {
		refuse(" has Items, and Before does not look each one up by itself")
	}
	if len(change.Along) > 0 {
		refuse(" has Along, which nobody looks up for each of many items")
	}
	for _, field := range change.Same {
		if len(c.schemasAt(body, []string{field})) == 0 ||
			len(c.schemasAt(state, []string{field})) == 0 {
			refuse(": the item and the object do not both have %q", field)
		}
	}
	return problems
}

// checkLookup returns what is wrong with a read that the plan of a write sends. before are the
// schemas of the object that the plan got first, or nil when there is none yet, and part those of a
// part of it.
func (c *Catalog) checkLookup(write Operation, lookup Lookup, before, part []schema) error {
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
		case string:
			// Any other text may be a From that does not say so.
			if !strings.HasPrefix(value, "__") {
				return fmt.Errorf("%s is a string, and not a From or the key of a type that"+
					" Permit makes", name)
			}
		case From:
			source, path := value.Split()
			at := map[string][]schema{
				FromBody: c.written(write), FromBefore: before, FromPart: part,
				FromPath: {pathOf(write)},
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
	for field, from := range lookup.Match {
		source, path := from.Split()
		switch {
		case before != nil:
			return fmt.Errorf("%s has Match, which is for Before", read.ID)
		case read.List == ListNone || !takes(read, "page"):
			return fmt.Errorf("%s has no pages to look through", read.ID)
		case !slices.Contains(read.Fields, field):
			return fmt.Errorf("%s shows no %q", read.ID, field)
		case source == FromPath && !slices.Contains(read.Fields, "id"):
			return fmt.Errorf("%s does not show the id that the path can have", read.ID)
		case source == FromPath && c.hasText([]schema{pathOf(write)}, path...):
		case source != FromBody || !c.hasText(c.written(write), path...):
			return fmt.Errorf("%s: there is no value at %q", field, from)
		}
	}
	for _, name := range lookup.Exact {
		if _, matched := lookup.Match[name]; matched {
			continue
		}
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

// pathOf returns the schema of the parameters in the path of an operation, each by its name.
func pathOf(operation Operation) schema {
	parameters := map[string]any{}
	for _, parameter := range operation.Parameters {
		if parameter.In == "path" {
			parameters[parameter.Name] = map[string]any{"type": "string"}
		}
	}
	return schema{"properties": parameters}
}

// written returns the schemas of what a write with a Change sends about one object: its body, or an
// item of the list in it.
func (c *Catalog) written(write Operation) []schema {
	body := bodyOf(write, c.schemas)
	if write.Change.Items == "" {
		return body
	}
	_, path := write.Change.Items.Split()
	return c.schemasAt(body, path)
}

// hasList reports whether path leads from a schema to a list.
func hasList(source any, path []string, schemas map[string]json.RawMessage) bool {
	s, _ := source.(map[string]any)
	if target, isRef := s["$ref"].(string); isRef {
		var next any
		// One that cannot be read has no list.
		_ = json.Unmarshal(schemas[strings.TrimPrefix(target, "#/$defs/")], &next)
		return hasList(next, path, schemas)
	}
	if len(path) == 0 {
		return s["type"] == "array"
	}
	properties, _ := s["properties"].(map[string]any)
	return hasList(properties[path[0]], path[1:], schemas)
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
