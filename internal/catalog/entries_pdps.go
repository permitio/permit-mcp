package catalog

import "slices"

// pdpsDecisionFields are shown of a recorded decision. What the application sent along with its
// question, and the whole answer of the PDP, are left out: they can hold anything.
var pdpsDecisionFields = []string{
	"id", "timestamp", "query", "decision", "user_key", "user_email", "user_name", "action",
	"resource_type", "tenant", "pdp_config_id",
}

// pdpsEntries are the decisions about the operations below /v2/pdps.
var pdpsEntries = map[string]Entry{
	"get_edge_pdp_key": {
		Reason: "It answers with the API key of a PDP, which is a secret.",
		Tier:   TierAdmin,
	},
	"list_audit_logs": {
		Exposed: true, Tier: TierRead,
		Description: "Lists the access decisions that were recorded in an environment, newest " +
			"first: the user, the action, the resource type, the tenant and whether it was " +
			"allowed, but not why, nor for which resource instance. A time range needs both " +
			"ends, in seconds since 1970; one alone is ignored. list_activity_events has the " +
			"changes that people made in Permit.",
		Fields: pdpsDecisionFields,
	},
	"get_detailed_audit_log": {
		Exposed: true, Tier: TierRead,
		Description: "Shows one recorded access decision by its id, with the same fields as " +
			"list_audit_logs. An old one can also have the user, the tenant, the resource type " +
			"and the action as they were at that time.",
		Fields: slices.Concat(pdpsDecisionFields, []string{
			"objects.user_object.key", "objects.user_object.email",
			"objects.user_object.first_name", "objects.user_object.last_name",
			"objects.user_object.assigned_roles", "objects.user_object.attributes.*",
			"objects.tenant_object.key", "objects.tenant_object.name",
			"objects.tenant_object.attributes.*",
			"objects.resource_type_object.key", "objects.resource_type_object.name",
			"objects.action_object.key", "objects.action_object.name",
		}),
	},
	"list_pdp_configs": {
		Exposed: true, Tier: TierRead,
		Description: "Lists the PDP configurations of an environment with their settings, " +
			"without their keys. Several running PDPs can share one, and it does not say " +
			"whether any is running.",
		Fields: []string{"id", "name", "debug_audit_logs", "num_shards", "min_pdp_version"},
	},
	"migrate_shards": {
		Reason: "It answers with the key of a new PDP configuration, which is a secret.",
		Tier:   TierAdmin,
	},
	"refresh_environment_pdp_data": {
		Reason: "Changes to PDPs are not offered, see PER-22070.",
		Tier:   TierAdmin,
	},
	"disable_debug_audit_logs": {
		Reason: "It answers with the key of the PDP, which is a secret.",
		Tier:   TierAdmin,
	},
	"enable_debug_audit_logs": {
		Reason: "It answers with the key of the PDP, which is a secret.",
		Tier:   TierAdmin,
	},
	"refresh_pdp_data": {
		Reason: "Changes to PDPs are not offered, see PER-22070.",
		Tier:   TierAdmin,
	},
	"rotate_pdp_api_key": {
		Reason: "It answers with the new key of the PDP, and the old one stops working.",
		Tier:   TierAdmin,
	},
	"get_pdp_config_values": {
		Reason: "It answers with the token of the PDP, which is a secret.",
		Tier:   TierAdmin,
	},
}
