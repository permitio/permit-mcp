package catalog

import "slices"

// orgsOrganizationFields are shown of an organization. Its settings are left out: they are a free
// map.
var orgsOrganizationFields = []string{
	"id", "key", "name", "is_enterprise", "usage_limits.billing_tier", "usage_limits.mau",
	"usage_limits.tenants", "created_at", "updated_at",
}

// orgsEntries are the decisions about the operations below /v2/orgs.
var orgsEntries = map[string]Entry{
	"list_organizations": {
		Exposed: true, Tier: TierRead,
		Description: "Lists the organizations that the caller has access to. " +
			"get_active_organization shows the one that the other operations work in.",
		Fields: orgsOrganizationFields,
	},
	"create_organization": {
		Reason: "Its answer can hold a new API key, which is a secret.",
		Tier:   TierAdmin,
	},
	"get_active_organization": {
		Exposed: true, Tier: TierRead,
		Description: "Shows the organization that the caller works in now, with its plan and " +
			"limits. It needs no id; get_organization shows another one.",
		Fields: orgsOrganizationFields,
	},
	"get_organization": {
		Exposed: true, Tier: TierRead,
		Description: "Shows one organization by its id or key, with its plan and limits. " +
			"stats_organization has what it uses of them.",
		Fields: orgsOrganizationFields,
	},
	"update_organization": {
		Reason: "It changes the settings of the whole organization, which is not offered to " +
			"agents.",
		Tier: TierAdmin,
	},
	"delete_organization": {
		Reason: "Deleting a whole organization is never left to an agent.",
		Tier:   TierAdmin,
	},
	"list_organization_invites": {
		Exposed: true, Tier: TierRead,
		Description: "Lists the invites to an organization that nobody has accepted yet. A " +
			"caller who may not invite members gets an empty list, not an error. " +
			"list_organization_members has everyone with access, the invited too.",
		Fields: []string{"id", "email", "role", "status", "member_id", "created_at"},
	},
	"invite_members_to_organization": {
		Reason: "It answers with the codes of the invites, which let their holders join.",
		Tier:   TierAdmin,
	},
	"cancel_invite": {
		Reason: "delete_organization_member is the one way offered to remove a person, invited " +
			"or not.",
		Tier: TierAdmin,
	},
	"restore_organization": {
		Reason: "Agents cannot delete an organization, so they have none to restore.",
		Tier:   TierAdmin,
	},
	"stats_organization": {
		Exposed: true, Tier: TierRead,
		Description: "Counts the projects, environments and users of an organization, with its " +
			"monthly active users (mau) and tenants of the last three months and its limits; the " +
			"tenants of a month include those of the earlier months shown. It needs write access " +
			"to the organization. stats_environments has one environment.",
		Fields: slices.Concat(orgsOrganizationFields, []string{
			"stats.projects", "stats.environments", "stats.users",
			"historical_usage.current_month.year", "historical_usage.current_month.month",
			"historical_usage.current_month.mau", "historical_usage.current_month.tenants",
			"historical_usage.previous_month.year", "historical_usage.previous_month.month",
			"historical_usage.previous_month.mau", "historical_usage.previous_month.tenants",
			"historical_usage.two_months_ago.year", "historical_usage.two_months_ago.month",
			"historical_usage.two_months_ago.mau", "historical_usage.two_months_ago.tenants",
		}),
	},
}
