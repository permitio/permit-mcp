<!-- A test writes this page, so do not edit it by hand. To update it:
     go test ./internal/server -run '^TestToolReference$' -update -->

# Tool reference

What an agent can do through Permit MCP: the tools of the server, the operations of the Permit API
that these run, and what no tool offers.

## Tools

### whoami

- What it does: Shows who the tools of this server act as at Permit.io, and what they can reach: the signed-in member or the API key, the organizations and the access to each, the granted scopes and the limits. With organization_id, or when there is only one organization, it also lists the projects and environments with their ids.
- Scope: `permit:read`
- Changes something: no
- Listed: over stdio always; over HTTP to a token that grants `permit:read`

### search_operations

- What it does: Finds operations of the Permit.io API by a few words, best first. Use it first, to learn what there is. Then call describe_operation with the id of one, to see its input schema and the tool to call for it. For how Permit works or how to use an SDK, use search_docs.
- Scope: `permit:read`
- Changes something: no
- Listed: over stdio always; over HTTP to a token that grants `permit:read`

### describe_operation

- What it does: Shows the input schema and the output fields of one operation of the Permit.io API. Use it with an id from search_operations. Then call the tool that run_with names, with the id and such arguments.
- Scope: `permit:read`
- Changes something: no
- Listed: over stdio always; over HTTP to a token that grants `permit:read`

### read

- What it does: Runs one operation of the Permit.io API that reads. It changes nothing. It takes an id from search_operations, and arguments that describe_operation shows. A list comes in pages: when more is true, the note says how to get the rest.
- Scope: `permit:read`
- Changes something: no
- Listed: over stdio always; over HTTP to a token that grants `permit:read`

### plan_change

- What it does: Shows what one operation of the Permit.io API that writes would change, and what goes along with it. It changes nothing. It takes an id from search_operations, and arguments that describe_operation shows. apply_with names the tool that takes the plan_id, once and for five minutes.
- Scope: `permit:read`. A call can need the scope of its operation: `permit:admin`, `permit:data:write`, `permit:delete`, `permit:policy:write`
- Changes something: no
- Listed: over stdio always; over HTTP only when changes are turned on with `PERMIT_MCP_PLAN_KEYS`, to a token that grants `permit:read`

### apply_data_change

- What it does: Applies once a plan whose apply_with names this tool. Send the plan_change input and plan_id. Show the person the plan first.
- Scope: `permit:data:write`
- Changes something: yes
- Listed: over stdio always; over HTTP only when changes are turned on with `PERMIT_MCP_PLAN_KEYS`, to a token that grants `permit:data:write`

### apply_policy_change

- What it does: Applies once a plan whose apply_with names this tool. Send the plan_change input and plan_id. Show the person the plan first.
- Scope: `permit:policy:write`
- Changes something: yes
- Listed: over stdio always; over HTTP only when changes are turned on with `PERMIT_MCP_PLAN_KEYS`, to a token that grants `permit:policy:write`

### apply_delete

- What it does: Applies once a plan whose apply_with names this tool. Send the plan_change input and plan_id. Show the person the plan first.
- Scope: `permit:delete`
- Changes something: yes
- Listed: over stdio always; over HTTP only when changes are turned on with `PERMIT_MCP_PLAN_KEYS`, to a token that grants `permit:delete`

### apply_admin_change

- What it does: Applies once a plan whose apply_with names this tool. Send the plan_change input and plan_id.
- Scope: `permit:admin`
- Changes something: yes
- Listed: over stdio always; over HTTP only when changes are turned on with `PERMIT_MCP_PLAN_KEYS`, to a token that grants `permit:admin`

### check

- What it does: Asks Permit whether a user may do an action on a resource, or on a type of resource, in a tenant. user is whom the question is about, not who asks. Get project and environment from whoami. It changes no data and no policy. A change to roles or policies takes a while to reach the PDP, which answers.
- Scope: `permit:read`
- Changes something: no
- Listed: over stdio always; over HTTP to a token that grants `permit:read`

### check_bulk

- What it does: Asks Permit up to 100 questions like those of check at once, and answers them in the order asked. In each, user is whom the question is about, not who asks. Get project and environment from whoami. It changes no data and no policy, but Permit counts each user asked about as active in this month, which plans limit. A change to roles or policies takes a while to reach the PDP, which answers.
- Scope: `permit:read`
- Changes something: no
- Listed: over stdio always; over HTTP to a token that grants `permit:read`

### who_can

- What it does: Lists the users who may do an action on a resource, or on a type of resource, in a tenant, with the roles that let them. At most 100 users are listed. Get project and environment from whoami. It changes no data and no policy. A change to roles or policies takes a while to reach the PDP, which answers.
- Scope: `permit:read`
- Changes something: no
- Listed: over stdio always; over HTTP to a token that grants `permit:read`

### what_can

- What it does: Lists what a user may do: the tenants and resources where they have permissions, with those and their roles. user is whom the question is about, not who asks. At most 50 of them are listed. Get project and environment from whoami. It changes no data and no policy. A change to roles or policies takes a while to reach the PDP, which answers.
- Scope: `permit:read`
- Changes something: no
- Listed: over stdio always; over HTTP to a token that grants `permit:read`

### search_docs

- What it does: Searches the public docs of Permit.io: concepts, guides, SDKs, deployment and errors. Give 2 to 6 keywords in English. Name an SDK as the docs do: Node.js (not JavaScript), Python, Go, Java, .NET (not C#), PHP, Ruby, C++ or Erlang. Then open a page with read_doc. To find an operation to run, use search_operations.
- Scope: `permit:read`
- Changes something: no
- Listed: over stdio always; over HTTP to a token that grants `permit:read`

### read_doc

- What it does: Shows a page of the public docs of Permit.io as Markdown. It takes the path and the part of a result of search_docs, or the path of a link in a page. When parts is more than 1, get the others with part. Link to the url when you answer from it.
- Scope: `permit:read`
- Changes something: no
- Listed: over stdio always; over HTTP to a token that grants `permit:read`

## Operations

The operations of the Permit API that a tool runs. Each has an id, which the tools take.
A write takes two tools: the first shows what would change, and the second applies that
plan. [Tools](#tools) says what each of them does.

[Activity](#activity) ·
[Elements](#elements) ·
[Facts: email configurations](#facts-email-configurations) ·
[Facts: email templates](#facts-email-templates) ·
[Facts: proxy configs](#facts-proxy-configs) ·
[Facts: relationship tuples](#facts-relationship-tuples) ·
[Facts: resource instances](#facts-resource-instances) ·
[Facts: role assignments](#facts-role-assignments) ·
[Facts: set rules](#facts-set-rules) ·
[Facts: tenants](#facts-tenants) ·
[Facts: user invites](#facts-user-invites) ·
[Facts: users](#facts-users) ·
[History](#history) ·
[Members](#members) ·
[Orgs](#orgs) ·
[PDPs](#pdps) ·
[Policy guards](#policy-guards) ·
[Projects](#projects) ·
[Schema: condition sets](#schema-condition-sets) ·
[Schema: groups](#schema-groups) ·
[Schema: resources](#schema-resources) ·
[Schema: roles](#schema-roles) ·
[Schema: users](#schema-users)

### Activity

- `list_activity_events`: Lists what was changed in an organization, newest first, such as a created resource or an assigned role: who did it, to what and when. A time range needs both ends; one alone is ignored. It needs an admin of the organization; list_api_events_v2_history_get also has failed requests, and list_audit_logs has the access decisions.
  - Scope `permit:read`. Runs with `read`.

### Elements

- `delete_elements_config`: Deletes an Elements component for good, such as the user management that an application embeds.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: The component stops working in every application that embeds it. Also deletes the permission levels that roles have in it. The roles and their assignments stay, and so do the actions and roles that a component for operation approval added to a resource. Components for user management that link to a deleted one for access requests, and the other way round, lose that link.
- `list_elements_configs`: Lists the Elements components of an environment, which are the user interfaces that an application embeds for its own end users, such as user management or an audit log, with the permission level that each role has in them.
  - Scope `permit:read`. Runs with `read`.

### Facts: email configurations

- `get_email_configuration`: Returns how an environment sends email to the end users of its Elements components: the provider, its server and the sender. The account at the provider is not shown.
  - Scope `permit:read`. Runs with `read`.

### Facts: email templates

- `get_template_by_type`: Returns the email template of one type: approval_flows, user_management or test_email. list_templates returns all.
  - Scope `permit:read`. Runs with `read`.
- `list_templates`: Lists the email templates of an environment for the end users of its Elements components, such as the invite, with their subject, text and link. get_template_by_type returns one.
  - Scope `permit:read`. Runs with `read`.

### Facts: proxy configs

- `get_proxy_config`: Returns one proxy config with its mapping rules. The secret, the URLs and the headers for the backend are not shown. list_proxy_configs returns all.
  - Scope `permit:read`. Runs with `read`.
- `list_proxy_configs`: Lists the proxy configs of an environment, which map the URLs and HTTP methods of a backend to resources and actions. The secret, the URLs and the headers for the backend are not shown.
  - Scope `permit:read`. Runs with `read`.

### Facts: relationship tuples

- `bulk_create_relationship_tuples`: Creates many relationships between resource instances at once. Those that exist are skipped. create_relationship_tuple creates one.
  - Scope `permit:data:write`. Runs with `plan_change`, then [`apply_data_change`](#apply_data_change).
  - Side effects: Creates each subject or object that is named as type:key when there is none, in the tenant of the other one, or in the one that is named when there is neither. When both are there, the tenant that is named has no effect. Users get the roles that role derivations give them through the relationships.
- `bulk_delete_relationship_tuples`: Deletes many relationships between resource instances at once. The instances stay. delete_relationship_tuple deletes one.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Users lose the roles that role derivations gave them through the relationships. This can also take a role away from a group, or a group out of another one, because these are relationships too.
- `create_relationship_tuple`: Creates a relationship between two resource instances of the same tenant. bulk_create_relationship_tuples creates many.
  - Scope `permit:data:write`. Runs with `plan_change`, then [`apply_data_change`](#apply_data_change).
  - Side effects: Creates the subject or object when it is named as type:key and there is none, in the tenant of the other one, or in the one that is named when there is neither. When both are there, the tenant that is named has no effect. Users get the roles that role derivations give them through the relationship.
- `delete_relationship_tuple`: Deletes one relationship between two resource instances, which both stay. bulk_delete_relationship_tuples deletes many.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Users lose the roles that role derivations gave them through the relationship. This can also take a role away from a group, or a group out of another one, because these are relationships too.
- `list_relationship_tuples`: Lists the relationships between resource instances, each as a subject, a relation and an object, by any of them, their types or a tenant. list_relationship_tuples_detailed adds the attributes of both instances. Roles of users are in list_role_assignments_detailed.
  - Scope `permit:read`. Runs with `read`.
- `list_relationship_tuples_detailed`: Lists the relationships between resource instances like list_relationship_tuples, and adds the attributes of both instances and the names of the relation and the tenant.
  - Scope `permit:read`. Runs with `read`.

### Facts: resource instances

- `bulk_delete_resource_instances`: Deletes many resource instances at once. delete_resource_instance deletes one.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Also deletes the relationships of each instance, the role assignments on it and the invites to it, so users lose the access that came from them. When it is a group, its users are no longer members.
- `bulk_replace_resource_instances`: Creates many resource instances at once, and replaces the attributes of those that exist. create_resource_instance creates one, and update_resource_instance changes one.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Replaces all attributes of an instance that exists, and removes them all when none are sent. The conditions of resource sets use them, so users can gain or lose access to the instances. Such an instance stays in its tenant and keeps its relationships and role assignments.
- `create_resource_instance`: Creates one instance of a resource type in a tenant. It fails when the type has an instance with this key; update_resource_instance changes that one. bulk_replace_resource_instances creates many.
  - Scope `permit:data:write`. Runs with `plan_change`, then [`apply_data_change`](#apply_data_change).
  - Side effects: The conditions of resource sets use its attributes, so users can get access to it from the start.
- `delete_resource_instance`: Deletes one resource instance. bulk_delete_resource_instances deletes many.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Also deletes the relationships of the instance, the role assignments on it and the invites to it, so users lose the access that came from them. When it is a group, its users are no longer members.
- `get_resource_instance`: Returns one resource instance with its attributes, by its id or as type:key. list_resource_instances_detailed has the relationships.
  - Scope `permit:read`. Runs with `read`.
- `list_resource_instances`: Lists the resource instances of an environment with their attributes, by tenant, by resource type or by a part of the key. list_resource_instances_detailed adds their relationships, but finds whole keys only.
  - Scope `permit:read`. Runs with `read`.
- `list_resource_instances_detailed`: Lists the resource instances of an environment with their attributes and relationships, by tenant, by resource type or by whole keys. list_resource_instances finds a part of a key.
  - Scope `permit:read`. Runs with `read`.
- `update_resource_instance`: Replaces the attributes of one resource instance. Nothing else of an instance can change.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Replaces all attributes: those that are not sent are removed. The conditions of resource sets use them, so users can gain or lose access to the instance.

### Facts: role assignments

- `assign_role`: Assigns a role to a user that exists, in a whole tenant or on one resource instance. bulk_assign_role assigns many; assign_role_to_user does the same as this.
  - Scope `permit:data:write`. Runs with `plan_change`, then [`apply_data_change`](#apply_data_change).
  - Side effects: Makes the user a member of the tenant. Creates the resource instance when it is named as type:key and there is none. The role can give more roles through role derivations. On a resource instance, a derived role that is set not to apply next to a direct one stops applying to the user.
- `bulk_assign_role`: Assigns many roles to users at once and returns how many were new. missing_user_policy says whether a user that does not exist makes it fail, is ignored or is created.
  - Scope `permit:data:write`. Runs with `plan_change`, then [`apply_data_change`](#apply_data_change).
  - Side effects: Makes the users members of the tenants. Creates each resource instance that is named as type:key when there is none, and with the policy create also each user. The roles can give more roles through role derivations. On a resource instance, a derived role that is set not to apply next to a direct one stops applying to the user. A text that is the id of one user and the key of another means the one with the id.
- `bulk_unassign_role`: Takes many roles away from users at once and returns how many. Those that are not assigned are skipped. unassign_role takes away one.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Ends the membership of a tenant for each user who has no role left in it and on its resource instances. The users stay, and lose the roles that role derivations gave them through these. On a resource instance, a derived role that is set not to apply next to a direct one can apply to the user again. Permit refuses the whole call when an item names a resource instance that is not in its tenant.
- `list_role_assignments`: Lists which users have which roles in tenants and on resource instances, by their keys and ids. list_role_assignments_detailed takes the same filters and also has names and attributes.
  - Scope `permit:read`. Runs with `read`.
- `list_role_assignments_detailed`: Lists which users have which roles in tenants and on resource instances, by user, role, tenant, resource type or instance, with names, attributes and the permissions of the role. It has the roles that were assigned, not those that are derived through relationships.
  - Scope `permit:read`. Runs with `read`.
- `unassign_role`: Takes a role away from a user, in a tenant or on one resource instance. delete_tenant_user takes away all roles in a tenant; unassign_role_from_user does the same as this.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: When this was the last role of the user in the tenant and on its resource instances, also ends their membership of the tenant. The user stays, and loses the roles that role derivations gave them through this one. On a resource instance, a derived role that is set not to apply next to a direct one can apply to the user again.

### Facts: set rules

- `assign_set_permissions`: Gives a user set one permission, such as document:read, on a resource set. A role can take the place of the user set, and a resource type that of the resource set. It fails when the rule exists.
  - Scope `permit:policy:write`. Runs with `plan_change`, then [`apply_policy_change`](#apply_policy_change).
  - Side effects: Every user who matches the user set gets the permission on everything that matches the resource set. For a role or a resource type, Permit writes the rule for the set that it made for it, whose key is \_\_autogen\_ and the key of the role or type.
- `list_set_permissions`: Lists the rules between condition sets: which permission a user set has on a resource set. list_condition_sets has the conditions of the sets.
  - Scope `permit:read`. Runs with `read`.
- `unassign_set_permissions`: Takes one permission on a resource set away from a user set. Both sets stay.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Every user who matches the user set loses the permission on what matches the resource set, unless another role or rule gives it.

### Facts: tenants

- `add_user_to_tenant`: Creates a new user as a member of one tenant. It fails when the user exists; assign_role makes such a user a member. create_user creates a user without a tenant.
  - Scope `permit:data:write`. Runs with `plan_change`, then [`apply_data_change`](#apply_data_change).
  - Side effects: The conditions of user sets use the attributes, so the user can have access from the start. Each of role_assignments makes the user a member of the tenant that it names, also when that is another one, creates the resource instance that it names as type:key when there is none, and can give more roles through role derivations.
- `bulk_create_tenants`: Creates many tenants at once. It fails when one of them exists. create_tenant creates one.
  - Scope `permit:data:write`. Runs with `plan_change`, then [`apply_data_change`](#apply_data_change).
- `bulk_delete_tenants`: Deletes many tenants at once. delete_tenant deletes one.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Also deletes their resource instances, relationships, role assignments and invites, and ends the membership and the Elements sessions of their users. The users stay, but lose the access that they had there.
- `create_tenant`: Creates one tenant. It fails when there is one with this key; update_tenant changes that one. bulk_create_tenants creates many.
  - Scope `permit:data:write`. Runs with `plan_change`, then [`apply_data_change`](#apply_data_change).
- `delete_tenant`: Deletes one tenant with everything in it. bulk_delete_tenants deletes many; delete_tenant_user removes one user from a tenant.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Also deletes its resource instances, relationships, role assignments and invites, and ends the membership and the Elements sessions of its users. The users stay, but lose the access that they had there.
- `delete_tenant_user`: Removes one user from one tenant. unassign_role takes away a single role, and delete_user deletes the user from all tenants.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Takes away all roles of the user in the tenant and on its resource instances, and the membership of its groups. Also deletes the user when they have no role or membership in another tenant.
- `get_tenant`: Returns one tenant with its attributes, by its key or id.
  - Scope `permit:read`. Runs with `read`.
- `list_tenant_users`: Lists the members of one tenant with their roles in it, by a part of the email, key or name, or by role. Roles on resource instances need include_resource_instance_roles. list_users has the users of all tenants.
  - Scope `permit:read`. Runs with `read`.
- `list_tenants`: Lists the tenants of an environment with their attributes, by a part of the name or key. list_tenant_users has the users of one.
  - Scope `permit:read`. Runs with `read`.
- `update_tenant`: Changes the name, description or attributes of one tenant. What is not sent stays.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: attributes replaces all attributes of the tenant. The conditions of condition sets use them, so users can gain or lose access in it.

### Facts: user invites

- `approve_user_invite`: Approves one invite without the person, for the user with the key that is sent. The email has to be that of the invite.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Creates the user, with the names in the invite, when there is none with the key, makes them a member of the tenant and assigns the role of the invite. The invite gets the status approved and the key. A user that exists with another email gets that of the invite, and then attributes replaces all of their attributes when it is not empty. For any other user that exists, attributes is ignored. The conditions of user sets use the attributes, so the user can gain or lose access. On a resource instance, a derived role that is set not to apply next to a direct one stops applying to the user.
- `create_user_invite`: Stores an invite of a person to a tenant with a role, both by id, for approve_user_invite or for the person to accept in the application. Leave the status pending: approve_user_invite refuses an approved invite. It sends no email.
  - Scope `permit:data:write`. Runs with `plan_change`, then [`apply_data_change`](#apply_data_change).
  - Side effects: The person who accepts it becomes a member of the tenant with the role.
- `delete_user_invite`: Deletes one invite.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: The person can no longer accept it. A user whom an approved invite created stays and keeps the role.
- `get_user_invite`: Returns one invite by its id. list_user_invites finds it by email.
  - Scope `permit:read`. Runs with `read`.
- `list_user_invites`: Lists the invites of an environment: who is invited to which tenant with which role, and whether the invite is approved. Finds them by tenant, by role or by a part of the email, key or name.
  - Scope `permit:read`. Runs with `read`.
- `update_user_invite`: Overwrites one invite. Every field is required, so read it with get_user_invite first.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Only a person with the new key can accept the invite from then on, or with the new email when it has no key. Do not set the status approved: it neither creates the user nor assigns the role, and approve_user_invite then refuses the invite.

### Facts: users

- `assign_role_to_user`: Assigns a role to a user, in a whole tenant or on one resource instance. It does the same as assign_role, with the user in the path.
  - Scope `permit:data:write`. Runs with `plan_change`, then [`apply_data_change`](#apply_data_change).
  - Side effects: Makes the user a member of the tenant. Creates the resource instance when it is named as type:key and there is none. The role can give more roles through role derivations. On a resource instance, a derived role that is set not to apply next to a direct one stops applying to the user.
- `bulk_create_users`: Creates many users at once, with roles when role_assignments has some. It fails when one of them exists; bulk_replace_users updates those. create_user creates one.
  - Scope `permit:data:write`. Runs with `plan_change`, then [`apply_data_change`](#apply_data_change).
  - Side effects: The conditions of user sets use the attributes, so a user can have access from the start. Each of role_assignments makes the user a member of the tenant that it names, creates the resource instance that it names as type:key when there is none, and can give more roles through role derivations.
- `bulk_delete_users`: Deletes many users of an environment at once. delete_user deletes one.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Also deletes the role assignments of each user, their memberships of tenants and groups, and their Elements sessions. Access requests that they reviewed no longer name a reviewer. A text that is the id of one user and the key of another deletes both, and a plan shows one of them.
- `bulk_replace_users`: Creates many users at once, and updates those that exist with the fields that are sent. replace_user does so for one user.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: attributes replaces all attributes of a user. The conditions of user sets use them, so users can gain or lose access. A field that is not sent keeps its value, and null clears it. role_assignments adds roles and removes none. Each of role_assignments makes the user a member of the tenant that it names, creates the resource instance that it names as type:key when there is none, and can give more roles through role derivations. On a resource instance, a derived role that is set not to apply next to a direct one stops applying to the user.
- `create_user`: Creates one user, with roles when role_assignments has some. It fails when the user exists; replace_user updates that one. bulk_create_users creates many.
  - Scope `permit:data:write`. Runs with `plan_change`, then [`apply_data_change`](#apply_data_change).
  - Side effects: The conditions of user sets use the attributes, so the user can have access from the start. Each of role_assignments makes the user a member of the tenant that it names, creates the resource instance that it names as type:key when there is none, and can give more roles through role derivations.
- `delete_user`: Deletes one user from the environment. delete_tenant_user removes a user from one tenant only. bulk_delete_users deletes many.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Also deletes the role assignments of the user, their memberships of tenants and groups, and their Elements sessions. Access requests that they reviewed no longer name a reviewer.
- `get_user`: Returns one user by key or id, with their attributes, tenants and roles in them. list_role_assignments_detailed also has the roles on resource instances.
  - Scope `permit:read`. Runs with `read`.
- `list_users`: Lists the users of an environment with their tenants and roles, by a part of the email, key or name, or by role; an empty role finds users without any. Roles on resource instances need include_resource_instance_roles. list_tenant_users has one tenant.
  - Scope `permit:read`. Runs with `read`.
- `replace_user`: Creates one user, or updates the one that exists with the fields that are sent. update_user never creates one. bulk_replace_users does so for many.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: attributes replaces all attributes of the user. The conditions of user sets use them, so the user can gain or lose access. A field that is not sent keeps its value, and null clears it. role_assignments adds roles and removes none. Each of role_assignments makes the user a member of the tenant that it names, creates the resource instance that it names as type:key when there is none, and can give more roles through role derivations. On a resource instance, a derived role that is set not to apply next to a direct one stops applying to the user.
- `unassign_role_from_user`: Takes a role away from a user, in a tenant or on one resource instance. It does the same as unassign_role, with the user in the path.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: When this was the last role of the user in the tenant and on its resource instances, also ends their membership of the tenant. The user stays, and loses the roles that role derivations gave them through this one. On a resource instance, a derived role that is set not to apply next to a direct one can apply to the user again.
- `update_user`: Changes the email, name or attributes of one user. What is not sent stays. assign_role and unassign_role change the roles.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: attributes replaces all attributes of the user. The conditions of user sets use them, so the user can gain or lose access.

### History

- `list_api_events_v2_history_get`: Lists the requests to the Permit API that were made in an organization, newest first, failed ones too: who sent each, its path and its status, without the bodies. GET requests and changes to PDPs and policy repositories are not recorded. A time range needs both ends; one alone is ignored. It needs an admin of the organization, and list_activity_events has the successful changes in words.
  - Scope `permit:read`. Runs with `read`.

### Members

- `create_organization_members`: Gives a person access to the active organization or to projects or environments of it, or changes the level of that access. Somebody without a Permit account gets an invite by e-mail. Name a member by id, and by email only a person who is not a member yet. delete_organization_permissions takes access away.
  - Scope `permit:admin`. Runs with `plan_change`, then [`apply_admin_change`](#apply_admin_change).
  - Side effects: Sets the access level on each object that is named, also when that lowers it; access to other objects stays. A pending invite gets the highest level that is named. For an email address that Permit does not know it also creates the member and sends an invite by e-mail. A person with a Permit account gets the access without an invite or an e-mail. A server with an API key cannot invite an address that Permit does not know: Permit then asks for the name and the address of the person who invites, and answers 400 without changing anything. A member who is signed in cannot change their own access.
  - Warning: This gives a person access to Permit itself, or changes the level of the access that they have.
  - Warning when `body.email` is given: Permit shows no member of this organization with this email address. A person who has a Permit account gets the access at once and without an e-mail. For anybody else, Permit creates a member and sends an invite to the address.
- `delete_organization_member`: Removes a member, named by id or email address, from the active organization. It is also the way to cancel an open invite, which then gives no access but stays in the list. delete_organization_permissions takes away only a part of the access.
  - Scope `permit:admin`. Runs with `plan_change`, then [`apply_admin_change`](#apply_admin_change).
  - Side effects: Takes away all access of the member to the organization, its projects and environments. The person's Permit account and access to other organizations stay. API keys that the member created keep working. A pending invite stays in the list, but gives no access any more. A member who is signed in cannot remove themselves.
- `delete_organization_permissions`: Takes away a member's access to the objects that are named: the organization, projects or environments. delete_organization_member takes away all of it.
  - Scope `permit:admin`. Runs with `plan_change`, then [`apply_admin_change`](#apply_admin_change).
  - Side effects: Removes the access to each named object, whatever access_level the request has; access to other objects stays. The member is not deleted, but Permit no longer shows them in the organization when no access is left, and only their email address can then give them access again. API keys that the member created keep working. A member who is signed in cannot change their own access.
- `get_authenticated_member`: Shows the member who is signed in, with the access to all of their organizations. It is refused with an API key, which belongs to no member.
  - Scope `permit:read`. Runs with `read`.
- `get_organization_member`: Shows one member of the active organization by id or email address, with their access. It has only the ids of projects and environments; list_organization_members has their keys and names too.
  - Scope `permit:read`. Runs with `read`.
- `list_organization_members`: Lists the people who work in Permit itself in the active organization, with their access (grants) to it, its projects and environments; project_id or env_id narrows the list to who has access there. project_id alone leaves out who has access to single environments only; env_id has them. It needs admin access. last_login is the time of creation for a member who never signed in. list_users has the users of an application.
  - Scope `permit:read`. Runs with `read`.

### Orgs

- `get_active_organization`: Shows the organization that the call runs in, with its plan and limits. get_organization shows the same.
  - Scope `permit:read`. Runs with `read`.
- `get_organization`: Shows the organization that the call runs in, with its plan and limits, as get_active_organization does. stats_organization has what it uses of them.
  - Scope `permit:read`. Runs with `read`.
- `list_organization_invites`: Lists the invites to an organization that nobody has accepted yet. A caller who may not invite members gets an empty list, not an error. list_organization_members has everyone with access, the invited too.
  - Scope `permit:read`. Runs with `read`.
- `list_organizations`: Lists the organizations that the caller has access to. get_active_organization shows the one that the other operations work in.
  - Scope `permit:read`. Runs with `read`.
- `stats_organization`: Counts the projects, environments and users of an organization, with its limits and, for each of the last three months, the monthly active users (mau) and all tenants that were created by its end and still exist. It needs write access to the organization. stats_environments has one environment.
  - Scope `permit:read`. Runs with `read`.

### PDPs

- `get_detailed_audit_log`: Shows one recorded access decision by its id, with the same fields as list_audit_logs. An old one can also have the user, the tenant, the resource type and the action as they were at that time.
  - Scope `permit:read`. Runs with `read`.
- `list_audit_logs`: Lists the access decisions that were recorded in an environment, newest first: the user, the action, the resource type, the tenant and whether it was allowed, but not why, nor for which resource instance. A time range needs both ends, in seconds since 1970; one alone is ignored. list_activity_events has the changes that people made in Permit.
  - Scope `permit:read`. Runs with `read`.
- `list_pdp_configs`: Lists the PDP configurations of an environment with their settings, without their keys. Several running PDPs can share one, and it does not say whether any is running.
  - Scope `permit:read`. Runs with `read`.

### Policy guards

- `associate_policy_guard_scope`: Adds a project to a policy guard scope and applies the rules of the scope to its environments. That can go on after the answer, whose status is then processing. Its result cannot be asked for later.
  - Scope `permit:admin`. Runs with `plan_change`, then [`apply_admin_change`](#apply_admin_change).
  - Side effects: Guards all environments of the project, also those created later. Nobody can change or delete a guarded environment, delete its project, or change its proxy configurations, its OPAL scope or the policy repository that its project uses. In each environment, also creates the resources, actions, roles and condition sets that the rules name and that are missing, grants the permissions that rules allow, and takes from a role each permission that a rule without resource_set denies it. Nobody can change what the rules name any more.
- `create_policy_guard_rule`: Adds a rule to a policy guard scope, which allows or denies an action on a resource to a role or a user set in all environments of its projects. That can go on after the answer, whose status is then processing. Its result cannot be asked for later. All names in a rule have to be keys, also the attribute of a set: country and not user.country. The value of a set is a text, so its operator is equals, not-equals, contains, or array_contains for an attribute that is a list. With a date as the value, in the digits 0 to 9 like 2026-01-31, less-than, less-than-equals, greater-than and greater-than-equals work too. A rule needs a role_key or a user_set, and not both. One that allows an action cannot have both user_set and resource_set here. One that denies and has a set takes no access away: it protects what it names from changes.
  - Scope `permit:admin`. Runs with `plan_change`, then [`apply_admin_change`](#apply_admin_change).
  - Side effects: Applies all rules of the scope again in every environment of its projects: creates the resources, actions, roles and condition sets that they name and that are missing, grants the permissions that they allow, and takes from a role each permission that a rule without resource_set denies it. Nobody can change the role, resource, action and condition sets that the rule names in these environments any more, nor roles and actions with the same key on other resources.
  - Warning when `body.user_set` is given: An environment that has a user set with this key keeps it with its own conditions, not those in user_set, and the rule is about that set. A rule that denies takes no access away from a user set.
  - Warning when `body.resource_set` is given: An environment that has a resource set with this key keeps it with its own conditions, not those in resource_set, and the rule is about that set. A rule that denies takes away no access to a resource set.
- `create_policy_guard_scope`: Creates the policy guard scope of the organization, which protects the environments of the projects in it from changes. An organization has at most one. create_policy_guard_rule adds the rules, associate_policy_guard_scope more projects.
  - Scope `permit:admin`. Runs with `plan_change`, then [`apply_admin_change`](#apply_admin_change).
  - Side effects: Guards all environments of the projects that it names, also those created later. Nobody can change or delete a guarded environment, delete its project, or change its proxy configurations, its OPAL scope or the policy repository that its project uses.
- `delete_policy_guard_rule`: Deletes the rule of a policy guard scope that has the role, resource, action and sets in the body. delete_policy_guard_scope deletes all rules.
  - Scope `permit:admin`. Runs with `plan_change`, then [`apply_admin_change`](#apply_admin_change).
  - Side effects: Lifts the protection of the role, resource, action and condition sets in the rule, unless another rule names them, in all environments of the projects in the scope. Permissions that the rule granted or took away stay as they are. A body without user_set or resource_set also matches a rule that has one.
  - Warning: This lifts the policy guard from what the rule names, unless another rule names it too, so that it can be changed and deleted.
- `delete_policy_guard_scope`: Deletes the policy guard scope of the organization with all its rules. disassociate_policy_guard_scope takes a single project out of it, and delete_policy_guard_rule deletes a single rule.
  - Scope `permit:admin`. Runs with `plan_change`, then [`apply_admin_change`](#apply_admin_change).
  - Side effects: Lifts the protection of all guarded environments of the organization. Also deletes the rules of the scope and its associations with projects. The roles, resources, actions, condition sets and permissions that the rules created stay, and can be changed and deleted again.
  - Warning: This lifts the policy guard from every project of the organization, so that what it protects can be changed and deleted.
- `disassociate_policy_guard_scope`: Takes a project out of a policy guard scope. delete_policy_guard_scope does so for all projects at once.
  - Scope `permit:admin`. Runs with `plan_change`, then [`apply_admin_change`](#apply_admin_change).
  - Side effects: Lifts the protection of all environments of the project: they, and everything in them that the rules protected, can be changed and deleted again. What the rules created, granted or took away there stays as it is.
  - Warning: This lifts the policy guard from the project, so that what it protects there can be changed and deleted.
- `get_policy_guard_scope`: Gets a policy guard scope with the projects in it. Only an organization admin may; list_policy_guard_scopes returns the same to everybody who has access to the whole organization.
  - Scope `permit:read`. Runs with `read`.
- `list_policy_guard_rules`: Lists the rules of a policy guard scope. Each allows or denies an action on a resource to a role or a user set in all environments of the projects in the scope, and protects what it names from changes there. One that denies and has a set takes no access away.
  - Scope `permit:read`. Runs with `read`.
- `list_policy_guard_scopes`: Lists the policy guard scope of the organization, which has at most one, with the projects in it. For a caller without access to the whole organization the list is empty, even when there is one.
  - Scope `permit:read`. Runs with `read`.

### Projects

- `copy_environment_async`: Creates a new environment with the policy of another one of the same project (resources, roles, relations, user sets, resource sets, rules and role derivations). It works in the background and answers with a task_id, and get_copy_environment_async_result has the result. It does not copy into an environment that is there.
  - Scope `permit:admin`. Runs with `plan_change`, then [`apply_admin_change`](#apply_admin_change).
  - Side effects: Creates the new environment as create_environment does, then copies into it what scope selects of the source, and in a project with a policy repository its custom policy files. Users, tenants, role assignments, resource instances, relationship tuples and settings are not copied, nor are action groups, the permissions that a role has through them and the roles that it extends.
  - Warning: This does not list what is copied: the resources, roles, user sets, resource sets and custom policies of the source that scope selects, with what links them and what else Permit keeps with a resource, which can switch on what the source has switched on. Without scope, all of them are copied, and an empty include selects all of its kind.
- `create_environment`: Creates an empty environment in a project. copy_environment_async creates one with the policy of another.
  - Scope `permit:admin`. Runs with `plan_change`, then [`apply_admin_change`](#apply_admin_change).
  - Side effects: Also creates a tenant with the key default and a PDP configuration with a new API key, and the default roles when the organization or the settings switch them on. In a project that a policy guard protects, the environment is protected too and gets the rules of the guard.
- `create_project`: Creates a project in the active organization, with its first environments. create_environment adds an environment to a project that exists.
  - Scope `permit:admin`. Runs with `plan_change`, then [`apply_admin_change`](#apply_admin_change).
  - Side effects: Also creates the environments Development and Production, unless initial_environments names others or is empty. Each gets a tenant with the key default and a PDP configuration with a new API key, and the default roles when the organization has them switched on.
  - Warning when `body.initial_environments` is given: The project gets only the environments that are listed under initial_environments. When none are, it has none.
- `delete_environment`: Deletes an environment with everything in it. delete_project deletes all environments of a project.
  - Scope `permit:admin`. Runs with `plan_change`, then [`apply_admin_change`](#apply_admin_change).
  - Side effects: Also deletes everything in the environment: resources, roles, relations, user sets, resource sets, users, tenants, role assignments, resource instances, relationship tuples, Elements and PDP configurations. Its API keys stop working, those of PDPs too. Members lose the access that they were given to this environment alone. Its branch in the policy repository is deleted when the repository has delete_env_branch_on_env_delete. It cannot be undone.
  - Warning: This deletes the environment with everything in it, and its API keys stop working. It cannot be undone.
- `delete_project`: Deletes a project with all its environments. delete_environment deletes only one of them.
  - Scope `permit:admin`. Runs with `plan_change`, then [`apply_admin_change`](#apply_admin_change).
  - Side effects: Also deletes all environments of the project with everything in them: resources, roles, relations, user sets, resource sets, users, tenants, role assignments, resource instances, relationship tuples, Elements and PDP configurations. The API keys of the project and of its environments stop working, those of PDPs too. Members lose the access that they were given to the project or its environments. Its connections to policy repositories are removed. It cannot be undone.
  - Warning: This deletes the project with all its environments and everything in them, and their API keys stop working. What is in them is not counted here. It cannot be undone.
- `get_active_policy_repo`: Shows the policy repository that a project uses now. It answers not found when the project uses none.
  - Scope `permit:read`. Runs with `read`.
- `get_copy_environment_async_result`: Shows whether a copy that copy_environment_async started has ended, with the environment that it copied into or the reason why it failed. It needs the environment that was copied from, and knows a copy only for some time.
  - Scope `permit:read`. Runs with `read`.
- `get_environment`: Shows one environment by its id or key, with whose tokens sign users in to Elements there (jwks). jwks_unpinned names the checks of these tokens that are not set.
  - Scope `permit:read`. Runs with `read`.
- `get_policy_repo`: Shows one policy repository of a project by its id or key, with the reason when Permit cannot use it (failure_reason).
  - Scope `permit:read`. Runs with `read`.
- `get_project`: Shows one project by its id or key. An active_policy_repo_id means that it uses a policy repository, which get_active_policy_repo shows.
  - Scope `permit:read`. Runs with `read`.
- `list_environments`: Lists the environments of a project. stats_environments counts what is in one.
  - Scope `permit:read`. Runs with `read`.
- `list_policy_repos`: Lists the git repositories that are connected to a project for its policy, used or not. For a caller with access to single environments only the list is empty, even when there are some. get_active_policy_repo shows the one in use.
  - Scope `permit:read`. Runs with `read`.
- `list_projects`: Lists the projects of the active organization. list_environments has the environments of one.
  - Scope `permit:read`. Runs with `read`.
- `stats_environments`: Counts the users, tenants, roles and resources of an environment, the actions of its resources (policies) and its active users in this month (mau). It needs write access to the environment. stats_organization has a whole organization.
  - Scope `permit:read`. Runs with `read`.
- `update_environment`: Changes the name, the description, the settings or the branch name of an environment. The key cannot be changed.
  - Scope `permit:admin`. Runs with `plan_change`, then [`apply_admin_change`](#apply_admin_change).
  - Side effects: settings replaces the settings of the environment, except some that Permit manages itself.
  - Warning when `body.custom_branch_name` is given: custom_branch_name changes which branch of a policy repository has the policy of this environment.
- `update_project`: Changes the name, the description or the settings of a project. The key cannot be changed, and no tool changes which policy repository the project uses.
  - Scope `permit:admin`. Runs with `plan_change`, then [`apply_admin_change`](#apply_admin_change).
  - Side effects: settings replaces all settings of the project.

### Schema: condition sets

- `create_condition_set`: Creates a user set or a resource set from conditions on attributes. It gives no access by itself: assign_set_permissions allows a user set an action on a resource set. Take the ids for parent_id and resource_id from list_condition_sets and list_resources: a plan takes no keys there. Permit refuses a new set without conditions. conditions look like {"allOf": \[{"user.location": {"equals": "us"}}\]}. Each condition has one attribute that exists, with user., resource. or tenant. before its key, and one operator, such as equals, not-equals, in, contains, greater-than or array_contains. allOf, anyOf and not combine them.
  - Scope `permit:policy:write`. Runs with `plan_change`, then [`apply_policy_change`](#apply_policy_change).
  - Side effects: A user set has no resource: Permit leaves out the resource_id that the body has. Permit also stores conditions that it cannot make a policy from. Then the set has no effect, and get_condition_set says why in render_issue, a little after the change.
- `delete_condition_set`: Deletes a user set or resource set. unassign_set_permissions removes a single rule and keeps the set.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Also deletes all sets below it, at every depth, and every condition set rule that names one of the deleted sets, which revokes the access that these rules give.
- `get_condition_set`: Gets a user set or resource set with its conditions and, when its policy cannot be generated, what is wrong with it. get_condition_set_ancestors has the sets whose conditions apply to it as well.
  - Scope `permit:read`. Runs with `read`.
- `get_condition_set_ancestors`: Lists the sets above a condition set: its parent, the parent of that, and so on. A set matches only what also fits the conditions of all of these. get_condition_set_descendants has the sets below it.
  - Scope `permit:read`. Runs with `read`.
- `get_condition_set_descendants`: Lists the sets below a condition set, at every depth, which take over its conditions and are deleted with it. get_condition_set_ancestors has the sets above it.
  - Scope `permit:read`. Runs with `read`.
- `list_condition_sets`: Lists the condition sets of an environment with their conditions: user sets, which match users by their attributes, and resource sets, which match resource instances. Nobody is assigned to a set as to a role; list_set_permissions has the rules that say what a user set may do on a resource set. The sets that Permit creates for roles and resources are left out.
  - Scope `permit:read`. Runs with `read`.
- `update_condition_set`: Changes the name, description, conditions or parent of a condition set. Its key, type and resource cannot change. parent_id takes an id: a plan takes no key there. assign_set_permissions and unassign_set_permissions change the rules that name it. conditions look like {"allOf": \[{"user.location": {"equals": "us"}}\]}. Each condition has one attribute that exists, with user., resource. or tenant. before its key, and one operator, such as equals, not-equals, in, contains, greater-than or array_contains. allOf, anyOf and not combine them.
  - Scope `permit:policy:write`. Runs with `plan_change`, then [`apply_policy_change`](#apply_policy_change).
  - Side effects: conditions replaces all conditions of the set. That changes which users or resource instances it matches, and so who has access through every rule that names it or a set below it. parent_id moves the set below another one, whose conditions then apply too, and null takes it out from under its parent. Permit also stores conditions that it cannot make a policy from. Then the policy that the set had before stays in force, and get_condition_set says why in render_issue, a little after the change.

### Schema: groups

- `assign_group_to_group`: Makes a group a member of another group of the same type: the members of the group in the path get the roles of the group in the body. Name the group in the path as type:key and the one in the body by its key alone. assign_user_to_group adds a single user.
  - Scope `permit:policy:write`. Runs with `plan_change`, then [`apply_policy_change`](#apply_policy_change).
  - Side effects: The members of the group that is named as type:key get the roles of the group that is named by its key alone, and not the other way round. The first time for a resource type, also creates a relation of the type to itself and a derived role rule that gives its member role over that relation. When a rule gives the member role over another relation of the type to itself already, Permit adds none, and the members do not get the roles by this.
- `assign_role_to_group`: Gives all members of a group a role on one resource instance. Name the group as type:key and the instance by its key. assign_role gives a role to one user.
  - Scope `permit:policy:write`. Runs with `plan_change`, then [`apply_policy_change`](#apply_policy_change).
  - Side effects: Creates the resource instance in the tenant of the group when there is none with that key; Permit takes an id there for a key too. tenant in the body has no effect. The first time for this role and type of group, also creates a relation between the two resource types and a derived role rule that gives the role to the members over it. When a rule gives members of such groups the role over another relation already, Permit adds none, and the members do not get the role by this.
- `assign_user_to_group`: Makes a user a member of a group, which gives them the roles of the group. Name the group as type:key. assign_group_to_group adds all members of another group.
  - Scope `permit:data:write`. Runs with `plan_change`, then [`apply_data_change`](#apply_data_change).
  - Side effects: The user gets the roles of the group and those of the groups that it is a member of, and becomes a member of its tenant. tenant in the body has no effect.
- `create_group`: Creates an empty group in a tenant. A group is a resource instance of a type that has a member role; its members get the roles that the group has. assign_user_to_group adds users, assign_role_to_group roles. group_instance_key is the key alone, without the type. Name the type, which is group when it is left out, and the tenant by their keys.
  - Scope `permit:policy:write`. Runs with `plan_change`, then [`apply_policy_change`](#apply_policy_change).
  - Side effects: Creates the resource instance of the group. Creates the resource type as well, with the actions read, write, delete and update, when there is none with that key. Adds the member role to the type when it has none, which makes a group of every other instance of that type. Permit refuses a key that another instance of the type has, also when that is no group.
- `delete_group`: Deletes a group. remove_user_from_group and remove_role_from_group take a single user or role out of it.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Deletes the resource instance that the key names, also when it is not a group, with its relationships, the role assignments on it and the invites to it. Its members lose the roles that they have only through it; the users stay. When no other instance of its type is left, also deletes the member role of the type, with its permissions and the derived role rules that use it.
- `get_direct_group`: Gets one group with its resource type and tenant. list_group_users has its users and list_group_roles its roles.
  - Scope `permit:read`. Runs with `read`.
- `list_direct_group`: Lists the groups of an environment, also by tenant or resource type. A group is a resource instance of a type that has a member role. list_group_users, list_group_roles, list_group_parents and list_group_children tell what belongs to one group.
  - Scope `permit:read`. Runs with `read`.
- `list_group_children`: Lists the groups that a group is a member of, whose roles its members get. list_group_parents has the opposite direction. Name the group as type:key: with an id the list is empty.
  - Scope `permit:read`. Runs with `read`.
- `list_group_parents`: Lists the groups that are members of a group, whose members get its roles. list_group_children has the opposite direction. Name the group as type:key: with an id the list is empty.
  - Scope `permit:read`. Runs with `read`.
- `list_group_roles`: Lists the roles that a group gives to its members, each with the resource type and instance on which they have it. Roles through other groups are left out: list_group_children has those groups. Name the group as type:key: with an id the list is empty.
  - Scope `permit:read`. Runs with `read`.
- `list_group_users`: Lists the users who are members of a group themselves. Members through another group are left out: list_group_parents has those groups. Name the group as type:key: with an id the list is empty.
  - Scope `permit:read`. Runs with `read`.
- `remove_group_from_group`: Ends the membership of the group in the path in the group in the body, which assign_group_to_group made. Both groups stay. Name the group in the path as type:key and the one in the body by its key alone.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: The members of the group that is named as type:key lose the roles that they have only through the group that is named by its key alone.
- `remove_role_from_group`: Takes a role on one resource instance away from a group. Name the group as type:key and the instance by its key. unassign_role takes a role away from one user.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: The members of the group lose the role on that instance, unless they also have it in another way. When no group of the type has a role with this key on any instance anymore, also deletes the derived role rule that gave it. tenant in the body has no effect.
- `remove_user_from_group`: Ends the membership of a user in a group. Name the group as type:key. remove_group_from_group does it for all members of another group.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: The user loses the roles that they have only through the group, or through the groups that it is a member of. When membership of the group was their last role in its tenant and on the resource instances there, also ends their membership of the tenant. tenant in the body has no effect.

### Schema: resources

- `assign_permissions_to_resource_role`: Adds actions or action groups of the resource type to one of its roles and keeps the permissions that it has. assign_permissions_to_role does it for a role that belongs to no resource type.
  - Scope `permit:policy:write`. Runs with `plan_change`, then [`apply_policy_change`](#apply_policy_change).
  - Side effects: Everyone who has the role, or a role that extends it, gains these permissions.
- `create_implicit_grant`: Adds a derived role rule to a role of a resource type: whoever has a given role on a related instance also has this role, such as the editors of a folder on its documents. assign_role gives a role directly.
  - Scope `permit:policy:write`. Runs with `plan_change`, then [`apply_policy_change`](#apply_policy_change).
  - Side effects: Everyone who fits the rule has the role without an assignment. when in the body has no effect: update_implicit_grants_conditions sets that condition for all rules of the role.
- `create_resource`: Creates a resource type, a kind of object that the policy protects, with the actions, attributes, relations and roles in the body. create_resource_instance creates a single object of it.
  - Scope `permit:policy:write`. Runs with `plan_change`, then [`apply_policy_change`](#apply_policy_change).
  - Side effects: Also creates a resource set that matches every instance of the type. When the environment has default roles turned on and a signed-in member makes the call, also grants these roles their default actions on the new type, and creates the ones that are missing, so users who have them get access to it.
- `create_resource_action`: Adds an action to a resource type. No role has it yet: assign_permissions_to_role and assign_permissions_to_resource_role grant it.
  - Scope `permit:policy:write`. Runs with `plan_change`, then [`apply_policy_change`](#apply_policy_change).
- `create_resource_action_group`: Creates an action group of a resource type from actions that it has. No role has it yet: assign_permissions_to_role and assign_permissions_to_resource_role grant it.
  - Scope `permit:policy:write`. Runs with `plan_change`, then [`apply_policy_change`](#apply_policy_change).
- `create_resource_attribute`: Declares an attribute that instances of a resource type can have, for the conditions of resource sets. update_resource_instance sets its value on an instance.
  - Scope `permit:policy:write`. Runs with `plan_change`, then [`apply_policy_change`](#apply_policy_change).
- `create_resource_relation`: Adds a relation to the resource type in the path, the object, from the type in the body, the subject. create_relationship_tuple then relates two instances, and create_implicit_grant derives a role over the relation.
  - Scope `permit:policy:write`. Runs with `plan_change`, then [`apply_policy_change`](#apply_policy_change).
- `create_resource_role`: Creates a role of a resource type, which users get on single instances of it. create_role creates one for a whole tenant.
  - Scope `permit:policy:write`. Runs with `plan_change`, then [`apply_policy_change`](#apply_policy_change).
  - Side effects: With granted_to, everyone who fits its derived role rules has the role without an assignment.
- `delete_implicit_grant`: Deletes one derived role rule of a role of a resource type, named by its role, resource and relation. update_resource_role replaces all rules at once.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Users who have the role only through this rule lose it. Direct assignments of the role stay.
- `delete_resource`: Deletes a resource type with everything that belongs to it. delete_resource_instance deletes a single object of it.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Also deletes its actions, action groups, attributes and roles, its relations and those of other types to it, all its instances with their relationships and role assignments, the resource sets on it with their rules, the derived role rules that use it, the invites to its instances and with its roles, and the permission levels of its roles in Elements. All access that comes from these ends.
- `delete_resource_action`: Deletes an action of a resource type. remove_permissions_from_role and remove_permissions_from_resource_role take it from a single role and keep it.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Also takes the action out of the permissions of every role and out of all action groups, and deletes the condition set rules that allow it.
- `delete_resource_action_group`: Deletes an action group of a resource type. delete_resource_action deletes an action itself.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Also takes the group out of the permissions of every role, so users lose the actions that they have only through it. The actions stay, and so do the permissions that a role has on them directly.
- `delete_resource_attribute`: Deletes an attribute of a resource type. A built-in attribute cannot be deleted.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Also deletes the resource sets of that type whose conditions use the attribute, unless only inside a not, all sets below them and the condition set rules that name any of these, which revokes the access that the rules give.
- `delete_resource_relation`: Deletes a relation between two resource types. delete_relationship_tuple deletes the relationship of two instances and keeps the relation.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Also deletes all relationships between instances in this relation and the derived role rules that use it, so users lose the roles that they have only over it.
- `delete_resource_role`: Deletes a role of a resource type. delete_role deletes one that belongs to no resource type, and unassign_role takes a role away from one user.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Also deletes all assignments of the role, its permissions, the derived role rules that give it or that start from it, its permission levels in Elements, and the invites with it. Roles that extend it lose the permissions that they have from it.
- `get_resource`: Gets one resource type with its actions, action groups, attributes, relations and roles. get_resource_instance gets a single object of a type.
  - Scope `permit:read`. Runs with `read`.
- `get_resource_action`: Gets one action of a resource type.
  - Scope `permit:read`. Runs with `read`.
- `get_resource_action_group`: Gets one action group of a resource type with the keys of its actions.
  - Scope `permit:read`. Runs with `read`.
- `get_resource_attribute`: Gets one attribute of a resource type with its data type.
  - Scope `permit:read`. Runs with `read`.
- `get_resource_relation`: Gets one relation of a resource type with its subject and object.
  - Scope `permit:read`. Runs with `read`.
- `get_resource_role`: Gets one role of a resource type with its permissions and, in granted_to, the rules that derive it from roles on related instances. get_role gets a role that belongs to no resource type.
  - Scope `permit:read`. Runs with `read`.
- `get_resource_role_ancestors`: Lists the roles that a role of a resource type extends, directly or through others, whose permissions it has as well. get_resource_role_descendants has the roles that extend it.
  - Scope `permit:read`. Runs with `read`.
- `get_resource_role_descendants`: Lists the roles that extend a role of a resource type, directly or through others, and so have its permissions as well. get_resource_role_ancestors has the roles that it extends.
  - Scope `permit:read`. Runs with `read`.
- `list_resource_action_groups`: Lists the action groups of a resource type. An action group is a key for several actions, which a role can have as one permission. list_resource_actions has the actions.
  - Scope `permit:read`. Runs with `read`.
- `list_resource_actions`: Lists the actions of a resource type, which are what a permission allows. list_resource_action_groups has the groups of them.
  - Scope `permit:read`. Runs with `read`.
- `list_resource_attributes`: Lists the attributes that instances of a resource type can have, with their types. The conditions of resource sets use them. list_user_attributes has those of users.
  - Scope `permit:read`. Runs with `read`.
- `list_resource_relations`: Lists the relations that other resource types can have to a resource type, such as parent from folder to document. Relationships between single instances are in list_relationship_tuples.
  - Scope `permit:read`. Runs with `read`.
- `list_resource_roles`: Lists the roles of a resource type. A user has such a role on single instances of the type, and its permissions are actions of that type. list_roles has the roles that a user has in a whole tenant.
  - Scope `permit:read`. Runs with `read`.
- `list_resources`: Lists the resource types of an environment, each with its actions, action groups, attributes, relations and roles: most of the policy model in one answer. list_resource_instances has the objects of these types, and list_roles the roles that belong to no resource type.
  - Scope `permit:read`. Runs with `read`.
- `remove_permissions_from_resource_role`: Removes the named permissions from a role of a resource type and keeps the others. remove_permissions_from_role does it for a role that belongs to no resource type.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Everyone who has the role, or a role that extends it, loses these permissions, unless they also have them in another way.
- `replace_resource`: Replaces the definition of a resource type, or creates the type when there is none with that key. update_resource changes only the fields that it is given.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Deletes every action that the body does not list, also from the roles, action groups and condition set rules that have it. When the body has attributes, relations or roles, deletes the ones that it does not list: an attribute with the resource sets of the type that use it, a relation with its relationships and derived role rules, a role with its permissions, assignments and invites and the derived role rules that name it. Relations that it lists get a new description. A relation that gets another resource type keeps its relationships and derived role rules, and the access that they give. Other fields that the body leaves out stay as they are, and a null urn gives the type the one that Permit makes. When it creates the type, it has the effects of create_resource.
- `update_implicit_grants_conditions`: Sets whether the derived role rules of a role skip an instance on which the user already has a role directly. create_implicit_grant and delete_implicit_grant change the rules.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Applies to all derived role rules of the role at once, so users can gain or lose the role on many instances. When the body leaves the setting out, it becomes false.
- `update_resource`: Changes the fields of a resource type that the body has. create_resource_action, create_resource_attribute, create_resource_relation and create_resource_role add a single item without touching the others.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: actions, attributes, relations and roles each replace the whole map: what a given map leaves out is deleted. An action is also deleted from the roles, action groups and condition set rules that have it, an attribute with the resource sets of the type that use it, a relation with its relationships and derived role rules, a role with its permissions, assignments and invites and the derived role rules that name it. Relations that it lists get a new description. A relation that gets another resource type keeps its relationships and derived role rules, and the access that they give. type_attributes replaces the whole map too. In a role that stays, permissions, extends and granted_to do what they do in update_resource_role.
- `update_resource_action`: Changes the name, description or attributes of an action. Its key cannot change.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: attributes replaces the whole map.
- `update_resource_action_group`: Changes the name, description, attributes or actions of an action group.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: actions replaces the whole list. Everyone who has a role with the group gains the actions that are added and loses the ones that are left out. attributes replaces the whole map.
- `update_resource_attribute`: Changes the data type or the description of an attribute of a resource type. Its key cannot change, and neither can a built-in attribute.
  - Scope `permit:policy:write`. Runs with `plan_change`, then [`apply_policy_change`](#apply_policy_change).
- `update_resource_role`: Changes a role of a resource type. assign_permissions_to_resource_role and remove_permissions_from_resource_role change single permissions, create_implicit_grant and delete_implicit_grant single derived role rules.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: permissions replaces the whole list, with the permissions through action groups: everyone who has the role, or a role that extends it, loses what the list leaves out. extends replaces all roles that it extends. users_with_role in granted_to replaces all its derived role rules, but a rule that is there already keeps its when. A null granted_to deletes them. attributes replaces the whole map.

### Schema: roles

- `assign_permissions_to_role`: Adds permissions, written as resource:action, to a role that users have in a whole tenant, and keeps the ones that it has. assign_permissions_to_resource_role does it for a role of a resource type.
  - Scope `permit:policy:write`. Runs with `plan_change`, then [`apply_policy_change`](#apply_policy_change).
  - Side effects: Everyone who has the role, or a role that extends it, gains these permissions.
- `bulk_create_or_replace_roles`: Creates or replaces many roles at once, environment roles and the roles of resource types alike. update_role and update_resource_role change one role, and only the fields that they are given.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: A role that exists gets the name, description, attributes and permissions of the body: what the body leaves out of these is emptied, and permissions that it does not list are revoked from everyone who has the role. Permissions through action groups stay, although a plan shows them as removed, and permissions cannot name an action group. extends and granted_to replace the roles that it extends and its derived role rules when they are given, and a null granted_to deletes the rules. when of granted_to changes only together with the rules. Roles that the body does not name stay, and so do all role assignments. Also creates a user set for each new role.
- `create_role`: Creates a role that users get in a whole tenant, with permissions on any resource type. create_resource_role creates one for single instances of a resource type.
  - Scope `permit:policy:write`. Runs with `plan_change`, then [`apply_policy_change`](#apply_policy_change).
  - Side effects: Also creates a user set that matches the users who have the role. With granted_to, everyone who fits its derived role rules has the role without an assignment.
- `delete_role`: Deletes a role that users have in a whole tenant. delete_resource_role deletes a role of a resource type, and unassign_role takes a role away from one user.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Also deletes all assignments of the role, its permissions, the derived role rules that give it or that start from it, the user set that Permit makes for its users, whose key is \_\_autogen\_ with that of the role, with the sets below it and their rules, its permission levels in Elements, and the invites with it. Roles that extend it lose the permissions that they have from it.
- `get_role`: Gets one role that users have in a whole tenant, with its permissions and the roles that it extends. get_resource_role gets a role of a resource type.
  - Scope `permit:read`. Runs with `read`.
- `get_role_ancestors`: Lists the roles that a role extends, directly or through others, whose permissions it has as well. get_role_descendants has the roles that extend it, and get_resource_role_ancestors does the same for a role of a resource type.
  - Scope `permit:read`. Runs with `read`.
- `get_role_descendants`: Lists the roles that extend a role, directly or through others, and so have its permissions as well. get_role_ancestors has the roles that it extends, and get_resource_role_descendants does the same for a role of a resource type.
  - Scope `permit:read`. Runs with `read`.
- `list_roles`: Lists the roles of an environment that a user has in a whole tenant, with permissions written as resource:action. list_resource_roles has the roles of one resource type, which users have on single instances, and list_role_assignments who has a role.
  - Scope `permit:read`. Runs with `read`.
- `remove_permissions_from_role`: Removes the named permissions from a role that users have in a whole tenant and keeps the others. remove_permissions_from_resource_role does it for a role of a resource type.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: Everyone who has the role, or a role that extends it, loses these permissions, unless they also have them in another way.
- `update_role`: Changes a role that users have in a whole tenant. assign_permissions_to_role and remove_permissions_from_role change single permissions. update_resource_role changes a role of a resource type.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: permissions replaces the whole list, with the permissions through action groups: everyone who has the role, or a role that extends it, loses what the list leaves out. extends replaces all roles that it extends. users_with_role in granted_to replaces all its derived role rules, but a rule that is there already keeps its when. A null granted_to deletes them. attributes replaces the whole map.

### Schema: users

- `create_user_attribute`: Declares an attribute that users can have, for the conditions of user sets. update_user sets its value on a user.
  - Scope `permit:policy:write`. Runs with `plan_change`, then [`apply_policy_change`](#apply_policy_change).
- `delete_user_attribute`: Deletes an attribute that users can have. A built-in attribute cannot be deleted.
  - Scope `permit:delete`. Runs with `plan_change`, then [`apply_delete`](#apply_delete).
  - Side effects: The user sets whose conditions use the attribute stay, and so do the condition set rules that name them. These rules can go on giving access to users who have a value for the attribute. update_condition_set changes such a condition.
- `get_user_attribute`: Gets one attribute that users can have, with its data type. get_user has the values of a user.
  - Scope `permit:read`. Runs with `read`.
- `list_user_attributes`: Lists the attributes that users can have, with their types. The conditions of user sets use them. list_resource_attributes has those of a resource type.
  - Scope `permit:read`. Runs with `read`.
- `update_user_attribute`: Changes the data type or the description of an attribute that users can have. Its key cannot change, and neither can a built-in attribute.
  - Scope `permit:policy:write`. Runs with `plan_change`, then [`apply_policy_change`](#apply_policy_change).

## What no tool offers

`search_operations` lists none of these, and no tool runs them. By reason:

- API keys are for people to manage: deleting one cuts off whatever uses it.
  - `delete_api_key`
- API keys are for people to manage: no agent gets to see which there are.
  - `list_api_keys`
- All it adds to list_api_events_v2_history_get are the bodies of the request and the response, which can hold secrets.
  - `get_api_event_v2_history__event_id__get`
- Changes to PDPs are not offered, see PER-22070.
  - `refresh_environment_pdp_data`, `refresh_pdp_data`
- Changes to policy repositories are not offered, see PER-22070.
  - `activate_policy_repo`, `delete_policy_repo`, `disable_active_policy_repo`, `update_policy_repo`
- Deletes the stored secret of the customer's backend, and no tool can create the proxy config again.
  - `delete_proxy_config`
- Deleting a whole organization is never left to an agent.
  - `delete_organization`
- Deprecated: get_api_event_v2_history\_\_event_id\_\_get replaces it.
  - `get_api_event`
- Deprecated: get_direct_group replaces it.
  - `get_group`
- Deprecated: get_request_body_v2_history\_\_event_id\_\_request_get replaces it.
  - `get_request_body`
- Deprecated: get_response_body_v2_history\_\_event_id\_\_response_get replaces it.
  - `get_response_body`
- Deprecated: list_activity_events replaces it.
  - `list_activity_events_v2_deprecated_activity_get`
- Deprecated: list_activity_types replaces it.
  - `list_activity_types_v2_deprecated_activity_types_get`
- Deprecated: list_api_events_v2_history_get replaces it.
  - `list_api_events`
- Deprecated: list_direct_group replaces it.
  - `list_group`
- Internal: a PDP loads all data of its environment with it.
  - `get_all_data`
- Internal: a PDP loads the relationships of its environment with it.
  - `get_all_relationships_data`
- Internal: a PDP loads the resource instances of its environment with it.
  - `get_all_resource_instances_data`
- Internal: a PDP loads the role assignments of its environment with it.
  - `get_all_role_assignments_data`
- Internal: a PDP loads the users of its environment with it.
  - `get_all_users_data`
- It acts as the end user that the path names, and no tool acts as another user.
  - `approve_access_request`, `cancel_access_request`, `create_access_request`, `deny_access_request`, `get_access_request`, `list_access_requests`, `update_access_request_reviewer`
- It answers when the copy is done, which can take longer than a request may here. copy_environment_async does the same copy.
  - `copy_environment`
- It answers with a link to all data of the organization, secrets too.
  - `get_organization_export`
- It answers with the API key itself, which is a secret.
  - `get_api_key`
- It answers with the API key of a PDP, which is a secret.
  - `get_edge_pdp_key`
- It answers with the API key of the environment, which is a secret.
  - `get_environment_api_key`
- It answers with the codes of the invites, which let their holders join.
  - `invite_members_to_organization`
- It answers with the key of a new PDP configuration, which is a secret.
  - `migrate_shards`
- It answers with the key of the PDP, which is a secret.
  - `disable_debug_audit_logs`, `enable_debug_audit_logs`
- It answers with the new API key, and the old one stops working.
  - `rotate_api_key`
- It answers with the new API key, which is a secret.
  - `create_api_key`
- It answers with the new key of the PDP, and the old one stops working.
  - `rotate_pdp_api_key`
- It answers with the token of the PDP, which is a secret.
  - `get_pdp_config_values`
- It changes only the dashboard preferences of a member, in all of their organizations, and could be taken for a change of access.
  - `update_organization_member`
- It changes the settings of the whole organization, which is not offered to agents.
  - `update_organization`
- It exports all data of the organization, secrets too.
  - `start_organization_export`
- It makes Permit send a request to a URL that the caller chooses.
  - `test_jwks_by_url`
- It removes the custom data sources of the PDPs of an environment, which no agent can see or put back.
  - `reset_scope_config`
- It sends recorded decisions to the address of a PDP that the caller picks.
  - `run_audit_log_replay`
- It sets the link in the emails to people who are invited, which is for people to decide.
  - `update_template_by_type`
- It takes a private key, which is a secret.
  - `create_policy_repo`
- It takes data sources that can hold credentials, and decides which data PDPs load.
  - `set_scope_config`
- Its answer can hold a new API key, which is a secret.
  - `create_organization`
- Its answer has no schema, so nobody can say which fields to show.
  - `list_activity_types`
- Its webhook sends the data of users to any address and holds a token.
  - `create_elements_config`, `update_elements_config`
- Needs the session of an end user of Elements, which this server never has.
  - `approve_access_request_v2_elements__proj_id___env_id__config__elements_config_id__access_requests__access_request_id__approve_put`, `approve_operation_approval`, `cancel_access_request_v2_elements__proj_id___env_id__config__elements_config_id__access_requests__access_request_id__cancel_put`, `cancel_operation_approval`, `create_access_request_v2_elements__proj_id___env_id__config__elements_config_id__access_requests_post`, `create_operation_approval`, `deny_access_request_v2_elements__proj_id___env_id__config__elements_config_id__access_requests__access_request_id__deny_put`, `deny_operation_approval`, `elements_assign_role_to_user`, `elements_create_user`, `elements_delete_user`, `elements_list_audit_logs`, `elements_list_roles`, `elements_list_users`, `elements_unassign_role_from_user`, `get_access_request_v2_elements__proj_id___env_id__config__elements_config_id__access_requests__access_request_id__get`, `get_elements_config_runtime`, `get_operation_approval`, `list_access_requests_v2_elements__proj_id___env_id__config__elements_config_id__access_requests_get`, `list_elements_user_invites`, `list_operation_approvals`, `set_config_active`, `update_access_request_reviewer_v2_elements__proj_id___env_id__config__elements_config_id__access_requests__access_request_id__reviewer_patch`, `update_operation_approval_reviewer`
- Only Permit support can restore an organization.
  - `restore_organization`
- Only an API key can call it, and the tool whoami already says what the key is for.
  - `get_api_key_scope`
- Sends an email with a text of the caller's choice through the customer's email provider.
  - `send_test_email_by_type`
- Takes the password or API key of the customer's email provider as input, and sends an email.
  - `send_test_email`
- Takes the password or API key of the customer's email provider as input.
  - `create_or_update_email_configuration`
- Takes the secret that signs in to the customer's backend as input.
  - `create_proxy_config`, `update_proxy_config`
- The body of a request can hold secrets.
  - `get_request_body_v2_history__event_id__request_get`
- The body of a response can hold secrets.
  - `get_response_body_v2_history__event_id__response_get`
- The data sources in its answer can hold credentials.
  - `get_scope_config`
- delete_organization_member is the one way offered to remove a person, invited or not.
  - `cancel_invite`
- list_elements_configs returns the same configuration.
  - `get_elements_config`
