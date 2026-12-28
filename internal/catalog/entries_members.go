package catalog

import "slices"

// membersMemberFields are shown of a member, who is a person that works in Permit. Never shown are
// the code of the invite, with which its holder joins, the identities and the settings.
var membersMemberFields = []string{
	"id", "name", "email", "created_at", "last_login", "grants.object_type", "grants.access_level",
	"grants.organization_id", "grants.project_id", "grants.environment_id", "invite.status",
	"invite.created_at",
}

// membersEntries are the decisions about the operations below /v2/members.
var membersEntries = map[string]Entry{
	"list_organization_members": {
		Exposed: true, Tier: TierRead,
		Description: "Lists the people who work in Permit itself in the active organization, " +
			"with their access (grants) to it, its projects and environments; project_id or " +
			"env_id narrows the list to who has access there. project_id alone leaves out who " +
			"has access to single environments only; env_id has them. It needs admin access. " +
			"last_login is the time of creation for a member who never signed in. list_users has " +
			"the users of an application.",
		Fields: slices.Concat(membersMemberFields, []string{
			"grants.project_key", "grants.project_name", "grants.environment_key",
			"grants.environment_name",
		}),
		Whole: true,
	},
	"create_organization_members": {
		Reason: "It takes the name and the email address of the person who invites. Expose it " +
			"once the tool that runs it refuses both.",
		Tier: TierAdmin,
		Description: "Gives a person access to the active organization or to projects or " +
			"environments of it, or changes the level of that access. The person is named by " +
			"email or by member id. delete_organization_permissions takes access away.",
		Effects: "Sets the access level on each object that is named, also when that lowers it; " +
			"access to other objects stays. For an email address that Permit does not know it " +
			"also creates the member and sends an invite by e-mail. A person with a Permit " +
			"account gets the access without an invite or an e-mail.",
	},
	"delete_organization_permissions": {
		Exposed: true, Tier: TierAdmin,
		Description: "Takes away a member's access to the objects that are named: the " +
			"organization, projects or environments. delete_organization_member takes away all " +
			"of it.",
		Effects: "Removes the access to each named object, whatever access_level the request " +
			"has; access to other objects stays. The member is not deleted, even when no access " +
			"is left. API keys that the member created keep working.",
	},
	"get_authenticated_member": {
		Exposed: true, Tier: TierRead,
		Description: "Shows the member who is signed in, with the access to all of their " +
			"organizations. It is refused with an API key, which belongs to no member.",
		Fields: membersMemberFields,
	},
	"get_organization_member": {
		Exposed: true, Tier: TierRead,
		Description: "Shows one member of the active organization by id or email address, with " +
			"their access. It has only the ids of projects and environments; " +
			"list_organization_members has their keys and names too.",
		Fields: membersMemberFields,
	},
	"update_organization_member": {
		Reason: "It changes only the dashboard preferences of a member, in all of their " +
			"organizations, and could be taken for a change of access.",
		Tier: TierAdmin,
	},
	"delete_organization_member": {
		Exposed: true, Tier: TierAdmin,
		Description: "Removes a member, named by id or email address, from the active " +
			"organization. delete_organization_permissions takes away only a part of the access.",
		Effects: "Takes away all access of the member to the organization, its projects and " +
			"environments. The person's Permit account and access to other organizations stay. " +
			"API keys that the member created keep working. A pending invite stays in the list, " +
			"but gives no access any more.",
	},
}
