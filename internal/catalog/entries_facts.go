package catalog

import "slices"

// factsEmailTemplateFields are shown of an email template of Elements.
var factsEmailTemplateFields = []string{
	"id", "template_type", "subject", "from_address", "redirect_to", "url_ttl",
	"messages.message_type", "messages.message_content",
}

// factsProxyConfigFields are shown of a proxy config. Its secret is not, and neither are the
// headers and the URLs of its rules. Permit takes any text for a URL, so it can hold a password or
// a key. As it can be a regular expression too, there is no safe way to cut them out.
var factsProxyConfigFields = []string{
	"id", "key", "name", "auth_mechanism", "mapping_rules.http_method", "mapping_rules.resource",
	"mapping_rules.action", "mapping_rules.priority", "created_at", "updated_at",
}

// factsTupleFields are shown of a relationship between two resource instances.
var factsTupleFields = []string{
	"id", "subject", "relation", "object", "tenant", "created_at",
}

// factsTuple gets the relationship that the body of a write names. There is one at most, whatever
// its tenant.
var factsTuple = Lookup{Read: "list_relationship_tuples", With: map[string]any{
	"subject": From("body.subject"), "relation": From("body.relation"),
	"object": From("body.object"),
}}

// factsInstanceFields are shown of a resource instance. Only a detailed answer has relationships.
var factsInstanceFields = []string{
	"id", "key", "resource", "tenant", "attributes.*", "relationships.subject",
	"relationships.relation", "relationships.object", "created_at", "updated_at",
}

// factsInstanceState is what an instance has itself, without its relationships.
var factsInstanceState = []string{
	"id", "key", "resource", "tenant", "attributes.*", "created_at", "updated_at",
}

// factsAssignmentFields are shown of a role assignment that an operation made or removed.
var factsAssignmentFields = []string{
	"id", "user", "role", "tenant", "resource_instance", "created_at",
}

// factsRuleFields are shown of a rule between a user set and a resource set.
var factsRuleFields = []string{
	"id", "user_set", "permission", "resource_set", "created_at",
}

// factsTenantFields are shown of a tenant.
var factsTenantFields = []string{
	"id", "key", "name", "description", "attributes.*", "created_at", "updated_at",
}

// factsInviteFields are shown of an invite of a user.
var factsInviteFields = []string{
	"id", "email", "first_name", "last_name", "key", "status", "role_id", "tenant_id",
	"resource_instance_id", "created_at", "updated_at",
}

// factsDirectRole and factsNoDirectRole say what else an assignment does, and the end of one.
// update_implicit_grants_conditions sets which derived roles do not apply to a user who has a role
// on the instance directly.
const (
	factsDirectRole = "On a resource instance, a derived role that is set not to apply next to a " +
		"direct one stops applying to the user."
	factsNoDirectRole = "On a resource instance, a derived role that is set not to apply next to " +
		"a direct one can apply to the user again."
)

// factsInvitesTo looks up the invites to a resource instance that goes. No list has a filter for
// them, so a plan looks through those of the tenant of the instance. An invite to an instance of
// another tenant can never be approved.
func factsInvitesTo(tenant From) Along {
	return Along{
		What: "invites to it", Read: "list_user_invites", Scan: true,
		With: map[string]any{"tenant": tenant},
	}
}

// factsUserFields are shown of a user. The roles on resource instances are missing, because only
// the lists of users can have them.
var factsUserFields = []string{
	"id", "key", "email", "first_name", "last_name", "attributes.*", "associated_tenants.tenant",
	"associated_tenants.roles", "associated_tenants.status", "created_at", "updated_at",
}

// factsListedUserFields are shown of a user in a list.
var factsListedUserFields = slices.Concat(factsUserFields, []string{
	"associated_tenants.resource_instance_roles.resource",
	"associated_tenants.resource_instance_roles.resource_instance",
	"associated_tenants.resource_instance_roles.role",
})

// factsAssignment gets the role assignment that the body of a write names. The key of a role can
// also be that of a role on resource instances, so an assignment for a whole tenant is one that
// names no instance.
var factsAssignment = Lookup{
	Read: "list_role_assignments_detailed",
	With: map[string]any{
		"user": From("body.user"), "role": From("body.role"), "tenant": From("body.tenant"),
		"resource_instance": From("body.resource_instance"),
	},
	Exact: []string{"resource_instance"},
	OneOf: []string{"tenant", "resource_instance"},
	Show:  factsAssignmentKeys,
}

// factsPathAssignment gets the one of a write that has the user in its path.
var factsPathAssignment = Lookup{
	Read: factsAssignment.Read,
	With: map[string]any{
		"user": From("path.user_id"), "role": From("body.role"), "tenant": From("body.tenant"),
		"resource_instance": From("body.resource_instance"),
	},
	Exact: factsAssignment.Exact, OneOf: factsAssignment.OneOf, Show: factsAssignmentKeys,
}

// factsLastRole says whether a user stays a member of a tenant when a role is taken away.
var factsLastRole = Along{
	What: "roles of the user in the tenant, with this one: when it is the only one, " +
		"the membership ends too",
	Explains: true, Read: "list_role_assignments_detailed",
	With: map[string]any{"user": From("before.user.id"), "tenant": From("before.tenant.id")},
	Show: factsAssignmentKeys,
}

// factsRule gets the rule that the body of a write names. The filter of the list for a permission
// takes the key of an action alone, which can be one of several resource types.
var factsRule = Lookup{
	Read: "list_set_permissions",
	With: map[string]any{
		"user_set": From("body.user_set"), "resource_set": From("body.resource_set"),
	},
	Match: map[string]From{"permission": "body.permission"},
}

// factsRuleKeys are what of a rule names a part of the policy.
var factsRuleKeys = []string{"user_set", "permission", "resource_set"}

// factsAssignmentKeys say which user has which role where, without their names and attributes.
var factsAssignmentKeys = []string{
	"id", "user.id", "user.key", "role.id", "role.key", "tenant.id", "tenant.key",
	"resource_instance.id", "resource_instance.key", "resource_instance.resource", "created_at",
}

// factsActsAsUser is why no operation on access requests is exposed.
const factsActsAsUser = "It acts as the end user that the path names, and no tool acts as " +
	"another user."

// factsEntries are the decisions about the operations below /v2/facts.
var factsEntries = map[string]Entry{
	"list_access_requests": {
		Reason: factsActsAsUser, Tier: TierAdmin,
	},
	"create_access_request": {
		Reason: factsActsAsUser, Tier: TierAdmin,
	},
	"get_access_request": {
		Reason: factsActsAsUser, Tier: TierAdmin,
	},
	"approve_access_request": {
		Reason: factsActsAsUser, Tier: TierAdmin,
	},
	"cancel_access_request": {
		Reason: factsActsAsUser, Tier: TierAdmin,
	},
	"deny_access_request": {
		Reason: factsActsAsUser, Tier: TierAdmin,
	},
	"update_access_request_reviewer": {
		Reason: factsActsAsUser, Tier: TierAdmin,
	},
	"bulk_replace_resource_instances": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Creates many resource instances at once, and replaces the attributes of " +
			"those that exist. create_resource_instance creates one, and " +
			"update_resource_instance changes one.",
		Effects: "Replaces all attributes of an instance that exists, and removes them all when " +
			"none are sent. The conditions of resource sets use them, so users can gain or lose " +
			"access to the instances. Such an instance stays in its tenant and keeps its " +
			"relationships and role assignments.",
		Change: &Change{
			Kind: KindReplace, Items: "body.operations", Same: []string{"key", "tenant"},
			Resets: map[string]any{"attributes": map[string]any{}}, Keys: []string{"resource"},
			// Its search also finds an instance by its id, and Same refuses that one.
			Before: Lookup{
				Read: "list_resource_instances_detailed",
				With: map[string]any{
					"resource": From("body.resource"), "search": From("body.key"),
				},
				Show: factsInstanceState,
			},
		},
	},
	"bulk_delete_resource_instances": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Deletes many resource instances at once. delete_resource_instance deletes " +
			"one.",
		Effects: "Also deletes the relationships of each instance, the role assignments on it " +
			"and the invites to it, so users lose the access that came from them. When it is a " +
			"group, its users are no longer members.",
		Change: &Change{
			Kind: KindDelete, Items: "body.idents", Idempotent: true,
			Before: Lookup{
				Read: "get_resource_instance",
				With: map[string]any{"instance_id": From(FromBody)},
			},
		},
	},
	"bulk_create_tenants": {
		Exposed: true,
		Tier:    TierDataWrite,
		Description: "Creates many tenants at once. It fails when one of them exists. " +
			"create_tenant creates one.",
		Change: &Change{
			Kind: KindCreate, Items: "body.operations",
			Before: Lookup{
				Read: "get_tenant", With: map[string]any{"tenant_id": From("body.key")},
			},
		},
	},
	"bulk_delete_tenants": {
		Exposed:     true,
		Tier:        TierDelete,
		Description: "Deletes many tenants at once. delete_tenant deletes one.",
		Effects: "Also deletes their resource instances, relationships, role assignments and " +
			"invites, and ends the membership and the Elements sessions of their users. The " +
			"users stay, but lose the access that they had there.",
		Change: &Change{
			Kind: KindDelete, Items: "body.idents",
			Before: Lookup{Read: "get_tenant", With: map[string]any{"tenant_id": From(FromBody)}},
		},
	},
	"bulk_create_users": {
		Exposed: true,
		Tier:    TierDataWrite,
		Description: "Creates many users at once, with roles when role_assignments has some. It " +
			"fails when one of them exists; bulk_replace_users updates those. create_user " +
			"creates one.",
		Effects: "The conditions of user sets use the attributes, so a user can have access from " +
			"the start. Each of role_assignments makes the user a member of the tenant that it " +
			"names, creates the resource instance that it names as type:key when there is none, " +
			"and can give more roles through role derivations.",
		// Any of role_assignments gives access.
		Change: &Change{
			Kind: KindCreate, Items: "body.operations", Access: true,
			Keys:   []string{"role_assignments.role"},
			Before: Lookup{Read: "get_user", With: map[string]any{"user_id": From("body.key")}},
		},
	},
	"bulk_replace_users": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Creates many users at once, and updates those that exist with the fields " +
			"that are sent. replace_user does so for one user.",
		Effects: "attributes replaces all attributes of a user. The conditions of user sets use " +
			"them, so users can gain or lose access. A field that is not sent keeps its value, " +
			"and null clears it. role_assignments adds roles and removes none. Each of " +
			"role_assignments makes the user a member of the tenant that it names, creates the " +
			"resource instance that it names as type:key when there is none, and can give more " +
			"roles through role derivations. " + factsDirectRole,
		Change: &Change{
			Kind: KindReplace, Items: "body.operations", Same: []string{"key"},
			Before: Lookup{Read: "get_user", With: map[string]any{"user_id": From("body.key")}},
			Adds:   []string{"role_assignments"}, Keys: []string{"role_assignments.role"},
		},
	},
	"bulk_delete_users": {
		Exposed:     true,
		Tier:        TierDelete,
		Description: "Deletes many users of an environment at once. delete_user deletes one.",
		Effects: "Also deletes the role assignments of each user, their memberships of tenants " +
			"and groups, and their Elements sessions. Access requests that they reviewed no " +
			"longer name a reviewer. A text that is the id of one user and the key of another " +
			"deletes both, and a plan shows one of them.",
		Change: &Change{
			Kind: KindDelete, Items: "body.idents", Idempotent: true,
			Before: Lookup{Read: "get_user", With: map[string]any{"user_id": From(FromBody)}},
		},
	},
	"get_email_configuration": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Returns how an environment sends email to the end users of its Elements " +
			"components: the provider, its server and the sender. The account at the provider is " +
			"not shown.",
		Fields: []string{
			"id", "email_provider_type", "from_address", "host", "port", "domain", "region",
		},
	},
	"create_or_update_email_configuration": {
		Reason: "Takes the password or API key of the customer's email provider as input.",
		Tier:   TierAdmin,
	},
	"send_test_email": {
		Reason: "Takes the password or API key of the customer's email provider as input, and " +
			"sends an email.",
		Tier: TierAdmin,
	},
	"list_templates": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the email templates of an environment for the end users of its " +
			"Elements components, such as the invite, with their subject, text and link. " +
			"get_template_by_type returns one.",
		Fields: factsEmailTemplateFields,
	},
	"get_template_by_type": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Returns the email template of one type: approval_flows, user_management or " +
			"test_email. list_templates returns all.",
		Fields: factsEmailTemplateFields,
	},
	"update_template_by_type": {
		Reason: "It sets the link in the emails to people who are invited, which is for people " +
			"to decide.",
		Tier: TierDelete,
	},
	"send_test_email_by_type": {
		Reason: "Sends an email with a text of the caller's choice through the customer's email " +
			"provider.",
		Tier: TierAdmin,
	},
	"list_proxy_configs": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the proxy configs of an environment, which map the URLs and HTTP " +
			"methods of a backend to resources and actions. The secret, the URLs and the headers " +
			"for the backend are not shown.",
		Fields: factsProxyConfigFields,
	},
	"create_proxy_config": {
		Reason: "Takes the secret that signs in to the customer's backend as input.",
		Tier:   TierAdmin,
	},
	"get_proxy_config": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Returns one proxy config with its mapping rules. The secret, the URLs and " +
			"the headers for the backend are not shown. list_proxy_configs returns all.",
		Fields: factsProxyConfigFields,
	},
	"update_proxy_config": {
		Reason: "Takes the secret that signs in to the customer's backend as input.",
		Tier:   TierAdmin,
	},
	"delete_proxy_config": {
		Reason: "Deletes the stored secret of the customer's backend, and no tool can create the " +
			"proxy config again.",
		Tier: TierAdmin,
	},
	"list_relationship_tuples": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the relationships between resource instances, each as a subject, a " +
			"relation and an object, by any of them, their types or a tenant. " +
			"list_relationship_tuples_detailed adds the attributes of both instances. Roles of " +
			"users are in list_role_assignments_detailed.",
		Fields: factsTupleFields,
	},
	"create_relationship_tuple": {
		Exposed: true,
		Tier:    TierDataWrite,
		Description: "Creates a relationship between two resource instances of the same tenant. " +
			"bulk_create_relationship_tuples creates many.",
		Fields: factsTupleFields,
		Effects: "Creates the subject or object when it is named as type:key and there is none, " +
			"in the tenant of the other one, or in the one that is named when there is neither. " +
			"When both are there, the tenant that is named has no effect. Users get the roles " +
			"that role derivations give them through the relationship.",
		Change: &Change{
			Kind: KindCreate, Idempotent: true, Access: true, Keys: []string{"relation"},
			Before: factsTuple,
		},
	},
	"delete_relationship_tuple": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Deletes one relationship between two resource instances, which both stay. " +
			"bulk_delete_relationship_tuples deletes many.",
		Effects: "Users lose the roles that role derivations gave them through the relationship. " +
			"This can also take a role away from a group, or a group out of another one, because " +
			"these are relationships too.",
		// A list has a relationship by the id of its relation too, and Permit deletes none by it.
		Change: &Change{Kind: KindDelete, Before: factsTuple, Keys: []string{"relation"}},
	},
	"bulk_create_relationship_tuples": {
		Exposed: true,
		Tier:    TierDataWrite,
		Description: "Creates many relationships between resource instances at once. Those that " +
			"exist are skipped. create_relationship_tuple creates one.",
		Effects: "Creates each subject or object that is named as type:key when there is none, " +
			"in the tenant of the other one, or in the one that is named when there is neither. " +
			"When both are there, the tenant that is named has no effect. Users get the roles " +
			"that role derivations give them through the relationships.",
		Change: &Change{
			Kind: KindCreate, Items: "body.operations", Idempotent: true, Access: true,
			Keys: []string{"relation"}, Before: factsTuple,
		},
	},
	"bulk_delete_relationship_tuples": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Deletes many relationships between resource instances at once. The " +
			"instances stay. delete_relationship_tuple deletes one.",
		Effects: "Users lose the roles that role derivations gave them through the " +
			"relationships. This can also take a role away from a group, or a group out of " +
			"another one, because these are relationships too.",
		Change: &Change{
			Kind: KindDelete, Items: "body.idents", Idempotent: true, Before: factsTuple,
			Keys: []string{"relation"},
		},
	},
	"list_relationship_tuples_detailed": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the relationships between resource instances like " +
			"list_relationship_tuples, and adds the attributes of both instances and the names " +
			"of the relation and the tenant.",
		Fields: slices.Concat(factsTupleFields, []string{
			"subject_details.attributes.*", "object_details.attributes.*", "relation_details.name",
			"relation_details.description", "tenant_details.name", "tenant_details.description",
			"tenant_details.attributes.*",
		}),
	},
	"list_resource_instances": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the resource instances of an environment with their attributes, by " +
			"tenant, by resource type or by a part of the key. list_resource_instances_detailed " +
			"adds their relationships, but finds whole keys only.",
		Fields: factsInstanceFields,
	},
	"create_resource_instance": {
		Exposed: true,
		Tier:    TierDataWrite,
		Description: "Creates one instance of a resource type in a tenant. It fails when the " +
			"type has an instance with this key; update_resource_instance changes that one. " +
			"bulk_replace_resource_instances creates many.",
		Fields: factsInstanceFields,
		Effects: "The conditions of resource sets use its attributes, so users can get access to " +
			"it from the start.",
		Change: &Change{
			Kind: KindCreate, Access: true, Keys: []string{"resource"},
			// Its search also finds an instance by its id, and then nothing is created.
			Before: Lookup{
				Read: "list_resource_instances_detailed",
				With: map[string]any{
					"resource": From("body.resource"), "search": From("body.key"),
				},
				Show: factsInstanceState,
			},
		},
	},
	"list_resource_instances_detailed": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the resource instances of an environment with their attributes and " +
			"relationships, by tenant, by resource type or by whole keys. " +
			"list_resource_instances finds a part of a key.",
		Fields: factsInstanceFields,
	},
	"get_resource_instance": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Returns one resource instance with its attributes, by its id or as " +
			"type:key. list_resource_instances_detailed has the relationships.",
		Fields: factsInstanceFields,
	},
	"update_resource_instance": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Replaces the attributes of one resource instance. Nothing else of an " +
			"instance can change.",
		Fields: factsInstanceFields,
		Effects: "Replaces all attributes: those that are not sent are removed. The conditions " +
			"of resource sets use them, so users can gain or lose access to the instance.",
		Change: &Change{
			Kind: KindUpdate, Before: Lookup{Read: "get_resource_instance"},
		},
	},
	"delete_resource_instance": {
		Exposed:     true,
		Tier:        TierDelete,
		Description: "Deletes one resource instance. bulk_delete_resource_instances deletes many.",
		Effects: "Also deletes the relationships of the instance, the role assignments on it and " +
			"the invites to it, so users lose the access that came from them. When it is a " +
			"group, its users are no longer members.",
		Change: &Change{
			Kind:   KindDelete,
			Before: Lookup{Read: "get_resource_instance"},
			Along: []Along{
				{
					What: "relationships that have it as the subject",
					Read: "list_relationship_tuples",
					With: map[string]any{
						"subject": From("before.id"), "include_total_count": true,
					},
				},
				{
					What: "relationships that have it as the object",
					Read: "list_relationship_tuples",
					With: map[string]any{
						"object": From("before.id"), "include_total_count": true,
					},
				},
				{
					What: "role assignments on it", Read: "list_role_assignments_detailed",
					With: map[string]any{"resource_instance": From("before.id")},
					Show: factsAssignmentKeys,
				},
				factsInvitesTo("before.tenant_id"),
			},
		},
	},
	"list_role_assignments": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists which users have which roles in tenants and on resource instances, " +
			"by their keys and ids. list_role_assignments_detailed takes the same filters and " +
			"also has names and attributes.",
		// A detailed answer has an object where a plain one has a key, and no plain ids.
		Fields: []string{
			"id", "user", "role", "tenant", "resource_instance", "user_id", "role_id",
			"tenant_id", "resource_instance_id", "created_at",
			"user.id", "user.key", "role.id", "role.key", "tenant.id", "tenant.key",
			"resource_instance.id", "resource_instance.key", "resource_instance.resource",
		},
	},
	"assign_role": {
		Exposed: true,
		Tier:    TierDataWrite,
		Description: "Assigns a role to a user that exists, in a whole tenant or on one resource " +
			"instance. bulk_assign_role assigns many; assign_role_to_user does the same as this.",
		Fields: factsAssignmentFields,
		Effects: "Makes the user a member of the tenant. Creates the resource instance when it " +
			"is named as type:key and there is none. The role can give more roles through role " +
			"derivations. " + factsDirectRole,
		Change: &Change{
			Kind: KindCreate, Idempotent: true, Access: true, Keys: []string{"role"},
			Before: factsAssignment,
		},
	},
	"unassign_role": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Takes a role away from a user, in a tenant or on one resource instance. " +
			"delete_tenant_user takes away all roles in a tenant; unassign_role_from_user does " +
			"the same as this.",
		Fields: factsAssignmentFields,
		Effects: "When this was the last role of the user in the tenant and on its resource " +
			"instances, also ends their membership of the tenant. The user stays, and loses the " +
			"roles that role derivations gave them through this one. " + factsNoDirectRole,
		Change: &Change{
			Kind: KindDelete, Before: factsAssignment, Along: []Along{factsLastRole},
		},
	},
	"bulk_assign_role": {
		Exposed: true,
		Tier:    TierDataWrite,
		Description: "Assigns many roles to users at once and returns how many were new. " +
			"missing_user_policy says whether a user that does not exist makes it fail, is " +
			"ignored or is created.",
		Fields: []string{"assignments_created"},
		Effects: "Makes the users members of the tenants. Creates each resource instance that is " +
			"named as type:key when there is none, and with the policy create also each user. " +
			"The roles can give more roles through role derivations. " + factsDirectRole +
			" A text that is the id of one user and the key of another means the one with the id.",
		Change: &Change{
			Kind: KindCreate, Items: FromBody, Idempotent: true, Access: true,
			Keys: []string{"role"}, Before: factsAssignment,
		},
	},
	"bulk_unassign_role": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Takes many roles away from users at once and returns how many. Those that " +
			"are not assigned are skipped. unassign_role takes away one.",
		Fields: []string{"assignments_removed"},
		Effects: "Ends the membership of a tenant for each user who has no role left in it and " +
			"on its resource instances. The users stay, and lose the roles that role derivations " +
			"gave them through these. " + factsNoDirectRole + " Permit refuses the whole call " +
			"when an item names a resource instance that is not in its tenant.",
		Change: &Change{
			Kind: KindDelete, Items: FromBody, Idempotent: true, Before: factsAssignment,
			Keys: []string{"role"},
		},
	},
	"list_role_assignments_detailed": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists which users have which roles in tenants and on resource instances, " +
			"by user, role, tenant, resource type or instance, with names, attributes and the " +
			"permissions of the role. It has the roles that were assigned, not those that are " +
			"derived through relationships.",
		Fields: []string{
			"id", "user.id", "user.key", "user.email", "user.first_name", "user.last_name",
			"user.attributes.*", "role.id", "role.key", "role.name", "role.permissions",
			"tenant.id", "tenant.key", "tenant.name", "tenant.attributes.*", "resource_instance.id",
			"resource_instance.key", "resource_instance.resource", "resource_instance.attributes.*",
			"created_at",
		},
	},
	"list_set_permissions": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the rules between condition sets: which permission a user set has on " +
			"a resource set. list_condition_sets has the conditions of the sets.",
		Fields: factsRuleFields,
	},
	"assign_set_permissions": {
		Exposed: true,
		Tier:    TierPolicyWrite,
		Description: "Gives a user set one permission, such as document:read, on a resource set. " +
			"A role can take the place of the user set, and a resource type that of the resource " +
			"set. It fails when the rule exists.",
		Fields: factsRuleFields,
		Effects: "Every user who matches the user set gets the permission on everything that " +
			"matches the resource set. For a role or a resource type, Permit writes the rule for " +
			"the set that it made for it, whose key is __autogen_ and the key of the role or type.",
		Change: &Change{Kind: KindCreate, Keys: factsRuleKeys, Before: factsRule},
	},
	"unassign_set_permissions": {
		Exposed:     true,
		Tier:        TierDelete,
		Description: "Takes one permission on a resource set away from a user set. Both sets stay.",
		Effects: "Every user who matches the user set loses the permission on what matches the " +
			"resource set, unless another role or rule gives it.",
		Change: &Change{Kind: KindDelete, Keys: factsRuleKeys, Before: factsRule},
	},
	"list_tenants": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the tenants of an environment with their attributes, by a part of " +
			"the name or key. list_tenant_users has the users of one.",
		Fields: factsTenantFields,
	},
	"create_tenant": {
		Exposed: true,
		Tier:    TierDataWrite,
		Description: "Creates one tenant. It fails when there is one with this key; " +
			"update_tenant changes that one. bulk_create_tenants creates many.",
		Fields: factsTenantFields,
		Change: &Change{
			Kind: KindCreate,
			Before: Lookup{
				Read: "get_tenant", With: map[string]any{"tenant_id": From("body.key")},
			},
		},
	},
	"get_tenant": {
		Exposed:     true,
		Tier:        TierRead,
		Description: "Returns one tenant with its attributes, by its key or id.",
		Fields:      factsTenantFields,
	},
	"update_tenant": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Changes the name, description or attributes of one tenant. What is not " +
			"sent stays.",
		Fields: factsTenantFields,
		Effects: "attributes replaces all attributes of the tenant. The conditions of condition " +
			"sets use them, so users can gain or lose access in it.",
		Change: &Change{Kind: KindUpdate, Before: Lookup{Read: "get_tenant"}},
	},
	"delete_tenant": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Deletes one tenant with everything in it. bulk_delete_tenants deletes " +
			"many; delete_tenant_user removes one user from a tenant.",
		Effects: "Also deletes its resource instances, relationships, role assignments and " +
			"invites, and ends the membership and the Elements sessions of its users. The users " +
			"stay, but lose the access that they had there.",
		Change: &Change{
			Kind: KindDelete, Before: Lookup{Read: "get_tenant"},
			Along: []Along{
				{
					What: "members, who lose their roles in it", Read: "list_tenant_users",
					With: map[string]any{"tenant_id": From("before.id")},
					Show: []string{"id", "key", "associated_tenants.roles"},
				},
				{
					What: "resource instances", Read: "list_resource_instances",
					With: map[string]any{"tenant": From("before.id"), "include_total_count": true},
					Show: []string{"id", "key", "resource"},
				},
				{
					What: "role assignments in it and on its resource instances",
					Read: "list_role_assignments_detailed",
					With: map[string]any{"tenant": From("before.id")},
					Show: factsAssignmentKeys,
				},
				{
					What: "relationships", Read: "list_relationship_tuples",
					With: map[string]any{"tenant": From("before.id"), "include_total_count": true},
				},
				{
					What: "invites", Read: "list_user_invites",
					With: map[string]any{"tenant": From("before.id")},
				},
			},
		},
	},
	"list_tenant_users": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the members of one tenant with their roles in it, by a part of the " +
			"email, key or name, or by role. Roles on resource instances need " +
			"include_resource_instance_roles. list_users has the users of all tenants.",
		Fields: factsListedUserFields,
	},
	"add_user_to_tenant": {
		Exposed: true,
		Tier:    TierDataWrite,
		Description: "Creates a new user as a member of one tenant. It fails when the user " +
			"exists; assign_role makes such a user a member. create_user creates a user without " +
			"a tenant.",
		Fields: factsUserFields,
		Effects: "The conditions of user sets use the attributes, so the user can have access " +
			"from the start. Each of role_assignments makes the user a member of the tenant that " +
			"it names, also when that is another one, creates the resource instance that it " +
			"names as type:key when there is none, and can give more roles through role " +
			"derivations.",
		Change: &Change{
			Kind: KindCreate, Access: true, Keys: []string{"role_assignments.role"},
			Before: Lookup{Read: "get_user", With: map[string]any{"user_id": From("body.key")}},
		},
	},
	"delete_tenant_user": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Removes one user from one tenant. unassign_role takes away a single role, " +
			"and delete_user deletes the user from all tenants.",
		Effects: "Takes away all roles of the user in the tenant and on its resource instances, " +
			"and the membership of its groups. Also deletes the user when they have no role or " +
			"membership in another tenant.",
		Change: &Change{
			Kind: KindDelete,
			// It names the user. What is removed is what the list of the members has of them.
			Before: Lookup{
				Read: "get_user",
				Show: []string{
					"id", "key", "associated_tenants.tenant", "associated_tenants.roles",
					"associated_tenants.status",
				},
			},
			Along: []Along{
				{
					What: "roles of the user in the tenant and on its resource instances",
					Read: "list_role_assignments_detailed",
					With: map[string]any{
						"user": From("before.id"), "tenant": From("path.tenant_id"),
					},
					Show: factsAssignmentKeys,
				},
				{
					What: "the user with all their tenants: when this is the only one, the user " +
						"is deleted too",
					Explains: true, Read: "get_user",
					With: map[string]any{"user_id": From("before.id")},
				},
			},
		},
	},
	"list_user_invites": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the invites of an environment: who is invited to which tenant with " +
			"which role, and whether the invite is approved. Finds them by tenant, by role or by " +
			"a part of the email, key or name.",
		Fields: factsInviteFields,
	},
	"create_user_invite": {
		Exposed: true,
		Tier:    TierDataWrite,
		Description: "Stores an invite of a person to a tenant with a role, both by id, for " +
			"approve_user_invite or for the person to accept in the application. Leave the " +
			"status pending: approve_user_invite refuses an approved invite. It sends no email.",
		Fields:  factsInviteFields,
		Effects: "The person who accepts it becomes a member of the tenant with the role.",
		Change: &Change{
			Kind: KindCreate, Access: true,
			// Permit makes a second invite of the same body, and nobody can tell the two apart.
			Before: Lookup{
				Read: "list_user_invites",
				With: map[string]any{
					"search": From("body.email"), "role": From("body.role_id"),
					"tenant": From("body.tenant_id"),
				},
				Match: map[string]From{
					"email": "body.email", "resource_instance_id": "body.resource_instance_id",
					// Nobody can accept one that is approved already.
					"status": "body.status",
				},
				Exact: []string{"resource_instance_id"},
			},
		},
	},
	"get_user_invite": {
		Exposed:     true,
		Tier:        TierRead,
		Description: "Returns one invite by its id. list_user_invites finds it by email.",
		Fields:      factsInviteFields,
	},
	"update_user_invite": {
		Exposed: true,
		Tier:    TierDataWrite,
		Description: "Overwrites one invite. Every field is required, so read it with " +
			"get_user_invite first.",
		Fields: factsInviteFields,
		Effects: "Only a person with the new key can accept the invite from then on, or with the " +
			"new email when it has no key. Do not set the status approved: it neither creates " +
			"the user nor assigns the role, and approve_user_invite then refuses the invite.",
		Change: &Change{Kind: KindUpdate, Access: true, Before: Lookup{Read: "get_user_invite"}},
	},
	"delete_user_invite": {
		Exposed:     true,
		Tier:        TierDelete,
		Description: "Deletes one invite.",
		Effects: "The person can no longer accept it. A user whom an approved invite created " +
			"stays and keeps the role.",
		Change: &Change{Kind: KindDelete, Before: Lookup{Read: "get_user_invite"}},
	},
	"approve_user_invite": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Approves one invite without the person, for the user with the key that is " +
			"sent. The email has to be that of the invite.",
		Fields: factsUserFields,
		Effects: "Creates the user, with the names in the invite, when there is none with the " +
			"key, makes them a member of the tenant and assigns the role of the invite. The " +
			"invite gets the status approved and the key. A user that exists with another email " +
			"gets that of the invite, and then attributes replaces all of their attributes when " +
			"it is not empty. For any other user that exists, attributes is ignored. The " +
			"conditions of user sets use the attributes, so the user can gain or lose access. " +
			factsDirectRole,
		// It is planned as a write of the user, whose fields and role come from the invite.
		Change: &Change{
			Kind:   KindReplace,
			Before: Lookup{Read: "get_user", With: map[string]any{"user_id": From("body.key")}},
			Along: []Along{{
				What:     "the user, who exists already with these tenants and roles",
				Explains: true, Read: "get_user",
				With: map[string]any{"user_id": From("before.id")},
				Show: []string{
					"id", "key", "email", "first_name", "last_name", "associated_tenants.tenant",
					"associated_tenants.roles", "associated_tenants.status",
				},
			}},
		},
	},
	"list_users": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the users of an environment with their tenants and roles, by a part " +
			"of the email, key or name, or by role; an empty role finds users without any. Roles " +
			"on resource instances need include_resource_instance_roles. list_tenant_users has " +
			"one tenant.",
		Fields: factsListedUserFields,
	},
	"create_user": {
		Exposed: true,
		Tier:    TierDataWrite,
		Description: "Creates one user, with roles when role_assignments has some. It fails when " +
			"the user exists; replace_user updates that one. bulk_create_users creates many.",
		Fields: factsUserFields,
		Effects: "The conditions of user sets use the attributes, so the user can have access " +
			"from the start. Each of role_assignments makes the user a member of the tenant that " +
			"it names, creates the resource instance that it names as type:key when there is " +
			"none, and can give more roles through role derivations.",
		// Any of role_assignments gives access.
		Change: &Change{
			Kind: KindCreate, Access: true, Keys: []string{"role_assignments.role"},
			Before: Lookup{Read: "get_user", With: map[string]any{"user_id": From("body.key")}},
		},
	},
	"get_user": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Returns one user by key or id, with their attributes, tenants and roles in " +
			"them. list_role_assignments_detailed also has the roles on resource instances.",
		Fields: factsUserFields,
	},
	"replace_user": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Creates one user, or updates the one that exists with the fields that are " +
			"sent. update_user never creates one. bulk_replace_users does so for many.",
		Fields: factsUserFields,
		Effects: "attributes replaces all attributes of the user. The conditions of user sets " +
			"use them, so the user can gain or lose access. A field that is not sent keeps its " +
			"value, and null clears it. role_assignments adds roles and removes none. Each of " +
			"role_assignments makes the user a member of the tenant that it names, creates the " +
			"resource instance that it names as type:key when there is none, and can give more " +
			"roles through role derivations. " + factsDirectRole,
		Change: &Change{
			Kind: KindReplace, Before: Lookup{Read: "get_user"}, Adds: []string{"role_assignments"},
			Keys: []string{"role_assignments.role"},
		},
	},
	"update_user": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Changes the email, name or attributes of one user. What is not sent stays. " +
			"assign_role and unassign_role change the roles.",
		Fields: factsUserFields,
		Effects: "attributes replaces all attributes of the user. The conditions of user sets " +
			"use them, so the user can gain or lose access.",
		Change: &Change{Kind: KindUpdate, Before: Lookup{Read: "get_user"}},
	},
	"delete_user": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Deletes one user from the environment. delete_tenant_user removes a user " +
			"from one tenant only. bulk_delete_users deletes many.",
		Effects: "Also deletes the role assignments of the user, their memberships of tenants " +
			"and groups, and their Elements sessions. Access requests that they reviewed no " +
			"longer name a reviewer.",
		Change: &Change{
			Kind: KindDelete, Before: Lookup{Read: "get_user"},
			Along: []Along{{
				What: "role assignments", Read: "list_role_assignments_detailed",
				With: map[string]any{"user": From("before.id")},
				Show: factsAssignmentKeys,
			}},
		},
	},
	"assign_role_to_user": {
		Exposed: true,
		Tier:    TierDataWrite,
		Description: "Assigns a role to a user, in a whole tenant or on one resource instance. " +
			"It does the same as assign_role, with the user in the path.",
		Fields: factsAssignmentFields,
		Effects: "Makes the user a member of the tenant. Creates the resource instance when it " +
			"is named as type:key and there is none. The role can give more roles through role " +
			"derivations. " + factsDirectRole,
		Change: &Change{
			Kind: KindCreate, Idempotent: true, Access: true, Keys: []string{"role"},
			Before: factsPathAssignment,
		},
	},
	"unassign_role_from_user": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Takes a role away from a user, in a tenant or on one resource instance. It " +
			"does the same as unassign_role, with the user in the path.",
		Fields: factsAssignmentFields,
		Effects: "When this was the last role of the user in the tenant and on its resource " +
			"instances, also ends their membership of the tenant. The user stays, and loses the " +
			"roles that role derivations gave them through this one. " + factsNoDirectRole,
		Change: &Change{
			Kind: KindDelete, Before: factsPathAssignment, Along: []Along{factsLastRole},
		},
	},
}
