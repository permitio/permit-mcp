package catalog

// historyEntries are the decisions about the operations below /v2/history.
var historyEntries = map[string]Entry{
	"list_api_events_v2_history_get": {
		Exposed: true, Tier: TierRead,
		Description: "Lists the requests to the Permit API that were made in an organization, " +
			"newest first, failed ones too: who sent each, its path and its status, without the " +
			"bodies. GET requests and changes to PDPs and policy repositories are not recorded. " +
			"A time range needs both ends; one alone is ignored. It needs an admin of the " +
			"organization, and list_activity_events has the successful changes in words.",
		Fields: []string{
			"id", "timestamp", "method", "path", "status", "actor_type", "actor_id",
			"actor_display_name", "project_id", "project_key", "env_id", "env_key",
		},
	},
	"get_api_event_v2_history__event_id__get": {
		Reason: "All it adds to list_api_events_v2_history_get are the bodies of the request " +
			"and the response, which can hold secrets.",
		Tier: TierAdmin,
	},
	"get_request_body_v2_history__event_id__request_get": {
		Reason: "The body of a request can hold secrets.",
		Tier:   TierAdmin,
	},
	"get_response_body_v2_history__event_id__response_get": {
		Reason: "The body of a response can hold secrets.",
		Tier:   TierAdmin,
	},
}
