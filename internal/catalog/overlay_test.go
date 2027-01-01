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
}

// replacesParts reports whether a write is an update whose body names parts of the policy, has
// attributes or has to have every field.
func (c *Catalog) replacesParts(write Operation) bool {
	if write.Change == nil ||
		write.Change.Kind != KindUpdate && write.Change.Kind != KindReplace {
		return false
	}
	for _, body := range c.written(write) {
		fields, _ := body["properties"].(map[string]any)
		required, _ := body["required"].([]any)
		if len(required) > 0 && len(required) == len(fields) {
			return true
		}
	}
	return len(write.Change.Keys) > 0 ||
		len(c.schemasAt(c.written(write), []string{"attributes"})) > 0
}

// TestOverwritesAreDeletes sees that what replaces an object, and so can take away what the caller
// left out, needs the scope of a delete. So does an update with attributes or parts of the policy
// in its body, such as the permissions of a role: they take the place of those that are there. And
// so does one that has to send every field, such as that of an invite. A copy of an environment
// replaces everything in the other one, which is for administrators.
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

// takenOfAdministrators are the paths of everything that the writes of administrators take, however
// deep. Permit can add a field to one at any time, and a test fails until somebody has put it here
// or into Refused. A secret does not belong here, nor who may sign users in, an address that Permit
// calls, or in whose name something happens.
var takenOfAdministrators = map[string]string{
	"associate_policy_guard_scope": "body.project_id policy_guard_scope_id wait",
	"copy_environment_async": "body.scope body.scope.custom_policies " +
		"body.scope.custom_policies.exclude body.scope.custom_policies.include " +
		"body.scope.resource_sets body.scope.resource_sets.exclude " +
		"body.scope.resource_sets.include body.scope.resources body.scope.resources.exclude " +
		"body.scope.resources.include body.scope.roles body.scope.roles.exclude " +
		"body.scope.roles.include body.scope.user_sets body.scope.user_sets.exclude " +
		"body.scope.user_sets.include body.target_env body.target_env.new " +
		"body.target_env.new.custom_branch_name body.target_env.new.description " +
		"body.target_env.new.key body.target_env.new.name body.target_env.new.settings env_id " +
		"proj_id wait",
	"create_environment": "body.custom_branch_name body.description body.key body.name " +
		"body.settings proj_id",
	"create_organization_members": "body.email body.id body.permissions " +
		"body.permissions.access_level body.permissions.environment_id " +
		"body.permissions.object_type body.permissions.organization_id " +
		"body.permissions.project_id",
	"create_policy_guard_rule": "body.action_key body.is_allowed body.resource_key " +
		"body.resource_set body.resource_set.attribute body.resource_set.key " +
		"body.resource_set.operator body.resource_set.value body.role_key body.user_set " +
		"body.user_set.attribute body.user_set.key body.user_set.operator body.user_set.value " +
		"policy_guard_scope_id wait",
	"create_policy_guard_scope": "body.key body.policy_guard_scope_details " +
		"body.policy_guard_scope_details.project_id",
	"create_project": "body.description body.initial_environments " +
		"body.initial_environments.custom_branch_name body.initial_environments.description " +
		"body.initial_environments.key body.initial_environments.name " +
		"body.initial_environments.settings body.key body.name body.settings " +
		"body.urn_namespace",
	"delete_environment":         "env_id proj_id",
	"delete_organization_member": "member_id",
	"delete_organization_permissions": "body.id body.permissions " +
		"body.permissions.access_level body.permissions.environment_id " +
		"body.permissions.object_type body.permissions.organization_id " +
		"body.permissions.project_id",
	"delete_policy_guard_rule": "body.action_key body.resource_key body.resource_set " +
		"body.resource_set.attribute body.resource_set.key body.resource_set.operator " +
		"body.resource_set.value body.role_key body.user_set body.user_set.attribute " +
		"body.user_set.key body.user_set.operator body.user_set.value policy_guard_scope_id",
	"delete_policy_guard_scope":       "policy_guard_scope_id",
	"delete_project":                  "proj_id",
	"disassociate_policy_guard_scope": "body.project_id policy_guard_scope_id",
	"update_environment": "body.custom_branch_name body.description body.name body.settings " +
		"env_id proj_id",
	"update_project": "body.description body.name body.settings proj_id",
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
			var body map[string]any
			if err := json.Unmarshal(schema, &body); err != nil {
				t.Fatal(err)
			}
			shared, _ := body["$defs"].(map[string]any)
			names = append(names, fieldPaths(body, shared, "body.")...)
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

// fieldPaths returns the paths of the fields in a schema, which begin with at. shared are the
// schemas that it can name.
func fieldPaths(schema any, shared map[string]any, at string) []string {
	var paths []string
	object, isObject := schema.(map[string]any)
	if !isObject {
		return nil
	}
	if name, ok := object["$ref"].(string); ok {
		paths = fieldPaths(shared[strings.TrimPrefix(name, "#/$defs/")], shared, at)
	}
	fields, _ := object["properties"].(map[string]any)
	for name, field := range fields {
		paths = append(append(paths, at+name), fieldPaths(field, shared, at+name+".")...)
	}
	for _, word := range []string{"anyOf", "oneOf", "allOf"} {
		parts, _ := object[word].([]any)
		for _, part := range parts {
			paths = append(paths, fieldPaths(part, shared, at)...)
		}
	}
	for _, word := range []string{"items", "additionalProperties"} {
		paths = append(paths, fieldPaths(object[word], shared, at)...)
	}
	return paths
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
