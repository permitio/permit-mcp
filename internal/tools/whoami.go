package tools

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"uuid"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/limits"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

const (
	// maxProjects is how many projects whoami lists the environments of, as each takes a request
	// of its own to the Permit API.
	maxProjects = 20
	// pageSize is the most that the Permit API lists at once for an API key. A member gets all.
	pageSize = 100
)

// The notes of whoami. They are fixed: a name that a customer chose has no place in them.
const (
	noteChoose = "Call whoami again with the organization_id of one of the organizations to get" +
		" its projects and environments."
	noteCut = "The lists may not be complete: this has the first 100 projects of an API key, the" +
		" environments of the first 20 projects, and the first 100 environments of each."
)

type whoamiInput struct {
	OrganizationID string `json:"organization_id,omitempty" jsonschema:"The id (a UUID) of the organization whose projects and environments to list. It can be left out when there is only one."`
}

type whoamiOutput struct {
	ActingAs       string               `json:"acting_as"                 jsonschema:"Who the tools act as: member is the member who signed in; api_key is the API key that the server was started with"`
	Member         *whoamiMember        `json:"member"                    jsonschema:"The member who signed in. It is null with an API key, which stands for no member"`
	Organizations  []whoamiOrganization `json:"organizations"             jsonschema:"The organizations that the member has a grant in, as far as Permit lists them, or the one of the API key"`
	OrganizationID string               `json:"organization_id,omitempty" jsonschema:"The organization that the projects are of"`
	Projects       []whoamiProject      `json:"projects"                  jsonschema:"The projects of the organization. It is null when there are several organizations and none was asked for"`
	Scopes         []string             `json:"scopes"                    jsonschema:"What the sign-in allows. It is null with an API key, which has no scopes"`
	Limits         whoamiLimits         `json:"limits"                    jsonschema:"How many tool calls are allowed"`
	Note           string               `json:"note,omitempty"            jsonschema:"What is missing here and how to get it"`
}

type whoamiMember struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	Name  string `json:"name,omitempty"`
}

type whoamiOrganization struct {
	ID   string `json:"id"`
	Key  string `json:"key,omitempty"`
	Name string `json:"name,omitempty"`
	// MCPEnabled is nil on a server that does not ask for it, and when only the id is known.
	MCPEnabled *bool         `json:"mcp_enabled,omitempty" jsonschema:"Whether MCP is turned on for the organization. The other tools refuse where it is false. It is left out when this server does not ask for it, or does not know it"`
	Grants     []whoamiGrant `json:"grants"                jsonschema:"The access that the Permit API says there is. Nothing is worked out from it here"`
}

type whoamiGrant struct {
	Level         string `json:"level"                    jsonschema:"What the grant is for: organization, project or environment"`
	Access        string `json:"access,omitempty"         jsonschema:"admin, write, read or no_access. The Permit API does not say it for an API key"`
	ProjectID     string `json:"project_id,omitempty"`
	EnvironmentID string `json:"environment_id,omitempty"`
}

type whoamiProject struct {
	ID           string              `json:"id"`
	Key          string              `json:"key"`
	Name         string              `json:"name"`
	Environments []whoamiEnvironment `json:"environments" jsonschema:"It is null when the environments were not asked for, because there are too many projects"`
}

type whoamiEnvironment struct {
	ID   string `json:"id"`
	Key  string `json:"key"`
	Name string `json:"name"`
}

type whoamiLimits struct {
	Caller       whoamiLimit `json:"caller"       jsonschema:"For the calls of one member, or of an API key"`
	Organization whoamiLimit `json:"organization" jsonschema:"For the calls of all members of an organization together"`
}

type whoamiLimit struct {
	CallsPerMinute int `json:"calls_per_minute"`
	Burst          int `json:"burst"            jsonschema:"How many calls can come at once after a pause"`
}

// whoami returns the tool that says who the calls act as and what they can reach.
func whoami() definition[whoamiInput, whoamiOutput] {
	return definition[whoamiInput, whoamiOutput]{
		name:  "whoami",
		title: "Who am I at Permit.io",
		description: "Shows who the tools of this server act as at Permit.io, and what they can" +
			" reach: the signed-in member or the API key, the organizations and the access to" +
			" each, the granted scopes and the limits. With organization_id, or when there is" +
			" only one organization, it also lists the projects and environments with their ids.",
		scope: oauth.ScopeRead, operation: "account.read", tier: catalog.TierRead, idempotent: true,
		targets: func(in whoamiInput) []string { return []string{in.OrganizationID} },
		run:     runWhoami,
	}
}

func runWhoami(ctx context.Context, c *call, in whoamiInput) (whoamiOutput, error) {
	session, err := c.open(ctx, in.OrganizationID)
	if choose, ok := errors.AsType[*permitapi.ChooseOrganizationError](err); ok {
		out, failed := describe(ctx, c, choose.Account)
		if len(out.Organizations) > 0 {
			out.Note = noteChoose
		}
		return out, failed
	}
	if closed, ok := errors.AsType[*notServedError](err); ok {
		out, failed := describe(ctx, c, closed.account)
		out.Note = noteNotServed
		return out, failed
	}
	if off, ok := errors.AsType[*mcpOffError](err); ok {
		out, failed := describe(ctx, c, off.account)
		out.Note = noteMCPOff
		return out, failed
	}
	if err != nil {
		return whoamiOutput{}, err
	}
	out, err := describe(ctx, c, &session.Account)
	if err != nil {
		return whoamiOutput{}, err
	}
	out.OrganizationID = session.Organization().ID.String()
	var cut bool
	if out.Projects, cut, err = listProjects(ctx, session); err != nil {
		return whoamiOutput{}, err
	}
	if cut {
		out.Note = noteCut
	}
	return out, nil
}

// describe returns what is the same in every organization.
func describe(
	ctx context.Context, c *call, account *permitapi.Account,
) (whoamiOutput, error) {
	listed, err := account.Organizations(ctx)
	if err != nil {
		return whoamiOutput{}, err
	}
	organizations := byOrganization(account.Grants(), listed)
	if c.registry.deps.RequireEnabled {
		showSwitch(organizations, listed)
	}
	out := whoamiOutput{
		ActingAs:      "api_key",
		Organizations: organizations,
		Limits: whoamiLimits{
			Caller: showLimit(callerLimit), Organization: showLimit(organizationLimit),
		},
	}
	if member := account.Member(); member != nil {
		out.ActingAs = "member"
		out.Member = &whoamiMember{member.ID.String(), member.Email, member.Name}
	}
	if c.caller != nil {
		out.Scopes = c.caller.Scopes
	}
	return out, nil
}

func showLimit(limit limits.Limit) whoamiLimit {
	return whoamiLimit{CallsPerMinute: limit.PerMinute, Burst: limit.Burst}
}

// byOrganization returns the grants of each organization, with the key and the name that listed
// has for it. An organization that listed does not have was deleted, or the grant in it is too new
// for the Permit API, and is left out. That does not hold for a grant of no_access, for which the
// Permit API lists none, and for an API key, whose grant has no access level.
func byOrganization(
	grants []permitapi.Grant, listed []permitapi.Organization,
) []whoamiOrganization {
	levels := map[string]string{"org": "organization", "env": "environment"}
	byID := map[uuid.UUID]permitapi.Organization{}
	for _, organization := range listed {
		byID[organization.ID] = organization
	}
	organizations := []whoamiOrganization{}
	at := map[uuid.UUID]int{}
	for _, grant := range grants {
		organization, there := byID[grant.OrganizationID]
		if !there && grant.AccessLevel != "" && grant.AccessLevel != "no_access" {
			continue
		}
		i, known := at[grant.OrganizationID]
		if !known {
			i = len(organizations)
			at[grant.OrganizationID] = i
			organizations = append(organizations, whoamiOrganization{
				ID: grant.OrganizationID.String(), Key: organization.Key, Name: organization.Name,
			})
		}
		shown := whoamiGrant{
			Level: grant.ObjectType, Access: grant.AccessLevel,
			ProjectID: idText(grant.ProjectID), EnvironmentID: idText(grant.EnvironmentID),
		}
		if level, ok := levels[grant.ObjectType]; ok {
			shown.Level = level
		}
		organizations[i].Grants = append(organizations[i].Grants, shown)
	}
	return organizations
}

// showSwitch says of each organization whether listed has it with MCP turned on. One without a key
// was not looked up, so nothing is known of it but its id.
func showSwitch(organizations []whoamiOrganization, listed []permitapi.Organization) {
	for _, known := range listed {
		for i := range organizations {
			if organizations[i].ID == known.ID.String() && known.Key != "" {
				organizations[i].MCPEnabled = &known.MCPEnabled
			}
		}
	}
}

// idText returns the text of id, or nothing for the nil UUID, which stands for none.
func idText(id uuid.UUID) string {
	if id == uuid.Nil() {
		return ""
	}
	return id.String()
}

// listed is an entry of a list of the Permit API, which has more fields than these.
type listed struct {
	ID   uuid.UUID `json:"id"`
	Key  string    `json:"key"`
	Name string    `json:"name"`
}

// listProjects returns the projects and environments of the organization of session, and whether
// some are left out.
func listProjects(
	ctx context.Context, session *permitapi.Session,
) (projects []whoamiProject, cut bool, err error) {
	// get returns the list at the path that segments name.
	get := func(segments ...string) ([]listed, error) {
		var page url.Values
		if session.Member() == nil {
			page = url.Values{"per_page": {strconv.Itoa(pageSize)}}
		}
		var list []listed
		failed := session.Read(ctx, &list, page, segments...)
		cut = cut || (page != nil && len(list) >= pageSize)
		return list, failed
	}
	found, err := get("v2", "projects")
	if err != nil {
		return nil, false, err
	}
	cut = cut || len(found) > maxProjects
	projects = make([]whoamiProject, len(found))
	for i, project := range found {
		projects[i] = whoamiProject{ID: project.ID.String(), Key: project.Key, Name: project.Name}
		if i >= maxProjects {
			continue
		}
		environments, err := get("v2", "projects", projects[i].ID, "envs")
		if err != nil {
			return nil, false, err
		}
		projects[i].Environments = make([]whoamiEnvironment, len(environments))
		for j, environment := range environments {
			projects[i].Environments[j] = whoamiEnvironment{
				environment.ID.String(), environment.Key, environment.Name,
			}
		}
	}
	return projects, cut, nil
}
