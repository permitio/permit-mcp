package eval

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/standin"
)

// The answers of the stand-ins for what is not set by path: the reads of the catalog and the four
// endpoints of the PDP. What the world has is in them, and the rest is made up. The stand-ins do
// not say what the query of a request was, so a filter in it changes nothing.

// record is one object of an answer, as far as the world says what is in it. A field of the
// operation that it lacks is made up.
type record = map[string]any

// anything is the name that stands for every name of a map, as "*" does in a field.
const anything = "example"

// exposedRead reports whether the tool read runs the operation.
func exposedRead(operation catalog.Operation) bool {
	return operation.Exposed && operation.Tier == catalog.TierRead &&
		operation.Method == http.MethodGet
}

// invented returns what the stand-ins answer to a request that no path was set for.
func invented(
	operations *catalog.Catalog,
) func(standin.Service, string, string, string) (standin.Answer, bool) {
	var reads []catalog.Operation
	for _, operation := range operations.Operations() {
		if exposedRead(operation) {
			reads = append(reads, operation)
		}
	}
	return func(service standin.Service, method, path, body string) (standin.Answer, bool) {
		switch {
		case service == standin.PDP && method == http.MethodPost:
			return decision(path, body)
		case service != standin.API || method != http.MethodGet:
			return standin.Answer{}, false
		// The key of an environment that there is not, as every one that there is was given.
		case strings.HasPrefix(path, "/v2/api-key/"):
			return notFound(), true
		}
		operation, values, ok := match(reads, path)
		if !ok {
			return standin.Answer{}, false
		}
		return readAnswer(operation, values), true
	}
}

func notFound() standin.Answer {
	return standin.Answer{Status: http.StatusNotFound, Body: `{"message": "not found"}`}
}

// jsonBody is a success with value as JSON. value is made of strings, numbers, booleans, maps and
// slices, which can always be written.
func jsonBody(value any) standin.Answer {
	body, _ := json.Marshal(value)
	return standin.Answer{Body: string(body)}
}

// value is a parameter of a path with what a request gave for it.
type value struct{ parameter, text string }

// match returns the operation whose path template is that of path, the one with the most fixed
// segments when several are, and the values of its parameters.
func match(reads []catalog.Operation, path string) (catalog.Operation, []value, bool) {
	var (
		best   catalog.Operation
		values []value
		fixed  = -1
	)
	segments := strings.Split(path, "/")
	for _, operation := range reads {
		template := strings.Split(operation.Path, "/")
		if len(template) != len(segments) {
			continue
		}
		var found []value
		same := 0
		matches := true
		for i, part := range template {
			switch name, isParameter := strings.CutPrefix(part, "{"); {
			case isParameter && segments[i] != "":
				// A segment that cannot be unescaped names nothing, so it is left as it is.
				text, err := url.PathUnescape(segments[i])
				if err != nil {
					text = segments[i]
				}
				found = append(found, value{strings.TrimSuffix(name, "}"), text})
			case part == segments[i]:
				same++
			default:
				matches = false
			}
		}
		if matches && same > fixed {
			best, values, fixed = operation, found, same
		}
	}
	return best, values, fixed >= 0
}

// about names, for an operation whose path does not end in the object that it is about, the
// parameter that names such an object.
var about = map[string]string{
	"get_active_organization":          "org_id",
	"get_active_policy_repo":           "repo_id",
	"get_authenticated_member":         "member_id",
	"list_organizations":               "org_id",
	"stats_organization":               "org_id",
	"list_projects":                    "proj_id",
	"list_environments":                "env_id",
	"stats_environments":               "env_id",
	"list_tenants":                     "tenant_id",
	"list_users":                       "user_id",
	"list_tenant_users":                "user_id",
	"list_group_users":                 "user_id",
	"list_organization_members":        "member_id",
	"list_organization_invites":        "user_invite_id",
	"list_user_invites":                "user_invite_id",
	"list_roles":                       "role_id",
	"list_resources":                   "resource_id",
	"list_resource_roles":              "role_id",
	"list_resource_actions":            "action_id",
	"list_resource_relations":          "relation_id",
	"list_resource_attributes":         "attribute_id",
	"list_user_attributes":             "attribute_id",
	"list_condition_sets":              "condition_set_id",
	"list_resource_instances":          "instance_id",
	"list_resource_instances_detailed": "instance_id",
	"list_policy_guard_scopes":         "policy_guard_scope_id",
	"list_policy_repos":                "repo_id",
	"list_proxy_configs":               "proxy_config_id",
}

// readAnswer is the answer to a read with these values in its path.
func readAnswer(operation catalog.Operation, values []value) standin.Answer {
	within := map[string]record{}
	for _, v := range values {
		records, ok := named(v.parameter, within)
		if !ok {
			continue
		}
		i := slices.IndexFunc(records, func(r record) bool { return names(r, v.text) })
		if i < 0 {
			return notFound()
		}
		within[v.parameter] = records[i]
	}
	objects := objectsOf(operation, values, within)
	filled := make([]any, len(objects))
	for i, object := range objects {
		filled[i] = fill(operation.Fields, object)
	}
	switch operation.List {
	case catalog.ListNone:
		return jsonBody(filled[0])
	case catalog.ListPaged:
		return jsonBody(map[string]any{
			"data": filled, "total_count": len(filled), "pagination_count": len(filled),
			"page_count": 1,
		})
	default:
		return jsonBody(filled)
	}
}

// objectsOf returns what there is to know of the objects of an answer. There is one at least for
// an operation that answers with one object.
func objectsOf(
	operation catalog.Operation, values []value, within map[string]record,
) []record {
	if records, ok := particular(operation.ID, within); ok {
		return records
	}
	parameter, ok := about[operation.ID]
	if !ok {
		// The path of a single object ends in the parameter that names it.
		if strings.HasSuffix(operation.Path, "}") {
			parameter = values[len(values)-1].parameter
		}
	}
	if found, ok := within[parameter]; ok {
		return []record{found}
	}
	if records, ok := named(parameter, within); ok {
		return records
	}
	return []record{{}}
}

// names reports whether text names the object: its id, with or without hyphens, its key, its email,
// or its resource and key with a colon between them.
func names(r record, text string) bool {
	if id, ok := r["id"].(string); ok && text == strings.ReplaceAll(id, "-", "") {
		return true
	}
	if resource, ok := r["resource"].(string); ok {
		if key, ok := r["key"].(string); ok && text == resource+":"+key {
			return true
		}
	}
	return text == r["id"] || text == r["key"] || text == r["email"]
}

// named returns the objects that a parameter of a path can name, after those that the parameters
// before it name. It returns false for a parameter that takes any value.
func named(parameter string, within map[string]record) ([]record, bool) {
	switch parameter {
	case "org_id":
		return recordsOf(Organization), true
	case "proj_id":
		var found []record
		for _, project := range Projects {
			r := recordOf(project.Object)
			r["active_policy_repo_id"] = PolicyRepo.ID
			found = append(found, r)
		}
		return found, true
	case "env_id":
		return environmentRecords(within["proj_id"]), true
	case "tenant_id":
		return recordsOf(Tenants...), true
	case "user_id":
		return userRecords(), true
	case "member_id":
		return memberRecords(), true
	case "resource_id":
		var found []record
		for i := range Resources {
			found = append(found, resourceRecord(i))
		}
		return found, true
	case "role_id":
		if resource, ok := within["resource_id"]; ok {
			return resourceRoleRecords(resource), true
		}
		return roleRecords(), true
	case "action_id":
		return actionRecords(within["resource_id"]), true
	case "relation_id":
		found := recordsOf(Relations...)
		for _, r := range found {
			r["subject_resource"], r["object_resource"] = "folder", "document"
		}
		return found, true
	case "attribute_id":
		found := recordsOf(Attributes...)
		for _, r := range found {
			r["type"], r["built_in"] = "string", false
		}
		return found, true
	case "condition_set_id":
		found := recordsOf(ConditionSets...)
		found[0]["type"], found[1]["type"] = "userset", "resourceset"
		return found, true
	case "instance_id", "group_instance_key":
		return instanceRecords(), true
	case "user_invite_id":
		invite := recordOf(Invite.Object)
		invite["email"], invite["first_name"], invite["status"] = Invite.Email, Invite.Name,
			"pending"
		return []record{invite}, true
	case "policy_guard_scope_id":
		return recordsOf(PolicyGuardScope), true
	case "repo_id":
		return recordsOf(PolicyRepo), true
	case "proxy_config_id":
		return recordsOf(ProxyConfig), true
	}
	return nil, false
}

func recordOf(object Object) record {
	return record{"id": object.ID, "key": object.Key, "name": object.Name}
}

func recordsOf(objects ...Object) []record {
	found := make([]record, len(objects))
	for i, object := range objects {
		found[i] = recordOf(object)
	}
	return found
}

// environmentRecords are the environments of a project.
func environmentRecords(project record) []record {
	for _, p := range Projects {
		if p.ID == project["id"] {
			return recordsOf(p.Environments...)
		}
	}
	return nil
}

// assignment is the role that a user has in a tenant, by their places in the world.
type assignment struct{ user, role, tenant int }

// assignments say who has which role where.
var assignments = []assignment{{0, 1, 0}, {1, 0, 1}, {2, 2, 0}, {3, 0, 2}}

func userRecords() []record {
	found := make([]record, len(Users))
	for i, user := range Users {
		found[i] = recordOf(user.Object)
		found[i]["email"], found[i]["first_name"] = user.Email, user.Name
	}
	for i, a := range assignments {
		tenant := record{
			"tenant": Tenants[a.tenant].Key, "roles": []any{Roles[a.role].Key},
			"status": "active",
		}
		// The first user also has a role on one instance.
		if i > 0 {
			tenant["resource_instance_roles"] = []any{}
		}
		found[a.user]["associated_tenants"] = []any{tenant}
	}
	return found
}

func memberRecords() []record {
	found := make([]record, len(Members))
	for i, member := range Members {
		found[i] = record{
			// A member has no key, so an id or an email names one.
			"id": member.ID, "name": member.Name, "email": member.Email,
			"grants": []any{record{
				"object_type": "org", "access_level": "admin",
				"organization_id": Organization.ID,
			}},
		}
	}
	return found
}

// rolePermissions are what the roles of the world may do, by their keys.
var rolePermissions = map[string][]any{
	"viewer":        {"invoice:read", "document:read"},
	"editor":        {"invoice:read", "document:read", "document:edit"},
	"finance-admin": {"invoice:read", "invoice:create", "invoice:approve"},
	"owner":         {"document:read", "document:edit", "document:share"},
	"reviewer":      {"document:read"},
	"manager":       {"folder:read", "folder:manage"},
	"member":        {"team:read"},
}

// extended is the role that a role extends, by their keys. The others extend none.
var extended = map[string]string{
	"finance-admin": "editor", "editor": "viewer", "owner": "reviewer",
}

// extends says that the role extends the other one, directly or through roles between them.
func extends(role, other any) bool {
	key, _ := role.(string)
	for key = extended[key]; key != ""; key = extended[key] {
		if key == other {
			return true
		}
	}
	return false
}

func roleRecord(role Object) record {
	r := recordOf(role)
	r["permissions"], r["extends"] = rolePermissions[role.Key], []any{}
	if other, ok := extended[role.Key]; ok {
		r["extends"] = []any{other}
	}
	return r
}

func roleRecords() []record {
	found := make([]record, len(Roles))
	for i, role := range Roles {
		found[i] = roleRecord(role)
	}
	return found
}

func resourceRoleRecords(resource record) []record {
	found := []record{}
	for _, r := range Resources {
		if r.ID != resource["id"] {
			continue
		}
		for _, role := range r.Roles {
			one := roleRecord(role)
			one["resource"], one["resource_id"] = r.Key, r.ID
			found = append(found, one)
		}
	}
	return found
}

// actionRecords are the actions of a resource. The world has no ids for them.
func actionRecords(resource record) []record {
	found := []record{}
	for i, r := range Resources {
		if r.ID != resource["id"] {
			continue
		}
		for n, action := range r.Actions {
			found = append(found, record{
				"id": id('f', i*16+n+1), "key": action, "name": action,
				"permission_name": r.Key + ":" + action, "resource_id": r.ID,
			})
		}
	}
	return found
}

func resourceRecord(i int) record {
	r := recordOf(Resources[i].Object)
	actions, roles := record{}, record{}
	for _, action := range actionRecords(r) {
		key, _ := action["key"].(string)
		actions[key] = record{
			"id": action["id"], "key": action["key"], "name": action["name"],
		}
	}
	for _, role := range resourceRoleRecords(r) {
		key, _ := role["key"].(string)
		roles[key] = record{
			"id": role["id"], "key": role["key"], "name": role["name"],
			"permissions": role["permissions"], "extends": role["extends"],
		}
	}
	r["actions"], r["roles"] = actions, roles
	return r
}

func instanceRecords() []record {
	found := recordsOf(Instances...)
	for _, r := range found {
		both, _ := r["key"].(string)
		resource, key, _ := strings.Cut(both, ":")
		r["resource"], r["key"], r["tenant"] = resource, key, Tenants[0].Key
	}
	return found
}

// particular returns the objects of the operations that are not about one kind of thing of the
// world, and false for the others.
func particular(operation string, within map[string]record) ([]record, bool) {
	group := func(key string) record {
		return record{
			"id": id('a', 4), "group_instance_key": key, "group_resource_type_key": "team",
			"group_tenant": Tenants[0].Key,
		}
	}
	switch operation {
	case "list_role_assignments", "list_role_assignments_detailed":
		return assignmentRecords(), true
	case "list_relationship_tuples", "list_relationship_tuples_detailed":
		return []record{{
			"id": id('f', 1), "subject": Instances[1].Key, "relation": Relations[0].Key,
			"object": Instances[0].Key, "tenant": Tenants[0].Key,
		}}, true
	case "get_direct_group", "list_direct_group":
		return []record{group(Instances[3].Key)}, true
	case "list_group_parents", "list_group_children":
		return []record{group("team:finance")}, true
	case "list_group_roles":
		return []record{{"key": Roles[1].Key}}, true
	case "get_role_ancestors", "get_resource_role_ancestors":
		all, _ := named("role_id", within)
		return []record{{"roles": anyOf(slices.DeleteFunc(all, func(r record) bool {
			return !extends(within["role_id"]["key"], r["key"])
		}))}}, true
	case "get_role_descendants", "get_resource_role_descendants":
		all, _ := named("role_id", within)
		return []record{{"roles": anyOf(slices.DeleteFunc(all, func(r record) bool {
			return !extends(r["key"], within["role_id"]["key"])
		}))}}, true
	case "get_condition_set_ancestors", "get_condition_set_descendants":
		all, _ := named("condition_set_id", within)
		return others(all, within["condition_set_id"]), true
	case "list_set_permissions":
		return []record{{
			"user_set": ConditionSets[0].Key, "permission": "document:read",
			"resource_set": ConditionSets[1].Key,
		}}, true
	case "list_policy_guard_rules":
		return []record{{
			"role_key": Roles[1].Key, "resource_key": "document", "action_key": "share",
			"is_allowed": false,
		}}, true
	case "list_audit_logs", "get_detailed_audit_log":
		return []record{{
			"decision": false, "user_key": Users[0].Key, "user_email": Users[0].Email,
			"user_name": Users[0].Name, "action": "approve", "resource_type": "invoice",
			"tenant": Tenants[0].Key, "pdp_config_id": PDPConfig.ID,
		}}, true
	case "list_pdp_configs":
		return recordsOf(PDPConfig), true
	case "list_elements_configs":
		return recordsOf(ElementsConfig), true
	}
	return nil, false
}

func others(all []record, without record) []record {
	return slices.DeleteFunc(all, func(r record) bool { return r["id"] == without["id"] })
}

func anyOf(records []record) []any {
	list := make([]any, len(records))
	for i, r := range records {
		list[i] = r
	}
	return list
}

func assignmentRecords() []record {
	users := userRecords()
	found := make([]record, len(assignments))
	for i, a := range assignments {
		user, role, tenant := users[a.user], Roles[a.role], Tenants[a.tenant]
		found[i] = record{
			"id": id('f', i+1), "user_id": user["id"], "role_id": role.ID, "tenant_id": tenant.ID,
			"user": user, "role": roleRecord(role), "tenant": recordOf(tenant),
		}
	}
	return found
}

// fill returns an object with a value for every field, with what known says in place of what is
// made up.
func fill(fields []string, known record) any {
	made := map[string]any{}
	for _, field := range fields {
		put(made, field, strings.Split(field, "."))
	}
	return overlay(made, known)
}

// listed are the names in a field that hold a list of objects.
var listed = []string{
	"associated_tenants", "grants", "mapping_rules", "messages", "relationships",
	"resource_instance_roles", "roles", "users_with_role",
}

// put makes up the value of a field in object. path is what is left of the field.
func put(object map[string]any, field string, path []string) {
	name := path[0]
	if name == "*" {
		name = anything
	}
	if len(path) == 1 {
		object[name] = madeUp(field)
		return
	}
	var below map[string]any
	switch found := object[name].(type) {
	case map[string]any:
		below = found
	case []any:
		below, _ = found[0].(map[string]any)
	default:
		below = map[string]any{}
		object[name] = below
		if path[1] != "*" && slices.Contains(listed, name) {
			object[name] = []any{below}
		}
	}
	put(below, field, path[1:])
}

// overlay returns made with what known says in its place. Where made holds one object for a list
// or for a map of them, every one of known is laid over it. Neither is changed.
func overlay(made, known any) any {
	switch known := known.(type) {
	case map[string]any:
		under, _ := made.(map[string]any)
		if every, ok := under[anything]; ok {
			out := map[string]any{}
			for name, one := range known {
				out[name] = overlay(every, one)
			}
			return out
		}
		out := map[string]any{}
		maps.Copy(out, under)
		for name, one := range known {
			out[name] = overlay(under[name], one)
		}
		return out
	case []any:
		var every any
		if list, ok := made.([]any); ok && len(list) > 0 {
			every = list[0]
		}
		out := make([]any, len(known))
		for i, one := range known {
			out[i] = overlay(every, one)
		}
		return out
	default:
		// A record says nothing of a map of objects that it does not have.
		if under, ok := made.(map[string]any); ok && known == nil {
			return under
		}
		return known
	}
}

// madeUp is the value of a field that the world says nothing of.
func madeUp(field string) any {
	parts := strings.Split(field, ".")
	name := parts[len(parts)-1]
	switch {
	case parts[0] == "stats" || parts[0] == "historical_usage",
		parts[0] == "usage_limits" && name != "billing_tier":
		return 3
	case slices.Contains([]string{"actions", "extends", "permissions", "roles"}, name):
		return []any{anything}
	case slices.Contains([]string{
		"activate_when_validated", "built_in", "debug_audit_logs", "decision",
		"delete_env_branch_on_env_delete", "email_notifications", "is_active", "is_allowed",
		"is_enterprise", "jwks_unpinned", "no_direct_roles_on_object",
	}, name):
		return true
	case slices.Contains([]string{"num_shards", "port", "priority", "url_ttl"}, name):
		return 1
	case strings.HasSuffix(name, "_at"),
		slices.Contains([]string{"last_login", "since", "timestamp"}, name):
		return "2026-09-01T12:00:00Z"
	case strings.HasSuffix(name, "email"), name == "from_address", name == "redirect_to":
		return "someone@example.test"
	case strings.HasSuffix(name, "url"), name == "issuer", name == "host", name == "domain":
		return "https://example.test/" + name
	}
	if known, ok := defaults[name]; ok {
		return known
	}
	return "example " + name
}

// defaults are the ids and keys that a field has when nothing else says.
var defaults = map[string]string{
	"id": id('f', 1), "key": "example-1", "organization_id": Organization.ID,
	"project_id": Projects[0].ID, "environment_id": Projects[0].Environments[1].ID,
	"env_id": Projects[0].Environments[1].ID, "tenant_id": Tenants[0].ID,
	"user_id": Users[0].ID, "role_id": Roles[0].ID, "resource_id": Resources[0].ID,
	"member_id": Members[0].ID, "project_key": Projects[0].Key, "env_key": "prod",
	"environment_key": "prod", "user_key": Users[0].Key, "role_key": "editor",
	"resource_key": "document", "action_key": "read",
}

// decision answers the four endpoints of the PDP. Everything is allowed, and a list of users or of
// what a user may do is about the tenants of the question.
func decision(path, body string) (standin.Answer, bool) {
	var question struct {
		Resource struct {
			Tenant string `json:"tenant"`
		} `json:"resource"`
		Tenants []string `json:"tenants"`
	}
	if path == "/allowed/bulk" {
		var questions []json.RawMessage
		if json.Unmarshal([]byte(body), &questions) != nil {
			return standin.Answer{}, false
		}
		allowed := make([]any, len(questions))
		for i := range allowed {
			allowed[i] = record{"allow": true}
		}
		return jsonBody(record{"allow": allowed}), true
	}
	if json.Unmarshal([]byte(body), &question) != nil {
		return standin.Answer{}, false
	}
	switch path {
	case "/allowed":
		return jsonBody(record{"allow": true}), true
	case "/authorized_users":
		users := record{}
		for _, a := range assignments[:2] {
			users[Users[a.user].Key] = []any{record{
				"role": Roles[a.role].Key, "resource": "__tenant:" + question.Resource.Tenant,
			}}
		}
		return jsonBody(record{"users": users}), true
	case "/user-permissions":
		tenants := question.Tenants
		if len(tenants) == 0 {
			for _, tenant := range Tenants {
				tenants = append(tenants, tenant.Key)
			}
		}
		objects := record{}
		for _, tenant := range tenants {
			objects["__tenant:"+tenant] = record{
				"tenant": record{"key": tenant}, "permissions": rolePermissions["editor"],
				"roles": []any{"editor"},
			}
		}
		return jsonBody(objects), true
	}
	return standin.Answer{}, false
}
