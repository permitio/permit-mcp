package catalog

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// refusedFile is a file with the write "op", whose body has the field "secret" in every place that
// a schema can have one.
func refusedFile() (File, map[string]Entry) {
	return File{
		Operations: []Definition{{
			ID: "op", Method: "POST", Path: "/v2/things/{id}",
			Parameters: []Parameter{
				{Name: "id", In: "path", Required: true, Schema: json.RawMessage(`{}`)},
				{Name: "sender", In: "query", Schema: json.RawMessage(`{}`)},
			},
			Body: &Body{Required: true, Schema: json.RawMessage(`{"$ref":"#/$defs/Whole"}`)},
		}},
		Schemas: map[string]json.RawMessage{
			"Whole": json.RawMessage(`{"type":"object","additionalProperties":false,
				"required":["key"],"properties":{
				"key":{"type":"string","maxLength":9007199254740993},
				"secret":{"type":"string"},
				"free":{"type":"object","properties":{"secret":{"type":"string"}}},
				"list":{"type":"array","items":{"$ref":"#/$defs/Part"}},
				"part":{"description":"One.","anyOf":[
					{"$ref":"#/$defs/Part"},{"type":"null"},{"$ref":"#/$defs/Part"}]},
				"other":{"description":"Two.","$ref":"#/$defs/Part"}}}`),
			"Part": json.RawMessage(`{"type":"object","additionalProperties":false,
				"properties":{"name":{"type":"string"},"secret":{"type":"string"}}}`),
		},
	}, map[string]Entry{"op": {Exposed: true, Tier: TierAdmin, Description: "Writes."}}
}

// TestRefusedFieldsAreNotTaken looks for what is left of a refused argument in what the operation
// says that it takes.
func TestRefusedFieldsAreNotTaken(t *testing.T) {
	t.Parallel()
	file, entries := refusedFile()
	entry := entries["op"]
	entry.Refused = []string{
		"sender", "body.secret", "body.list.secret", "body.part.secret", "body.other.secret",
	}
	entries["op"] = entry
	c, err := New(file, entries)
	if err != nil {
		t.Fatal(err)
	}
	operation, _ := c.Operation("op")
	if slices.ContainsFunc(operation.Parameters,
		func(p Parameter) bool { return p.Name == "sender" }) || len(operation.Parameters) != 1 {
		t.Errorf("the parameters are %v", operation.Parameters)
	}
	schema, err := c.Bundle(operation.Body.Schema)
	if err != nil {
		t.Fatal(err)
	}
	// The one in free was not refused.
	if count := strings.Count(string(schema), `"secret"`); count != 1 {
		t.Errorf("the body still has %d times the field: %s", count, schema)
	}
	for _, kept := range []string{
		`"name"`, `"One."`, `"Two."`, `"null"`, `["key"]`, "9007199254740993",
	} {
		if !strings.Contains(string(schema), kept) {
			t.Errorf("the body lost %s: %s", kept, schema)
		}
	}
	// Other operations use the same schemas.
	if len(file.Operations[0].Parameters) != 2 ||
		!strings.Contains(string(file.Schemas["Part"]), `"secret"`) {
		t.Error("the file changed")
	}
}

func TestNewRefusesARefusal(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		change func(*Entry)
		want   string
	}{
		"no such parameter": {
			func(e *Entry) { e.Refused = []string{"receiver"} }, `there is no "receiver"`,
		},
		"a parameter that is needed": {
			func(e *Entry) { e.Refused = []string{"id"} }, `"id" is required`,
		},
		"no such field": {
			func(e *Entry) { e.Refused = []string{"body.part.key"} }, `there is no "body.part.key"`,
		},
		"a field that is needed": {
			func(e *Entry) { e.Refused = []string{"body.key"} }, `"body.key" is required`,
		},
		"a field that passes under any name": {
			func(e *Entry) { e.Refused = []string{"body.free.secret"} },
			`"body.free.secret" is in an object that takes any field`,
		},
		"the whole body": {
			func(e *Entry) { e.Refused = []string{"body"} }, `there is no "body"`,
		},
		"an operation that nobody runs": {
			func(e *Entry) {
				*e = Entry{Tier: TierAdmin, Reason: "a test", Refused: []string{"sender"}}
			}, "is not exposed but has refused arguments",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			file, entries := refusedFile()
			entry := entries["op"]
			tt.change(&entry)
			entries["op"] = entry
			_, err := New(file, entries)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("the error is %v, want %q", err, tt.want)
			}
		})
	}
}

// TestNewRefusesAWayAround: the field is there and could be taken out, but would still pass.
func TestNewRefusesAWayAround(t *testing.T) {
	t.Parallel()
	for want, part := range map[string]string{
		"is in an object that takes any field": `{"type":"object",
			"additionalProperties":false,"patternProperties":{"^s":{}},
			"properties":{"secret":{"type":"string"}}}`,
		"is in a value that can be anything": `{"anyOf":[true,{"type":"object",
			"additionalProperties":false,"properties":{"secret":{"type":"string"}}}]}`,
	} {
		t.Run(want, func(t *testing.T) {
			t.Parallel()
			file, entries := refusedFile()
			file.Schemas["Part"] = json.RawMessage(part)
			entry := entries["op"]
			entry.Refused = []string{"body.part.secret"}
			entries["op"] = entry
			_, err := New(file, entries)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("the error is %v, want %q", err, want)
			}
		})
	}
}
