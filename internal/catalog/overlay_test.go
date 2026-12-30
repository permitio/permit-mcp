package catalog

import (
	"encoding/json"
	"maps"
	"net/http"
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
	"get_api_event", "get_api_event_v2_history__event_id__get",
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

// replacesParts reports whether a write is an update whose body names parts of the policy or has
// attributes.
func (c *Catalog) replacesParts(write Operation) bool {
	if write.Change == nil ||
		write.Change.Kind != KindUpdate && write.Change.Kind != KindReplace {
		return false
	}
	return len(write.Change.Keys) > 0 ||
		len(c.schemasAt(c.written(write), []string{"attributes"})) > 0
}

// TestOverwritesAreDeletes sees that what replaces an object, and so can take away what the caller
// left out, needs the scope of a delete. So does an update with attributes or parts of the policy
// in its body, such as the permissions of a role: they take the place of those that are there. A
// copy of an environment replaces everything in the other one, which is for administrators.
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
		case operation.Method == http.MethodPut, strings.Contains(operation.ID, "replace"),
			c.replacesParts(operation):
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

// takenOfAdministrators are the names of everything that the writes of administrators take, however
// deep. Permit can add a field to one at any time, and a test fails until somebody has put it here
// or into Refused. A secret does not belong here, nor who may sign users in, an address that Permit
// calls, or in whose name something happens.
var takenOfAdministrators = map[string]string{
	"associate_policy_guard_scope": "policy_guard_scope_id project_id wait",
	"copy_environment_async": "custom_branch_name custom_policies description env_id exclude " +
		"include key name new proj_id resource_sets resources roles scope settings target_env " +
		"user_sets wait",
	"create_environment": "custom_branch_name description key name proj_id settings",
	"create_organization_members": "access_level email environment_id id object_type " +
		"organization_id permissions project_id",
	"create_policy_guard_rule": "action_key attribute is_allowed key operator " +
		"policy_guard_scope_id resource_key resource_set role_key user_set value wait",
	"create_policy_guard_scope": "key policy_guard_scope_details project_id",
	"create_project": "custom_branch_name description initial_environments key name settings " +
		"urn_namespace",
	"delete_environment":         "env_id proj_id",
	"delete_organization_member": "member_id",
	"delete_organization_permissions": "access_level environment_id id object_type " +
		"organization_id permissions project_id",
	"delete_policy_guard_rule": "action_key attribute key operator policy_guard_scope_id " +
		"resource_key resource_set role_key user_set value",
	"delete_policy_guard_scope":       "policy_guard_scope_id",
	"delete_project":                  "proj_id",
	"disassociate_policy_guard_scope": "policy_guard_scope_id project_id",
	"update_environment": "custom_branch_name description env_id name " +
		"proj_id settings",
	"update_project": "description name proj_id settings",
}

func TestWhatAdministratorsSend(t *testing.T) {
	t.Parallel()
	c, err := Default()
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for _, operation := range c.Operations() {
		if !operation.Exposed || operation.Tier != TierAdmin {
			continue
		}
		var names []string
		for _, parameter := range operation.Parameters {
			names = append(names, parameter.Name)
		}
		if operation.Body != nil {
			schema, err := c.Bundle(operation.Body.Schema)
			if err != nil {
				t.Fatal(err)
			}
			var body any
			if err := json.Unmarshal(schema, &body); err != nil {
				t.Fatal(err)
			}
			names = append(names, fieldNames(body)...)
		}
		slices.Sort(names)
		found[operation.ID] = strings.Join(slices.Compact(names), " ")
	}
	for id := range takenOfAdministrators {
		if _, ok := found[id]; !ok {
			t.Errorf("%q is no write of administrators", id)
		}
	}
	for id, names := range found {
		if names != takenOfAdministrators[id] {
			t.Errorf("%q takes %q, want %q", id, names, takenOfAdministrators[id])
		}
	}
}

// fieldNames returns the names of the fields in a schema, and in all the schemas that it has.
func fieldNames(schema any) []string {
	var names []string
	switch schema := schema.(type) {
	case []any:
		for _, part := range schema {
			names = append(names, fieldNames(part)...)
		}
	case map[string]any:
		if fields, ok := schema["properties"].(map[string]any); ok {
			names = slices.Collect(maps.Keys(fields))
		}
		for _, part := range schema {
			names = append(names, fieldNames(part)...)
		}
	}
	return names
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

// withTheSwitchOfMCP returns the operations of the Permit API with the two of the switch of MCP,
// which the pinned specification does not have yet, and the entries of today.
func withTheSwitchOfMCP(t *testing.T) (File, map[string]Entry) {
	t.Helper()
	file, err := PermitAPI()
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string]Entry{}
	for _, section := range sections {
		maps.Copy(entries, section)
	}
	organization := Parameter{
		Name: "org_id", In: "path", Required: true, Schema: json.RawMessage(`{"type":"string"}`),
	}
	response := json.RawMessage(`{"type":"object","properties":{"enabled":{"type":"boolean"}}}`)
	for id, method := range map[string]string{
		"get_organization_mcp": http.MethodGet, "set_organization_mcp": http.MethodPut,
	} {
		file.Operations = append(file.Operations, Definition{
			ID: id, Method: method, Path: "/v2/orgs/{org_id}/mcp",
			Parameters: []Parameter{organization}, Response: response,
		})
	}
	return file, entries
}

// TestTheSwitchOfMCPIsNotOffered has the specification of a Permit API that has the switch.
// Somebody has to decide about its operations then, and the one decision that is taken is not to
// offer them.
func TestTheSwitchOfMCPIsNotOffered(t *testing.T) {
	t.Parallel()
	file, entries := withTheSwitchOfMCP(t)
	_, err := New(file, entries)
	for _, id := range []string{"get_organization_mcp", "set_organization_mcp"} {
		if err == nil || !strings.Contains(err.Error(), `"`+id+`" has no entry of its own`) {
			t.Errorf("without an entry for %q the error is %v", id, err)
		}
	}

	get := Entry{Tier: TierRead, Reason: "a test"}
	set := Entry{Tier: TierAdmin, Reason: "a test"}
	entries["get_organization_mcp"], entries["set_organization_mcp"] = get, set
	if _, err = New(file, entries); err != nil {
		t.Errorf("not offered: %v", err)
	}
	get = Entry{
		Exposed: true, Tier: TierRead, Description: "Shows it.", Fields: []string{"enabled"},
	}
	set = Entry{Exposed: true, Tier: TierAdmin, Description: "Turns it."}
	for id, offered := range map[string]Entry{
		"get_organization_mcp": get, "set_organization_mcp": set,
	} {
		changed := maps.Clone(entries)
		changed[id] = offered
		if _, err = New(file, changed); err == nil || !strings.Contains(err.Error(),
			`"`+id+`": the switch of MCP is only for an owner`) {
			t.Errorf("with %q offered the error is %v", id, err)
		}
	}

	// The same holds for a route below that of the switch.
	below := File{Operations: []Definition{{
		ID: "op", Method: http.MethodPut, Path: "/v2/orgs/{org_id}/mcp/members",
	}}}
	refuses(t, below, set, "the switch of MCP is only for an owner")
}
