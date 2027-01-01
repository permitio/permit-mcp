package catalog

import "slices"

var (
	// schemaConditionSetFields are shown of a user set or resource set. Its conditions are the rule
	// that the customer wrote.
	schemaConditionSetFields = []string{
		"id", "key", "name", "description", "type", "conditions.*", "parent_id", "resource_id",
		"resource.key", "resource.name", "render_issue.code", "render_issue.message",
		"render_issue.since", "created_at", "updated_at",
	}

	// schemaConditionSetState are the fields of a condition set that matter to a plan. The others
	// change by themselves: times, what is wrong with its policy, and what its type has.
	schemaConditionSetState = []string{
		"id", "key", "name", "description", "type", "conditions.*", "parent_id", "resource_id",
		"resource.key", "resource.name",
	}

	// schemaConditionSetNames say which condition set one is.
	schemaConditionSetNames = []string{"id", "key", "name", "type"}

	// schemaGroupLinkFields are shown of a group in the lists of its links to other groups. The id
	// there is that of the link and not of the group.
	schemaGroupLinkFields = []string{
		"group_instance_key", "group_resource_type_key", "group_tenant",
	}

	// schemaGroupLink finds the group in the body among those that the group in the path is a
	// member of. What looks like an id in the body is always one to Permit, never the key of a
	// group, so schemaGroupLinkKeys keeps no group out.
	schemaGroupLink = Lookup{
		Read:  "list_group_children",
		Match: map[string]From{"group_instance_key": "body.group_instance_key"},
	}
	schemaGroupLinkKeys = []string{"group_instance_key"}

	// schemaGroupRole finds the role in the body among those that a group has.
	schemaGroupRole = Lookup{
		Read: "list_group_roles",
		Match: map[string]From{
			"key": "body.role", "resource.key": "body.resource",
			"resource_instance.key": "body.resource_instance",
		},
	}

	// schemaGroupUser gets the user in the path from the users of the group there.
	schemaGroupUser = Lookup{
		Read: "list_group_users", Match: map[string]From{"key": "path.user_id"},
	}

	// schemaGroupFields are shown of a group.
	schemaGroupFields = slices.Concat([]string{"id"}, schemaGroupLinkFields)

	// schemaGroupWriteFields are shown of a group in the answer to a change of it. The ids of all
	// its users are left out: list_group_users has them in pages.
	schemaGroupWriteFields = slices.Concat(schemaGroupLinkFields, []string{"assigned_roles"})

	// schemaResourceFields are shown of a resource type, with everything that belongs to it.
	schemaResourceFields = []string{
		"id", "key", "name", "description", "urn", "type_attributes.*",
		"actions.*.id", "actions.*.key", "actions.*.name", "actions.*.description",
		"action_groups.*",
		"attributes.*.id", "attributes.*.key", "attributes.*.type", "attributes.*.description",
		"relations.*.resource",
		"roles.*.id", "roles.*.key", "roles.*.name", "roles.*.description", "roles.*.permissions",
		"roles.*.extends", "roles.*.granted_to.users_with_role.role",
		"roles.*.granted_to.users_with_role.on_resource",
		"roles.*.granted_to.users_with_role.linked_by_relation",
		"roles.*.granted_to.users_with_role.when.no_direct_roles_on_object",
		"roles.*.granted_to.when.no_direct_roles_on_object",
		"created_at", "updated_at",
	}

	// schemaActionGroupFields are shown of an action group.
	schemaActionGroupFields = []string{
		"id", "key", "name", "description", "actions", "attributes.*", "resource_id", "created_at",
		"updated_at",
	}

	// schemaActionFields are shown of an action.
	schemaActionFields = []string{
		"id", "key", "name", "description", "permission_name", "attributes.*", "resource_id",
		"created_at", "updated_at",
	}

	// schemaAttributeFields are shown of an attribute of a resource type or of users.
	schemaAttributeFields = []string{
		"id", "key", "type", "description", "built_in", "resource_key", "resource_id",
		"created_at", "updated_at",
	}

	// schemaRelationFields are shown of a relation.
	schemaRelationFields = []string{
		"id", "key", "name", "description", "subject_resource", "subject_resource_id",
		"object_resource", "object_resource_id", "created_at", "updated_at",
	}

	// schemaDerivedRoleRuleFields are shown of a rule that derives a role from another one.
	schemaDerivedRoleRuleFields = []string{
		"role", "on_resource", "linked_by_relation", "when.no_direct_roles_on_object",
	}

	// schemaRoleKeys are where the body of a role names other parts of the policy.
	schemaRoleKeys = []string{
		"permissions", "extends", "granted_to.users_with_role.role",
		"granted_to.users_with_role.on_resource", "granted_to.users_with_role.linked_by_relation",
	}
	// schemaRoleFields are shown of a role.
	schemaRoleFields = []string{
		"id", "key", "name", "description", "permissions", "extends", "attributes.*",
		"granted_to.users_with_role.role", "granted_to.users_with_role.on_resource",
		"granted_to.users_with_role.linked_by_relation",
		"granted_to.users_with_role.when.no_direct_roles_on_object",
		"granted_to.when.no_direct_roles_on_object", "created_at", "updated_at",
	}

	// schemaResourceRoleFields are shown of a role of a resource type.
	schemaResourceRoleFields = slices.Concat(schemaRoleFields, []string{"resource", "resource_id"})

	// schemaRoleListFields are shown of the roles above or below a role.
	schemaRoleListFields = schemaRoleList(schemaRoleFields)

	// schemaResourceRoleListFields are shown of the roles above or below a role of a resource type.
	schemaResourceRoleListFields = schemaRoleList(schemaResourceRoleFields)
)

// schemaRoleList returns what is shown of a list of roles. The specification has them below
// "roles", as an array or as a page with the array below "data".
func schemaRoleList(role []string) []string {
	shown := []string{"roles.total_count", "roles.page_count"}
	for _, field := range role {
		shown = append(shown, "roles."+field, "roles.data."+field)
	}
	return shown
}

// schemaConditionsForm says how conditions are written, for which the specification has no schema.
const schemaConditionsForm = `conditions look like {"allOf": [{"user.location": {"equals": ` +
	`"us"}}]}. Each condition has one attribute that exists, with user., resource. or tenant. ` +
	"before its key, and one operator, such as equals, not-equals, in, contains, greater-than or " +
	"array_contains. allOf, anyOf and not combine them."

// schemaRuleChange returns what a write does to one of the derived role rules of a role. Two of
// them are the same when they start from the same role over the same relation.
func schemaRuleChange(kind Kind) *Change {
	return &Change{
		Kind: kind, At: "granted_to.users_with_role", Before: Lookup{Read: "get_resource_role"},
		Keys: []string{"role", "on_resource", "linked_by_relation"},
	}
}

// schemaResourceChange returns what an update of a resource type does, or its replacement. They
// differ in what a null urn does: an update leaves the urn as it is, and for a replacement Permit
// makes one, which a plan puts into the body.
func schemaResourceChange(kind Kind) *Change {
	keys := []string{"relations.*"}
	for _, key := range schemaRoleKeys {
		keys = append(keys, "roles.*."+key)
	}
	return &Change{
		Kind: kind, Before: Lookup{Read: "get_resource"}, Keys: keys,
		Merge: []string{"actions.*", "attributes.*", "roles.*", "roles.*.granted_to"},
		NullKeeps: []string{
			"urn", "attributes", "relations", "roles", "roles.*.permissions", "roles.*.extends",
		},
		Nested: []string{"relations.*.resource"},
		// By ids where there is a filter, as a key can also be that of a part of another type.
		Along: []Along{
			{
				What: "condition set rules that allow an action that goes", Of: "actions",
				Read: "list_set_permissions", With: map[string]any{"permission": From("part.id")},
			},
			{
				What: "environment roles, with the permissions that they lose", Of: "actions",
				Read: "list_roles", Scan: true,
			},
			{
				What: "assignments of a role that goes", Of: "roles",
				Read: "list_role_assignments_detailed",
				With: map[string]any{"role": From("part.id")}, Show: factsAssignmentKeys,
			},
			{
				What: "invites with a role that goes", Of: "roles",
				Read: "list_user_invites", With: map[string]any{"role": From("part.id")},
			},
			{
				What: "other resource types, with the derived role rules that their roles lose. " +
					"__tenant has the environment roles",
				Of: "roles", Read: "list_resources", Scan: true,
				With: map[string]any{"include_built_in": true},
			},
			{
				What: "relationships in a relation that goes", Of: "relations",
				Read: "list_relationship_tuples", With: map[string]any{
					"relation": From("part.key"), "object_type": From("before.id"),
					"include_total_count": true,
				},
			},
			{
				// A plan adds the rules of these sets, and the sets that stay although they use it.
				What: "resource sets of the type that use an attribute that goes, and the sets " +
					"below them. Permit does not list the sets that it makes itself, whose keys " +
					"start with __autogen_",
				Of: "attributes", Read: "list_condition_sets", Scan: true,
				Show: []string{"id", "key", "name", "type"},
			},
		},
	}
}

// schemaPartCreate returns what a create of one part of a resource type does. read gets such a
// part, and by is the parameter that names it there. keys are where the body names parts of the
// policy.
func schemaPartCreate(read, by string, keys ...string) *Change {
	return &Change{
		Kind: KindCreate, Keys: keys,
		Before: Lookup{Read: read, With: map[string]any{by: From("body.key")}},
	}
}

// schemaPartDelete returns what a delete of one part of a resource type does. It does the same as
// an update of the type that leaves the part out, so the same goes along with it.
func schemaPartDelete(of, by string) *Change {
	return &Change{
		Kind: KindDelete, Before: Lookup{Read: "get_resource"}, Part: &Part{Of: of, By: by},
		Along: slices.DeleteFunc(schemaResourceChange(KindUpdate).Along,
			func(along Along) bool { return along.Of != of }),
	}
}

// schemaUserAttributeDelete returns what a delete of an attribute of users does: they are a type
// that Permit makes itself, and that no argument names.
func schemaUserAttributeDelete() *Change {
	change := schemaPartDelete("attributes", "attribute_id")
	change.Before.With = map[string]any{"resource_id": "__user"}
	return change
}

// schemaEntries are the decisions about the operations below /v2/schema.
var schemaEntries = map[string]Entry{
	"bulk_create_or_replace_roles": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Creates or replaces many roles at once, environment roles and the roles of " +
			"resource types alike. update_role and update_resource_role change one role, and " +
			"only the fields that they are given.",
		Fields: []string{"created", "updated"},
		Effects: "A role that exists gets the name, description, attributes and permissions of " +
			"the body: what the body leaves out of these is emptied, and permissions that it " +
			"does not list are revoked from everyone who has the role. Permissions through " +
			"action groups stay, although a plan shows them as removed, and permissions cannot " +
			"name an action group. extends and granted_to replace the roles that it extends and " +
			"its derived role rules when they are given, and a null granted_to deletes the " +
			"rules. when of granted_to changes only together with the rules. Roles that the " +
			"body does not name stay, and so do all role assignments. Also " +
			"creates a user set for each new role.",
		// The tools read a role of a resource type with get_resource_role instead.
		Change: &Change{
			Kind: KindReplace, Items: "body.operations", Same: []string{"key"},
			Resets: map[string]any{"description": nil, "attributes": nil, "permissions": nil},
			Merge:  []string{"granted_to"}, NullKeeps: []string{"extends"},
			Keys:   slices.Concat([]string{"resource"}, schemaRoleKeys),
			Before: Lookup{Read: "get_role", With: map[string]any{"role_id": From("body.key")}},
		},
	},
	"list_condition_sets": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the condition sets of an environment with their conditions: user " +
			"sets, which match users by their attributes, and resource sets, which match " +
			"resource instances. Nobody is assigned to a set as to a role; list_set_permissions " +
			"has the rules that say what a user set may do on a resource set. The sets that " +
			"Permit creates for roles and resources are left out.",
		Fields: schemaConditionSetFields,
	},
	"create_condition_set": {
		Exposed: true,
		Tier:    TierPolicyWrite,
		Description: "Creates a user set or a resource set from conditions on attributes. It " +
			"gives no access by itself: assign_set_permissions allows a user set an action on a " +
			"resource set. Take the ids for parent_id and resource_id from list_condition_sets " +
			"and list_resources: a plan takes no keys there. Permit refuses a new set without " +
			"conditions. " + schemaConditionsForm,
		Fields: schemaConditionSetFields,
		Effects: "A user set has no resource: Permit leaves out the resource_id that the body " +
			"has. Permit also stores conditions that it cannot make a policy from. Then the set " +
			"has no effect, and get_condition_set says why in render_issue, a little after the " +
			"change.",
		Change: &Change{
			Kind: KindCreate,
			Before: Lookup{
				Read: "get_condition_set",
				With: map[string]any{"condition_set_id": From("body.key")},
				Show: schemaConditionSetState,
			},
		},
	},
	"get_condition_set": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Gets a user set or resource set with its conditions and, when its policy " +
			"cannot be generated, what is wrong with it. get_condition_set_ancestors has the " +
			"sets whose conditions apply to it as well.",
		Fields: schemaConditionSetFields,
	},
	"update_condition_set": {
		Exposed: true,
		// It is decided that this is no delete, although new conditions can end access. As one, it
		// would be refused with every client that cannot ask a person.
		Tier: TierPolicyWrite,
		Description: "Changes the name, description, conditions or parent of a condition set. " +
			"Its key, type and resource cannot change. parent_id takes an id: a plan takes no " +
			"key there. assign_set_permissions and unassign_set_permissions change the rules " +
			"that name it. " + schemaConditionsForm,
		Fields: schemaConditionSetFields,
		Effects: "conditions replaces all conditions of the set. That changes which users or " +
			"resource instances it matches, and so who has access through every rule that names " +
			"it or a set below it. parent_id moves the set below another one, whose conditions " +
			"then apply too, and null takes it out from under its parent. Permit also stores " +
			"conditions that it cannot make a policy from. Then the policy that the set had " +
			"before stays in force, and get_condition_set says why in render_issue, a little " +
			"after the change.",
		Change: &Change{
			Kind:   KindUpdate,
			Before: Lookup{Read: "get_condition_set", Show: schemaConditionSetState},
			Along: []Along{{
				What: "condition sets below it, to which its conditions apply as well",
				Read: "get_condition_set_descendants", Show: schemaConditionSetNames,
			}},
		},
	},
	"delete_condition_set": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Deletes a user set or resource set. unassign_set_permissions removes a " +
			"single rule and keeps the set.",
		Effects: "Also deletes all sets below it, at every depth, and every condition set rule " +
			"that names one of the deleted sets, which revokes the access that these rules give.",
		Change: &Change{
			Kind:   KindDelete,
			Before: Lookup{Read: "get_condition_set", Show: schemaConditionSetState},
			// A plan adds the rules of all these sets.
			Along: []Along{{
				What: "condition sets below it",
				Read: "get_condition_set_descendants", Show: schemaConditionSetNames,
			}},
		},
	},
	"get_condition_set_ancestors": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the sets above a condition set: its parent, the parent of that, and " +
			"so on. A set matches only what also fits the conditions of all of these. " +
			"get_condition_set_descendants has the sets below it.",
		Fields: schemaConditionSetFields,
		Whole:  true,
	},
	"get_condition_set_descendants": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the sets below a condition set, at every depth, which take over its " +
			"conditions and are deleted with it. get_condition_set_ancestors has the sets above " +
			"it.",
		Fields: schemaConditionSetFields,
		Whole:  true,
	},
	"list_group": {
		Tier:   TierRead,
		Reason: "Deprecated: list_direct_group replaces it.",
	},
	"create_group": {
		Exposed: true,
		Tier:    TierPolicyWrite,
		Description: "Creates an empty group in a tenant. A group is a resource instance of a " +
			"type that has a member role; its members get the roles that the group has. " +
			"assign_user_to_group adds users, assign_role_to_group roles. group_instance_key is " +
			"the key alone, without the type. Name the type, which is group when it is left out, " +
			"and the tenant by their keys.",
		Fields: schemaGroupWriteFields,
		Effects: "Creates the resource instance of the group. Creates the resource type as well, " +
			"with the actions read, write, delete and update, when there is none with that key. " +
			"Adds the member role to the type when it has none, which makes a group of every " +
			"other instance of that type. Permit refuses a key that another instance of the " +
			"type has, also when that is no group.",
		Change: &Change{
			Kind: KindCreate, Keys: []string{"group_resource_type_key"},
			Before: Lookup{
				Read: "list_direct_group",
				With: map[string]any{"search": From("body.group_instance_key")},
				Match: map[string]From{
					"group_instance_key":      "body.group_instance_key",
					"group_resource_type_key": "body.group_resource_type_key",
				},
			},
		},
	},
	"list_direct_group": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the groups of an environment, also by tenant or resource type. A " +
			"group is a resource instance of a type that has a member role. list_group_users, " +
			"list_group_roles, list_group_parents and list_group_children tell what belongs to " +
			"one group.",
		Fields: schemaGroupFields,
	},
	"get_direct_group": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Gets one group with its resource type and tenant. list_group_users has its " +
			"users and list_group_roles its roles.",
		Fields: schemaGroupFields,
	},
	"get_group": {
		Tier:   TierRead,
		Reason: "Deprecated: get_direct_group replaces it.",
	},
	"delete_group": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Deletes a group. remove_user_from_group and remove_role_from_group take a " +
			"single user or role out of it.",
		Effects: "Deletes the resource instance that the key names, also when it is not a group, " +
			"with its relationships, the role assignments on it and the invites to it. Its " +
			"members lose the roles that they have only through it; the users stay. When no " +
			"other instance of its type is left, also deletes the member role of the type, with " +
			"its permissions and the derived role rules that use it.",
		Change: &Change{
			Kind: KindDelete, Before: Lookup{Read: "get_direct_group"},
			Along: []Along{
				{
					What: "relationships that have it as the subject, such as the roles that it " +
						"has",
					Read: "list_relationship_tuples", With: map[string]any{
						"subject": From("before.id"), "include_total_count": true,
					},
				},
				{
					What: "relationships that have it as the object",
					Read: "list_relationship_tuples", With: map[string]any{
						"object": From("before.id"), "include_total_count": true,
					},
				},
				{
					What: "role assignments on it, such as those of its members",
					Read: "list_role_assignments_detailed",
					With: map[string]any{"resource_instance": From("before.id")},
					Show: factsAssignmentKeys,
				},
				factsInvitesTo("before.group_tenant"),
				{
					What: "instances of its type, with this one: when it is the only one, the " +
						"member role of the type is deleted too",
					Explains: true,
					Read:     "list_resource_instances", With: map[string]any{
						"resource":            From("before.group_resource_type_key"),
						"include_total_count": true,
					},
					Show: []string{"key"},
				},
			},
		},
	},
	"assign_group_to_group": {
		Exposed: true,
		Tier:    TierPolicyWrite,
		Description: "Makes a group a member of another group of the same type: the members of " +
			"the group in the path get the roles of the group in the body. Name the group in the " +
			"path as type:key and the one in the body by its key alone. assign_user_to_group " +
			"adds a single user.",
		Fields: schemaGroupWriteFields,
		// A person who is asked sees two names, and not which of them is in the path.
		Effects: "The members of the group that is named as type:key get the roles of the group " +
			"that is named by its key alone, and not the other way round. The first time for a " +
			"resource type, also creates a relation of the type to itself and a derived role " +
			"rule that gives its member role over that relation. When a rule gives the member " +
			"role over another relation of the type to itself already, Permit adds none, and " +
			"the members do not get the roles by this.",
		Change: &Change{Kind: KindCreate, Before: schemaGroupLink, Keys: schemaGroupLinkKeys},
	},
	"remove_group_from_group": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Ends the membership of the group in the path in the group in the body, " +
			"which assign_group_to_group made. Both groups stay. Name the group in the path as " +
			"type:key and the one in the body by its key alone.",
		Effects: "The members of the group that is named as type:key lose the roles that they " +
			"have only through the group that is named by its key alone.",
		Change: &Change{Kind: KindDelete, Before: schemaGroupLink, Keys: schemaGroupLinkKeys},
	},
	"list_group_children": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the groups that a group is a member of, whose roles its members get. " +
			"list_group_parents has the opposite direction. Name the group as type:key: with an " +
			"id the list is empty.",
		Fields: schemaGroupLinkFields,
	},
	"list_group_parents": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the groups that are members of a group, whose members get its roles. " +
			"list_group_children has the opposite direction. Name the group as type:key: with an " +
			"id the list is empty.",
		Fields: schemaGroupLinkFields,
	},
	"list_group_roles": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the roles that a group gives to its members, each with the resource " +
			"type and instance on which they have it. Roles through other groups are left out: " +
			"list_group_children has those groups. Name the group as type:key: with an id the " +
			"list is empty.",
		Fields: []string{
			"key", "resource.id", "resource.key", "resource_instance.id", "resource_instance.key",
		},
	},
	"assign_role_to_group": {
		Exposed: true,
		Tier:    TierPolicyWrite,
		Description: "Gives all members of a group a role on one resource instance. Name the " +
			"group as type:key and the instance by its key. assign_role gives a role to one user.",
		Fields: schemaGroupWriteFields,
		Effects: "Creates the resource instance in the tenant of the group when there is none " +
			"with that key; Permit takes an id there for a key too. tenant in the body has no " +
			"effect. The first time for this role and type of group, also creates a relation " +
			"between the two resource types and a derived role rule that gives the role to the " +
			"members over it. When a rule gives members of such groups the role over another " +
			"relation already, Permit adds none, and the members do not get the role by this.",
		Change: &Change{
			Kind: KindCreate, Idempotent: true, Before: schemaGroupRole,
			Keys: []string{"role", "resource"},
		},
	},
	"remove_role_from_group": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Takes a role on one resource instance away from a group. Name the group as " +
			"type:key and the instance by its key. unassign_role takes a role away from one user.",
		Effects: "The members of the group lose the role on that instance, unless they also have " +
			"it in another way. When no group of the type has a role with this key on any " +
			"instance anymore, also deletes the derived role rule that gave it. tenant in the " +
			"body has no effect.",
		Change: &Change{
			Kind: KindDelete, Before: schemaGroupRole,
			// What looks like an id is always the id of an instance here, never its key.
			Keys: []string{"role", "resource", "resource_instance"},
		},
	},
	"list_group_users": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the users who are members of a group themselves. Members through " +
			"another group are left out: list_group_parents has those groups. Name the group as " +
			"type:key: with an id the list is empty.",
		Fields: []string{"id", "key"},
	},
	"assign_user_to_group": {
		Exposed: true,
		Tier:    TierDataWrite,
		Description: "Makes a user a member of a group, which gives them the roles of the group. " +
			"Name the group as type:key. assign_group_to_group adds all members of another group.",
		Fields: schemaGroupWriteFields,
		Effects: "The user gets the roles of the group and those of the groups that it is a " +
			"member of, and becomes a member of its tenant. tenant in the body has no effect.",
		Change: &Change{
			Kind: KindCreate, Idempotent: true, Access: true, Before: schemaGroupUser,
		},
	},
	"remove_user_from_group": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Ends the membership of a user in a group. Name the group as type:key. " +
			"remove_group_from_group does it for all members of another group.",
		Effects: "The user loses the roles that they have only through the group, or through " +
			"the groups that it is a member of. When membership of the group was their last role " +
			"in its tenant and on the resource instances there, also ends their membership of " +
			"the tenant. tenant in the body has no effect.",
		Change: &Change{
			Kind: KindDelete, Before: schemaGroupUser,
			Along: []Along{
				{
					What: "roles that the group has itself, which the user loses unless they " +
						"have them in another way",
					Read: "list_group_roles",
				},
				{
					What: "roles of the user, with this membership as the role member: when no " +
						"other one is in the same tenant, the membership of the tenant ends too",
					Explains: true, Read: "list_role_assignments_detailed",
					With: map[string]any{"user": From("before.id")}, Show: factsAssignmentKeys,
				},
			},
		},
	},
	"list_resources": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the resource types of an environment, each with its actions, action " +
			"groups, attributes, relations and roles: most of the policy model in one answer. " +
			"list_resource_instances has the objects of these types, and list_roles the roles " +
			"that belong to no resource type.",
		Fields: schemaResourceFields,
	},
	"create_resource": {
		Exposed: true,
		Tier:    TierPolicyWrite,
		Description: "Creates a resource type, a kind of object that the policy protects, with " +
			"the actions, attributes, relations and roles in the body. create_resource_instance " +
			"creates a single object of it.",
		Fields: schemaResourceFields,
		Effects: "Also creates a resource set that matches every instance of the type. When the " +
			"environment has default roles turned on and a signed-in member makes the call, also " +
			"grants these roles their default actions on the new type, and creates the ones that " +
			"are missing, so users who have them get access to it.",
		Change: &Change{
			Kind: KindCreate, Nested: []string{"relations.*.resource"},
			Before: Lookup{
				Read: "get_resource", With: map[string]any{"resource_id": From("body.key")},
			},
			Keys: schemaResourceChange(KindUpdate).Keys,
		},
	},
	"get_resource": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Gets one resource type with its actions, action groups, attributes, " +
			"relations and roles. get_resource_instance gets a single object of a type.",
		Fields: schemaResourceFields,
	},
	"replace_resource": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Replaces the definition of a resource type, or creates the type when there " +
			"is none with that key. update_resource changes only the fields that it is given.",
		Fields: schemaResourceFields,
		Effects: "Deletes every action that the body does not list, also from the roles, action " +
			"groups and condition set rules that have it. When the body has attributes, " +
			"relations or roles, deletes the ones that it does not list: an attribute with the " +
			"resource sets of the type that use it, a relation with its relationships and " +
			"derived role rules, a role with its permissions, assignments and invites and the " +
			"derived role rules that name it. Relations that it lists get a new description. A " +
			"relation that gets another resource type keeps its relationships and derived role " +
			"rules, and the access that they give. Other fields that the body leaves out stay as " +
			"they are, and a null urn gives the type the one that Permit makes. When it creates " +
			"the type, it has the effects of create_resource.",
		Change: schemaResourceChange(KindReplace),
	},
	"update_resource": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Changes the fields of a resource type that the body has. " +
			"create_resource_action, create_resource_attribute, create_resource_relation and " +
			"create_resource_role add a single item without touching the others.",
		Fields: schemaResourceFields,
		Effects: "actions, attributes, relations and roles each replace the whole map: what a " +
			"given map leaves out is deleted. An action is also deleted from the roles, action " +
			"groups and condition set rules that have it, an attribute with the resource sets " +
			"of the type that use it, a relation with its relationships and derived role rules, " +
			"a role with its permissions, assignments and invites and the derived role rules " +
			"that name it. Relations that it lists get a new description. A relation that gets " +
			"another resource type keeps its relationships and derived role rules, and the " +
			"access that they give. type_attributes replaces the whole map too. In a role that " +
			"stays, permissions, extends and granted_to do what they do in update_resource_role.",
		Change: schemaResourceChange(KindUpdate),
	},
	"delete_resource": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Deletes a resource type with everything that belongs to it. " +
			"delete_resource_instance deletes a single object of it.",
		Effects: "Also deletes its actions, action groups, attributes and roles, its relations " +
			"and those of other types to it, all its instances with their relationships and role " +
			"assignments, the resource sets on it with their rules, the derived role rules that " +
			"use it, the invites to its instances and with its roles, and the permission levels " +
			"of its roles in Elements. All access that comes from these ends.",
		Change: &Change{
			Kind: KindDelete, Before: Lookup{Read: "get_resource"},
			// By ids where there is a filter, as in schemaResourceChange.
			Along: []Along{
				{
					What: "instances of the type", Read: "list_resource_instances",
					With: map[string]any{
						"resource": From("before.id"), "include_total_count": true,
					},
					Show: []string{"id", "key", "tenant"},
				},
				{
					What: "role assignments on these instances",
					Read: "list_role_assignments_detailed",
					With: map[string]any{"resource": From("before.id")}, Show: factsAssignmentKeys,
				},
				{
					What: "invites with a role of the type", Of: "roles",
					Read: "list_user_invites", With: map[string]any{"role": From("part.id")},
				},
				{
					What: "relationships that have one of these instances as the object",
					Read: "list_relationship_tuples", With: map[string]any{
						"object_type": From("before.id"), "include_total_count": true,
					},
				},
				{
					What: "relationships that have one of these instances as the subject",
					Read: "list_relationship_tuples", With: map[string]any{
						"subject_type": From("before.id"), "include_total_count": true,
					},
				},
				// The sets on the type have rules for its actions alone, so these are all rules.
				{
					What: "condition set rules that allow an action of the type", Of: "actions",
					Read: "list_set_permissions",
					With: map[string]any{"permission": From("part.id")},
				},
				{
					What: "resource sets on the type. Permit does not list the one that it makes " +
						"itself, whose key starts with __autogen_",
					Read: "list_condition_sets", Scan: true,
					Show: []string{"id", "key", "name", "type"},
				},
				{
					What: "environment roles, with the permissions and derived role rules that " +
						"they lose",
					Read: "list_roles", Scan: true,
				},
				{
					What: "other resource types, with the relations and derived role rules that " +
						"they lose. __tenant has the environment roles",
					Read: "list_resources", Scan: true,
					With: map[string]any{"include_built_in": true},
				},
			},
		},
	},
	"list_resource_action_groups": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the action groups of a resource type. An action group is a key for " +
			"several actions, which a role can have as one permission. list_resource_actions has " +
			"the actions.",
		Fields: schemaActionGroupFields,
	},
	"create_resource_action_group": {
		Exposed: true,
		Tier:    TierPolicyWrite,
		Description: "Creates an action group of a resource type from actions that it has. No " +
			"role has it yet: assign_permissions_to_role and assign_permissions_to_resource_role " +
			"grant it.",
		Fields: schemaActionGroupFields,
		Change: schemaPartCreate(
			"get_resource_action_group", "action_group_id", "actions",
		),
	},
	"get_resource_action_group": {
		Exposed:     true,
		Tier:        TierRead,
		Description: "Gets one action group of a resource type with the keys of its actions.",
		Fields:      schemaActionGroupFields,
	},
	"update_resource_action_group": {
		Exposed:     true,
		Tier:        TierDelete,
		Description: "Changes the name, description, attributes or actions of an action group.",
		Fields:      schemaActionGroupFields,
		Effects: "actions replaces the whole list. Everyone who has a role with the group gains " +
			"the actions that are added and loses the ones that are left out. attributes " +
			"replaces the whole map.",
		Change: &Change{
			Kind: KindUpdate, Before: Lookup{Read: "get_resource_action_group"},
			Keys: []string{"actions"},
		},
	},
	"delete_resource_action_group": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Deletes an action group of a resource type. delete_resource_action deletes " +
			"an action itself.",
		Effects: "Also takes the group out of the permissions of every role, so users lose the " +
			"actions that they have only through it. The actions stay, and so do the permissions " +
			"that a role has on them directly.",
		Change: &Change{
			Kind: KindDelete, Before: Lookup{Read: "get_resource"},
			Part: &Part{Of: "action_groups", By: "action_group_id"},
			Along: []Along{{
				What: "environment roles, with the permissions that they lose",
				Of:   "action_groups", Read: "list_roles", Scan: true,
			}},
		},
	},
	"list_resource_actions": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the actions of a resource type, which are what a permission allows. " +
			"list_resource_action_groups has the groups of them.",
		Fields: schemaActionFields,
	},
	"create_resource_action": {
		Exposed: true,
		Tier:    TierPolicyWrite,
		Description: "Adds an action to a resource type. No role has it yet: " +
			"assign_permissions_to_role and assign_permissions_to_resource_role grant it.",
		Fields: schemaActionFields,
		Change: schemaPartCreate("get_resource_action", "action_id"),
	},
	"get_resource_action": {
		Exposed:     true,
		Tier:        TierRead,
		Description: "Gets one action of a resource type.",
		Fields:      schemaActionFields,
	},
	"update_resource_action": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Changes the name, description or attributes of an action. Its key cannot " +
			"change.",
		Fields:  schemaActionFields,
		Effects: "attributes replaces the whole map.",
		Change:  &Change{Kind: KindUpdate, Before: Lookup{Read: "get_resource_action"}},
	},
	"delete_resource_action": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Deletes an action of a resource type. remove_permissions_from_role and " +
			"remove_permissions_from_resource_role take it from a single role and keep it.",
		Effects: "Also takes the action out of the permissions of every role and out of all " +
			"action groups, and deletes the condition set rules that allow it.",
		Change: schemaPartDelete("actions", "action_id"),
	},
	"list_resource_attributes": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the attributes that instances of a resource type can have, with " +
			"their types. The conditions of resource sets use them. list_user_attributes has " +
			"those of users.",
		Fields: schemaAttributeFields,
	},
	"create_resource_attribute": {
		Exposed: true,
		Tier:    TierPolicyWrite,
		Description: "Declares an attribute that instances of a resource type can have, for the " +
			"conditions of resource sets. update_resource_instance sets its value on an instance.",
		Fields: schemaAttributeFields,
		Change: schemaPartCreate("get_resource_attribute", "attribute_id"),
	},
	"get_resource_attribute": {
		Exposed:     true,
		Tier:        TierRead,
		Description: "Gets one attribute of a resource type with its data type.",
		Fields:      schemaAttributeFields,
	},
	"update_resource_attribute": {
		Exposed: true,
		Tier:    TierPolicyWrite,
		Description: "Changes the data type or the description of an attribute of a resource " +
			"type. Its key cannot change, and neither can a built-in attribute.",
		Fields: schemaAttributeFields,
		Change: &Change{
			Kind: KindUpdate, Before: Lookup{Read: "get_resource_attribute"},
		},
	},
	"delete_resource_attribute": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Deletes an attribute of a resource type. A built-in attribute cannot be " +
			"deleted.",
		Effects: "Also deletes the resource sets of that type whose conditions use the " +
			"attribute, unless only inside a not, all sets below them and the condition set " +
			"rules that name any of these, which revokes the access that the rules give.",
		Change: schemaPartDelete("attributes", "attribute_id"),
	},
	"list_resource_relations": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the relations that other resource types can have to a resource type, " +
			"such as parent from folder to document. Relationships between single instances are " +
			"in list_relationship_tuples.",
		Fields: schemaRelationFields,
	},
	"create_resource_relation": {
		Exposed: true,
		Tier:    TierPolicyWrite,
		Description: "Adds a relation to the resource type in the path, the object, from the " +
			"type in the body, the subject. create_relationship_tuple then relates two " +
			"instances, and create_implicit_grant derives a role over the relation.",
		Fields: schemaRelationFields,
		Change: schemaPartCreate(
			"get_resource_relation", "relation_id", "subject_resource",
		),
	},
	"get_resource_relation": {
		Exposed:     true,
		Tier:        TierRead,
		Description: "Gets one relation of a resource type with its subject and object.",
		Fields:      schemaRelationFields,
	},
	"delete_resource_relation": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Deletes a relation between two resource types. delete_relationship_tuple " +
			"deletes the relationship of two instances and keeps the relation.",
		Effects: "Also deletes all relationships between instances in this relation and the " +
			"derived role rules that use it, so users lose the roles that they have only over it.",
		Change: schemaPartDelete("relations", "relation_id"),
	},
	"list_resource_roles": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the roles of a resource type. A user has such a role on single " +
			"instances of the type, and its permissions are actions of that type. list_roles has " +
			"the roles that a user has in a whole tenant.",
		Fields: schemaResourceRoleFields,
	},
	"create_resource_role": {
		Exposed: true,
		Tier:    TierPolicyWrite,
		Description: "Creates a role of a resource type, which users get on single instances of " +
			"it. create_role creates one for a whole tenant.",
		Fields: schemaResourceRoleFields,
		Effects: "With granted_to, everyone who fits its derived role rules has the role without " +
			"an assignment.",
		Change: schemaPartCreate(
			"get_resource_role", "role_id", schemaRoleKeys...,
		),
	},
	"get_resource_role": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Gets one role of a resource type with its permissions and, in granted_to, " +
			"the rules that derive it from roles on related instances. get_role gets a role that " +
			"belongs to no resource type.",
		Fields: schemaResourceRoleFields,
	},
	"update_resource_role": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Changes a role of a resource type. assign_permissions_to_resource_role and " +
			"remove_permissions_from_resource_role change single permissions, " +
			"create_implicit_grant and delete_implicit_grant single derived role rules.",
		Fields: schemaResourceRoleFields,
		Effects: "permissions replaces the whole list, with the permissions through action " +
			"groups: everyone who has the role, or a role that extends it, loses what the list " +
			"leaves out. extends replaces all roles that it extends. users_with_role in " +
			"granted_to replaces all its derived role rules, but a rule that is there already " +
			"keeps its when. A null granted_to deletes them. attributes replaces the whole map.",
		Change: &Change{
			Kind:      KindUpdate,
			Before:    Lookup{Read: "get_resource_role"},
			Merge:     []string{"granted_to"},
			NullKeeps: []string{"permissions", "extends"},
			Keys:      schemaRoleKeys,
		},
	},
	"delete_resource_role": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Deletes a role of a resource type. delete_role deletes one that belongs to " +
			"no resource type, and unassign_role takes a role away from one user.",
		Effects: "Also deletes all assignments of the role, its permissions, the derived role " +
			"rules that give it or that start from it, its permission levels in Elements, and " +
			"the invites with it. Roles that extend it lose the permissions that they have from " +
			"it.",
		Change: schemaPartDelete("roles", "role_id"),
	},
	"get_resource_role_ancestors": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the roles that a role of a resource type extends, directly or " +
			"through others, whose permissions it has as well. get_resource_role_descendants has " +
			"the roles that extend it.",
		Fields: schemaResourceRoleListFields,
	},
	"get_resource_role_descendants": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the roles that extend a role of a resource type, directly or through " +
			"others, and so have its permissions as well. get_resource_role_ancestors has the " +
			"roles that it extends.",
		Fields: schemaResourceRoleListFields,
	},
	"create_implicit_grant": {
		Exposed: true,
		Tier:    TierPolicyWrite,
		Description: "Adds a derived role rule to a role of a resource type: whoever has a given " +
			"role on a related instance also has this role, such as the editors of a folder on " +
			"its documents. assign_role gives a role directly.",
		Fields: schemaDerivedRoleRuleFields,
		Effects: "Everyone who fits the rule has the role without an assignment. when in the " +
			"body has no effect: update_implicit_grants_conditions sets that condition for all " +
			"rules of the role.",
		Change: schemaRuleChange(KindAdd),
	},
	"delete_implicit_grant": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Deletes one derived role rule of a role of a resource type, named by its " +
			"role, resource and relation. update_resource_role replaces all rules at once.",
		Effects: "Users who have the role only through this rule lose it. Direct assignments of " +
			"the role stay.",
		Change: schemaRuleChange(KindRemove),
	},
	"update_implicit_grants_conditions": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Sets whether the derived role rules of a role skip an instance on which " +
			"the user already has a role directly. create_implicit_grant and " +
			"delete_implicit_grant change the rules.",
		Fields: []string{"no_direct_roles_on_object"},
		Effects: "Applies to all derived role rules of the role at once, so users can gain or " +
			"lose the role on many instances. When the body leaves the setting out, it becomes " +
			"false.",
		Change: &Change{
			Kind: KindUpdate, At: "granted_to.when", Before: Lookup{Read: "get_resource_role"},
			Resets: map[string]any{"no_direct_roles_on_object": false},
		},
	},
	"assign_permissions_to_resource_role": {
		Exposed: true,
		Tier:    TierPolicyWrite,
		Description: "Adds actions or action groups of the resource type to one of its roles and " +
			"keeps the permissions that it has. assign_permissions_to_role does it for a role " +
			"that belongs to no resource type.",
		Fields:  schemaResourceRoleFields,
		Effects: "Everyone who has the role, or a role that extends it, gains these permissions.",
		Change: &Change{
			Kind: KindAdd, List: "permissions", Keys: []string{"permissions"},
			Before: Lookup{Read: "get_resource_role"},
		},
	},
	"remove_permissions_from_resource_role": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Removes the named permissions from a role of a resource type and keeps the " +
			"others. remove_permissions_from_role does it for a role that belongs to no resource " +
			"type.",
		Fields: schemaResourceRoleFields,
		Effects: "Everyone who has the role, or a role that extends it, loses these permissions, " +
			"unless they also have them in another way.",
		Change: &Change{
			Kind: KindRemove, List: "permissions", Keys: []string{"permissions"},
			Before: Lookup{Read: "get_resource_role"},
		},
	},
	"list_roles": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the roles of an environment that a user has in a whole tenant, with " +
			"permissions written as resource:action. list_resource_roles has the roles of one " +
			"resource type, which users have on single instances, and list_role_assignments who " +
			"has a role.",
		Fields: schemaRoleFields,
	},
	"create_role": {
		Exposed: true,
		Tier:    TierPolicyWrite,
		Description: "Creates a role that users get in a whole tenant, with permissions on any " +
			"resource type. create_resource_role creates one for single instances of a resource " +
			"type.",
		Fields: schemaRoleFields,
		Effects: "Also creates a user set that matches the users who have the role. With " +
			"granted_to, everyone who fits its derived role rules has the role without an " +
			"assignment.",
		Change: &Change{
			Kind:   KindCreate,
			Before: Lookup{Read: "get_role", With: map[string]any{"role_id": From("body.key")}},
			Keys:   schemaRoleKeys,
		},
	},
	"get_role": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Gets one role that users have in a whole tenant, with its permissions and " +
			"the roles that it extends. get_resource_role gets a role of a resource type.",
		Fields: schemaRoleFields,
	},
	"update_role": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Changes a role that users have in a whole tenant. " +
			"assign_permissions_to_role and remove_permissions_from_role change single " +
			"permissions. update_resource_role changes a role of a resource type.",
		Fields: schemaRoleFields,
		Effects: "permissions replaces the whole list, with the permissions through action " +
			"groups: everyone who has the role, or a role that extends it, loses what the list " +
			"leaves out. extends replaces all roles that it extends. users_with_role in " +
			"granted_to replaces all its derived role rules, but a rule that is there already " +
			"keeps its when. A null granted_to deletes them. attributes replaces the whole map.",
		Change: &Change{
			Kind:      KindUpdate,
			Before:    Lookup{Read: "get_role"},
			Merge:     []string{"granted_to"},
			NullKeeps: []string{"permissions", "extends"},
			Keys:      schemaRoleKeys,
		},
	},
	"delete_role": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Deletes a role that users have in a whole tenant. delete_resource_role " +
			"deletes a role of a resource type, and unassign_role takes a role away from one user.",
		Effects: "Also deletes all assignments of the role, its permissions, the derived role " +
			"rules that give it or that start from it, the user set that Permit makes for its " +
			"users, whose key is __autogen_ with that of the role, with the sets below it and " +
			"their rules, its permission levels in Elements, and the invites with it. Roles that " +
			"extend it lose the permissions that they have from it.",
		Change: &Change{
			Kind:   KindDelete,
			Before: Lookup{Read: "get_role"},
			// By its id, as the key can also be that of a role of a resource type.
			Along: []Along{
				{
					What: "assignments of the role", Read: "list_role_assignments_detailed",
					With: map[string]any{"role": From("before.id")},
					Show: factsAssignmentKeys,
				},
				{
					What: "invites with the role", Read: "list_user_invites",
					With: map[string]any{"role": From("before.id")},
				},
				{
					// A plan looks up that user set, which is the object here and not the role, and
					// adds the rules of all these sets.
					What: "condition sets below the user set that Permit makes for the role",
					Read: "get_condition_set_descendants",
					With: map[string]any{"condition_set_id": From("before.id")},
					Show: schemaConditionSetNames,
				},
				{
					What: "resource types, with what their roles lose: derived role rules that " +
						"start from the role, and the role among those that they extend. " +
						"__tenant has the environment roles",
					Read: "list_resources", Scan: true,
					With: map[string]any{"include_built_in": true},
				},
			},
		},
	},
	"get_role_ancestors": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the roles that a role extends, directly or through others, whose " +
			"permissions it has as well. get_role_descendants has the roles that extend it, and " +
			"get_resource_role_ancestors does the same for a role of a resource type.",
		Fields: schemaRoleListFields,
	},
	"get_role_descendants": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the roles that extend a role, directly or through others, and so " +
			"have its permissions as well. get_role_ancestors has the roles that it extends, and " +
			"get_resource_role_descendants does the same for a role of a resource type.",
		Fields: schemaRoleListFields,
	},
	"assign_permissions_to_role": {
		Exposed: true,
		Tier:    TierPolicyWrite,
		Description: "Adds permissions, written as resource:action, to a role that users have in " +
			"a whole tenant, and keeps the ones that it has. assign_permissions_to_resource_role " +
			"does it for a role of a resource type.",
		Fields:  schemaRoleFields,
		Effects: "Everyone who has the role, or a role that extends it, gains these permissions.",
		Change: &Change{
			Kind: KindAdd, List: "permissions", Keys: []string{"permissions"},
			Before: Lookup{Read: "get_role"},
		},
	},
	"remove_permissions_from_role": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Removes the named permissions from a role that users have in a whole " +
			"tenant and keeps the others. remove_permissions_from_resource_role does it for a " +
			"role of a resource type.",
		Fields: schemaRoleFields,
		Effects: "Everyone who has the role, or a role that extends it, loses these permissions, " +
			"unless they also have them in another way.",
		Change: &Change{
			Kind: KindRemove, List: "permissions", Keys: []string{"permissions"},
			Before: Lookup{Read: "get_role"},
		},
	},
	"list_user_attributes": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the attributes that users can have, with their types. The conditions " +
			"of user sets use them. list_resource_attributes has those of a resource type.",
		Fields: schemaAttributeFields,
	},
	"create_user_attribute": {
		Exposed: true,
		Tier:    TierPolicyWrite,
		Description: "Declares an attribute that users can have, for the conditions of user " +
			"sets. update_user sets its value on a user.",
		Fields: schemaAttributeFields,
		Change: schemaPartCreate("get_user_attribute", "attribute_id"),
	},
	"get_user_attribute": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Gets one attribute that users can have, with its data type. get_user has " +
			"the values of a user.",
		Fields: schemaAttributeFields,
	},
	"update_user_attribute": {
		Exposed: true,
		Tier:    TierPolicyWrite,
		Description: "Changes the data type or the description of an attribute that users can " +
			"have. Its key cannot change, and neither can a built-in attribute.",
		Fields: schemaAttributeFields,
		Change: &Change{Kind: KindUpdate, Before: Lookup{Read: "get_user_attribute"}},
	},
	"delete_user_attribute": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Deletes an attribute that users can have. A built-in attribute cannot be " +
			"deleted.",
		Effects: "The user sets whose conditions use the attribute stay, and so do the condition " +
			"set rules that name them. These rules can go on giving access to users who have a " +
			"value for the attribute. update_condition_set changes such a condition.",
		Change: schemaUserAttributeDelete(),
	},
}
