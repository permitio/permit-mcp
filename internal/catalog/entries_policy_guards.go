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

	// policyGuardsProject is how a plan compares the project that a scope gets or loses.
	policyGuardsProject = Objects{In: "body", IDs: map[string]string{"": "project_id"}}

	// policyGuardsRule finds the rule that Permit takes a body for. It compares condition sets by
	// their keys, and a set that the body leaves out matches every rule, but a role does not.
	policyGuardsRule = Lookup{
		Read: "list_policy_guard_rules",
		Match: map[string]From{
			"resource_key": "body.resource_key", "action_key": "body.action_key",
			"role_key": "body.role_key", "user_set.key": "body.user_set.key",
			"resource_set.key": "body.resource_set.key",
		},
		Exact: []string{"role_key"},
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
		Change: &Change{
			Kind: KindCreate, List: "policy_guard_scope_details",
			Objects: &Objects{
				In: "body.policy_guard_scope_details", IDs: map[string]string{"": "project_id"},
			},
			// An organization has one at most, whatever its key is. The list is empty also for a
			// caller who may not see it, and Permit does not let them create one.
			Before: Lookup{Read: "list_policy_guard_scopes"},
		},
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
		Change: &Change{
			Kind: KindDelete, Before: Lookup{Read: "get_policy_guard_scope"},
			Along: []Along{{
				What: "rules of the scope", Read: "list_policy_guard_rules",
			}},
			Warnings: []Warning{{Text: "This lifts the policy guard from every project of the " +
				"organization, so that what it protects can be changed and deleted."}},
		},
	},
	"associate_policy_guard_scope": {
		Exposed: true,
		Tier:    TierAdmin,
		Description: "Adds a project to a policy guard scope and applies the rules of the scope " +
			"to its environments. That can go on after the answer, whose status is then " +
			"processing. Its result cannot be asked for later.",
		Fields: policyGuardsTaskFields,
		Effects: "Guards all environments of the project, also those created later. Nobody can " +
			"change or delete a guarded environment, delete its project, or change its proxy " +
			"configurations, its OPAL scope or the policy repository that its project uses. In " +
			"each environment, also creates the resources, actions, roles and condition sets " +
			"that the rules name and that are missing, grants the permissions that rules allow, " +
			"and takes from a role each permission that a rule without resource_set denies it. " +
			"Nobody can change what the rules name any more.",
		Change: &Change{
			Kind: KindAdd, List: "policy_guard_scope_details", Objects: &policyGuardsProject,
			Task: true, Before: Lookup{Read: "get_policy_guard_scope"},
			Along: []Along{{
				What: "rules that are applied in the environments of the project",
				Read: "list_policy_guard_rules",
			}},
		},
	},
	"disassociate_policy_guard_scope": {
		Exposed: true,
		Tier:    TierAdmin,
		Description: "Takes a project out of a policy guard scope. delete_policy_guard_scope " +
			"does so for all projects at once.",
		Effects: "Lifts the protection of all environments of the project: they, and everything " +
			"in them that the rules protected, can be changed and deleted again. What the rules " +
			"created, granted or took away there stays as it is.",
		Change: &Change{
			Kind: KindRemove, List: "policy_guard_scope_details", Objects: &policyGuardsProject,
			Before: Lookup{Read: "get_policy_guard_scope"},
			Along: []Along{{
				What: "rules that no longer protect anything in the project",
				Read: "list_policy_guard_rules",
			}},
			Warnings: []Warning{{Text: "This lifts the policy guard from the project, so that " +
				"what it protects there can be changed and deleted."}},
		},
	},
	"list_policy_guard_rules": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the rules of a policy guard scope. Each allows or denies an action " +
			"on a resource to a role or a user set in all environments of the projects in the " +
			"scope, and protects what it names from changes there. One that denies and has a " +
			"set takes no access away.",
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
			"on after the answer, whose status is then processing. Its result cannot be asked " +
			"for later. All names in a rule have to be keys, also the attribute of a set: " +
			"country and not user.country. The value of a set is a text, so its operator is " +
			"equals, not-equals, contains, or array_contains for an attribute that is a list. " +
			"With a date as the value, in the digits 0 to 9 like 2026-01-31, less-than, " +
			"less-than-equals, greater-than and greater-than-equals work too. A rule needs a " +
			"role_key or a user_set, and not both. One that allows an action cannot have both " +
			"user_set and resource_set here. One that denies and has a set takes no access " +
			"away: it protects what it names from changes.",
		Fields: policyGuardsTaskFields,
		Effects: "Applies all rules of the scope again in every environment of its projects: " +
			"creates the resources, actions, roles and condition sets that they name and that " +
			"are missing, grants the permissions that they allow, and takes from a role each " +
			"permission that a rule without resource_set denies it. Nobody can change the role, " +
			"resource, action and condition sets that the rule names in these environments any " +
			"more, nor roles and actions with the same key on other resources.",
		Change: &Change{
			Kind: KindCreate, Before: policyGuardsRule, Task: true,
			Warnings: []Warning{
				{When: "body.user_set", Text: "An environment that has a user set with this key " +
					"keeps it with its own conditions, not those in user_set, and the rule is " +
					"about that set. A rule that denies takes no access away from a user set."},
				{When: "body.resource_set", Text: "An environment that has a resource set with " +
					"this key keeps it with its own conditions, not those in resource_set, and " +
					"the rule is about that set. A rule that denies takes away no access to " +
					"a resource set."},
			},
		},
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
		Change: &Change{
			Kind: KindDelete, Before: policyGuardsRule,
			Warnings: []Warning{{Text: "This lifts the policy guard from what the rule names, " +
				"unless another rule names it too, so that it can be changed and deleted."}},
		},
	},
}
