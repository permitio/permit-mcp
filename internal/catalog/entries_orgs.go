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
		Description: "Shows the organization that the call runs in, with its plan and limits. " +
			"get_organization shows the same.",
		Fields: orgsOrganizationFields,
	},
	"get_organization": {
		Exposed: true, Tier: TierRead,
		Description: "Shows the organization that the call runs in, with its plan and limits, as " +
			"get_active_organization does. stats_organization has what it uses of them.",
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
		Reason: "Only Permit support can restore an organization.",
		Tier:   TierAdmin,
	},
	"stats_organization": {
		Exposed: true, Tier: TierRead,
		Description: "Counts the projects, environments and users of an organization, with its " +
			"limits and, for each of the last three months, the monthly active users (mau) and " +
			"all tenants that were created by its end and still exist. It needs write access to " +
			"the organization. stats_environments has one environment.",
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
