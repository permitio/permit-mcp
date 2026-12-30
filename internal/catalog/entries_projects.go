package catalog

// projectsProjectFields are shown of a project. Its settings are left out: they are a free map.
var projectsProjectFields = []string{
	"id", "key", "name", "description", "urn_namespace", "active_policy_repo_id", "created_at",
	"updated_at",
}

// projectsEnvironmentFields are shown of an environment. Left out are its settings, which are a
// free map, and the keys below jwks, which are free maps too.
var projectsEnvironmentFields = []string{
	"id", "key", "name", "description", "custom_branch_name", "jwks.url", "jwks.issuer",
	"jwks.audience", "jwks.user_key_claim", "jwks_unpinned", "created_at", "updated_at",
}

// projectsCopyFields are shown of a copy that runs in the background: how far it is, why it failed,
// and the environment that it copied into.
var projectsCopyFields = []string{
	"task_id", "status", "error.title", "error.message", "error.error_code", "result.id",
	"result.key", "result.name", "result.description", "result.custom_branch_name",
	"result.created_at", "result.updated_at",
}

// projectsRepoFields are shown of a policy repository. Its url never holds a password: Permit takes
// only SSH URLs, and none with a password.
var projectsRepoFields = []string{
	"id", "key", "url", "main_branch_name", "status", "failure_reason", "activate_when_validated",
	"delete_env_branch_on_env_delete", "credentials.auth_type",
}

// projectsCopyEffects is what else a copy of an environment changes, in the background or not.
const projectsCopyEffects = "Into a new environment: creates it as create_environment does. Into " +
	"an existing one, it can change what the users there may do. A role that both environments " +
	"have gets the name, the description, the attributes and the missing permissions of the " +
	"source. With the conflict_strategy fail, the default, nothing is written when the target " +
	"already has a resource, relation, user set or resource set that is copied, or a role that " +
	"both have with other attributes. With overwrite, each of them becomes as it is in the " +
	"source: copied resources lose the actions, attributes, permissions, rules, relations (with " +
	"their relationship tuples) and role derivations that only the target has. " +
	"delete_target_only_condition_sets also deletes the user sets and resource sets that only " +
	"the target has, with their rules. In a project with a policy repository, the custom policy " +
	"files are copied too, but into an existing environment only with overwrite. Users, tenants, " +
	"role assignments, resource instances, relationship tuples and settings are not copied, nor " +
	"are action groups, the permissions that a role has through them and the roles that it " +
	"extends."

// projectsEntries are the decisions about the operations below /v2/projects.
var projectsEntries = map[string]Entry{
	"list_projects": {
		Exposed: true, Tier: TierRead,
		Description: "Lists the projects of the active organization. list_environments has the " +
			"environments of one.",
		Fields: projectsProjectFields,
	},
	"create_project": {
		Exposed: true, Tier: TierAdmin,
		Description: "Creates a project in the active organization, with its first environments. " +
			"create_environment adds an environment to a project that exists.",
		Fields: projectsProjectFields,
		Effects: "Also creates the environments Development and Production, unless " +
			"initial_environments names others or is empty. Each gets a tenant with the key " +
			"default and a PDP configuration with a new API key, and the default roles when the " +
			"organization has them switched on. jwks in initial_environments decides whose " +
			"tokens sign users in to Elements there.",
	},
	"get_project": {
		Exposed: true, Tier: TierRead,
		Description: "Shows one project by its id or key. An active_policy_repo_id means that it " +
			"uses a policy repository, which get_active_policy_repo shows.",
		Fields: projectsProjectFields,
	},
	"update_project": {
		Exposed: true, Tier: TierAdmin,
		Description: "Changes the name, the description, the settings or the active policy " +
			"repository of a project. The key cannot be changed.",
		Fields: projectsProjectFields,
		Effects: "settings replaces all settings of the project. active_policy_repo_id changes " +
			"where the policy of all environments of the project comes from: another policy " +
			"repository or, with null, Permit itself.",
	},
	"delete_project": {
		Exposed: true, Tier: TierAdmin,
		Description: "Deletes a project with all its environments. delete_environment deletes " +
			"only one of them.",
		Effects: "Also deletes all environments of the project with everything in them: " +
			"resources, roles, relations, user sets, resource sets, users, tenants, role " +
			"assignments, resource instances, relationship tuples, Elements and PDP " +
			"configurations. The API keys of the project and of its environments stop working, " +
			"those of PDPs too. Members lose the access that they were given to the project or " +
			"its environments. Its connections to policy repositories are removed. It cannot be " +
			"undone.",
	},
	"list_environments": {
		Exposed: true, Tier: TierRead,
		Description: "Lists the environments of a project. stats_environments counts what is in " +
			"one.",
		Fields: projectsEnvironmentFields,
	},
	"create_environment": {
		Exposed: true, Tier: TierAdmin,
		Description: "Creates an empty environment in a project. copy_environment creates one " +
			"with the policy of another.",
		Fields: projectsEnvironmentFields,
		Effects: "Also creates a tenant with the key default and a PDP configuration with a new " +
			"API key, and the default roles when the organization or the settings switch them " +
			"on. jwks decides whose tokens sign users in to Elements there. In a project that a " +
			"policy guard protects, the environment is protected too and gets the rules of the " +
			"guard.",
	},
	"get_environment": {
		Exposed: true, Tier: TierRead,
		Description: "Shows one environment by its id or key, with whose tokens sign users in to " +
			"Elements there (jwks). jwks_unpinned names the checks of these tokens that are not " +
			"set.",
		Fields: projectsEnvironmentFields,
	},
	"update_environment": {
		Reason: "Its jwks decides whose tokens sign users in to Elements. Expose it once the " +
			"tool that runs it refuses that field.",
		Tier: TierAdmin,
		Description: "Changes the name, the description, the settings, the branch name or the " +
			"sign-in of Elements users (jwks) of an environment. The key cannot be changed.",
		Effects: "settings replaces all settings of the environment. jwks replaces the whole " +
			"configuration, but keeps an issuer, audience or user_key_claim that is left out. It " +
			"decides whose tokens sign users in to Elements; null removes it, and nobody can " +
			"sign in with such a token any more.",
	},
	"delete_environment": {
		Exposed: true, Tier: TierAdmin,
		Description: "Deletes an environment with everything in it. delete_project deletes all " +
			"environments of a project.",
		Effects: "Also deletes everything in the environment: resources, roles, relations, user " +
			"sets, resource sets, users, tenants, role assignments, resource instances, " +
			"relationship tuples, Elements and PDP configurations. Its API keys stop working, " +
			"those of PDPs too. Members lose the access that they were given to this environment " +
			"alone. Its branch in the policy repository is deleted when the repository has " +
			"delete_env_branch_on_env_delete. It cannot be undone.",
	},
	"copy_environment": {
		Exposed: true, Tier: TierAdmin,
		Description: "Copies the policy of an environment (resources, roles, relations, user " +
			"sets, resource sets, rules and role derivations) into a new or an existing " +
			"environment of the same project, and waits for the result. copy_environment_async " +
			"does it in the background.",
		Fields:  projectsEnvironmentFields,
		Effects: projectsCopyEffects,
	},
	"copy_environment_async": {
		Exposed: true, Tier: TierAdmin,
		Description: "Starts the same copy as copy_environment in the background and answers " +
			"with a task_id, for a large environment. get_copy_environment_async_result has the " +
			"result.",
		Fields:  projectsCopyFields,
		Effects: projectsCopyEffects,
	},
	"get_copy_environment_async_result": {
		Exposed: true, Tier: TierRead,
		Description: "Shows whether a copy that copy_environment_async started has ended, with " +
			"the environment that it copied into or the reason why it failed. It needs the " +
			"environment that was copied from, and knows a copy only for some time.",
		Fields: projectsCopyFields,
	},
	"stats_environments": {
		Exposed: true, Tier: TierRead,
		Description: "Counts the users, tenants, roles and resources of an environment, the " +
			"actions of its resources (policies) and its active users in this month (mau). It " +
			"needs write access to the environment. stats_organization has a whole organization.",
		Fields: []string{
			"id", "key", "name", "stats.users", "stats.tenants", "stats.roles", "stats.resources",
			"stats.policies", "stats.mau",
		},
	},
	"test_jwks_by_url": {
		Reason: "It makes Permit send a request to a URL that the caller chooses.",
		Tier:   TierAdmin,
	},
	"list_policy_repos": {
		Exposed: true, Tier: TierRead,
		Description: "Lists the git repositories that are connected to a project for its policy, " +
			"used or not. For a caller with access to single environments only the list is " +
			"empty, even when there are some. get_active_policy_repo shows the one in use.",
		Fields: projectsRepoFields,
	},
	"create_policy_repo": {
		Reason: "It takes a private key, which is a secret.",
		Tier:   TierAdmin,
	},
	"get_active_policy_repo": {
		Exposed: true, Tier: TierRead,
		Description: "Shows the policy repository that a project uses now. It answers not found " +
			"when the project uses none.",
		Fields: projectsRepoFields,
	},
	"disable_active_policy_repo": {
		Reason: "Changes to policy repositories are not offered, see PER-22070.",
		Tier:   TierAdmin,
	},
	"get_policy_repo": {
		Exposed: true, Tier: TierRead,
		Description: "Shows one policy repository of a project by its id or key, with the reason " +
			"when Permit cannot use it (failure_reason).",
		Fields: projectsRepoFields,
	},
	"update_policy_repo": {
		Reason: "Changes to policy repositories are not offered, see PER-22070.",
		Tier:   TierAdmin,
	},
	"delete_policy_repo": {
		Reason: "Changes to policy repositories are not offered, see PER-22070.",
		Tier:   TierAdmin,
	},
	"activate_policy_repo": {
		Reason: "Changes to policy repositories are not offered, see PER-22070.",
		Tier:   TierAdmin,
	},
	"get_scope_config": {
		Reason: "The data sources in its answer can hold credentials.",
		Tier:   TierAdmin,
	},
	"set_scope_config": {
		Reason: "It takes data sources that can hold credentials, and decides which data PDPs " +
			"load.",
		Tier: TierAdmin,
	},
	"reset_scope_config": {
		Reason: "It removes the custom data sources of the PDPs of an environment, which no " +
			"agent can see or put back.",
		Tier: TierAdmin,
	},
}
