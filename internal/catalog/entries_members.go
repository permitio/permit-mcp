package catalog

import "slices"

// membersMemberFields are shown of a member, who is a person that works in Permit. Never shown are
// the code of the invite, with which its holder joins, the identities and the settings.
var membersMemberFields = []string{
	"id", "name", "email", "created_at", "last_login", "grants.object_type", "grants.access_level",
	"grants.organization_id", "grants.project_id", "grants.environment_id", "invite.status",
	"invite.created_at",
}

// membersAccess is how a plan compares the access of a member. The type of a grant says what the
// access is to.
var membersAccess = Objects{
	In: "body.permissions", Type: "object_type", Value: "access_level",
	IDs: map[string]string{
		"org": "organization_id", "project": "project_id", "env": "environment_id",
	},
}

// membersNames are fields of a permission that Permit ignores. Another name beside an id would
// mislead the person who confirms.
var membersNames = []string{
	"body.permissions.organization_key", "body.permissions.organization_name",
	"body.permissions.project_key", "body.permissions.project_name",
	"body.permissions.environment_key", "body.permissions.environment_name",
}

// membersGrantFields are what a plan shows of a member whose access changes. The rest, such as the
// time of the last login, changes without a write.
var membersGrantFields = []string{
	"id", "grants.object_type", "grants.access_level", "grants.organization_id",
	"grants.project_id", "grants.environment_id",
}

// membersWho shows who the member is, as a write that has their id does not say so.
var membersWho = []Along{{
	What: "the member", Explains: true, Read: "get_organization_member",
	With: map[string]any{"member_id": From("before.id")}, Show: []string{"id", "name", "email"},
}}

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
		Exposed: true, Tier: TierAdmin,
		Description: "Gives a person access to the active organization or to projects or " +
			"environments of it, or changes the level of that access. Somebody without a Permit " +
			"account gets an invite by e-mail. Name a member by id, and by email only a person " +
			"who is not a member yet. delete_organization_permissions takes access away.",
		Fields: membersMemberFields,
		// They would say that somebody else invites the person.
		Refused: slices.Concat([]string{"inviter_name", "inviter_email"}, membersNames),
		Effects: "Sets the access level on each object that is named, also when that lowers it; " +
			"access to other objects stays. A pending invite gets the highest level that is " +
			"named. For an email address that Permit does not know it also creates the member " +
			"and sends an invite by e-mail. A person with a Permit account gets the access " +
			"without an invite or an e-mail. A server with an API key cannot invite an address " +
			"that Permit does not know: Permit then asks for the name and the address of the " +
			"person who invites, and answers 400 without changing anything. A member who is " +
			"signed in cannot change their own access.",
		Change: &Change{
			Kind: KindAdd, List: "grants", Objects: &membersAccess, New: "body.email",
			Before: Lookup{
				Read: "get_organization_member", With: map[string]any{"member_id": From("body.id")},
				Show: membersGrantFields,
			},
			Along: membersWho,
			Warnings: []Warning{
				{Text: "This gives a person access to Permit itself, or changes the level of the " +
					"access that they have."},
				// A plan refuses the address of somebody whom the read finds.
				{When: "body.email", Text: "Permit shows no member of this organization with " +
					"this email address. A person who has a Permit account gets the access at " +
					"once and without an e-mail. For anybody else, Permit creates a member and " +
					"sends an invite to the address."},
			},
		},
	},
	"delete_organization_permissions": {
		Exposed: true, Tier: TierAdmin,
		Description: "Takes away a member's access to the objects that are named: the " +
			"organization, projects or environments. delete_organization_member takes away all " +
			"of it.",
		Refused: membersNames,
		Effects: "Removes the access to each named object, whatever access_level the request " +
			"has; access to other objects stays. The member is not deleted, but Permit no longer " +
			"shows them in the organization when no access is left, and only their email address " +
			"can then give them access again. API keys that the member created keep working. A " +
			"member who is signed in cannot change their own access.",
		Change: &Change{
			Kind: KindRemove, List: "grants", Objects: &membersAccess,
			Before: Lookup{
				Read: "get_organization_member", With: map[string]any{"member_id": From("body.id")},
				Show: membersGrantFields,
			},
			Along: membersWho,
		},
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
			"organization. It is also the way to cancel an open invite, which then gives no " +
			"access but stays in the list. delete_organization_permissions takes away only a " +
			"part of the access.",
		Effects: "Takes away all access of the member to the organization, its projects and " +
			"environments. The person's Permit account and access to other organizations stay. " +
			"API keys that the member created keep working. A pending invite stays in the list, " +
			"but gives no access any more. A member who is signed in cannot " +
			"remove themselves.",
		Change: &Change{Kind: KindDelete, Before: Lookup{
			Read: "get_organization_member",
			// Who it is, and what goes.
			Show: slices.Concat([]string{"name", "email"}, membersGrantFields),
		}},
	},
}
