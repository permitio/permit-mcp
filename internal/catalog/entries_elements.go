package catalog

// elementsConfigFields are shown of the configuration of an Elements component.
var elementsConfigFields = []string{
	"id", "key", "name", "elements_type", "is_active", "email_notifications",
	"roles_to_levels.*.id", "roles_to_levels.*.key", "roles_to_levels.*.name",
	"roles_to_levels.*.resource_id", "created_at", "updated_at",
}

// elementsEntries are the decisions about the operations below /v2/elements. Most of them serve the
// end users of an application, who sign in to a component that it embeds.
var elementsEntries = map[string]Entry{
	"list_elements_configs": {
		Exposed: true,
		Tier:    TierRead,
		Description: "Lists the Elements components of an environment, which are the user " +
			"interfaces that an application embeds for its own end users, such as user " +
			"management or an audit log, with the permission level that each role has in them.",
		Fields: elementsConfigFields,
	},
	"create_elements_config": {
		Reason: "Its webhook sends the data of users to any address and holds a token. Expose it " +
			"once the tool that runs it refuses that field.",
		Tier: TierPolicyWrite,
		Description: "Creates an Elements component, which is a user interface that an " +
			"application embeds for its own end users. roles_to_levels takes the ids of roles.",
		Effects: "End users whose role is in LEVEL_1 or LEVEL_2 may manage users or review " +
			"requests in the component. For the type operation_approval, also adds the actions " +
			"operate, review, approve and deny and the roles _Reviewer_ and _Approved_ to the " +
			"resource in settings.resource, where they are missing. With email_notifications, a " +
			"user who is added in the component with an email address and a role gets an " +
			"invitation first, not the role at once.",
	},
	"get_elements_config": {
		Reason: "list_elements_configs returns the same configuration.",
		Tier:   TierRead,
	},
	"update_elements_config": {
		Reason: "Its webhook sends the data of users to any address and holds a token. Expose it " +
			"once the tool that runs it refuses that field.",
		Tier: TierPolicyWrite,
		Description: "Changes the fields of an Elements component that the body has, such as its " +
			"name or the permission levels of roles. roles_to_levels is required and takes the " +
			"ids of roles; an empty one changes no level.",
		Effects: "Changes what the end users with those roles may do in the component: LEVEL_1 " +
			"and LEVEL_2 may manage users or review requests. Roles that roles_to_levels does " +
			"not name keep their level, but a change of elements_type does not carry the levels " +
			"over. settings replaces all options, also those that no answer here shows. For the " +
			"type operation_approval, a new elements_type or settings also adds the actions " +
			"operate, review, approve and deny and the roles _Reviewer_ and _Approved_ to the " +
			"resource in settings.resource, where they are missing.",
	},
	"list_access_requests_v2_elements__proj_id___env_id__config__elements_config_id__access_requests_get": { //nolint:lll // An id is not split.
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierRead,
	},
	"create_access_request_v2_elements__proj_id___env_id__config__elements_config_id__access_requests_post": { //nolint:lll // An id is not split.
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierAdmin,
	},
	"get_access_request_v2_elements__proj_id___env_id__config__elements_config_id__access_requests__access_request_id__get": { //nolint:lll // An id is not split.
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierRead,
	},
	"approve_access_request_v2_elements__proj_id___env_id__config__elements_config_id__access_requests__access_request_id__approve_put": { //nolint:lll // An id is not split.
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierAdmin,
	},
	"cancel_access_request_v2_elements__proj_id___env_id__config__elements_config_id__access_requests__access_request_id__cancel_put": { //nolint:lll // An id is not split.
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierAdmin,
	},
	"deny_access_request_v2_elements__proj_id___env_id__config__elements_config_id__access_requests__access_request_id__deny_put": { //nolint:lll // An id is not split.
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierAdmin,
	},
	"update_access_request_reviewer_v2_elements__proj_id___env_id__config__elements_config_id__access_requests__access_request_id__reviewer_patch": { //nolint:lll // An id is not split.
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierAdmin,
	},
	"set_config_active": {
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierAdmin,
	},
	"elements_list_audit_logs": {
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierRead,
	},
	"elements_list_roles": {
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierRead,
	},
	"list_elements_user_invites": {
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierRead,
	},
	"elements_list_users": {
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierRead,
	},
	"elements_create_user": {
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierAdmin,
	},
	"elements_delete_user": {
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierAdmin,
	},
	"elements_assign_role_to_user": {
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierAdmin,
	},
	"elements_unassign_role_from_user": {
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierAdmin,
	},
	"list_operation_approvals": {
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierRead,
	},
	"create_operation_approval": {
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierAdmin,
	},
	"get_operation_approval": {
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierRead,
	},
	"approve_operation_approval": {
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierAdmin,
	},
	"cancel_operation_approval": {
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierAdmin,
	},
	"deny_operation_approval": {
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierAdmin,
	},
	"update_operation_approval_reviewer": {
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierAdmin,
	},
	"get_elements_config_runtime": {
		Reason: "Needs the session of an end user of Elements, which this server never has.",
		Tier:   TierAdmin,
	},
	"delete_elements_config": {
		Exposed: true,
		Tier:    TierDelete,
		Description: "Deletes an Elements component for good, such as the user management that " +
			"an application embeds.",
		Effects: "The component stops working in every application that embeds it. Also deletes " +
			"the permission levels that roles have in it. The roles and their assignments stay, " +
			"and so do the actions and roles that a component for operation approval added to a " +
			"resource. Components for user management that link to a deleted one for access " +
			"requests, and the other way round, lose that link.",
		Change: &Change{
			Kind: KindDelete, Before: Lookup{
				Read:  "list_elements_configs",
				Match: map[string]From{"key": "path.elements_config_id"},
			},
		},
	},
}
