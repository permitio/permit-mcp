package tools

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/change"
	"github.com/permitio/permit-mcp/v2/internal/plan"
)

const (
	rulesOf = factsAt + "/set_rules?page=1&per_page=100&resource_set=%s&user_set=%s"
	// aSetRule is a rule as Permit shows it.
	aSetRule = `{"id": "%[2]s", "user_set": "%[1]s", "permission": "%[2]s",
		"resource_set": "%[3]s"}`
)

// changed returns the value after each change, by its path.
func changed(changes []change.Difference) map[string]any {
	after := map[string]any{}
	for _, difference := range changes {
		after[difference.Path] = difference.After
	}
	return after
}

// TestPlanOfARule has the names that Permit takes for the two sets of a rule. It shows the rule of
// a role or a resource type with the set that it made for it.
func TestPlanOfARule(t *testing.T) {
	t.Parallel()
	const (
		staff, reports   = "staff", "reports"
		ofEditor, ofDocs = "__autogen_editor", "__autogen_document"
	)
	answers := planned{}
	for _, key := range []string{staff, reports, ofEditor, ofDocs} {
		answers[setsAt+"/"+key] = `{"id": "id-of-` + key + `", "key": "` + key + `"}`
	}
	rule := func(userSet, permission, resourceSet string) string {
		return fmt.Sprintf(aSetRule, userSet, permission, resourceSet)
	}
	answers[fmt.Sprintf(rulesOf, reports, staff)] = `[` +
		rule(staff, "document:write", reports) + `,` + rule(staff, "document:read", reports) + `]`
	answers[fmt.Sprintf(rulesOf, ofDocs, ofEditor)] = `[` +
		rule(ofEditor, "document:read", ofDocs) + `]`
	answers[fmt.Sprintf(rulesOf, ofDocs, staff)] = `[]`
	answers[fmt.Sprintf(rulesOf, reports, ofEditor)] = `[]`

	const read, sign = "document:read", "document:sign"
	for name, tt := range map[string]struct {
		// sent are the user set, the permission and the resource set of the body, and flags what
		// comes after them.
		sent  [3]any
		flags string
		// userSet and resourceSet are what the plan names. there says that there is such a rule.
		userSet, resourceSet string
		there                bool
		refusal              inputError
	}{
		"of two sets": {
			sent: [3]any{staff, read, reports}, userSet: staff, resourceSet: reports, there: true,
		},
		"with a permission that the sets do not have": {
			sent: [3]any{staff, sign, reports}, userSet: staff, resourceSet: reports,
		},
		"of a role and a resource type": {
			sent:    [3]any{"editor", read, "document"},
			userSet: ofEditor, resourceSet: ofDocs, there: true,
		},
		"of a role and a resource type that are called so": {
			sent:    [3]any{"editor", read, "document"},
			flags:   `, "is_role": true, "is_resource": true`,
			userSet: ofEditor, resourceSet: ofDocs, there: true,
		},
		"of the set of a role that is called a role": {
			sent: [3]any{ofEditor, read, reports}, flags: `, "is_role": true`,
			userSet: ofEditor, resourceSet: reports,
		},
		"of a set and a resource type": {
			sent: [3]any{staff, read, "document"}, userSet: staff, resourceSet: ofDocs,
		},
		"of a set that is called a role": {
			sent: [3]any{staff, read, reports}, flags: `, "is_role": true`, refusal: errGone,
		},
		"of nothing": {sent: [3]any{"nobody", read, reports}, refusal: errGone},
		"of a set by its id": {
			sent: [3]any{roleID, read, reports}, refusal: errPolicyID,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b, _ := planBench(t, false, answers)
			body := fmt.Sprintf(`{"body": {"user_set": "%s", "permission": "%s",
				"resource_set": "%s"`, tt.sent[:]...) + tt.flags + `}}`
			switch {
			case tt.refusal != "":
				b.refuses("assign_set_permissions", body, tt.refusal)
				b.refuses("unassign_set_permissions", body, tt.refusal)
				return
			case tt.there:
				b.refuses("assign_set_permissions", body, errExists)
				out := b.plan("unassign_set_permissions", body)
				if !slices.ContainsFunc(out.Changes, func(d change.Difference) bool {
					return d.Path == "permission" && d.Before == "document:read"
				}) {
					t.Errorf("the plan to take it away is %+v", out.Changes)
				}
				return
			}
			b.refuses("unassign_set_permissions", body, errGone)
			after := changed(b.plan("assign_set_permissions", body).Changes)
			if after["user_set"] != tt.userSet || after["resource_set"] != tt.resourceSet {
				t.Errorf("the plan is about %v", after)
			}
		})
	}
}

// TestPlanOfARuleIsForItsSets has a role for whose key somebody makes a set. Permit takes that one
// from then on, which is not the one of the plan.
func TestPlanOfARuleIsForItsSets(t *testing.T) {
	t.Parallel()
	const arguments = `{"body": {"user_set": "editor", "permission": "document:read",
		"resource_set": "reports"}}`
	aSet := func(key string) string { return `{"key": "` + key + `"}` }
	before := planned{
		setsAt + "/__autogen_editor": aSet("__autogen_editor"),
		setsAt + "/reports":          aSet("reports"), setRulesAt: `[]`,
	}
	p := &permit{now: before}
	b, made := applyBench(t, p)
	out := b.plan("assign_set_permissions", arguments)
	p.change(setsAt+"/editor", aSet("editor"))
	wantRefusal(t, b, p, made, out.ApplyWith, applyIn(out, arguments),
		refusal{string(errPlanOutdated), audit.InvalidInput}, true)
}

// TestPlanNeedsTheKeyOfASet has an answer that does not say which set it is.
func TestPlanNeedsTheKeyOfASet(t *testing.T) {
	t.Parallel()
	b, _ := planBench(t, false, planned{setsAt + "/staff": `{"id": "planted"}`})
	text, failed := b.call(toolPlan, planIn("assign_set_permissions", `{"body": {
		"user_set": "staff", "permission": "document:read", "resource_set": "reports"}}`))
	if !failed || strings.Contains(text, "planted") {
		t.Errorf("the answer is %q (an error: %t)", text, failed)
	}
}

// TestPlanOfARemovalThatPermitRefuses has names by which a list finds something, or finds nothing,
// and for which Permit refuses the whole call.
func TestPlanOfARemovalThatPermitRefuses(t *testing.T) {
	t.Parallel()
	const byID = `{"subject": "doc:a", "relation": "` + docID + `", "object": "doc:b"}`
	b, _ := planBench(t, false, planned{factsAt + "/relationship_tuples": `[{"id": "1"}]`})
	b.refuses("delete_relationship_tuple", `{"body": `+byID+`}`, errPolicyID)
	b.refuses("bulk_delete_relationship_tuples", `{"body": {"idents": [`+byID+`]}}`,
		"Item 0 of the list, counted from 0: "+errPolicyID)

	const want = "Permit refuses the whole call when an item names a resource instance that is" +
		" not in its tenant."
	if got := effectsOf(t, "bulk_unassign_role"); !strings.Contains(got, want) {
		t.Errorf("the effects of bulk_unassign_role do not say %q: %s", want, got)
	}
}

const (
	invitesAt = factsAt + "/user_invites"
	// The same instance, as a caller writes its id and as Permit shows it.
	instanceID    = "10B00000-0000-4000-8000-000000000001"
	instanceShown = "10b00000000040008000000000000001"
	// inviteOf is an invite to a tenant that somebody sends, to an instance.
	inviteOf = `{"body": {"key": null, "status": "pending", "email": "Lee@ACME.test",
		"first_name": null, "last_name": null, "role_id": "` + roleID + `",
		"tenant_id": "` + tenantID + `", "resource_instance_id": %s}}`
	// anInvite is one that Permit shows.
	anInvite = `{"id": "%s", "email": "%s", "status": "pending",
		"role_id": "10600000000040008000000000000001",
		"tenant_id": "7e000000000040008000000000000001", "resource_instance_id": %s}`
)

// invitePage is where a plan reads a page of the invites for the address, role and tenant.
func invitePage(number int) string {
	return fmt.Sprintf("%s?page=%d&per_page=100&role=%s&search=Lee%%40acme.test&tenant=%s",
		invitesAt, number, strings.ReplaceAll(roleID, "-", ""),
		strings.ReplaceAll(tenantID, "-", ""))
}

// TestPlanFindsTheInvite has the invites of Permit, which makes a second one of the same body.
func TestPlanFindsTheInvite(t *testing.T) {
	t.Parallel()
	const (
		quotedID, quotedShown = `"` + instanceID + `"`, `"` + instanceShown + `"`
		otherShown            = `"10b00000000040008000000000000002"`
		lee                   = "Lee@acme.test"
	)
	invite := func(id, email, instance string) string {
		return fmt.Sprintf(anInvite, id, email, instance)
	}
	many := func(n int) []string {
		invites := make([]string, n)
		for i := range invites {
			invites[i] = invite(fmt.Sprint("other-", i), "x"+lee, "null")
		}
		return invites
	}
	for name, tt := range map[string]struct {
		invites  []string
		instance string
		refusal  inputError
	}{
		"to the tenant":       {[]string{invite("1", lee, "null")}, "null", errExists},
		"to an instance":      {[]string{invite("1", lee, quotedShown)}, quotedID, errExists},
		"to another instance": {[]string{invite("1", lee, otherShown)}, quotedID, ""},
		"to an instance of the tenant": {
			[]string{invite("1", lee, otherShown)}, "null", "",
		},
		"of an address that ends like it": {[]string{invite("1", "x"+lee, "null")}, "null", ""},
		// Nobody can accept it again, so it is no reason against another one.
		"approved": {
			[]string{strings.Replace(invite("1", lee, "null"), "pending", "approved", 1)},
			"null", "",
		},
		"none": {[]string{}, "null", ""},
		"several": {
			[]string{invite("1", lee, "null"), invite("2", lee, "null")}, "null", errManyMatch,
		},
		"on another page": {
			append(many(maxPageSize), invite("1", lee, "null")), "null", errExists,
		},
		"on a page too far": {
			append(many(maxPages*maxPageSize), invite("1", lee, "null")), "null", errLongList,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			answers := ofInvites()
			number := 0
			for page := range slices.Chunk(tt.invites, maxPageSize) {
				number++
				answers[invitePage(number)] = fmt.Sprintf(
					`{"data": [%s], "total_count": %d, "page_count": 1}`,
					strings.Join(page, ","), len(tt.invites))
			}
			b, asked := planBench(t, false, answers)
			body := fmt.Sprintf(inviteOf, tt.instance)
			if tt.refusal != "" {
				b.refuses("create_user_invite", body, tt.refusal)
			} else {
				after := changed(b.plan("create_user_invite", body).Changes)
				if after["email"] != lee ||
					after["tenant_id"] != strings.ReplaceAll(tenantID, "-", "") {
					t.Errorf("the plan is %v", after)
				}
			}
			if got := asked(); !slices.Contains(got, invitePage(1)) {
				t.Errorf("the plan asked for %q", got)
			}
		})
	}
}

// TestPlanOfTheSameInvite has an update with what is there, in the forms that Permit does not show.
func TestPlanOfTheSameInvite(t *testing.T) {
	t.Parallel()
	answers := ofInvites()
	answers[invitesAt+"/1"] = fmt.Sprintf(anInvite, "1", "Lee@acme.test", `"`+instanceShown+`"`)
	b, _ := planBench(t, false, answers)
	arguments := `{"user_invite_id": "1", ` +
		strings.TrimPrefix(fmt.Sprintf(inviteOf, `"`+instanceID+`"`), "{")
	if out := b.plan("update_user_invite", arguments); out.Outcome != outcomeUnchanged {
		t.Errorf("the plan is %+v", out)
	}
}

const (
	membersAt = tenantListAt + "/acme/users"
	leeID     = "10a00000000040008000000000000001"
	// aMember is a user as Permit shows them, with their tenants.
	aMember = `{"id": "` + leeID + `", "key": "lee", "email": "lee@example.com",
		"associated_tenants": [%s]}`
	inAcme     = `{"tenant": "acme", "roles": ["editor"], "status": "active"}`
	inGlobex   = `{"tenant": "globex", "roles": [], "status": "active"}`
	aNamesake  = `{"id": "10a00000000040008000000000000002", "key": "lee-ann"}`
	listOfOne  = `{"data": [%s], "total_count": 1, "page_count": 1}`
	memberPage = membersAt + "?page=%d&per_page=100&search=lee"
)

// TestPlanOfAUserWhoLeaves has the members of a tenant, among whom a search finds others too.
func TestPlanOfAUserWhoLeaves(t *testing.T) {
	t.Parallel()
	inTenant := fmt.Sprintf(aMember, inAcme)
	everywhere := fmt.Sprintf(aMember, inAcme+","+inGlobex)
	page := func(items ...string) string {
		return fmt.Sprintf(`{"data": [%s], "total_count": %d, "page_count": 1}`,
			strings.Join(items, ","), len(items))
	}
	full := page(slices.Repeat([]string{aNamesake}, maxPageSize)...)
	for name, tt := range map[string]struct {
		user    string
		members planned
		refusal inputError
	}{
		"by their key": {"lee", planned{membersAt: page(aNamesake, inTenant)}, ""},
		"by their id":  {leeID, planned{membersAt: page(aNamesake, inTenant)}, ""},
		"on another page": {
			"lee", planned{membersAt: page(inTenant), fmt.Sprintf(memberPage, 1): full}, "",
		},
		"who is no member": {"lee", planned{membersAt: page(aNamesake)}, errGone},
		"who is on none of the pages": {
			"lee", planned{membersAt: full}, errManyMembers,
		},
		"who does not exist": {"nobody", planned{membersAt: page(inTenant)}, errGone},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, user := range []string{"lee", leeID} {
				tt.members[factsAt+"/users/"+user] = everywhere
			}
			tt.members[factsAt+"/role_assignments/detailed"] = noItems
			b, _ := planBench(t, false, tt.members)
			arguments := `{"tenant_id": "acme", "user_id": "` + tt.user + `"}`
			if tt.refusal != "" {
				b.refuses("delete_tenant_user", arguments, tt.refusal)
				return
			}
			out := b.plan("delete_tenant_user", arguments)
			for _, difference := range out.Changes {
				if strings.Contains(fmt.Sprint(difference), "globex") {
					t.Errorf("it takes away %+v", difference)
				}
			}
			if out.Outcome != outcomeRemoved || len(out.GoesAlong) != 2 {
				t.Errorf("the plan is %+v", out)
			}
		})
	}
}

// TestPlanSaysWhetherTheUserGoes has a user whom Permit deletes with their last tenant. A plan of
// one state is none for the other.
func TestPlanSaysWhetherTheUserGoes(t *testing.T) {
	t.Parallel()
	const arguments = `{"tenant_id": "acme", "user_id": "lee"}`
	states := map[plan.Digest]bool{}
	for _, tenants := range []string{inAcme, inAcme + "," + inGlobex} {
		b, _ := planBench(t, false, planned{
			factsAt + "/users/lee":      fmt.Sprintf(aMember, tenants),
			factsAt + "/users/" + leeID: fmt.Sprintf(aMember, tenants),
			membersAt: fmt.Sprintf(
				listOfOne,
				fmt.Sprintf(aMember, inAcme),
			),
			factsAt + "/role_assignments/detailed": noItems,
		})
		out := b.plan("delete_tenant_user", arguments)
		if got := fmt.Sprint(out.GoesAlong[1].Items); strings.Contains(got, "globex") !=
			strings.Contains(tenants, "globex") {
			t.Errorf("of a user in %s the plan shows %s", tenants, got)
		}
		states[b.ticket(out, arguments).State] = true
	}
	if len(states) != 2 {
		t.Error("the state is the same whether or not the user goes")
	}
}

// TestPlanOfARoleOfTheUserInThePath has a user whom only the path names.
func TestPlanOfARoleOfTheUserInThePath(t *testing.T) {
	t.Parallel()
	const arguments = `{"user_id": "lee", "body": {"role": "editor", "tenant": "acme"}}`
	at := factsAt + "/role_assignments/detailed?per_page=100&"
	there := planned{
		at + "role=editor&tenant=acme&user=lee": fmt.Sprintf(listOfOne,
			`{"id": "1", "user": {"id": "u1"}, "tenant": {"id": "t1"}}`),
		at + "tenant=t1&user=u1": noItems,
	}
	b, _ := planBench(t, false, there)
	if out := b.plan("assign_role_to_user", arguments); out.Outcome != outcomeUnchanged {
		t.Errorf("the plan of a role that is there is %+v", out)
	}
	if out := b.plan("unassign_role_from_user", arguments); out.Outcome != outcomeRemoved ||
		len(out.GoesAlong) != 1 {
		t.Errorf("the plan to take it away is %+v", out)
	}
	b.refuses("assign_role_to_user", strings.Replace(arguments, `"lee"`, `""`, 1), errEmptyValue)

	// The role on one instance is not the role in the tenant.
	b, _ = planBench(
		t,
		false,
		planned{at + "role=editor&tenant=acme&user=lee": fmt.Sprintf(
			listOfOne,
			`{"id": "2", "user": {"id": "u1"}, "tenant": {"id": "t1"},
				"resource_instance": {"id": "3"}}`,
		)},
	)
	if out := b.plan("assign_role_to_user", arguments); out.Outcome != outcomeCreated {
		t.Errorf("the plan of a role that is on an instance is %+v", out)
	}
	b.refuses("unassign_role_from_user", arguments, errGone)
}
