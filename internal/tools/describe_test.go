package tools

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/docs"
	"github.com/permitio/permit-mcp/v2/internal/valkey"
)

// described returns a bench with a read, a delete and a hidden operation.
func described(t *testing.T) *bench {
	t.Helper()
	text := json.RawMessage(`{"type": "string"}`)
	in := func(name string) catalog.Parameter {
		return catalog.Parameter{Name: name, In: "path", Required: true, Schema: text}
	}
	return catalogBench(t,
		map[string]json.RawMessage{"Kind": json.RawMessage(`{"type":"string","enum":["a"]}`)},
		catalogOperation{
			catalog.Definition{
				ID: "get_user", Method: "GET", Path: "/v2/{org_id}/{user_id}",
				Parameters: []catalog.Parameter{
					in("org_id"), in("user_id"),
					{
						Name: "kind", In: "query",
						Schema: json.RawMessage(`{"$ref":"#/$defs/Kind"}`),
					},
				},
				Response: json.RawMessage(`{"type": "object", "properties": {
					"key": {"type": "string"}, "attributes": {"type": "object"}}}`),
			},
			catalog.Entry{
				Exposed: true, Tier: catalog.TierRead, Description: "Gets a user.",
				Fields: []string{"key", "attributes.*"},
			},
		},
		catalogOperation{
			catalog.Definition{
				ID: "delete_user", Method: "DELETE", Path: "/v2/{user_id}",
				Parameters: []catalog.Parameter{in("user_id")},
			},
			catalog.Entry{
				Exposed: true, Tier: catalog.TierDelete, Description: "Deletes a user.",
				Effects: "Their roles are deleted too.",
			},
		},
		hidden("get_secret", "/secret"),
	)
}

// describeText calls describe_operation and returns its answer.
func describeText(t *testing.T, b *bench, id string) map[string]any {
	t.Helper()
	text, failed := b.call("describe_operation", describeInput{Operation: id})
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); failed || err != nil {
		t.Fatalf("the answer for %q is %q", id, text)
	}
	return out
}

func TestDescribeARead(t *testing.T) {
	got := describeText(t, described(t), "get_user")
	var want map[string]any
	if err := json.Unmarshal([]byte(`{
		"id": "get_user", "description": "Gets a user.", "tier": "read",
		"scope": "permit:read", "run_with": "read",
		"input_schema": {
			"type": "object", "additionalProperties": false, "required": ["user_id"],
			"properties": {"user_id": {"type": "string"}, "kind": {"$ref": "#/$defs/Kind"}},
			"$defs": {"Kind": {"type": "string", "enum": ["a"]}}
		},
		"output_fields": ["key", "attributes.*"]
	}`), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the answer is %v", got)
	}
}

func TestDescribeAWriteThatCannotRun(t *testing.T) {
	got := describeText(t, described(t), "delete_user")
	note, _ := got["note"].(string)
	if _, runs := got["run_with"]; runs ||
		!strings.Contains(note, "This server only reads") {
		t.Errorf("run_with is %v and the note %q", got["run_with"], note)
	}
	fields, ok := got["output_fields"].([]any)
	if !ok || len(fields) != 0 || got["effects"] != "Their roles are deleted too." ||
		got["tier"] != "delete" || got["scope"] != "permit:delete" {
		t.Errorf("the answer is %v", got)
	}
}

// TestAWriteWithoutAPlan calls the tools that plan and apply for a write that none of them runs.
func TestAWriteWithoutAPlan(t *testing.T) {
	b := described(t)
	b.caller = member("dana", allScopes...)
	b.registry.deps.Changes = &Changes{Plans: planSigner(), Claims: valkey.NewMemory()}
	add(b.registry, planChange(b.registry.deps.Catalog))
	add(b.registry, apply(catalog.TierDelete))
	for _, tool := range []string{toolPlan, "apply_delete"} {
		in := inOrg("delete_user", `{"user_id": "dana"}`)
		if tool != toolPlan {
			in["plan_id"] = "planted"
		}
		if text, failed := b.call(tool, in); !failed || text != noteCannotRun {
			t.Errorf("%s answers %q (an error: %t)", tool, text, failed)
		}
	}
}

// TestTheRecordNamesWhatIsNeverRun calls every tool that takes an operation with one that is not
// exposed. The record shows what somebody tried, although the tool refuses it.
func TestTheRecordNamesWhatIsNeverRun(t *testing.T) {
	t.Parallel()
	b := described(t)
	b.caller = member("dana", allScopes...)
	b.registry.deps.Changes = &Changes{Plans: planSigner(), Claims: valkey.NewMemory()}
	add(b.registry, read())
	add(b.registry, planChange(b.registry.deps.Catalog))
	add(b.registry, apply(catalog.TierDelete))
	for tool, in := range map[string]map[string]any{
		"describe_operation": {"operation": "get_secret"},
		toolRead:             inOrg("get_secret", `{}`),
		toolPlan:             inOrg("get_secret", `{}`),
		"apply_delete":       inOrg("get_secret", `{}`),
	} {
		if tool == "apply_delete" {
			in["plan_id"] = "planted"
		}
		if text, failed := b.call(tool, in); !failed || text != saysNeverRun {
			t.Errorf("%s answers %q (an error: %t)", tool, text, failed)
		}
	}
	records := b.records()
	if len(records) != 4 {
		t.Errorf("there are %d records", len(records))
	}
	for _, record := range records {
		if record["operation"] != "get_secret" || record["outcome"] != "invalid_input" {
			t.Errorf("the record is %v", record)
		}
	}
}

// TestDescribeAWriteHasNoOutputFields has a write whose answer has fields. No tool shows them: the
// one that applies a plan says what changed.
func TestDescribeAWriteHasNoOutputFields(t *testing.T) {
	t.Parallel()
	b, _ := planBench(t, false, nil)
	got := describeText(t, b, "create_role")
	fields, isList := got["output_fields"].([]any)
	if got["run_with"] != toolPlan || !isList || len(fields) > 0 {
		t.Errorf("it runs with %v and has the output fields %v", got["run_with"], fields)
	}
}

// TestDescribeSaysHowManyItems has operations whose schemas have the limit of Permit, or none.
func TestDescribeSaysHowManyItems(t *testing.T) {
	t.Parallel()
	b := writeBench(t, false, nil)
	for id, want := range map[string]any{
		"bulk_delete_users": fmt.Sprintf(
			"One call takes at most %d items, whatever the input schema says.", maxItems),
		"bulk_assign_role": fmt.Sprintf(
			"One call takes at most %d items, whatever the input schema says.", maxItems),
		"delete_user": nil,
	} {
		if got := describeText(t, b, id)["note"]; got != want {
			t.Errorf("the note of %s is %v, want %v", id, got, want)
		}
	}
}

// TestDescribeNamesPagesOfTheDocs has an operation with more pages than one answer names, one with
// none, and one that the server never runs, whose refusal is the same with a page. One of the pages
// has the link in its second part.
func TestDescribeNamesPagesOfTheDocs(t *testing.T) {
	t.Parallel()
	const link = "[It](https://api.permit.io/v2/redoc#tag/Users/operation/"
	files := fstest.MapFS{"about.json": {Data: []byte(`{"date": "2026-12-29", "pages": 4}`)}}
	for name, before := range map[string]string{
		"a": "", "b": strings.Repeat("A line.\n\n", 2500) + "## More\n\n", "c": "", "d": "",
	} {
		files[name+".md"] = &fstest.MapFile{Data: []byte("path: /" + name + "/\ntitle: Page " +
			name + "\n\n" + before + link + "delete_user), " + link + "get_secret), " + link +
			"gone).\n")}
	}
	index, err := docs.New(files)
	if err != nil {
		t.Fatal(err)
	}
	b := described(t)
	b.registry.deps.Docs = index
	add(b.registry, readDoc())
	want := []any{
		map[string]any{"title": "Page a", "path": "/a/", "part": 1.0},
		map[string]any{"title": "Page b", "path": "/b/", "part": 2.0},
		map[string]any{"title": "Page c", "path": "/c/", "part": 1.0},
	}
	if got := describeText(t, b, "delete_user")["docs"]; !reflect.DeepEqual(got, want) {
		t.Errorf("the pages are %v, want %v", got, want)
	}
	text, failed := b.call("read_doc", readDocInput{Path: "/b/", Part: 2})
	if failed || !strings.Contains(text, "/operation/delete_user") {
		t.Errorf("read_doc does not open the part with the link: %s", text)
	}
	if got, has := describeText(t, b, "get_user")["docs"]; has {
		t.Errorf("an operation without a page has the pages %v", got)
	}
	text, failed = b.call("describe_operation", describeInput{"get_secret"})
	if !failed || text != saysNeverRun {
		t.Errorf("an operation that is not exposed gives %q", text)
	}
}

// TestDescribeRefuses has an operation that is not exposed and one that does not exist.
func TestDescribeRefuses(t *testing.T) {
	b := described(t)
	hiddenText, hiddenFailed := b.call("describe_operation", describeInput{"get_secret"})
	missingText, missingFailed := b.call("describe_operation", describeInput{"planted_word"})
	if !hiddenFailed || hiddenText != saysNeverRun {
		t.Errorf("an operation that is not exposed gives %q", hiddenText)
	}
	if !missingFailed || missingText != saysNoOperation {
		t.Errorf("an operation that does not exist gives %q", missingText)
	}
	describeText(t, b, "get_user")
	var operations []any
	for _, record := range b.records() {
		operations = append(operations, record["operation"])
	}
	want := []any{"get_secret", "catalog.describe", "get_user"}
	if !slices.Equal(operations, want) {
		t.Errorf("the records name %v, want %v", operations, want)
	}
	if logs := b.logs.String(); strings.Contains(logs, "planted_word") {
		t.Errorf("the log has what the client wrote: %s", logs)
	}
}
