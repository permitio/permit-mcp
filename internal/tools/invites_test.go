package tools

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/audit"
)

const (
	roleShown   = "10600000000040008000000000000001"
	tenantShown = "7e000000000040008000000000000001"
	typeShown   = "10500000000040008000000000000001"

	// Where Permit has what an invite gives: a role of tenants, or one of the type of the instance.
	tenantRoleAt   = schemaAt + "/roles/" + roleShown
	instanceRoleAt = schemaAt + "/resources/" + typeShown + "/roles/" + roleShown
	userListAt     = factsAt + "/users"
	instanceAt     = factsAt + "/resource_instances/" + instanceShown

	theTenant   = `{"id": "` + tenantShown + `", "key": "acme", "name": "Acme"}`
	theInstance = `{"id": "` + instanceShown + `", "key": "report", "resource": "%s",
		"resource_id": "` + typeShown + `", "tenant": "acme", "tenant_id": "%s"}`

	anApproval = `{"user_invite_id": "1", "body": {"key": "lee", "email": "Lee@ACME.test",
		"attributes": {"team": "red"}}}`
)

// ofInvites are the answers about what an invite to the tenant and one to the instance give.
func ofInvites() planned {
	return planned{
		invitesAt:                        noItems,
		tenantListAt + "/" + tenantShown: theTenant,
		tenantListAt:                     `[` + theTenant + `]`,
		instanceAt:                       fmt.Sprintf(theInstance, "document", tenantShown),
		tenantRoleAt: `{"id": "` + roleShown + `", "key": "viewer",
			"name": "Viewer"}`,
		userListAt: noItems,
		instanceRoleAt: `{"id": "` + roleShown + `", "key": "editor", "name": "Editor",
			"resource": "document"}`,
	}
}

// inviteWrites are the arguments of both writes of an invite to an instance, or to the whole tenant
// when it is null. The invite with the id 1 is there.
func inviteWrites(answers planned, instance string) map[string]string {
	body := fmt.Sprintf(inviteOf, instance)
	answers[invitesAt+"/1"] = fmt.Sprintf(anInvite, "1", "kim@acme.test", "null")
	return map[string]string{
		"create_user_invite": body,
		"update_user_invite": `{"user_invite_id": "1", ` + strings.TrimPrefix(body, "{"),
	}
}

// gives returns what a plan shows along with the write, by what it says of that.
func gives(out planOutput) map[string]string {
	shown := map[string]string{}
	for _, list := range out.GoesAlong {
		shown[list.What] = fmt.Sprint(list.Items)
	}
	return shown
}

// TestPlanNamesWhatAnInviteGives has invites with ids alone, which nobody can read.
func TestPlanNamesWhatAnInviteGives(t *testing.T) {
	t.Parallel()
	role := func(key, name, resource string) string {
		return fmt.Sprintf("[map[id:%s key:%s name:%s%s]]", roleShown, key, name, resource)
	}
	tenant := fmt.Sprintf("[map[id:%s key:acme name:Acme]]", tenantShown)
	for name, tt := range map[string]struct {
		instance string
		want     map[string]string
		// notAsked is what the plan has no reason to read.
		notAsked string
	}{
		"to a tenant": {
			"null",
			map[string]string{whatRole: role("viewer", "Viewer", ""), whatTenant: tenant},
			"/resource",
		},
		"to an instance": {
			`"` + instanceID + `"`,
			map[string]string{
				whatRole: role("editor", "Editor", " resource:document"), whatTenant: tenant,
				whatInstance: fmt.Sprintf(
					"[map[id:%s key:report resource:document]]", instanceShown),
			},
			tenantRoleAt,
		},
	} {
		answers := ofInvites()
		// Permit shows the type by its id when somebody created the instance so.
		answers[instanceAt] = fmt.Sprintf(theInstance, typeShown, tenantShown)
		for operation, arguments := range inviteWrites(answers, tt.instance) {
			t.Run(operation+" "+name, func(t *testing.T) {
				t.Parallel()
				b, asked := planBench(t, false, answers)
				out := b.plan(operation, arguments)
				if got := gives(out); !maps.Equal(got, tt.want) || out.PlanID == "" {
					t.Errorf("the plan shows %v, want %v", got, tt.want)
				}
				if slices.ContainsFunc(asked(), func(uri string) bool {
					return strings.Contains(uri, tt.notAsked)
				}) {
					t.Errorf("the plan asked for %q", asked())
				}
			})
		}
	}
}

// TestPlanRefusesAnInviteThatGivesNothing has ids that Permit takes and that nobody can use.
func TestPlanRefusesAnInviteThatGivesNothing(t *testing.T) {
	t.Parallel()
	const quoted = `"` + instanceID + `"`
	for name, tt := range map[string]struct {
		instance string
		// path has another answer, and from in the arguments is to.
		path, answer, from, to string
		refusal                inputError
	}{
		"no such tenant": {
			instance: "null", path: tenantListAt + "/" + tenantShown, answer: "404",
			refusal: errInviteTenant,
		},
		"a tenant that is gone": {
			instance: "null", path: tenantListAt, answer: "[]", refusal: errInviteTenant,
		},
		"the key of the tenant": {
			instance: "null", path: tenantListAt + "/acme", answer: theTenant,
			from: tenantID, to: "acme", refusal: errInviteTenant,
		},
		"no such role in tenants": {
			instance: "null", path: tenantRoleAt, answer: "404", refusal: errInviteRole,
		},
		"the key of the role": {
			instance: "null", path: schemaAt + "/roles/viewer",
			answer: `{"id": "` + roleShown + `", "key": "viewer", "name": "Viewer"}`,
			from:   roleID, to: "viewer", refusal: errInviteRole,
		},
		"a role of another type": {
			instance: quoted, path: instanceRoleAt, answer: "404", refusal: errInviteRole,
		},
		"no such instance": {
			instance: quoted, path: instanceAt, answer: "404", refusal: errInviteInstance,
		},
		"an instance of another tenant": {
			instance: quoted, path: instanceAt,
			answer:  fmt.Sprintf(theInstance, "document", typeShown),
			refusal: errInviteInstance,
		},
		"the name of the instance": {
			instance: quoted, path: factsAt + "/resource_instances/document:report",
			answer: fmt.Sprintf(theInstance, "document", tenantShown),
			from:   instanceID, to: "document:report", refusal: errInviteInstance,
		},
	} {
		answers := ofInvites()
		writes := inviteWrites(answers, tt.instance)
		answers[tt.path] = tt.answer
		for operation, arguments := range writes {
			t.Run(operation+" "+name, func(t *testing.T) {
				t.Parallel()
				b, _ := planBench(t, false, answers)
				if tt.from != "" {
					arguments = strings.Replace(arguments, tt.from, tt.to, 1)
				}
				b.refuses(operation, arguments, tt.refusal)
			})
		}
	}
}

// TestPlanOfAnInviteIsForItsNames has something else behind an id by the time of the apply.
func TestPlanOfAnInviteIsForItsNames(t *testing.T) {
	t.Parallel()
	changes := map[string]planned{
		"the role": {instanceRoleAt: `{"id": "` + roleShown + `", "key": "editor",
			"name": "Owner", "resource": "document"}`},
		"the tenant": {tenantListAt: `[` + strings.Replace(theTenant, "Acme", "Globex", 1) + `]`},
		"the instance": {instanceAt: strings.Replace(
			fmt.Sprintf(theInstance, "document", tenantShown), "report", "budget", 1)},
	}
	for operation := range inviteWrites(planned{}, "null") {
		for name, change := range changes {
			t.Run(operation+" "+name, func(t *testing.T) {
				t.Parallel()
				answers := ofInvites()
				arguments := inviteWrites(answers, `"`+instanceID+`"`)[operation]
				p := &permit{now: answers}
				b, made := applyBench(t, p)
				out := b.plan(operation, arguments)
				for path, answer := range change {
					p.change(path, answer)
				}
				wantRefusal(t, b, p, made, out.ApplyWith, applyIn(out, arguments),
					refusal{string(errPlanOutdated), audit.InvalidInput}, true)
			})
		}
	}
}

// ofApprovals are the answers about an invite of the status to the instance, for the user lee.
// user is what Permit has of them, or 404.
func ofApprovals(status, user string) planned {
	answers := ofInvites()
	answers[invitesAt+"/1"] = strings.Replace(
		fmt.Sprintf(anInvite, "1", "Lee@acme.test", `"`+instanceShown+`", "first_name": "Lee"`),
		"pending", status, 1)
	answers[usersAt+"lee"] = user
	answers[usersAt+leeID] = user
	return answers
}

// TestPlanOfAnApproval has the user whom the approval creates or changes.
func TestPlanOfAnApproval(t *testing.T) {
	t.Parallel()
	const (
		assigned = "[map[resource_instance:document:report role:editor tenant:acme]]"
		aUser    = `{"id": "` + leeID + `", "key": "lee", "email": "%s", "first_name": "Li",
			"attributes": {"team": "blue", "level": 3}, "associated_tenants": [` + inGlobex + `]}`
	)
	for name, tt := range map[string]struct {
		user      string
		arguments string
		outcome   outcome
		want      map[string]string
	}{
		"of a new user": {
			"404", anApproval, outcomeCreated, map[string]string{
				"key": "lee", "email": "Lee@acme.test", "first_name": "Lee",
				"attributes.team": "red", "role_assignments": assigned,
			},
		},
		// Permit then leaves the attributes alone, and the name in any case.
		"of a user with the address": {
			fmt.Sprintf(aUser, "Lee@acme.test"), anApproval, outcomeChanged,
			map[string]string{"role_assignments": assigned},
		},
		"of a user with another address": {
			fmt.Sprintf(aUser, "li@acme.test"), anApproval, outcomeChanged, map[string]string{
				"email": "Lee@acme.test", "attributes.team": "red", "attributes.level": "<nil>",
				"role_assignments": assigned,
			},
		},
		"without attributes": {
			fmt.Sprintf(aUser, "li@acme.test"),
			strings.Replace(anApproval, `{"team": "red"}`, `{}`, 1), outcomeChanged,
			map[string]string{"email": "Lee@acme.test", "role_assignments": assigned},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			answers := ofApprovals("pending", tt.user)
			other := `{"id": "2", "key": "other", "email": "lee@acme.test"}`
			answers[userListAt] = fmt.Sprintf(listOfOne, other)
			b, asked := planBench(t, false, answers)
			out := b.plan("approve_user_invite", tt.arguments)
			got := map[string]string{}
			for path, after := range changed(out.Changes) {
				got[path] = fmt.Sprint(after)
			}
			if !maps.Equal(got, tt.want) || out.Outcome != tt.outcome || out.PlanID == "" {
				t.Errorf("the plan is %+v, want %v", out, tt.want)
			}
			shown := gives(out)
			for what, part := range map[string]string{
				whatRole: "name:Editor", whatTenant: "name:Acme", whatInstance: "key:report",
				whatInvite: "status:pending", whatAddress: "key:other",
			} {
				if !strings.Contains(shown[what], part) {
					t.Errorf("%s: the plan shows %q, want %s", what, shown[what], part)
				}
			}
			// Who the user is already is there when there is one.
			if there := strings.Contains(fmt.Sprint(shown), "globex"); there != (tt.user != "404") {
				t.Errorf("the plan shows %v", shown)
			}
			if !slices.Contains(asked(), userListAt+"?per_page=100&search=Lee%40acme.test") {
				t.Errorf("the plan asked for %q", asked())
			}
		})
	}
}

// TestPlanRefusesAnApproval has what Permit refuses, or does to another user than the one meant.
func TestPlanRefusesAnApproval(t *testing.T) {
	t.Parallel()
	lee := fmt.Sprintf(aMember, inGlobex)
	for name, tt := range map[string]struct {
		answers  planned
		from, to string
		refusal  inputError
	}{
		"of an approved invite": {ofApprovals("approved", lee), "", "", errInviteApproved},
		"with another address": {
			ofApprovals("pending", lee), "Lee@", "lee@", errInviteEmail,
		},
		"of no invite": {ofApprovals("pending", lee), `"1"`, `"2"`, errGone},
		"with the id of a user": {
			ofApprovals("pending", lee), `"lee"`, `"` + leeID + `"`, errUserID,
		},
		"of a role that is no more": {
			func() planned {
				answers := ofApprovals("pending", lee)
				answers[instanceRoleAt] = "404"
				return answers
			}(), "", "", errInviteRole,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b, _ := planBench(t, false, tt.answers)
			b.refuses("approve_user_invite", strings.Replace(anApproval, tt.from, tt.to, 1),
				tt.refusal)
		})
	}
}

// TestPlanOfAnApprovalIsForItsState has something else at Permit by the time of the apply.
func TestPlanOfAnApprovalIsForItsState(t *testing.T) {
	t.Parallel()
	before := ofApprovals("pending", "404")
	lee := fmt.Sprintf(aMember, inAcme)
	for name, changes := range map[string]planned{
		"the role has another name": {
			instanceRoleAt: strings.Replace(before[instanceRoleAt], "Editor", "Owner", 1),
		},
		"the invite has a key": {
			invitesAt + "/1": strings.Replace(
				before[invitesAt+"/1"], `"id"`, `"key": "kim", "id"`, 1),
		},
		"the user is there":        {usersAt + "lee": lee, usersAt + leeID: lee},
		"somebody has the address": {userListAt: fmt.Sprintf(listOfOne, lee)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &permit{now: before}
			b, made := applyBench(t, p)
			out := b.plan("approve_user_invite", anApproval)
			for path, answer := range changes {
				p.change(path, answer)
			}
			wantRefusal(t, b, p, made, out.ApplyWith, applyIn(out, anApproval),
				refusal{string(errPlanOutdated), audit.InvalidInput}, true)
		})
	}
}

// TestTheQuestionOfAnApprovalSaysWhoGetsWhat sends so many attributes that they do not all fit.
func TestTheQuestionOfAnApprovalSaysWhoGetsWhat(t *testing.T) {
	t.Parallel()
	attributes := map[string]string{}
	for i := range 60 {
		attributes[fmt.Sprintf("a%d", i)] = strings.Repeat("x", 250)
	}
	arguments := strings.Replace(anApproval, `{"team": "red"}`, encoded(t, attributes), 1)
	b, _ := applyBench(t, &permit{now: ofApprovals("pending", "404")})
	questions := b.asked(func(*mcp.ElicitParams) (*mcp.ElicitResult, error) {
		return &mcp.ElicitResult{Action: "decline"}, nil
	})
	out := b.plan("approve_user_invite", arguments)
	b.call(out.ApplyWith, applyIn(out, arguments))
	if len(*questions) != 1 {
		t.Fatalf("the person was asked %d times", len(*questions))
	}
	got := (*questions)[0].Message
	for _, want := range []string{
		textNotAll, `"key" gets "lee"`, `"email" gets "Lee@acme.test"`,
		`"resource_instance":"document:report","role":"editor","tenant":"acme"`,
		`"name":"Editor"`, `"name":"Acme"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the question does not have %q:\n%s", want, got)
		}
	}
}
