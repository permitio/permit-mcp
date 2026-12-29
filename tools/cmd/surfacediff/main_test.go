package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// base is a snapshot with one tool, which each test changes.
const base = `{
  "instructions": "Use it.",
  "tools": {
    "t": {
      "title": "T",
      "description": "Does a thing.",
      "scope": "permit:read",
      "annotations": {"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true},
      "inputSchema": {
        "type": "object",
        "additionalProperties": false,
        "properties": {
          "a": {"type": "string", "description": "A."},
          "any": true,
          "e": {"type": "string", "enum": ["x", "y"]},
          "f": {"type": "object", "additionalProperties": {"type": ["null", "string"]}},
          "g": {"type": "object"},
          "m": {"type": "string", "maxLength": 9},
          "n": {"type": ["null", "integer"]},
          "q": {"type": "integer", "enum": [1, 2]},
          "r": {"type": "array"},
          "z": {"type": "string", "default": "d"}
        },
        "required": ["a"]
      },
      "outputSchema": {
        "type": "object",
        "additionalProperties": false,
        "properties": {
          "a": {"type": "string"},
          "any": true,
          "anys": {"type": "array", "items": true},
          "e": {"type": "string", "enum": ["x", "y"]},
          "f": {"type": "object", "additionalProperties": {"type": "string"}},
          "l": {"type": "string", "maxLength": 9},
          "list": {"type": "array", "items": {
            "type": "object", "properties": {"id": {"type": "string"}}, "required": ["id"]
          }},
          "o": {"type": ["null", "string"]},
          "open": {"type": "object"}
        },
        "required": ["a", "o"]
      }
    }
  }
}`

// edit changes the value at a path of names, which a slash parts, of a decoded snapshot. A nil
// value removes the name.
type edit struct {
	path  string
	value any
}

// changed is base with the edits made to it.
func changed(t *testing.T, edits []edit) string {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(base), &doc); err != nil {
		t.Fatal(err)
	}
	for _, e := range edits {
		names := strings.Split(e.path, "/")
		at := doc
		for _, name := range names[:len(names)-1] {
			next, ok := at[name].(map[string]any)
			if !ok {
				t.Fatalf("base has no %s", e.path)
			}
			at = next
		}
		if e.value == nil {
			delete(at, names[len(names)-1])
		} else {
			at[names[len(names)-1]] = e.value
		}
	}
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// compared runs the command on two snapshots.
func compared(t *testing.T, before, after string) (int, string, string) {
	t.Helper()
	dir := t.TempDir()
	paths := []string{filepath.Join(dir, "old.json"), filepath.Join(dir, "new.json")}
	for i, content := range []string{before, after} {
		if err := os.WriteFile(paths[i], []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var stdout, stderr strings.Builder
	code := run(paths, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestEachKindOfChange(t *testing.T) {
	const (
		in    = "tools/t/inputSchema/"
		out   = "tools/t/outputSchema/"
		hints = "tools/t/annotations/"
	)
	str := map[string]any{"type": "string"}
	tool := map[string]any{"scope": "permit:read", "inputSchema": map[string]any{"type": "object"}}
	list := func(values ...string) []any {
		var out []any
		for _, v := range values {
			out = append(out, v)
		}
		return out
	}
	tests := []struct {
		name  string
		edits []edit
		want  []string // the lines, but for the last one, which counts them
	}{
		{name: "nothing changed"},
		{
			name: "a tool removed", edits: []edit{{"tools/t", nil}},
			want: []string{"BREAKING      t: removed"},
		},
		{
			name: "a tool added", edits: []edit{{"tools/u", tool}},
			want: []string{"non-breaking  u: added"},
		},
		{
			name: "a tool renamed", edits: []edit{{"tools/t", nil}, {"tools/u", tool}},
			want: []string{"BREAKING      t: removed", "non-breaking  u: added"},
		},
		{
			name: "a title changed", edits: []edit{{"tools/t/title", "U"}},
			want: []string{"non-breaking  t: title changed"},
		},
		{
			name: "a description changed", edits: []edit{{"tools/t/description", "Other."}},
			want: []string{"non-breaking  t: description changed"},
		},
		{
			name: "the instructions changed", edits: []edit{{"instructions", "Other."}},
			want: []string{"non-breaking  the server instructions changed"},
		},
		{
			name: "another scope", edits: []edit{{"tools/t/scope", "permit:admin"}},
			want: []string{"BREAKING      t: needs the scope permit:admin, not permit:read"},
		},
		{
			name: "a new optional input", edits: []edit{{in + "properties/b", str}},
			want: []string{"non-breaking  t input.b: new, and optional"},
		},
		{
			name:  "a new required input",
			edits: []edit{{in + "properties/b", str}, {in + "required", list("a", "b")}},
			want:  []string{"BREAKING      t input.b: new, and required"},
		},
		{
			name: "an input removed", edits: []edit{{in + "properties/e", nil}},
			want: []string{"BREAKING      t input.e: removed"},
		},
		{
			name: "an input made required", edits: []edit{{in + "required", list("a", "n")}},
			want: []string{"BREAKING      t input.n: now required"},
		},
		{
			name: "an input made optional", edits: []edit{{in + "required", nil}},
			want: []string{"non-breaking  t input.a: now optional"},
		},
		{
			name: "an input type narrowed", edits: []edit{{in + "properties/n/type", "integer"}},
			want: []string{"BREAKING      t input.n: type changed from integer or null to integer"},
		},
		{
			name:  "an input type widened",
			edits: []edit{{in + "properties/a/type", list("null", "string")}},
			want:  []string{"non-breaking  t input.a: type changed from string to null or string"},
		},
		{
			name:  "an input integer widened to a number",
			edits: []edit{{in + "properties/n/type", list("null", "number")}},
			want: []string{
				"non-breaking  t input.n: type changed from integer or null to null or number",
			},
		},
		{
			name:  "an input enum value removed",
			edits: []edit{{in + "properties/e/enum", list("x")}},
			want:  []string{`BREAKING      t input.e: no longer accepts "y"`},
		},
		{
			name:  "an input enum value added",
			edits: []edit{{in + "properties/e/enum", list("x", "y", "z")}},
			want:  []string{`non-breaking  t input.e: accepts "z" too`},
		},
		{
			name:  "an input limited to a list",
			edits: []edit{{in + "properties/a/enum", list("x")}},
			want:  []string{`BREAKING      t input.a: now accepts only "x"`},
		},
		{
			name: "an input no longer limited", edits: []edit{{in + "properties/e/enum", nil}},
			want: []string{"non-breaking  t input.e: no longer limited to a list of values"},
		},
		{
			name: "an output field removed", edits: []edit{{out + "properties/e", nil}},
			want: []string{"BREAKING      t output.e: removed"},
		},
		{
			name: "an output field added", edits: []edit{{out + "properties/b", str}},
			want: []string{"BREAKING      t output.b: new"},
		},
		{
			name: "an output field may be missing", edits: []edit{{out + "required", list("a")}},
			want: []string{"BREAKING      t output.o: may now be left out"},
		},
		{
			name:  "an output field always there",
			edits: []edit{{out + "required", list("a", "e", "o")}},
			want:  []string{"non-breaking  t output.e: is now always there"},
		},
		{
			name: "an output type narrowed", edits: []edit{{out + "properties/o/type", "string"}},
			want: []string{"BREAKING      t output.o: type changed from null or string to string"},
		},
		{
			name:  "an output type widened",
			edits: []edit{{out + "properties/a/type", list("null", "string")}},
			want:  []string{"BREAKING      t output.a: type changed from string to null or string"},
		},
		{
			name:  "an output enum value added",
			edits: []edit{{out + "properties/e/enum", list("x", "y", "z")}},
			want:  []string{`BREAKING      t output.e: may now be "z"`},
		},
		{
			name:  "an output enum value removed",
			edits: []edit{{out + "properties/e/enum", list("x")}},
			want:  []string{`non-breaking  t output.e: is no longer "y"`},
		},
		{
			name: "a field of the items of a list removed",
			edits: []edit{
				{out + "properties/list/items/properties/id", nil},
				{out + "properties/list/items/required", nil},
			},
			want: []string{"BREAKING      t output.list[].id: removed"},
		},
		{
			name: "the output schema removed", edits: []edit{{"tools/t/outputSchema", nil}},
			want: []string{"BREAKING      t: no longer says what it answers with"},
		},
		{
			name: "other inputs now taken", edits: []edit{{in + "additionalProperties", true}},
			want: []string{"non-breaking  t input: additionalProperties changed"},
		},
		{
			name:  "other inputs now refused",
			edits: []edit{{in + "properties/g/additionalProperties", false}},
			want:  []string{"BREAKING      t input.g: additionalProperties changed"},
		},
		{
			name:  "the values of a map input narrowed",
			edits: []edit{{in + "properties/f/additionalProperties/type", "string"}},
			want: []string{
				"BREAKING      t input.f.*: type changed from null or string to string",
			},
		},
		{
			name:  "the values of a map output no longer typed",
			edits: []edit{{out + "properties/f/additionalProperties", nil}},
			want:  []string{"BREAKING      t output.f: additionalProperties changed"},
		},
		{
			name:  "other output fields now allowed",
			edits: []edit{{out + "additionalProperties", nil}},
			want:  []string{"BREAKING      t output: additionalProperties changed"},
		},
		{
			name:  "a hint that the tool only reads dropped",
			edits: []edit{{hints + "readOnlyHint", nil}},
			want:  []string{"BREAKING      t: readOnlyHint is now false"},
		},
		{
			name: "a tool that may now destroy", edits: []edit{{hints + "destructiveHint", true}},
			want: []string{"BREAKING      t: destructiveHint is now true"},
		},
		{
			name:  "a call no longer safe to repeat",
			edits: []edit{{hints + "idempotentHint", false}},
			want:  []string{"BREAKING      t: idempotentHint is now false"},
		},
		{
			name:  "a tool that no longer reaches out",
			edits: []edit{{hints + "openWorldHint", false}},
			want:  []string{"non-breaking  t: openWorldHint is now false"},
		},
		{
			name:  "a limit added to an input",
			edits: []edit{{in + "properties/a/maxLength", 3}},
			want:  []string{"BREAKING      t input.a: maxLength added"},
		},
		{
			name:  "a limit of an input removed",
			edits: []edit{{in + "properties/m/maxLength", nil}},
			want:  []string{"non-breaking  t input.m: maxLength removed"},
		},
		{
			name:  "a format of an output added",
			edits: []edit{{out + "properties/a/format", "uuid"}},
			want:  []string{"non-breaking  t output.a: format added"},
		},
		{
			name:  "the description of a field changed",
			edits: []edit{{in + "properties/a/description", "B."}},
			want:  []string{"non-breaking  t input.a: description changed"},
		},
		{
			name:  "a field of a tool that is not known",
			edits: []edit{{"tools/t/execution", str}},
			want: []string{
				"BREAKING      t: execution changed, which this comparison does not know",
			},
		},
		{
			name:  "a field added to an output object that is open",
			edits: []edit{{out + "properties/open/properties", map[string]any{"k": str}}},
			want:  []string{"non-breaking  t output.open.k: new"},
		},
		{
			name:  "an input added to an object that took any property",
			edits: []edit{{in + "properties/g/properties", map[string]any{"k": str}}},
			want:  []string{"BREAKING      t input.g.k: new, where other properties were taken"},
		},
		{
			name:  "the default of an input removed",
			edits: []edit{{in + "properties/z/default", nil}},
			want:  []string{"BREAKING      t input.z: default changed"},
		},
		{
			name: "a default added to an input", edits: []edit{{in + "properties/a/default", "d"}},
			want: []string{"BREAKING      t input.a: default changed"},
		},
		{
			name:  "a default added to an output",
			edits: []edit{{out + "properties/a/default", "d"}},
			want:  []string{"non-breaking  t output.a: default changed"},
		},
		{
			name: "an input that takes nothing now", edits: []edit{{in + "properties/a", false}},
			want: []string{"BREAKING      t input.a: schema changed"},
		},
		{
			// The snapshot has true for a field of the type any.
			name:  "a description on a field of any kind",
			edits: []edit{{out + "properties/any", map[string]any{"description": "What it is."}}},
			want:  []string{"non-breaking  t output.any: description changed"},
		},
		{
			name: "a description on items of any kind",
			edits: []edit{
				{out + "properties/anys/items", map[string]any{"description": "What they are."}},
			},
			want: []string{"non-breaking  t output.anys[]: description changed"},
		},
		{
			name:  "a type for a field of any kind",
			edits: []edit{{out + "properties/any", str}},
			want:  []string{"BREAKING      t output.any: type changed from any to string"},
		},
		{
			name: "types that are only written in another way",
			edits: []edit{
				{in + "properties/a/type", list("string")},
				{in + "properties/n/type", list("integer", "null")},
				{out + "properties/o/type", list("string", "null")},
			},
		},
		{
			name:  "enum numbers that became texts",
			edits: []edit{{in + "properties/q/enum", list("1", "2")}},
			want: []string{
				"BREAKING      t input.q: no longer accepts 1, 2",
				`non-breaking  t input.q: accepts "1", "2" too`,
			},
		},
		{
			name: "a limit of an input changed", edits: []edit{{in + "properties/m/maxLength", 3}},
			want: []string{"BREAKING      t input.m: maxLength changed"},
		},
		{
			name:  "a limit of an output removed",
			edits: []edit{{out + "properties/l/maxLength", nil}},
			want:  []string{"BREAKING      t output.l: maxLength removed"},
		},
		{
			name: "an output no longer limited", edits: []edit{{out + "properties/e/enum", nil}},
			want: []string{"BREAKING      t output.e: no longer limited to a list of values"},
		},
		{
			name: "a type for an input of any kind", edits: []edit{{in + "properties/any", str}},
			want: []string{"BREAKING      t input.any: type changed from any to string"},
		},
		{
			name: "the items of an input limited", edits: []edit{{in + "properties/r/items", str}},
			want: []string{"BREAKING      t input.r: items added"},
		},
		{
			name:  "the items of an output no longer described",
			edits: []edit{{out + "properties/list/items", nil}},
			want:  []string{"BREAKING      t output.list: items removed"},
		},
		{
			name:  "a map input that takes nothing now",
			edits: []edit{{in + "properties/f/additionalProperties", false}},
			want:  []string{"BREAKING      t input.f: additionalProperties changed"},
		},
		{
			name: "a hint that is not known", edits: []edit{{hints + "newHint", true}},
			want: []string{
				"BREAKING      t: newHint changed, which this comparison does not know",
			},
		},
		{
			name: "a key of the snapshot that is not known", edits: []edit{{"prompts", str}},
			want: []string{"BREAKING      prompts changed, which this comparison does not know"},
		},
		{
			name:  "a name with a line break",
			edits: []edit{{"tools/u\n::error::", tool}},
			want:  []string{`non-breaking  u\n::error::: added`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code, stdout, stderr := compared(t, base, changed(t, tt.edits))
			if code != exitCompared || stderr != "" {
				t.Fatalf("exit %d: %s", code, stderr)
			}
			lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
			if got := lines[:len(lines)-1]; strings.Join(got, "\n") != strings.Join(tt.want, "\n") {
				t.Errorf(
					"got:\n%s\nwant:\n%s",
					strings.Join(got, "\n"),
					strings.Join(tt.want, "\n"),
				)
			}
		})
	}
}

func TestSummaryCountsTheChanges(t *testing.T) {
	_, stdout, _ := compared(t, base, base)
	if stdout != "Changes of what clients see: none.\n" {
		t.Errorf("no change is said as %q", stdout)
	}
	_, stdout, _ = compared(t, base, changed(t, []edit{
		{"instructions", "Other."}, {"tools/t/scope", "permit:admin"},
	}))
	// What can break a client is said first.
	const want = "BREAKING      t: needs the scope permit:admin, not permit:read\n" +
		"non-breaking  the server instructions changed\n" +
		"Changes of what clients see: 2, of which 1 BREAKING.\n"
	if stdout != want {
		t.Errorf("got %q, want %q", stdout, want)
	}
}

func TestNotCompared(t *testing.T) {
	for name, contents := range map[string][2]string{
		"the old is not JSON":   {"nope", base},
		"the new is not JSON":   {base, "nope"},
		"the old has no tools":  {"{}", base},
		"the new has no tools":  {base, `{"instructions":"i"}`},
		"tools are not objects": {base, `{"tools":{"t":1}}`},
		"two documents":         {base, base + base},
	} {
		t.Run(name, func(t *testing.T) {
			code, stdout, stderr := compared(t, contents[0], contents[1])
			if code != exitNotCompared || stdout != "" || stderr == "" {
				t.Errorf("exit %d, output %q, errors %q", code, stdout, stderr)
			}
		})
	}
	var stdout, stderr strings.Builder
	for _, args := range [][]string{nil, {"one"}, {"missing.json", "missing.json"}} {
		if code := run(args, &stdout, &stderr); code != exitNotCompared {
			t.Errorf("%q: exit %d", args, code)
		}
	}
}
