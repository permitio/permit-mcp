package catalog

import (
	"encoding/json"
	"strings"
	"testing"
)

// changeFile returns a file with the write "op", the reads "get_thing", "get_nested" and
// "list_links", and the read "get_hidden" that is not exposed.
func changeFile() (File, map[string]Entry) {
	path := func(name string) Parameter {
		return Parameter{Name: name, In: "path", Required: true, Schema: json.RawMessage(`{}`)}
	}
	query := func(name string) Parameter {
		return Parameter{Name: name, In: "query", Schema: json.RawMessage(`{}`)}
	}
	object := json.RawMessage(`{"$ref":"#/$defs/Object"}`)
	read := Entry{Exposed: true, Tier: TierRead, Description: "Reads.", Fields: []string{"key"}}
	links := read
	links.Fields = []string{"id", "key"}
	return File{
		Operations: []Definition{
			{
				ID: "op", Method: "PATCH", Path: "/v2/{env_id}/{thing_id}",
				Parameters: []Parameter{path("env_id"), path("thing_id"), query("force")},
				Body:       &Body{Schema: object},
			},
			{
				ID: "get_thing", Method: "GET", Path: "/v2/{env_id}/{thing_id}",
				Parameters: []Parameter{path("env_id"), path("thing_id")}, Response: object,
			},
			{
				ID: "list_links", Method: "GET", Path: "/v2/{env_id}/links",
				Parameters: []Parameter{
					path("env_id"), query("key"), query("counted"), query("page"),
				},
				List: ListArray,
				Response: json.RawMessage(
					`{"type":"array","items":{"$ref":"#/$defs/Object"}}`),
			},
			{ID: "get_hidden", Method: "GET", Path: "/v2/hidden", Response: object},
			{
				ID: "get_nested", Method: "GET", Path: "/v2/nested",
				Response: json.RawMessage(`{"type":"object","properties":{
					"key":{"type":"string"},"tags":{"type":"array","items":{"type":"string"}},
					"links":{"type":"object","additionalProperties":{"type":"object",
						"properties":{"to":{"type":"string"}}}},
					"held":{"type":"object","properties":{"thing":{"$ref":"#/$defs/Object"},
						"things":{"type":"array","items":{"$ref":"#/$defs/Object"}},
						"part":{"$ref":"#/$defs/Part"}}}}}`),
			},
		},
		Schemas: map[string]json.RawMessage{
			"Object": json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{
					"id":{"type":"string"},"key":{"type":"string"},
					"tags":{"type":"array","items":{"type":"string"}},
					"rule":{"type":"object","properties":{"when":{"type":"string"}}},
					"actions":{"type":"object","additionalProperties":{"type":"object",
						"properties":{"id":{"type":"string"}}}},
					"links":{"type":"object","additionalProperties":{"anyOf":[
						{"type":"string"},{"type":"null"}]}},
					"parts":{"type":"array","items":{"$ref":"#/$defs/Part"}}}}`),
			"Part": json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{
					"key":{"type":"string"},"size":{"type":"integer"},
					"tags":{"type":"array","items":{"type":"string"}}}}`),
		},
	}, map[string]Entry{
		"get_thing": read, "list_links": links, "get_nested": read,
		"get_hidden": {Tier: TierRead, Reason: "a test"},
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

// bulkChange is a change of the things that the list "parts" of the body names by their keys.
func bulkChange() *Change {
	return &Change{
		Kind: KindReplace, Items: "body.parts", Same: []string{"key"},
		Resets: map[string]any{"tags": nil}, Keys: []string{"tags"}, NullKeeps: []string{"size"},
		Before: Lookup{Read: "get_thing", With: map[string]any{"thing_id": From("body.key")}},
	}
}

// objectsChange is a change that adds objects to the list "parts".
func objectsChange() *Change {
	return &Change{
		Kind: KindAdd, List: "parts", Before: Lookup{Read: "get_thing"},
		Objects: &Objects{
			In: "body.parts", Type: "key", Value: "size",
			IDs: map[string]string{"one": "key", "other": "tags"},
		},
	}
}

// matchChange is a delete of what has the key and the time of the body.
func matchChange() *Change {
	return &Change{Kind: KindDelete, Before: Lookup{
		Read: "list_links", Match: map[string]From{"key": "body.rule.when"}, Exact: []string{"key"},
	}}
}

// heldChange is a change of what get_nested has further down, at the path.
func heldChange(kind Kind, at string) *Change {
	return &Change{Kind: kind, At: at, Keys: []string{"key"}, Before: Lookup{Read: "get_nested"}}
}

func TestNewAcceptsAChange(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*Entry){
		"an update": func(*Entry) {},
		"an addition to a list": func(e *Entry) {
			e.Change = &Change{Kind: KindAdd, List: "tags", Before: Lookup{Read: "get_thing"}}
		},
		"an addition of objects": func(e *Entry) { e.Change = objectsChange() },
		"an addition of an object that is the body": func(e *Entry) {
			e.Change = objectsChange()
			*e.Change.Objects = Objects{In: "body", IDs: map[string]string{"": "key"}}
		},
		"a removal of objects": func(e *Entry) {
			e.Change = objectsChange()
			e.Change.Kind = KindRemove
		},
		"a create with objects": func(e *Entry) {
			e.Change = objectsChange()
			e.Change.Kind = KindCreate
		},
		"an addition to what may not be there": func(e *Entry) {
			e.Change = objectsChange()
			e.Change.Before.With = map[string]any{"thing_id": From("body.key")}
			e.Change.New = "body.rule.when"
		},
		"an object that is matched in a list": func(e *Entry) { e.Change = matchChange() },
		"an object that the path names": func(e *Entry) {
			e.Change.Before.With = map[string]any{"thing_id": From("path.thing_id")}
			e.Change.Along[0].With["key"] = From("path.env_id")
		},
		"an object in a list that the path names": func(e *Entry) {
			e.Change = matchChange()
			e.Change.Before.Match["key"] = "path.thing_id"
		},
		"an update of what is further down": func(e *Entry) {
			e.Change = heldChange(KindUpdate, "held.thing")
			e.Change.Resets = map[string]any{"tags": nil}
		},
		"an addition to a list of objects": func(e *Entry) {
			e.Change = heldChange(KindAdd, "held.things")
		},
		"a removal from a list of objects": func(e *Entry) {
			e.Change = heldChange(KindRemove, "held.things")
		},
		"a create that is looked up in a list": func(e *Entry) {
			e.Change = &Change{Kind: KindCreate, Idempotent: true, Before: Lookup{
				Read: "list_links", With: map[string]any{"key": From("body.key")},
				Exact: []string{"key"},
			}}
		},
		"an update that deletes parts": func(e *Entry) {
			e.Change.Along = []Along{
				{
					What: "links of an action", Of: "actions", Read: "list_links",
					With: map[string]any{"key": From("part.id")},
				},
				{
					What: "links with the key of an action", Of: "actions", Read: "list_links",
					With: map[string]any{"key": From("part.key")},
				},
				{What: "links that use an action", Of: "actions", Scan: true, Read: "list_links"},
			}
		},
		"a delete with all parts": func(e *Entry) {
			*e.Change = Change{Kind: KindDelete, Before: e.Change.Before, Along: []Along{
				{
					What: "links of an action", Of: "actions", Read: "list_links",
					With: map[string]any{"key": From("part.id")},
				},
				{What: "links that use any part", Scan: true, Read: "list_links"},
			}}
		},
		"a delete of one part": func(e *Entry) {
			*e.Change = Change{
				Kind: KindDelete, Before: e.Change.Before,
				Part: &Part{Of: "actions", By: "thing_id"},
				Along: []Along{
					{
						What: "links of the action", Of: "actions", Read: "list_links",
						With: map[string]any{"key": From("part.key")},
					},
					{What: "links that use it", Of: "actions", Scan: true, Read: "list_links"},
				},
			}
		},
		"a part that is a text": func(e *Entry) {
			*e.Change = Change{
				Kind: KindDelete, Before: e.Change.Before, Part: &Part{Of: "links", By: "thing_id"},
				Along: []Along{{What: "all", Of: "links", Scan: true, Read: "list_links"}},
			}
		},
		"a type that Permit makes itself": func(e *Entry) {
			e.Change.Before.With = map[string]any{"thing_id": "__user"}
		},
		"a text that the object has further down": func(e *Entry) {
			e.Change.Before.Read, e.Change.Along = "get_nested", nil
			e.Change.Nested = []string{"links.*.to"}
		},
		// An update of what is there, with what goes along, and a create when there is nothing.
		"a replacement":         func(e *Entry) { e.Change.Kind = KindReplace },
		"no change at all":      func(e *Entry) { e.Change = nil },
		"a replacement of many": func(e *Entry) { e.Change = bulkChange() },
		"an admin operation":    func(e *Entry) { e.Tier, e.Change.Access = TierAdmin, false },
		"warnings": func(e *Entry) {
			e.Change.Warnings = []Warning{
				{Text: "Always."},
				{When: "thing_id", Text: "With a parameter."},
				{When: "body.rule.when", Text: "With a field of the body."},
				{When: "body.parts.size", Text: "With a field of an item."},
			}
		},
		"fields that nobody may send": func(e *Entry) {
			e.Refused = []string{"force", "body.parts.size"}
		},
		"a delete of many that a text names": func(e *Entry) {
			e.Change = &Change{Kind: KindDelete, Items: "body.tags", Idempotent: true}
			e.Change.Before = Lookup{
				Read: "get_thing", With: map[string]any{"thing_id": From("body")},
			}
		},
		// Its one object is the only item, without a total.
		"one object along": func(e *Entry) {
			e.Change.Along = []Along{{What: "it", Read: "get_thing"}}
		},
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
		"access of an admin operation": {
			func(e *Entry) { e.Tier = TierAdmin }, "Access, which only a data write needs",
		},
		"a warning without a text": {
			func(e *Entry) { e.Change.Warnings = []Warning{{When: "body.key"}} },
			"has a warning without a text",
		},
		"a warning about no parameter": {
			func(e *Entry) { e.Change.Warnings = []Warning{{"key", "It."}} },
			`Warnings: the operation takes no "key"`,
		},
		"a warning about nothing in the body": {
			func(e *Entry) { e.Change.Warnings = []Warning{{"body.rule.then", "It."}} },
			`Warnings: the operation takes no "body.rule.then"`,
		},
		"a warning about what nobody may send": {
			func(e *Entry) {
				e.Refused = []string{"body.parts.size"}
				e.Change.Warnings = []Warning{{"body.parts.size", "It."}}
			}, `Warnings: the operation takes no "body.parts.size"`,
		},
		"a task that is none": {
			func(e *Entry) { e.Change.Task = true }, "has Task, and the answer has no task",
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
			func(e *Entry) { e.Change.Kind = KindDelete },
			"NullKeeps or Adds, which are for an update",
		},
		"an addition of nothing": {
			func(e *Entry) { e.Change.Adds = []string{"rules"} }, `the body has no "rules"`,
		},
		"an addition of a delete": {
			func(e *Entry) {
				*e.Change = Change{
					Kind: KindDelete, Before: e.Change.Before, Adds: []string{"tags"}, Access: true,
				}
			}, "NullKeeps or Adds, which are for an update",
		},
		"a rule for nothing": {
			func(e *Entry) { e.Change.Merge = []string{"rule.then"} },
			`the body has no "rule.then"`,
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
		"a value that the path does not have": {
			func(e *Entry) {
				e.Change.Before.With = map[string]any{"thing_id": From("path.key")}
			}, `there is no value at "path.key"`,
		},
		"a value of the query": {
			func(e *Entry) {
				e.Change.Before.With = map[string]any{"thing_id": From("path.force")}
			}, `there is no value at "path.force"`,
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
		"objects of an update": {
			func(e *Entry) { e.Change = objectsChange(); e.Change.Kind = KindUpdate },
			"has Objects, which are for a create, an add or a remove",
		},
		"objects of many items": {
			func(e *Entry) {
				objects := objectsChange()
				e.Change = bulkChange()
				*e.Change = Change{
					Kind: KindAdd, Items: "body.parts", Before: e.Change.Before,
					List: "tags", Objects: objects.Objects,
				}
			}, "has Objects, which are for a create, an add or a remove",
		},
		"objects without an id": {
			func(e *Entry) { e.Change = objectsChange(); e.Change.Objects.IDs = nil },
			"Objects: IDs needs a field for each Type",
		},
		"objects with a type and one id for all": {
			func(e *Entry) {
				e.Change = objectsChange()
				e.Change.Objects.IDs = map[string]string{"": "key"}
			}, "Objects: IDs needs a field for each Type",
		},
		"objects with ids by a type that is not said": {
			func(e *Entry) { e.Change = objectsChange(); e.Change.Objects.Type = "" },
			"Objects: IDs needs a field for each Type",
		},
		"objects that are not in the body": {
			func(e *Entry) { e.Change = objectsChange(); e.Change.Objects.In = "body.things" },
			`Objects: the body and the list "parts" do not both have`,
		},
		"objects from elsewhere": {
			func(e *Entry) { e.Change = objectsChange(); e.Change.Objects.In = "before.parts" },
			`Objects: the body and the list "parts" do not both have`,
		},
		"objects that are not in the object": {
			func(e *Entry) { e.Change = objectsChange(); e.Change.List = "actions" },
			`Objects: the body and the list "actions" do not both have`,
		},
		"objects without their value": {
			func(e *Entry) { e.Change = objectsChange(); e.Change.Objects.Value = "level" },
			`Objects: the body and the list "parts" do not both have "level"`,
		},
		"a new name of an update": {
			func(e *Entry) { e.Change.New = "body.key" }, "has New, which is for an add",
		},
		"a new name beside no other": {
			func(e *Entry) { e.Change = objectsChange(); e.Change.New = "body.key" },
			"has New, which is for an add",
		},
		"a new name that is not in the body": {
			func(e *Entry) {
				e.Change = objectsChange()
				e.Change.Before.With = map[string]any{"thing_id": From("body.key")}
				e.Change.New = "body.name"
			}, `New: the body has no text at "body.name"`,
		},
		"a match in what is no list": {
			func(e *Entry) { e.Change = matchChange(); e.Change.Before.Read = "get_nested" },
			"get_nested has no pages to look through",
		},
		"a match by a field that the read does not show": {
			func(e *Entry) {
				e.Change = matchChange()
				e.Change.Before.Match = map[string]From{"rule.when": "body.key"}
				e.Change.Before.Exact = nil
			}, `list_links shows no "rule.when"`,
		},
		"a match with nothing": {
			func(e *Entry) {
				e.Change = matchChange()
				e.Change.Before.Match["key"] = "body.name"
			}, `there is no value at "body.name"`,
		},
		"a match from elsewhere": {
			func(e *Entry) {
				e.Change = matchChange()
				e.Change.Before.Match["key"] = "before.key"
			}, `there is no value at "before.key"`,
		},
		"a match with what is not in the path": {
			func(e *Entry) {
				e.Change = matchChange()
				e.Change.Before.Match["key"] = "path.key"
			}, `there is no value at "path.key"`,
		},
		"a match with a part of an argument": {
			func(e *Entry) {
				e.Change = matchChange()
				e.Change.Before.Match["key"] = "path.thing_id.key"
			}, `there is no value at "path.thing_id.key"`,
		},
		"a create of what is further down": {
			func(e *Entry) { e.Change = heldChange(KindCreate, "held.thing") },
			"has At, which is for an update, add or remove of one object",
		},
		"many of what is further down": {
			func(e *Entry) {
				e.Change = bulkChange()
				e.Change.At = "held.thing"
			}, "has At, which is for an update, add or remove of one object",
		},
		"another list of what is further down": {
			func(e *Entry) {
				e.Change = heldChange(KindAdd, "held.things")
				e.Change.List = "tags"
			}, "has At, which goes with none of List, Merge, NullKeeps, Adds and Nested",
		},
		"a rule for what is further down": {
			func(e *Entry) {
				e.Change = heldChange(KindUpdate, "held.thing")
				e.Change.NullKeeps = []string{"tags"}
			}, "has At, which goes with none of List, Merge, NullKeeps, Adds and Nested",
		},
		"an update of nothing further down": {
			func(e *Entry) { e.Change = heldChange(KindUpdate, "held.rule") },
			`At: the object has no "actions" of the body at "held.rule"`,
		},
		"an update of something else further down": {
			func(e *Entry) { e.Change = heldChange(KindUpdate, "held.part") },
			`At: the object has no "actions" of the body at "held.part"`,
		},
		"an addition of what has no keys": {
			func(e *Entry) {
				e.Change = heldChange(KindAdd, "held.things")
				e.Change.Keys = nil
			}, "At: no Keys tell one of the list from another",
		},
		"an update of many of what is further down": {
			func(e *Entry) {
				e.Change = heldChange(KindUpdate, "held.thing")
				e.Change.Items, e.Change.Before = "body.parts", bulkChange().Before
			}, "has At, which is for an update, add or remove of one object",
		},
		"an addition to a list of something else": {
			func(e *Entry) {
				e.Change = heldChange(KindAdd, "held.part")
				e.Change.Keys = []string{"rule.when"}
			}, `At: the object has no "rule.when" of the body at "held.part"`,
		},
		"a reset of an addition": {
			func(e *Entry) {
				e.Change = heldChange(KindAdd, "held.things")
				e.Change.Resets = map[string]any{"tags": nil}
			}, "Same or Resets, which are for Items of the kind replace",
		},
		"a reset of nothing further down": {
			func(e *Entry) {
				e.Change = heldChange(KindUpdate, "held.thing")
				e.Change.Resets = map[string]any{"name": nil}
			}, `the body has no "name"`,
		},
		"a match of what goes along": {
			func(e *Entry) {
				e.Change.Along[0].Match = map[string]From{"key": "body.key"}
			}, "Match, which is for Before",
		},
		"parts of an addition": {
			func(e *Entry) {
				*e.Change = Change{Kind: KindAdd, List: "tags", Before: e.Change.Before}
				e.Change.Along = []Along{{What: "a", Of: "actions", Scan: true, Read: "list_links"}}
			}, `no parts go at "actions"`,
		},
		"parts that are none": {
			func(e *Entry) { e.Change.Along[0].Of = "tags" }, `no parts go at "tags"`,
		},
		"parts that are none, of a delete": {
			func(e *Entry) {
				*e.Change = Change{Kind: KindDelete, Before: e.Change.Before}
				e.Change.Along = []Along{{What: "a", Of: "tags", Scan: true, Read: "list_links"}}
			}, `no parts go at "tags"`,
		},
		"one part of an update": {
			func(e *Entry) { e.Change.Part = &Part{Of: "actions", By: "thing_id"} },
			"has a Part, which is for a delete of one object",
		},
		"one part of what has none": {
			func(e *Entry) {
				*e.Change = Change{Kind: KindDelete, Before: e.Change.Before}
				e.Change.Part = &Part{Of: "tags", By: "thing_id"}
			}, `Part: the object has no parts at "tags"`,
		},
		"one part that no argument names": {
			func(e *Entry) {
				*e.Change = Change{Kind: KindDelete, Before: e.Change.Before}
				e.Change.Part = &Part{Of: "actions", By: "action_id"}
			}, `Part: the operation takes no "action_id"`,
		},
		"other parts than the one that goes": {
			func(e *Entry) {
				*e.Change = Change{Kind: KindDelete, Before: e.Change.Before}
				e.Change.Part = &Part{Of: "actions", By: "thing_id"}
				e.Change.Along = []Along{{What: "a", Of: "links", Scan: true, Read: "list_links"}}
			}, `no parts go at "links"`,
		},
		"a scan for all parts when one goes": {
			func(e *Entry) {
				*e.Change = Change{Kind: KindDelete, Before: e.Change.Before}
				e.Change.Part = &Part{Of: "actions", By: "thing_id"}
				e.Change.Along = []Along{{What: "a", Scan: true, Read: "list_links"}}
			}, "list_links has Scan without Of",
		},
		"a part that is not named": {
			func(e *Entry) { e.Change.Along[0].Of = "actions" },
			"list_links needs a value of the part or Scan, and not both",
		},
		"a part that is named in a scan": {
			func(e *Entry) {
				e.Change.Along[0].Of, e.Change.Along[0].Scan = "actions", true
				e.Change.Along[0].With["key"] = From("part.id")
			}, "list_links needs a value of the part or Scan, and not both",
		},
		"a scan for no part": {
			func(e *Entry) { e.Change.Along[0].Scan = true }, "list_links has Scan without Of",
		},
		"a value of no part": {
			func(e *Entry) { e.Change.Along[0].With["key"] = From("part.id") },
			`there is no value at "part.id"`,
		},
		"a value that the part does not have": {
			func(e *Entry) {
				e.Change.Along[0].Of = "actions"
				e.Change.Along[0].With["key"] = From("part.name")
			}, `there is no value at "part.name"`,
		},
		"a nested text that is not in the body": {
			func(e *Entry) { e.Change.Nested = []string{"links.a.b.to"} },
			`Nested: "links.a.b.to" is not one level below a text of the body`,
		},
		"a nested object": {
			func(e *Entry) { e.Change.Nested = []string{"rule.when"} },
			`Nested: "rule.when" is not one level below a text of the body`,
		},
		"a nested text that is not in the object": {
			func(e *Entry) { e.Change.Nested = []string{"links.*.to"} },
			`Nested: "links.*.to" is not one level below a text of the body`,
		},
		"a list without a name": {
			func(e *Entry) { e.Change.Along[0].What = "" }, "does not say what it lists",
		},
		"items that are not there": {
			func(e *Entry) { e.Change = bulkChange(); e.Change.Items = "body.things" },
			`the body has no list at "body.things"`,
		},
		"items that are no list": {
			func(e *Entry) { e.Change = bulkChange(); e.Change.Items = "body.rule" },
			`the body has no list at "body.rule"`,
		},
		"items that are the body, which is no list": {
			func(e *Entry) { e.Change = bulkChange(); e.Change.Items = "body" },
			`the body has no list at "body"`,
		},
		"items from elsewhere": {
			func(e *Entry) { e.Change = bulkChange(); e.Change.Items = "before.parts" },
			`the body has no list at "before.parts"`,
		},
		"a rule for what only the whole body has": {
			func(e *Entry) { e.Change = bulkChange(); e.Change.Keys = []string{"rule.when"} },
			`Keys: the body has no text at "rule.when"`,
		},
		"items that are all the same object": {
			func(e *Entry) { e.Change = bulkChange(); e.Change.Before.With = nil },
			"has Items, and Before does not look each one up by itself",
		},
		"what goes along with items": {
			func(e *Entry) {
				along := e.Change.Along
				e.Change = bulkChange()
				e.Change.Along = along
			}, "has Along, which nobody looks up for each of many items",
		},
		"an idempotent delete of one": {
			func(e *Entry) {
				*e.Change = Change{Kind: KindDelete, Before: e.Change.Before, Idempotent: true}
			}, "Idempotent, which is for a create",
		},
		"Same without items": {
			func(e *Entry) { e.Change.Same = []string{"key"} },
			"Same or Resets, which are for Items of the kind replace",
		},
		"Resets of a create": {
			func(e *Entry) {
				e.Change = bulkChange()
				e.Change.Kind, e.Change.NullKeeps, e.Change.Same = KindCreate, nil, nil
			}, "Same or Resets, which are for Items of the kind replace",
		},
		"the same as nothing in the object": {
			func(e *Entry) { e.Change = bulkChange(); e.Change.Same = []string{"size"} },
			`the item and the object do not both have "size"`,
		},
		"a reset of nothing": {
			func(e *Entry) {
				e.Change = bulkChange()
				e.Change.Resets = map[string]any{"rule": nil}
			}, `the body has no "rule"`,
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

	// Permit takes an id in the path, and nobody could find it in the list.
	file, entries = changeFile()
	entry := entries["op"]
	entry.Change = matchChange()
	entry.Change.Before.Match["key"] = "path.thing_id"
	entries["op"], entries["list_links"] = entry, entries["get_thing"]
	refusesChange(t, file, entries, "list_links does not show the id that the path can have")

	file, entries = changeFile()
	file.Operations[0].Method, file.Operations[0].Response = "GET", file.Operations[1].Response
	entry = entries["op"]
	entry.Tier, entry.Fields, entry.Change.Access = TierRead, []string{"key"}, false
	entries["op"] = entry
	refusesChange(t, file, entries, "no tool applies a change of the tier read")
}

// TestNewKnowsATask has an answer that comes before the change is done, which has to be said.
func TestNewKnowsATask(t *testing.T) {
	t.Parallel()
	const answer = `{"type":"object","properties":{
		"task_id":{"type":"string"},"status":{"type":"string"}}}`
	file, entries := changeFile()
	file.Operations[0].Response = json.RawMessage(answer)
	refusesChange(t, file, entries, "needs Task, as Permit goes on after the answer")

	entries["op"].Change.Task = true
	if _, err := New(file, entries); err != nil {
		t.Error(err)
	}
	bulk := bulkChange()
	bulk.Task = true
	entry := entries["op"]
	entry.Change = bulk
	entries["op"] = entry
	refusesChange(t, file, entries, "has Task and Items")
}

func TestNewTakesABodyThatIsTheItems(t *testing.T) {
	t.Parallel()
	file, entries := changeFile()
	file.Schemas["Parts"] = json.RawMessage(`{"type":"array","items":{"$ref":"#/$defs/Part"}}`)
	file.Operations[0].Body = &Body{Schema: json.RawMessage(`{"$ref":"#/$defs/Parts"}`)}
	entry := entries["op"]
	entry.Change = bulkChange()
	entry.Change.Items = "body"
	entries["op"] = entry
	if _, err := New(file, entries); err != nil {
		t.Error(err)
	}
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
