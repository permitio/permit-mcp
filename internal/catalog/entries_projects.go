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
		Fields:  projectsProjectFields,
		Refused: []string{"body.active_policy_repo_id", "body.initial_environments.jwks"},
		Effects: "Also creates the environments Development and Production, unless " +
			"initial_environments names others or is empty. Each gets a tenant with the key " +
			"default and a PDP configuration with a new API key, and the default roles when the " +
			"organization has them switched on.",
		Change: &Change{
			Kind: KindCreate, Before: Lookup{
				Read: "get_project", With: map[string]any{"proj_id": From("body.key")},
			},
			// A plan has no line for an empty list.
			Warnings: []Warning{{
				When: "body.initial_environments",
				Text: "The project gets only the environments that are listed under " +
					"initial_environments. When none are, it has none.",
			}},
		},
	},
	"get_project": {
		Exposed: true, Tier: TierRead,
		Description: "Shows one project by its id or key. An active_policy_repo_id means that it " +
			"uses a policy repository, which get_active_policy_repo shows.",
		Fields: projectsProjectFields,
	},
	"update_project": {
		Exposed: true, Tier: TierAdmin,
		Description: "Changes the name, the description or the settings of a project. The key " +
			"cannot be changed, and no tool changes which policy repository the project uses.",
		Fields: projectsProjectFields,
		// The routes that change which policy repository it uses are closed too.
		Refused: []string{"body.active_policy_repo_id"},
		Effects: "settings replaces all settings of the project.",
		Change:  &Change{Kind: KindUpdate, Before: Lookup{Read: "get_project"}},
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
		Change: &Change{
			Kind: KindDelete, Before: Lookup{Read: "get_project"},
			Along: []Along{
				{
					What: "environments of the project",
					Read: "list_environments", Show: []string{"id", "key", "name"},
				},
				{
					What: "connections to policy repositories",
					Read: "list_policy_repos",
					// The rest, such as the status, changes without a write.
					Show: []string{"id", "key", "url", "main_branch_name"},
				},
			},
			Warnings: []Warning{{
				Text: "This deletes the project with all its environments and everything in " +
					"them, and their API keys stop working. What is in them is not counted " +
					"here. It cannot be undone.",
			}},
		},
	},
	"list_environments": {
		Exposed: true, Tier: TierRead,
		Description: "Lists the environments of a project. stats_environments counts what is in " +
			"one.",
		Fields: projectsEnvironmentFields,
	},
	"create_environment": {
		Exposed: true, Tier: TierAdmin,
		Description: "Creates an empty environment in a project. copy_environment_async " +
			"creates one with the policy of another.",
		Fields:  projectsEnvironmentFields,
		Refused: []string{"body.jwks"},
		Effects: "Also creates a tenant with the key default and a PDP configuration with a new " +
			"API key, and the default roles when the organization or the settings switch them " +
			"on. In a project that a policy guard protects, the environment is protected too and " +
			"gets the rules of the guard.",
		Change: &Change{
			Kind: KindCreate, Before: Lookup{
				Read: "get_environment", With: map[string]any{"env_id": From("body.key")},
			},
		},
	},
	"get_environment": {
		Exposed: true, Tier: TierRead,
		Description: "Shows one environment by its id or key, with whose tokens sign users in to " +
			"Elements there (jwks). jwks_unpinned names the checks of these tokens that are not " +
			"set.",
		Fields: projectsEnvironmentFields,
	},
	"update_environment": {
		Exposed: true, Tier: TierAdmin,
		Description: "Changes the name, the description, the settings or the branch name of an " +
			"environment. The key cannot be changed.",
		Fields:  projectsEnvironmentFields,
		Refused: []string{"body.jwks"},
		Effects: "settings replaces the settings of the environment, except some that Permit " +
			"manages itself.",
		Change: &Change{
			Kind: KindUpdate, Before: Lookup{Read: "get_environment"},
			Warnings: []Warning{{
				When: "body.custom_branch_name",
				Text: "custom_branch_name changes which branch of a policy repository has the " +
					"policy of this environment.",
			}},
		},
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
		Change: &Change{
			Kind: KindDelete, Before: Lookup{Read: "get_environment"},
			Along: []Along{{
				What: "counts of what is in the environment",
				Read: "stats_environments",
				Show: []string{
					"stats.users", "stats.tenants", "stats.roles", "stats.resources",
					"stats.policies",
				},
			}},
			Warnings: []Warning{{
				Text: "This deletes the environment with everything in it, and its API keys " +
					"stop working. It cannot be undone.",
			}},
		},
	},
	"copy_environment": {
		Reason: "It answers when the copy is done, which can take longer than a request may " +
			"here. copy_environment_async does the same copy.",
		Tier: TierAdmin,
	},
	"copy_environment_async": {
		Exposed: true, Tier: TierAdmin,
		Description: "Creates a new environment with the policy of another one of the same " +
			"project (resources, roles, relations, user sets, resource sets, rules and role " +
			"derivations). It works in the background and answers with a task_id, and " +
			"get_copy_environment_async_result has the result. It does not copy into an " +
			"environment that is there.",
		Fields: projectsCopyFields,
		Refused: []string{
			"body.target_env.existing", "body.target_env.new.jwks", "body.conflict_strategy",
			"body.delete_target_only_condition_sets",
		},
		Effects: "Creates the new environment as create_environment does, then copies into it " +
			"what scope selects of the source, and in a project with a policy repository its " +
			"custom policy files. Users, tenants, role assignments, resource instances, " +
			"relationship tuples and settings are not copied, nor are action groups, the " +
			"permissions that a role has through them and the roles that it extends.",
		Change: &Change{
			Kind: KindCreate, Task: true,
			Before: Lookup{
				Read: "get_environment",
				With: map[string]any{"env_id": From("body.target_env.new.key")},
			},
			Warnings: []Warning{{
				Text: "This does not list what is copied: the resources, roles, user sets, " +
					"resource sets and custom policies of the source that scope selects, with " +
					"what links them and what else Permit keeps with a resource, which can " +
					"switch on what the source has switched on. Without scope, all of " +
					"them are copied, and an empty include selects all of its kind.",
			}},
		},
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
