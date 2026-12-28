package catalog

import (
	"strings"
	"testing"
)

// TestDescriptionsSayWhatTheSpecificationDoesNot has the writes that Permit refuses, after a person
// confirmed them, when a model goes by the schema alone. Conditions have none and may be left out
// there, and the text of the key of a group asks for one with its type, which a new one cannot
// have.
func TestDescriptionsSayWhatTheSpecificationDoesNot(t *testing.T) {
	t.Parallel()
	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	const form = `{"allOf": [{"user.location": {"equals": "us"}}]}`
	for id, wants := range map[string][]string{
		"create_condition_set": {form, "refuses a new set without conditions"},
		"update_condition_set": {form},
		"create_group":         {"group_instance_key is the key alone, without the type"},
	} {
		operation, _ := c.Operation(id)
		for _, want := range wants {
			if !strings.Contains(operation.Description, want) {
				t.Errorf("the description of %s does not say %q: %s", id, want,
					operation.Description)
			}
		}
	}
}
