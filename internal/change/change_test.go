package change_test

import (
	"encoding/json"
	"maps"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/change"
)

// value decodes a JSON text as the server does, which keeps numbers as they are written.
func value(t *testing.T, text string) any {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var decoded any
	if err := decoder.Decode(&decoded); err != nil {
		t.Fatalf("decode %s: %v", text, err)
	}
	return decoded
}

func object(t *testing.T, text string) map[string]any {
	t.Helper()
	decoded, ok := value(t, text).(map[string]any)
	if !ok {
		t.Fatalf("not an object: %s", text)
	}
	return decoded
}

func list(t *testing.T, text string) []any {
	t.Helper()
	decoded, ok := value(t, text).([]any)
	if !ok {
		t.Fatalf("not a list: %s", text)
	}
	return decoded
}

func encode(t *testing.T, data any) string {
	t.Helper()
	encoded, err := json.Marshal(data)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return string(encoded)
}

// same fails when got is not the value of the JSON text want.
func same(t *testing.T, got any, want string) {
	t.Helper()
	if encoded, expected := encode(t, got), encode(t, value(t, want)); encoded != expected {
		t.Errorf("got  %s\nwant %s", encoded, expected)
	}
}

// unchanged fails when an argument is no longer what its text says.
func unchanged(t *testing.T, argument any, text string) {
	t.Helper()
	if !reflect.DeepEqual(argument, value(t, text)) {
		t.Errorf("the argument %s became %s", text, encode(t, argument))
	}
}

func TestUpdate(t *testing.T) {
	t.Parallel()
	resource := change.Rules{
		Merge: []string{"actions.*", "attributes.*", "roles.*", "relations.*"},
	}
	for _, test := range []struct {
		name, before, body, want string
		rules                    change.Rules
	}{
		{
			name:   "a field that is not sent stays",
			before: `{"a":1,"b":2}`, body: `{"b":3,"c":4}`, want: `{"a":1,"b":3,"c":4}`,
		},
		{
			name:   "a sent object replaces the whole one",
			before: `{"o":{"a":1,"b":2}}`, body: `{"o":{"b":3}}`, want: `{"o":{"b":3}}`,
		},
		{
			name:   "a sent list replaces the whole one",
			before: `{"l":[1,2]}`, body: `{"l":[3]}`, want: `{"l":[3]}`,
		},
		{
			name:   "null clears",
			before: `{"a":1,"b":2}`, body: `{"a":null}`, want: `{"a":null,"b":2}`,
		},
		{
			name:   "null keeps where the rules say so",
			before: `{"a":1,"o":{"x":{"k":1,"d":2}}}`,
			body:   `{"a":null,"n":null,"o":{"x":{"k":null}}}`,
			rules:  change.Rules{NullKeeps: []string{"a", "n", "o.*.k"}},
			want:   `{"a":1,"o":{"x":{"k":1}}}`,
		},
		{
			name:   "the actions of a resource type",
			before: `{"key":"doc","actions":{"read":{"name":"Read","d":1},"write":{}}}`,
			body:   `{"actions":{"read":{}}}`,
			rules:  resource,
			want:   `{"key":"doc","actions":{"read":{"name":"Read","d":1}}}`,
		},
		{
			name:   "a new action and a cleared field",
			before: `{"actions":{"read":{"name":"Read","d":1}}}`,
			body:   `{"actions":{"read":{"d":null},"list":{"name":"List"}}}`,
			rules:  resource,
			want:   `{"actions":{"read":{"name":"Read","d":null},"list":{"name":"List"}}}`,
		},
		{
			name:   "a merged object keeps what is not sent",
			before: `{"granted_to":{"users_with_role":[{"r":"a"}],"when":"x"}}`,
			body:   `{"granted_to":{"users_with_role":[{"r":"b"}]}}`,
			rules:  change.Rules{Merge: []string{"granted_to"}},
			want:   `{"granted_to":{"users_with_role":[{"r":"b"}],"when":"x"}}`,
		},
		{
			name:   "a merged path without an object in the state",
			before: `{"granted_to":null}`, body: `{"granted_to":{"a":1}}`,
			rules: change.Rules{Merge: []string{"granted_to"}},
			want:  `{"granted_to":{"a":1}}`,
		},
		{
			name:   "keys with dots and a key named star",
			before: `{"actions":{"a.b":{"name":"1"},"*":{"name":"2"}}}`,
			body:   `{"actions":{"a.b":{},"*":{}}}`,
			rules:  resource,
			want:   `{"actions":{"a.b":{"name":"1"},"*":{"name":"2"}}}`,
		},
		{
			name:   "a key with a dot is not two names",
			before: `{"a.b":{"x":1},"a":{"b":{"x":1}}}`,
			body:   `{"a.b":{"y":2},"a":{"b":{"y":2}}}`,
			rules:  change.Rules{Merge: []string{"a", "a.b"}},
			want:   `{"a.b":{"y":2},"a":{"b":{"x":1,"y":2}}}`,
		},
		{
			name:   "a big integer survives",
			before: `{"n":9007199254740993,"o":{"m":1}}`, body: `{"o":{"m":9007199254740993}}`,
			want: `{"n":9007199254740993,"o":{"m":9007199254740993}}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			before, body := object(t, test.before), object(t, test.body)
			same(t, change.Update(before, body, test.rules), test.want)
			unchanged(t, before, test.before)
			unchanged(t, body, test.body)
		})
	}
}

func TestAddAndRemove(t *testing.T) {
	t.Parallel()
	type edit func(map[string]any, string, []any) map[string]any
	for _, test := range []struct {
		name                string
		edit                edit
		before, items, want string
	}{
		{
			"add what is no text to nothing", change.Add, `{"p":[{"a":1}]}`, `["a"]`,
			`{"p":[{"a":1},"a"]}`,
		},
		{
			"add new ones once", change.Add,
			`{"k":1,"p":["a"]}`, `["b","a","b"]`, `{"k":1,"p":["a","b"]}`,
		},
		{"add to a missing list", change.Add, `{}`, `["a"]`, `{"p":["a"]}`},
		{"add to a nil list", change.Add, `{"p":null}`, `["a"]`, `{"p":["a"]}`},
		{"add nothing", change.Add, `{}`, `[]`, `{}`},
		{
			"remove all named", change.Remove,
			`{"p":["a","b","a","c"]}`, `["a","x"]`, `{"p":["b","c"]}`,
		},
		{"remove the last one", change.Remove, `{"p":["a"]}`, `["a"]`, `{"p":[]}`},
		{"remove from a missing list", change.Remove, `{"k":1}`, `["a"]`, `{"k":1}`},
		{"remove from a nil list", change.Remove, `{"p":null}`, `["a"]`, `{"p":null}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			before, items := object(t, test.before), list(t, test.items)
			same(t, test.edit(before, "p", items), test.want)
			unchanged(t, before, test.before)
			unchanged(t, items, test.items)
		})
	}
}

func TestDiff(t *testing.T) {
	t.Parallel()
	data := []string{"attributes", "users.*.attributes"}
	for _, test := range []struct {
		name, before, after, want string
	}{
		{"nothing changes", `{"a":1,"o":{}}`, `{"a":1,"o":{},"n":null}`, `null`},
		{
			"paths in order", `{"b":1,"a":{"z":1,"c":"x"}}`, `{"b":2,"a":{"z":2,"c":"y"}}`,
			`[{"path":"a.c","before":"x","after":"y"},{"path":"a.z","before":1,"after":2},
			  {"path":"b","before":1,"after":2}]`,
		},
		{
			"false, zero and empty text are visible", `{"a":true,"b":1,"c":"x","d":null}`,
			`{"a":false,"b":0,"c":"","d":false}`,
			`[{"path":"a","before":true,"after":false},{"path":"b","before":1,"after":0},
			  {"path":"c","before":"x","after":""},{"path":"d","after":false}]`,
		},
		{
			"an object comes and goes leaf by leaf", `{"o":{"a":1,"b":{"c":2}}}`, `{"p":{"d":3}}`,
			`[{"path":"o.a","before":1},{"path":"o.b.c","before":2},{"path":"p.d","after":3}]`,
		},
		{
			"an empty object against nothing", `{"a":{}}`, `{"b":{}}`,
			`[{"path":"a","before":{}},{"path":"b","after":{}}]`,
		},
		{
			"an object of nulls against nothing", `{}`, `{"a":{"x":null}}`,
			`[{"path":"a","after":{"x":null}}]`,
		},
		{
			"an object against another value", `{"a":{"x":1},"b":{}}`, `{"a":"y","b":[]}`,
			`[{"path":"a","before":{"x":1},"after":"y"},{"path":"b","before":{},"after":[]}]`,
		},
		{
			"texts are sets", `{"p":["c","a","b"],"q":["a"],"r":["a","b"]}`,
			`{"p":["d","b","e","d"],"q":null,"r":["b","a","a"]}`,
			`[{"path":"p","added":["d","e"],"removed":["a","c"]},{"path":"q","removed":["a"]}]`,
		},
		{"an empty list of texts is nothing", `{"a":[]}`, `{"b":[]}`, `null`},
		{
			"other lists in another order",
			`{"l":[{"r":["x","y"],"s":1},{"r":[]}],"n":[1,2]}`,
			`{"l":[{"r":[]},{"r":["y","x"],"s":1}],"n":[2,1]}`, `null`,
		},
		{
			"other lists that differ", `{"l":[1,1,2],"m":[{"a":1}]}`, `{"l":[1,2,2]}`,
			`[{"path":"l","before":[1,1,2],"after":[1,2,2]},{"path":"m","before":[{"a":1}]}]`,
		},
		{
			"order counts in data", `{"attributes":{"l":["a","b"],"m":[1]},"other":["a","b"]}`,
			`{"attributes":{"l":["b","a"],"m":[1]},"other":["b","a"]}`,
			`[{"path":"attributes.l","before":["a","b"],"after":["b","a"]}]`,
		},
		{
			"order counts in the data of items",
			`{"users":{"a.b":{"attributes":[1,2]}}}`, `{"users":{"a.b":{"attributes":[2,1]}}}`,
			`[{"path":"users.a.b.attributes","before":[1,2],"after":[2,1]}]`,
		},
		{
			"an empty list in data", `{"attributes":{}}`, `{"attributes":{"l":[]}}`,
			`[{"path":"attributes.l","after":[]}]`,
		},
		{
			"a name in data with a dot or a quote",
			`{"attributes":{"a":{"b":1},"\"a.b\"":1}}`, `{"attributes":{"a.b":1}}`,
			`[{"path":"attributes.\"\\\"a.b\\\"\"","before":1},{"path":"attributes.a.b","before":1},
			  {"path":"attributes.\"a.b\"","after":1}]`,
		},
		{
			"data is not interpreted", `{"attributes":{"last_action_at":1}}`,
			`{"attributes":{"last_action_at":2}}`,
			`[{"path":"attributes.last_action_at","before":1,"after":2}]`,
		},
		{
			"keys with dots and a key named star", `{"a.b":1,"*":1}`, `{"a.b":2,"*":2}`,
			`[{"path":"*","before":1,"after":2},{"path":"a.b","before":1,"after":2}]`,
		},
		{
			"numbers are compared as written", `{"n":9007199254740992,"m":1}`,
			`{"n":9007199254740993,"m":1.0}`,
			`[{"path":"m","before":1,"after":1.0},
			  {"path":"n","before":9007199254740992,"after":9007199254740993}]`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			before, after := object(t, test.before), object(t, test.after)
			got := encode(t, change.Diff(before, after, data))
			if want := wanted(t, test.want); got != want {
				t.Errorf("got  %s\nwant %s", got, want)
			}
			unchanged(t, before, test.before)
			unchanged(t, after, test.after)
		})
	}
}

// wanted writes the differences of a text as their type encodes them, with the fields in order.
func wanted(t *testing.T, text string) string {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var differences []change.Difference
	if err := decoder.Decode(&differences); err != nil {
		t.Fatalf("decode %s: %v", text, err)
	}
	return encode(t, differences)
}

func TestDifferenceJSON(t *testing.T) {
	t.Parallel()
	before := object(t, `{"a":1,"b":1,"c":1,"d":1}`)
	after := object(t, `{"a":false,"b":0,"c":"","d":[{}]}`)
	after["e"] = []any{}
	got := encode(t, change.Diff(before, after, []string{"e"}))
	want := `[{"path":"a","before":1,"after":false},{"path":"b","before":1,"after":0},` +
		`{"path":"c","before":1,"after":""},{"path":"d","before":1,"after":[{}]},` +
		`{"path":"e","after":[]}]`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

// TestDiffSaysWhatIsData has data that is there, that is new and that goes, and names like those of
// data outside of it.
func TestDiffSaysWhatIsData(t *testing.T) {
	t.Parallel()
	got := change.Diff(
		object(t, `{"attributes": {"a": 1, "c": {"d": 1}}, "role": "x", "x": {"attributes": 1}}`),
		object(t, `{"attributes": {"a": 2}, "role": "y", "x": {"attributes": 2},
			"users": {"u": {"attributes": {"b": [1]}, "name": "U"}}}`),
		[]string{"attributes", "users.*.attributes"},
	)
	free := map[string]bool{}
	for _, difference := range got {
		free[difference.Path] = difference.Free
	}
	want := map[string]bool{
		"attributes.a": true, "attributes.c.d": true, "users.u.attributes.b": true,
		"role": false, "x.attributes": false, "users.u.name": false,
	}
	if !maps.Equal(free, want) {
		t.Errorf("the differences are %v, want %v", free, want)
	}
}

// TestDiffOfNullInData compares the text, because decoding a difference would lose a null.
func TestDiffOfNullInData(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct{ before, after, want string }{
		"set to null": {
			`{"d":{"a":1}}`, `{"d":{"a":null,"b":null}}`,
			`[{"path":"d.a","before":1,"after":null},{"path":"d.b","after":null}]`,
		},
		"goes away": {
			`{"d":{"a":null,"b":{"c":null}}}`, `{"d":{"b":{}}}`,
			`[{"path":"d.a","before":null},{"path":"d.b.c","before":null}]`,
		},
		"becomes an object": {
			`{"d":{"a":null}}`, `{"d":{"a":{"b":1}}}`,
			`[{"path":"d.a","before":null,"after":{"b":1}}]`,
		},
		"stays":           {`{"d":{"a":null}}`, `{"d":{"a":null}}`, `null`},
		"outside of data": {`{"a":null}`, `{}`, `null`},
		"all of the data": {`{"d":null}`, `{}`, `null`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			before, after := object(t, test.before), object(t, test.after)
			if got := encode(t, change.Diff(before, after, []string{"d"})); got != test.want {
				t.Errorf("got  %s\nwant %s", got, test.want)
			}
		})
	}
}

func TestState(t *testing.T) {
	t.Parallel()
	data := []string{"attributes"}
	for _, test := range []struct {
		name, value, want string
	}{
		{"texts are sorted and doubles kept", `{"p":["b","a","b"]}`, `{"p":["a","b","b"]}`},
		{
			"fields that change without a write",
			`{"render_issue":1,"last_action_at":"x","k":9007199254740993}`,
			`{"k":9007199254740993}`,
		},
		{
			"keys of customers with the names of such fields",
			`{"actions":{"last_action_at":{"name":"a"}},"roles":{"render_issue":1}}`,
			`{"actions":{"last_action_at":{"name":"a"}},"roles":{"render_issue":1}}`,
		},
		{
			"data is unchanged",
			`{"attributes":{"l":["b","a"],"last_action_at":1,"o":[{"render_issue":2}]}}`,
			`{"attributes":{"l":["b","a"],"last_action_at":1,"o":[{"render_issue":2}]}}`,
		},
		{
			"a list of objects",
			`[{"k":"b","attributes":[2,1],"last_action_at":1},{"k":"a","attributes":[2,1]}]`,
			`[{"attributes":[2,1],"k":"a"},{"attributes":[2,1],"k":"b"}]`,
		},
		{"a plain value", `"x"`, `"x"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			argument := value(t, test.value)
			same(t, change.State(argument, data), test.want)
			unchanged(t, argument, test.value)
		})
	}
}

func TestStateOfEqualStates(t *testing.T) {
	t.Parallel()
	data := []string{"attributes"}
	state := func(text string) string { return encode(t, change.State(value(t, text), data)) }
	one := `{"associated_tenants":[{"tenant":"a","roles":["x","y"]},{"tenant":"b","roles":[]}],
		"attributes":{"l":[1,2]}}`
	two := `{"attributes":{"l":[1,2]},
		"associated_tenants":[{"roles":[],"tenant":"b"},{"roles":["y","x"],"tenant":"a"}]}`
	if state(one) != state(two) {
		t.Errorf("the same state differs:\n%s\n%s", state(one), state(two))
	}
	if reordered := strings.Replace(one, "[1,2]", "[2,1]", 1); state(one) == state(reordered) {
		t.Errorf("a reorder inside attributes does not show: %s", state(one))
	}
}

// TestStateEncodesEachItemOnce counts allocations, as encoding a value takes one at least. It must
// not run in parallel with other tests, whose allocations would count.
func TestStateEncodesEachItemOnce(t *testing.T) {
	items := make([]any, 1000)
	for i := range items {
		// Each is far from its place in the order.
		items[i] = strconv.Itoa(i * 7919 % len(items))
	}
	allocations := testing.AllocsPerRun(1, func() { change.State(items, nil) })
	// A sort that encodes what it compares takes 60 for each item, and more in a longer list.
	if allocations > float64(5*len(items)) {
		t.Errorf("the state of a list of %d takes %.0f allocations", len(items), allocations)
	}
}
