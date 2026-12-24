package catalog

// deprecatedEntries are the decisions about the operations below /v2/deprecated.
var deprecatedEntries = map[string]Entry{
	"list_activity_events_v2_deprecated_activity_get": {
		Reason: "Deprecated: list_activity_events replaces it.",
		Tier:   TierRead,
	},
	"list_activity_types_v2_deprecated_activity_types_get": {
		Reason: "Deprecated: list_activity_types replaces it.",
		Tier:   TierRead,
	},
	"list_api_events": {
		Reason: "Deprecated: list_api_events_v2_history_get replaces it.",
		Tier:   TierRead,
	},
	"get_api_event": {
		Reason: "Deprecated: get_api_event_v2_history__event_id__get replaces it.",
		Tier:   TierAdmin,
	},
	"get_request_body": {
		Reason: "Deprecated: get_request_body_v2_history__event_id__request_get replaces it.",
		Tier:   TierAdmin,
	},
	"get_response_body": {
		Reason: "Deprecated: get_response_body_v2_history__event_id__response_get replaces it.",
		Tier:   TierAdmin,
	},
}
