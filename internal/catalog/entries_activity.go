package catalog

// activityEntries are the decisions about the operations below /v2/activity.
var activityEntries = map[string]Entry{
	"list_activity_events": {
		Exposed: true, Tier: TierRead,
		Description: "Lists what was changed in an organization, newest first, such as a " +
			"created resource or an assigned role: who did it, to what and when. A time range " +
			"needs both ends; one alone is ignored. It needs an admin of the organization; " +
			"list_api_events_v2_history_get also has failed requests, and list_audit_logs has " +
			"the access decisions.",
		Fields: []string{
			"id", "timestamp", "activity_id", "activity_description", "activity_details.*.type",
			"activity_details.*.id", "activity_details.*.key", "activity_details.*.items.id",
			"activity_details.*.items.key", "actor_type", "actor_id", "actor_display_name",
			"project_id", "project_key", "env_id", "env_key",
		},
	},
	"list_activity_types": {
		Reason: "Its answer has no schema, so nobody can say which fields to show.",
		Tier:   TierRead,
	},
}
