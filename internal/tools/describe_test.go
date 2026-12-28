package tools

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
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
		!strings.Contains(note, "cannot run this operation yet") {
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

// TestDescribeHidesWhatIsNotExposed compares the answer for an operation that is not exposed with
// that for one that does not exist.
func TestDescribeHidesWhatIsNotExposed(t *testing.T) {
	b := described(t)
	hiddenText, hiddenFailed := b.call("describe_operation", describeInput{"get_secret"})
	missingText, missingFailed := b.call("describe_operation", describeInput{"planted_word"})
	if !hiddenFailed || !missingFailed || hiddenText != missingText ||
		!strings.Contains(hiddenText, "search_operations") {
		t.Errorf("a hidden operation gives %q, and a missing one %q", hiddenText, missingText)
	}
	describeText(t, b, "get_user")
	var operations []any
	for _, record := range b.records() {
		operations = append(operations, record["operation"])
	}
	want := []any{"catalog.describe", "catalog.describe", "get_user"}
	if !slices.Equal(operations, want) {
		t.Errorf("the records name %v, want %v", operations, want)
	}
	if logs := b.logs.String(); strings.Contains(logs, "planted_word") {
		t.Errorf("the log has what the client wrote: %s", logs)
	}
}
