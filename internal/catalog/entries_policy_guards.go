package catalog

var (
	// policyGuardsScopeFields are shown of a policy guard scope.
	policyGuardsScopeFields = []string{"id", "key", "policy_guard_scope_details.project_id"}

	// policyGuardsTaskFields are shown of a change that goes on after the answer. Its result is the
	// scope.
	policyGuardsTaskFields = []string{
		"status", "result.id", "result.key", "result.policy_guard_scope_details.project_id",
		"error.error_code", "error.title", "error.message",
	}
)

// policyGuardsEntries are the decisions about the operations below /v2/policy_guards.
var policyGuardsEntries = map[string]Entry{
	"list_policy_guard_scopes": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the policy guard scope of the organization, which has at most one, " +
			"with the projects in it. For a caller without access to the whole organization the " +
			"list is empty, even when there is one.",
		Fields: policyGuardsScopeFields,
	},
	"create_policy_guard_scope": {
		Exposed: true,
		Tier:    TierAdmin,
		Description: "Creates the policy guard scope of the organization, which protects the " +
			"environments of the projects in it from changes. An organization has at most one. " +
			"create_policy_guard_rule adds the rules, associate_policy_guard_scope more projects.",
		Fields: policyGuardsScopeFields,
		Effects: "Guards all environments of the projects that it names, also those created " +
			"later. Nobody can change or delete a guarded environment, delete its project, or " +
			"change its proxy configurations, its OPAL scope or the policy repository that its " +
			"project uses.",
	},
	"get_policy_guard_scope": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Gets a policy guard scope with the projects in it. Only an organization " +
			"admin may; list_policy_guard_scopes returns the same to everybody who has access to " +
			"the whole organization.",
		Fields: policyGuardsScopeFields,
	},
	"delete_policy_guard_scope": {
		Exposed: true,
		Tier:    TierAdmin,
		Description: "Deletes the policy guard scope of the organization with all its rules. " +
			"disassociate_policy_guard_scope takes a single project out of it, and " +
			"delete_policy_guard_rule deletes a single rule.",
		Effects: "Lifts the protection of all guarded environments of the organization. Also " +
			"deletes the rules of the scope and its associations with projects. The roles, " +
			"resources, actions, condition sets and permissions that the rules created stay, and " +
			"can be changed and deleted again.",
	},
	"associate_policy_guard_scope": {
		Exposed: true,
		Tier:    TierAdmin,
		Description: "Adds a project to a policy guard scope and applies the rules of the scope " +
			"to its environments. That can go on after the answer, whose status is then " +
			"processing; wait gives it some seconds to finish, as its result cannot be asked for " +
			"later.",
		Fields: policyGuardsTaskFields,
		Effects: "Guards all environments of the project, also those created later. Nobody can " +
			"change or delete a guarded environment, delete its project, or change its proxy " +
			"configurations, its OPAL scope or the policy repository that its project uses. In " +
			"each environment, also creates the resources, actions, roles and condition sets " +
			"that the rules name and that are missing, grants the permissions that rules allow, " +
			"and takes from a role each permission that a rule without resource_set denies it. " +
			"Nobody can change what the rules name any more.",
	},
	"disassociate_policy_guard_scope": {
		Exposed: true,
		Tier:    TierAdmin,
		Description: "Takes a project out of a policy guard scope. delete_policy_guard_scope " +
			"does so for all projects at once.",
		Effects: "Lifts the protection of all environments of the project: they, and everything " +
			"in them that the rules protected, can be changed and deleted again. What the rules " +
			"created, granted or took away there stays as it is.",
	},
	"list_policy_guard_rules": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the rules of a policy guard scope. Each allows or denies an action " +
			"on a resource to a role or a user set in all environments of the projects in the " +
			"scope, and protects what it names from changes there.",
		Fields: []string{
			"id", "role_key", "resource_key", "action_key", "is_allowed",
			"user_set.key", "user_set.attribute", "user_set.operator", "user_set.value",
			"resource_set.key", "resource_set.attribute", "resource_set.operator",
			"resource_set.value",
		},
	},
	"create_policy_guard_rule": {
		Exposed: true,
		Tier:    TierAdmin,
		Description: "Adds a rule to a policy guard scope, which allows or denies an action on a " +
			"resource to a role or a user set in all environments of its projects. That can go " +
			"on after the answer, whose status is then processing; wait gives it some seconds to " +
			"finish, as its result cannot be asked for later.",
		Fields: policyGuardsTaskFields,
		Effects: "Applies all rules of the scope again in every environment of its projects: " +
			"creates the resources, actions, roles and condition sets that they name and that " +
			"are missing, grants the permissions that they allow, and takes from a role each " +
			"permission that a rule without resource_set denies it. Nobody can change the role, " +
			"resource, action and condition sets that the rule names in these environments any " +
			"more, nor roles and actions with the same key on other resources.",
	},
	"delete_policy_guard_rule": {
		Exposed: true,
		Tier:    TierAdmin,
		Description: "Deletes the rule of a policy guard scope that has the role, resource, " +
			"action and sets in the body. delete_policy_guard_scope deletes all rules.",
		Effects: "Lifts the protection of the role, resource, action and condition sets in the " +
			"rule, unless another rule names them, in all environments of the projects in the " +
			"scope. Permissions that the rule granted or took away stay as they are. A body " +
			"without user_set or resource_set also matches a rule that has one.",
	},
}
