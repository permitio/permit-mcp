// Command surfacediff compares two snapshots of what clients see of the MCP server
// (internal/server/testdata/surface.json) and says what changed, each change as BREAKING or
// non-breaking.
//
// Usage: surfacediff OLD NEW
//
// Exit codes:
//
//	0  the two were compared, whatever changed
//	2  they were not compared
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
)

const (
	exitCompared    = 0
	exitNotCompared = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run compares the snapshots in the files that args name and writes the changes to stdout.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) != 2 {
		fmt.Fprintln(stderr, "usage: surfacediff OLD NEW")
		return exitNotCompared
	}
	var docs [2]map[string]any
	for i, path := range args {
		doc, err := read(path)
		if err != nil {
			fmt.Fprintf(stderr, "surfacediff: %v\n", err)
			return exitNotCompared
		}
		docs[i] = doc
	}
	changes := compare(docs[0], docs[1])
	// What can break a client is said first.
	slices.SortStableFunc(changes, func(a, b change) int {
		if a.breaking == b.breaking {
			return 0
		}
		if a.breaking {
			return -1
		}
		return 1
	})
	breaking := 0
	for _, c := range changes {
		label := "non-breaking"
		if c.breaking {
			label = "BREAKING"
			breaking++
		}
		fmt.Fprintf(stdout, "%-12s  %s\n", label, c.what)
	}
	if len(changes) == 0 {
		fmt.Fprintln(stdout, "Changes of what clients see: none.")
		return exitCompared
	}
	fmt.Fprintf(stdout, "Changes of what clients see: %d, of which %d BREAKING.\n",
		len(changes), breaking)
	return exitCompared
}

// read reads a snapshot, which holds a map of tools, each a map.
func read(path string) (map[string]any, error) {
	content, err := os.ReadFile(path) //nolint:gosec // G304: the file that the caller names.
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.UseNumber()
	var doc map[string]any
	if err := decoder.Decode(&doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: it holds more than one JSON document", path)
	}
	tools, ok := doc["tools"].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%s: it has no tools", path)
	}
	for name, tool := range tools {
		if _, ok := tool.(map[string]any); !ok {
			return nil, fmt.Errorf("%s: the tool %q is not an object", path, name)
		}
	}
	return doc, nil
}

type change struct {
	breaking bool
	what     string
}

// changes collects what differs.
type changes []change

func (c *changes) add(breaking bool, format string, args ...any) {
	*c = append(*c, change{breaking: breaking, what: fmt.Sprintf(format, args...)})
}

// compare says how the snapshot after differs from before.
//
// A change is BREAKING when a client or an agent that works today can stop working: it sends
// something that is now refused, reads something that may now be missing or be of another kind,
// loses a tool or the right to call it, or may no longer call one as freely as before (the hints).
// An input that is removed is BREAKING, because the schemas take no other properties; a new one is
// when it is required, or when the object took any property before. A new output field is BREAKING
// where the object took no others: a client that holds the old schema refuses the answer. So is a
// change of an output type either way, a new value of an output enum, and a changed default of an
// input, which changes what a call means. Text that a model reads, such as a description, breaks
// nothing. What this comparison does not know, it calls BREAKING.
func compare(before, after map[string]any) []change {
	var c changes
	for _, key := range keys(before, after) {
		old, cur := before[key], after[key]
		switch {
		case key == "tools" || same(old, cur):
		case key == "instructions":
			c.add(false, "the server instructions changed")
		default:
			c.add(true, "%s changed, which this comparison does not know", printable(key))
		}
	}
	oldTools, _ := before["tools"].(map[string]any)
	curTools, _ := after["tools"].(map[string]any)
	for _, name := range keys(oldTools, curTools) {
		old, had := oldTools[name].(map[string]any)
		cur, has := curTools[name].(map[string]any)
		switch {
		case !has:
			c.add(true, "%s: removed", printable(name))
		case !had:
			c.add(false, "%s: added", printable(name))
		default:
			c.tool(printable(name), old, cur)
		}
	}
	return c
}

func (c *changes) tool(name string, before, after map[string]any) {
	for _, key := range keys(before, after) {
		old, cur := before[key], after[key]
		if same(old, cur) {
			continue
		}
		switch key {
		case "title", "description", "icons":
			c.add(false, "%s: %s changed", name, key)
		case "scope":
			c.add(true, "%s: needs the scope %s, not %s", name, printable(fmt.Sprint(cur)),
				printable(fmt.Sprint(old)))
		case "annotations":
			c.hints(name, object(old), object(cur))
		case "inputSchema":
			c.schema(name+" input", object(old), object(cur), input)
		case "outputSchema":
			switch {
			case cur == nil:
				c.add(true, "%s: no longer says what it answers with", name)
			case old == nil:
				c.add(false, "%s: now says what it answers with", name)
			default:
				c.schema(name+" output", object(old), object(cur), output)
			}
		default:
			c.add(true, "%s: %s changed, which this comparison does not know", name, printable(key))
		}
	}
}

// hint is what a hint of MCP says when a tool does not give it, and the value that a client that
// relies on it gets less freedom from.
var hint = map[string]struct{ absent, stricter bool }{
	"readOnlyHint":    {absent: false, stricter: false},
	"destructiveHint": {absent: true, stricter: true},
	"idempotentHint":  {absent: false, stricter: false},
	"openWorldHint":   {absent: true, stricter: true},
}

func (c *changes) hints(name string, before, after map[string]any) {
	for _, key := range keys(before, after) {
		if key == "title" {
			if !same(before[key], after[key]) {
				c.add(false, "%s: title changed", name)
			}
			continue
		}
		h, known := hint[key]
		if !known {
			if !same(before[key], after[key]) {
				c.add(true, "%s: %s changed, which this comparison does not know", name,
					printable(key))
			}
			continue
		}
		old, cur := boolean(before[key], h.absent), boolean(after[key], h.absent)
		if old != cur {
			c.add(cur == h.stricter, "%s: %s is now %t", name, key, cur)
		}
	}
}

// direction is which way the value of a schema travels.
type direction int

const (
	input  direction = iota // a client sends it
	output                  // a client reads it
)

// schema compares the schema at path, such as "whoami input.organization_id".
func (c *changes) schema(path string, before, after map[string]any, dir direction) {
	for _, key := range keys(before, after) {
		old, cur := before[key], after[key]
		if same(old, cur) {
			continue
		}
		switch key {
		case "description", "title", "examples", "$comment", "deprecated":
			c.add(false, "%s: %s changed", path, key)
		case "type":
			c.types(path, types(old), types(cur), dir)
		case "enum":
			c.enum(path, old, cur, dir)
		case "properties", "required":
			// Compared together, below.
		case "items":
			c.nested(path+"[]", key, path, old, cur, dir)
		case "additionalProperties":
			c.others(path, old, cur, dir)
		case "default":
			// A call that leaves the value out reaches the tool with another one.
			c.add(dir == input, "%s: default changed", path)
		default:
			// A keyword that limits values: adding one limits what a client may send, and dropping
			// one widens what it may read.
			switch {
			case old == nil:
				c.add(dir == input, "%s: %s added", path, printable(key))
			case cur == nil:
				c.add(dir == output, "%s: %s removed", path, printable(key))
			default:
				c.add(true, "%s: %s changed", path, printable(key))
			}
		}
	}
	c.properties(path, before, after, dir)
}

func (c *changes) properties(path string, before, after map[string]any, dir direction) {
	old, cur := object(before["properties"]), object(after["properties"])
	oldRequired, curRequired := listed(before["required"]), listed(after["required"])
	// Whether the old object took no property but those that it names.
	closed := before["additionalProperties"] == false
	for _, name := range keys(old, cur, oldRequired, curRequired) {
		at := path + "." + printable(name)
		_, had := old[name]
		_, has := cur[name]
		_, was := oldRequired[name]
		_, is := curRequired[name]
		switch {
		case had && !has:
			c.add(true, "%s: removed", at)
		case !had && has && dir == output:
			c.add(closed, "%s: new", at)
		case !had && has && is:
			c.add(true, "%s: new, and required", at)
		case !had && has && !closed:
			c.add(true, "%s: new, where other properties were taken", at)
		case !had && has:
			c.add(false, "%s: new, and optional", at)
		default:
			c.required(at, was, is, dir)
			c.property(at, old[name], cur[name], dir)
		}
	}
}

// schemaOf returns a schema as an object, and whether it is one. A schema may also be true, which
// takes every value as an empty object does, or false, which takes none.
func schemaOf(value any) (map[string]any, bool) {
	if value == true {
		return map[string]any{}, true
	}
	schema, ok := value.(map[string]any)
	return schema, ok
}

// property compares two schemas of a property.
func (c *changes) property(path string, old, cur any, dir direction) {
	before, beforeIsObject := schemaOf(old)
	after, afterIsObject := schemaOf(cur)
	switch {
	case beforeIsObject && afterIsObject:
		c.schema(path, before, after, dir)
	case !same(old, cur):
		c.add(true, "%s: schema changed", path)
	}
}

func (c *changes) required(path string, was, is bool, dir direction) {
	switch {
	case was == is:
	case is && dir == input:
		c.add(true, "%s: now required", path)
	case is:
		c.add(false, "%s: is now always there", path)
	case dir == input:
		c.add(false, "%s: now optional", path)
	default:
		c.add(true, "%s: may now be left out", path)
	}
}

func (c *changes) types(path string, old, cur []string, dir direction) {
	if slices.Equal(old, cur) {
		return // They are only written in another way.
	}
	// A value of an old type is refused unless a new type takes it too.
	narrowed := !covers(cur, old)
	c.add(narrowed || dir == output, "%s: type changed from %s to %s", path, anyOf(old), anyOf(cur))
}

// covers reports whether every value of the types of some is a value of the types of all. No types
// means any value.
func covers(all, some []string) bool {
	if len(all) == 0 {
		return true
	}
	if len(some) == 0 {
		return false
	}
	for _, t := range some {
		if !slices.Contains(all, t) && (t != "integer" || !slices.Contains(all, "number")) {
			return false
		}
	}
	return true
}

func anyOf(types []string) string {
	if len(types) == 0 {
		return "any"
	}
	return printable(strings.Join(types, " or "))
}

// types is the value of the keyword type, which is a name or a list of names, sorted.
func types(value any) []string {
	switch v := value.(type) {
	case string:
		return []string{v}
	case []any:
		var names []string
		for _, name := range v {
			names = append(names, fmt.Sprint(name))
		}
		slices.Sort(names)
		return names
	}
	return nil
}

func (c *changes) enum(path string, old, cur any, dir direction) {
	switch {
	case old == nil:
		c.add(dir == input, "%s: now accepts only %s", path, list(set(cur)))
		return
	case cur == nil:
		c.add(dir == output, "%s: no longer limited to a list of values", path)
		return
	}
	before, after := set(old), set(cur)
	gone, added := without(before, after), without(after, before)
	switch {
	case dir == input && len(gone) > 0:
		c.add(true, "%s: no longer accepts %s", path, list(gone))
	case dir == output && len(added) > 0:
		c.add(true, "%s: may now be %s", path, list(added))
	}
	switch {
	case dir == input && len(added) > 0:
		c.add(false, "%s: accepts %s too", path, list(added))
	case dir == output && len(gone) > 0:
		c.add(false, "%s: is no longer %s", path, list(gone))
	}
}

// nested compares the value of a keyword that holds a schema. Where one side holds none, the
// keyword only limits values, so adding it breaks a sender and dropping it breaks a reader.
func (c *changes) nested(path, key, parent string, old, cur any, dir direction) {
	before, beforeIsSchema := schemaOf(old)
	after, afterIsSchema := schemaOf(cur)
	switch {
	case beforeIsSchema && afterIsSchema:
		c.schema(path, before, after, dir)
	case old == nil:
		c.add(dir == input, "%s: %s added", parent, key)
	case cur == nil:
		c.add(dir == output, "%s: %s removed", parent, key)
	default:
		c.add(true, "%s: %s changed", parent, key)
	}
}

// others compares additionalProperties: absent or true takes any other property, false takes none,
// and a schema takes those that it describes. A reader that was told of no other property refuses
// one.
func (c *changes) others(path string, old, cur any, dir direction) {
	if old == true {
		old = nil
	}
	if cur == true {
		cur = nil
	}
	before, beforeIsSchema := old.(map[string]any)
	after, afterIsSchema := cur.(map[string]any)
	var breaking bool
	switch {
	case same(old, cur):
		return
	case beforeIsSchema && afterIsSchema:
		c.schema(path+".*", before, after, dir)
		return
	case dir == input:
		// What was taken is now refused, unless the change widens what is taken.
		breaking = old == nil || (beforeIsSchema && cur == false)
	default:
		// Other properties may now be there, or the values of a map may be of any kind or be gone.
		breaking = old == false || beforeIsSchema
	}
	c.add(breaking, "%s: additionalProperties changed", path)
}

// keys is the names in any of the objects, sorted.
func keys(objects ...map[string]any) []string {
	names := map[string]bool{}
	for _, o := range objects {
		for name := range o {
			names[name] = true
		}
	}
	return slices.Sorted(maps.Keys(names))
}

// set is the values of a list, by their JSON, which tells the number 1 from the text "1".
func set(value any) map[string]any {
	values, _ := value.([]any)
	out := map[string]any{}
	for _, v := range values {
		out[encode(v)] = v
	}
	return out
}

// listed is the names in a list, such as that of the keyword required.
func listed(value any) map[string]any {
	values, _ := value.([]any)
	out := map[string]any{}
	for _, v := range values {
		out[fmt.Sprint(v)] = v
	}
	return out
}

// without is the values of a that b does not hold.
func without(a, b map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range a {
		if _, ok := b[key]; !ok {
			out[key] = value
		}
	}
	return out
}

// list writes the values of a set.
func list(values map[string]any) string {
	var out []string
	for _, key := range keys(values) {
		out = append(out, printable(encode(values[key])))
	}
	return strings.Join(out, ", ")
}

func encode(value any) string {
	out, err := json.Marshal(value)
	if err != nil {
		return fmt.Sprint(value) // A value that was decoded from JSON always encodes.
	}
	return string(out)
}

func same(a, b any) bool { return encode(a) == encode(b) }

func object(value any) map[string]any {
	o, _ := value.(map[string]any)
	return o
}

func boolean(value any, absent bool) bool {
	if b, ok := value.(bool); ok {
		return b
	}
	return absent
}

// printable keeps a name of the snapshot, which a pull request writes, on its line.
func printable(s string) string {
	quoted := strconv.Quote(s)
	return strings.ReplaceAll(quoted[1:len(quoted)-1], `\"`, `"`)
}
