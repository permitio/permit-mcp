package catalog

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestDefault(t *testing.T) {
	t.Parallel()
	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	left := 0
	for _, entries := range sections {
		left += len(entries)
	}
	for _, operation := range c.Operations() {
		section := strings.Split(operation.Path, "/")[2]
		if _, ok := sections[section][operation.ID]; !ok {
			t.Errorf("the entry of %q is not with those of %q", operation.ID, section)
		}
		left--
	}
	if left != 0 {
		t.Errorf("%d operations have a second entry", left)
	}
}

// neverExposed are the operations that no edit of an entry may expose. Take one out only after a
// security review.
var neverExposed = []string{
	// They hand out API keys, or replace one.
	"create_api_key", "create_organization", "get_api_key", "get_environment_api_key",
	"list_api_keys", "rotate_api_key",
	// They hand out the key or the token of a PDP, or replace one.
	"get_edge_pdp_key", "get_pdp_config_values", "migrate_shards", "rotate_pdp_api_key",
	// They hand out everything that an organization has, or delete it.
	"delete_organization", "get_organization_export", "start_organization_export",
	// They act as a user that the caller names.
	"approve_access_request", "cancel_access_request", "create_access_request",
	"deny_access_request", "elements_login_as", "get_access_request", "list_access_requests",
	"update_access_request_reviewer",
	// They configure where the PDPs get their policy and data from.
	"get_scope_config", "reset_scope_config", "set_scope_config",
	// They are for the PDPs and hand out all data of an environment.
	"get_all_data", "get_all_relationships_data", "get_all_resource_instances_data",
	"get_all_role_assignments_data", "get_all_users_data",
	// They hand out the bodies of recorded requests, with any secret that was in them.
	"get_request_body", "get_request_body_v2_history__event_id__request_get",
	"get_response_body", "get_response_body_v2_history__event_id__response_get",
}

func TestNeverExposed(t *testing.T) {
	t.Parallel()
	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range neverExposed {
		operation, ok := c.Operation(id)
		if operation.Exposed {
			t.Errorf("%q is exposed", id)
		}
		// The pinned specification leaves elements_login_as out. Any other id that is missing has
		// a new name, under which it must stay in the list.
		if !ok && id != "elements_login_as" {
			t.Errorf("there is no operation %q", id)
		}
	}
}

// keepWhatIsThere are the exposed operations that take a PUT and overwrite nothing that a caller
// could lose without a word.
var keepWhatIsThere = []string{
	// They add a member to a group.
	"assign_group_to_group", "assign_user_to_group",
	// It sets one setting, which is all that its body has.
	"update_implicit_grants_conditions",
}

// TestOverwritesAreDeletes sees that what replaces an object, and so can take away what the caller
// left out, needs the scope of a delete. A copy of an environment replaces everything in the other
// one, which is for administrators.
func TestOverwritesAreDeletes(t *testing.T) {
	t.Parallel()
	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	copies := 0
	for _, operation := range c.Operations() {
		if !operation.Exposed || operation.Method == http.MethodGet {
			continue
		}
		want := operation.Tier
		switch {
		case strings.HasPrefix(operation.ID, "copy_"):
			want = TierAdmin
			copies++
		case slices.Contains(keepWhatIsThere, operation.ID):
		case operation.Method == http.MethodPut, strings.Contains(operation.ID, "replace"):
			want = TierDelete
		}
		if operation.Tier != want {
			t.Errorf("%q is of the tier %s, want %s", operation.ID, operation.Tier, want)
		}
	}
	if copies == 0 {
		t.Error("no operation copies an environment")
	}
}

// neverSent are the arguments that no write of an administrator has: who may sign users in to
// Elements, and in whose name an invite is sent.
var neverSent = []string{"jwks", "inviter_name", "inviter_email"}

// TestNeverSent looks for them in all that such a write takes, however deep.
func TestNeverSent(t *testing.T) {
	t.Parallel()
	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, operation := range c.Operations() {
		if !operation.Exposed || operation.Tier != TierAdmin {
			continue
		}
		checked++
		for _, parameter := range operation.Parameters {
			if slices.Contains(neverSent, parameter.Name) {
				t.Errorf("%q takes %q", operation.ID, parameter.Name)
			}
		}
		if operation.Body == nil {
			continue
		}
		schema, err := c.Bundle(operation.Body.Schema)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range neverSent {
			if bytes.Contains(schema, []byte(`"`+name+`":`)) {
				t.Errorf("the body of %q has %q", operation.ID, name)
			}
		}
	}
	if checked == 0 {
		t.Error("there is no write of an administrator, so this test checks nothing")
	}
}

// TestTextsNameExposedOperations checks that no text sends a model to an operation it cannot use.
func TestTextsNameExposedOperations(t *testing.T) {
	t.Parallel()
	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	word := regexp.MustCompile(`[a-z0-9_]+`)
	for _, operation := range c.Operations() {
		if !operation.Exposed {
			continue
		}
		for _, id := range word.FindAllString(operation.Description+" "+operation.Effects, -1) {
			if named, ok := c.Operation(id); ok && !named.Exposed {
				t.Errorf("%q names %q, which is not exposed", operation.ID, id)
			}
		}
	}
}

// TestNoFieldIsHiddenInTheSpecification checks the entries against schemas without the fields that
// the specification marks as hidden_from_schema, a mark that the generated catalog does not have.
func TestNoFieldIsHiddenInTheSpecification(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("spec/permit-api.json")
	if err != nil {
		t.Fatal(err)
	}
	raw = bytes.ReplaceAll(raw, []byte("#/components/schemas/"), []byte("#/$defs/"))
	var specification struct {
		Components struct {
			Schemas map[string]map[string]any `json:"schemas"`
		} `json:"components"`
	}
	if err = json.Unmarshal(raw, &specification); err != nil {
		t.Fatal(err)
	}
	file, err := PermitAPI()
	if err != nil {
		t.Fatal(err)
	}
	hidden := 0
	for name := range file.Schemas {
		properties, _ := specification.Components.Schemas[name]["properties"].(map[string]any)
		maps.DeleteFunc(properties, func(_ string, field any) bool {
			marked, _ := field.(map[string]any)
			if marked["hidden_from_schema"] != true {
				return false
			}
			hidden++
			return true
		})
		file.Schemas[name], err = json.Marshal(specification.Components.Schemas[name])
		if err != nil {
			t.Fatal(err)
		}
	}
	if hidden == 0 {
		t.Error("the specification hides no field, so this test checks nothing")
	}
	entries := map[string]Entry{}
	for _, section := range sections {
		maps.Copy(entries, section)
	}
	if _, err := New(file, entries); err != nil {
		t.Error(err)
	}
}
