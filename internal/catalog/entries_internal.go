package catalog

// internalEntries are the decisions about the operations below /v2/internal.
var internalEntries = map[string]Entry{
	"get_all_data": {
		Reason: "Internal: a PDP loads all data of its environment with it.",
		Tier:   TierAdmin,
	},
	"get_all_relationships_data": {
		Reason: "Internal: a PDP loads the relationships of its environment with it.",
		Tier:   TierAdmin,
	},
	"get_all_resource_instances_data": {
		Reason: "Internal: a PDP loads the resource instances of its environment with it.",
		Tier:   TierAdmin,
	},
	"get_all_role_assignments_data": {
		Reason: "Internal: a PDP loads the role assignments of its environment with it.",
		Tier:   TierAdmin,
	},
	"get_all_users_data": {
		Reason: "Internal: a PDP loads the users of its environment with it.",
		Tier:   TierAdmin,
	},
}
