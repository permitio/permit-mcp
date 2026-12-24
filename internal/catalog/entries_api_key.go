package catalog

// apiKeyEntries are the decisions about the operations below /v2/api-key.
var apiKeyEntries = map[string]Entry{
	"list_api_keys": {
		Reason: "API keys are for people to manage: no agent gets to see which there are.",
		Tier:   TierAdmin,
	},
	"create_api_key": {
		Reason: "It answers with the new API key, which is a secret.",
		Tier:   TierAdmin,
	},
	"get_api_key_scope": {
		Reason: "Only an API key can call it, and the tool whoami already says what the key " +
			"is for.",
		Tier: TierRead,
	},
	"get_api_key": {
		Reason: "It answers with the API key itself, which is a secret.",
		Tier:   TierAdmin,
	},
	"delete_api_key": {
		Reason: "API keys are for people to manage: deleting one cuts off whatever uses it.",
		Tier:   TierAdmin,
	},
	"rotate_api_key": {
		Reason: "It answers with the new API key, and the old one stops working.",
		Tier:   TierAdmin,
	},
	"get_environment_api_key": {
		Reason: "It answers with the API key of the environment, which is a secret.",
		Tier:   TierAdmin,
	},
}
