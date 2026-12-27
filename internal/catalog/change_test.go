package catalog

import (
	"encoding/json"
	"strings"
	"testing"
)

// changeFile returns a file with the write "op", the reads "get_thing" and "list_links", and the
// read "get_hidden" that is not exposed.
func changeFile() (File, map[string]Entry) {
	path := func(name string) Parameter {
		return Parameter{Name: name, In: "path", Required: true, Schema: json.RawMessage(`{}`)}
	}
	query := func(name string) Parameter {
		return Parameter{Name: name, In: "query", Schema: json.RawMessage(`{}`)}
	}
	object := json.RawMessage(`{"$ref":"#/$defs/Object"}`)
	read := Entry{Exposed: true, Tier: TierRead, Description: "Reads.", Fields: []string{"key"}}
	return File{
		Operations: []Definition{
			{
				ID: "op", Method: "PATCH", Path: "/v2/{env_id}/{thing_id}",
				Parameters: []Parameter{path("env_id"), path("thing_id")},
				Body:       &Body{Schema: object},
			},
			{
				ID: "get_thing", Method: "GET", Path: "/v2/{env_id}/{thing_id}",
				Parameters: []Parameter{path("env_id"), path("thing_id")}, Response: object,
			},
			{
				ID: "list_links", Method: "GET", Path: "/v2/{env_id}/links",
				Parameters: []Parameter{path("env_id"), query("key"), query("counted")},
				List:       ListArray,
				Response: json.RawMessage(
					`{"type":"array","items":{"$ref":"#/$defs/Object"}}`),
			},
			{ID: "get_hidden", Method: "GET", Path: "/v2/hidden", Response: object},
		},
		Schemas: map[string]json.RawMessage{
			"Object": json.RawMessage(`{"type":"object","properties":{
					"key":{"type":"string"},
					"tags":{"type":"array","items":{"type":"string"}},
					"rule":{"type":"object","properties":{"when":{"type":"string"}}},
					"actions":{"type":"object","additionalProperties":{"type":"object"}}}}`),
		},
	}, map[string]Entry{
		"get_thing": read, "list_links": read, "get_hidden": {Tier: TierRead, Reason: "a test"},
		"op": {Exposed: true, Tier: TierDataWrite, Description: "Writes.", Change: &Change{
			Kind: KindUpdate, Before: Lookup{Read: "get_thing"}, Access: true,
			Merge: []string{"actions.*"}, NullKeeps: []string{"tags", "rule.when"},
			Keys: []string{"key", "tags", "rule.when"},
			Along: []Along{{
				What: "links", Read: "list_links",
				With: map[string]any{"key": From("before.key"), "counted": true},
			}},
		}},
	}
}

func TestNewAcceptsAChange(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*Entry){
		"an update": func(*Entry) {},
		"an addition to a list": func(e *Entry) {
			e.Change = &Change{Kind: KindAdd, List: "tags", Before: Lookup{Read: "get_thing"}}
		},
		"a create that is looked up in a list": func(e *Entry) {
			e.Change = &Change{Kind: KindCreate, Idempotent: true, Before: Lookup{
				Read: "list_links", With: map[string]any{"key": From("body.key")},
				Exact: []string{"key"},
			}}
		},
		"no change at all": func(e *Entry) { e.Change = nil },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file, entries := changeFile()
			entry := entries["op"]
			change(&entry)
			entries["op"] = entry
			if _, err := New(file, entries); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestNewRefusesAChange(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]struct {
		change func(*Entry)
		want   string
	}{
		"not exposed": {
			func(e *Entry) { *e = Entry{Tier: e.Tier, Reason: "a test", Change: e.Change} },
			"the operation is not exposed",
		},
		"an admin operation": {
			func(e *Entry) { e.Tier, e.Change.Access = TierAdmin, false },
			"no tool applies a change of the tier admin",
		},
		"access of a policy write": {
			func(e *Entry) { e.Tier = TierPolicyWrite }, "Access, which only a data write needs",
		},
		"no kind": {
			func(e *Entry) { *e.Change = Change{Before: e.Change.Before} }, `there is no kind ""`,
		},
		"an idempotent update": {
			func(e *Entry) { e.Change.Idempotent = true }, "Idempotent, which is for a create",
		},
		"rules of a delete": {
			func(e *Entry) { e.Change.Kind = KindDelete }, "NullKeeps, which are for an update",
		},
		"a rule for nothing": {
			func(e *Entry) { e.Change.Merge = []string{"rule.then"} },
			`the body has no "rule.then"`,
		},
		"no list along": {
			func(e *Entry) { e.Change.Along = []Along{{What: "it", Read: "get_thing"}} },
			"Along: get_thing does not answer with a list",
		},
		"a key of nothing": {
			func(e *Entry) { e.Change.Keys = []string{"rule.then"} },
			`Keys: the body has no text at "rule.then"`,
		},
		"a key that is an object": {
			func(e *Entry) { e.Change.Keys = []string{"rule"} },
			`Keys: the body has no text at "rule"`,
		},
		"no read before": {
			func(e *Entry) { e.Change.Before.Read = "" }, `Before: "" is no exposed read`,
		},
		"a read that is not exposed": {
			func(e *Entry) { e.Change.Before.Read = "get_hidden" }, "is no exposed read",
		},
		"a write as a read": {
			func(e *Entry) { e.Change.Before.Read = "op" }, "is no exposed read",
		},
		"a parameter that the read has not": {
			func(e *Entry) { e.Change.Before.With = map[string]any{"page": true} },
			`get_thing takes no "page"`,
		},
		"a parameter that has no value": {
			func(e *Entry) {
				e.Change.Before.With = map[string]any{"thing_id": From("body.name")}
			}, `thing_id: there is no value at "body.name"`,
		},
		"a parameter that is an object": {
			func(e *Entry) {
				e.Change.Before.With = map[string]any{"thing_id": From("body.rule")}
			}, `there is no value at "body.rule"`,
		},
		"an object that is not there yet": {
			func(e *Entry) {
				e.Change.Before.With = map[string]any{"thing_id": From("before.key")}
			}, `there is no value at "before.key"`,
		},
		"a value from nowhere": {
			func(e *Entry) { e.Change.Before.With = map[string]any{"thing_id": From("key")} },
			`there is no value at "key"`,
		},
		"a text as a value": {
			func(e *Entry) { e.Change.Before.With = map[string]any{"thing_id": "body.key"} },
			"is a string, and not a From",
		},
		"an exact field that is no parameter": {
			func(e *Entry) { e.Change.Along[0].Exact = []string{"tags"} }, "Exact has tags",
		},
		"an exact parameter that is no field": {
			func(e *Entry) { e.Change.Along[0].Exact = []string{"counted"} }, "Exact has counted",
		},
		"one of what the read does not take": {
			func(e *Entry) { e.Change.Before.OneOf = []string{"key"} }, `get_thing takes no "key"`,
		},
		"a field that the read does not show": {
			func(e *Entry) { e.Change.Along[0].Show = []string{"secret"} }, `shows no "secret"`,
		},
		"what goes along with a create": {
			func(e *Entry) {
				e.Change.Kind, e.Change.Merge, e.Change.NullKeeps = KindCreate, nil, nil
			}, "is not there yet",
		},
		"a list of an update": {
			func(e *Entry) { e.Change.List = "tags" }, "a List, which is for the kinds",
		},
		"an addition to no list": {
			func(e *Entry) { *e.Change = Change{Kind: KindAdd, Before: e.Change.Before} },
			`do not both have the list ""`,
		},
		"a list without a name": {
			func(e *Entry) { e.Change.Along[0].What = "" }, "does not say what it lists",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file, entries := changeFile()
			entry := entries["op"]
			test.change(&entry)
			entries["op"] = entry
			refusesChange(t, file, entries, test.want)
		})
	}
}

func TestNewRefusesAChangeOfAnotherShape(t *testing.T) {
	t.Parallel()
	file, entries := changeFile()
	file.Operations[0].Body = nil
	*entries["op"].Change = Change{Kind: KindCreate, Before: Lookup{Read: "get_thing"}}
	refusesChange(t, file, entries, "is of the kind create, but the operation has no body")

	file, entries = changeFile()
	file.Operations[0].Parameters = file.Operations[0].Parameters[:1]
	refusesChange(t, file, entries, `get_thing needs "thing_id"`)
}

// refusesChange checks that New has one thing to say about the change of "op": want.
func refusesChange(t *testing.T, file File, entries map[string]Entry, want string) {
	t.Helper()
	_, err := New(file, entries)
	if err == nil {
		t.Fatal("no error")
	}
	if text := err.Error(); !strings.HasPrefix(text, `catalog: the change of "op"`) ||
		!strings.Contains(text, want) || strings.Contains(text, "\n") {
		t.Errorf("the error is %q, want one of the change with %q", text, want)
	}
}
