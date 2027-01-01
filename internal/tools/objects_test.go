package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/change"
)

const (
	staffID    = "10a00000-0000-4000-8000-000000000001"
	projectOne = "10200000-0000-4000-8000-000000000001"
	projectTwo = "10200000-0000-4000-8000-000000000002"
	envOne     = "10300000-0000-4000-8000-000000000001"
	leeAt      = "/v2/members/" + staffID

	giveAccess   = "create_organization_members"
	takeAccess   = "delete_organization_permissions"
	removeMember = "delete_organization_member"
	addProject   = "associate_policy_guard_scope"
	createRule   = "create_policy_guard_rule"
	deleteRule   = "delete_policy_guard_rule"
	deleteGuard  = "delete_policy_guard_scope"
)

// aGrant is the access of a member to a project or an environment, or a permission in a request.
func aGrant(kind, level, project, environment string) string {
	quoted := func(id string) string {
		if id == "" {
			return "null"
		}
		return `"` + id + `"`
	}
	return `{"object_type": "` + kind + `", "access_level": "` + level + `", "organization_id": "` +
		orgA + `", "project_id": ` + quoted(project) + `, "environment_id": ` +
		quoted(environment) + `}`
}

// leeWith is the member Lee with the access in grants.
func leeWith(grants ...string) string {
	return asPermit(
		`{"id": "` + staffID + `", "email": "lee@example.com", "name": "Lee", "grants": [` +
			strings.Join(grants, ",") + `]}`,
	)
}

// withPlaces adds the projects and the environment of these tests to what Permit has.
func withPlaces(now planned) planned {
	place := func(id, key, name string) string {
		return asPermit(`{"id": "` + id + `", "key": "` + key + `", "name": "` + name + `"}`)
	}
	maps.Copy(now, planned{
		"/v2/projects/" + projectOne:                     place(projectOne, "shop", "Shop"),
		"/v2/projects/" + projectTwo:                     place(projectTwo, "docs", "Docs"),
		"/v2/projects/" + projectTwo + "/envs/" + envOne: place(envOne, "prod", "Production"),
	})
	return now
}

// asPermit returns an answer with its ids as Permit writes them, which is without dashes.
func asPermit(answer string) string {
	return dashedID.ReplaceAllStringFunc(answer, func(id string) string {
		return strings.ReplaceAll(id, "-", "")
	})
}

var dashedID = regexp.MustCompile(`[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}`)

// toLee is a request about the access of Lee.
func toLee(permissions ...string) string {
	return `{"body": {"id": "` + staffID + `", "permissions": [` +
		strings.Join(permissions, ",") + `]}}`
}

// inOrg is planIn for an operation that is about no environment.
func inOrg(operation, arguments string) map[string]any {
	return map[string]any{
		"operation": operation, "organization_id": orgA, "arguments": json.RawMessage(arguments),
	}
}

// planInOrg plans a change that is about no environment.
func (b *bench) planInOrg(operation, arguments string) planOutput {
	b.t.Helper()
	text, failed := b.call(toolPlan, inOrg(operation, arguments))
	var out planOutput
	if err := json.Unmarshal([]byte(text), &out); failed || err != nil {
		b.t.Fatalf("the plan of %s is %s", operation, text)
	}
	return out
}

func wantChanges(t *testing.T, got, want []change.Difference) {
	t.Helper()
	if text := string(mustJSON(t, got)); text != string(mustJSON(t, want)) {
		t.Errorf("the changes are %s, want %s", text, mustJSON(t, want))
	}
}

func TestPlanOfAccess(t *testing.T) {
	t.Parallel()
	now := leeWith(aGrant("project", "write", projectOne, ""), aGrant("org", "read", "", ""),
		aGrant("env", "admin", projectTwo, envOne))
	const one, two = "grants.project:" + projectOne, "grants.project:" + projectTwo
	for name, tt := range map[string]struct {
		operation, arguments string
		want                 []change.Difference
	}{
		"it raises, lowers and adds": {
			giveAccess, toLee(aGrant("project", "read", projectOne, ""),
				aGrant("org", "admin", "", ""), aGrant("project", "write", projectTwo, "")),
			[]change.Difference{
				{Path: "grants.org:" + orgA, Before: "read", After: "admin"},
				{Path: one, Before: "write", After: "read"},
				{Path: two, After: "write"},
			},
		},
		"the type says what it is about": {
			// Permit does not look at the project, and gives access to the whole organization.
			giveAccess, toLee(aGrant("org", "admin", projectOne, envOne)),
			[]change.Difference{{Path: "grants.org:" + orgA, Before: "read", After: "admin"}},
		},
		"it is there already": {
			giveAccess, toLee(aGrant("env", "admin", projectTwo, envOne)), []change.Difference{},
		},
		"it takes what is there": {
			// The level in the request does not count.
			takeAccess, toLee(aGrant("project", "read", projectOne, ""),
				aGrant("project", "read", projectTwo, "")),
			[]change.Difference{{Path: one, Before: "write"}},
		},
		"there is nothing to take": {
			takeAccess, toLee(aGrant("project", "read", projectTwo, "")), []change.Difference{},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				b, _ := applyBench(t, &permit{now: withPlaces(planned{leeAt: now})})
				out := b.planInOrg(tt.operation, tt.arguments)
				wantChanges(t, out.Changes, tt.want)
				if (out.PlanID == "") != (len(tt.want) == 0) {
					t.Errorf("the plan is %+v", out)
				}
			})
		})
	}
}

// TestPlanSaysWhatAnIDIs has a body with nothing but ids, of which a person confirms the names.
func TestPlanSaysWhatAnIDIs(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		p := &permit{now: withPlaces(planned{leeAt: leeWith()})}
		b, _ := applyBench(t, p)
		out := b.planInOrg(giveAccess, toLee(
			aGrant("org", "read", projectOne, ""), aGrant("project", "read", projectTwo, ""),
			aGrant("env", "write", projectTwo, envOne),
		))
		want := `[{"id":"` + projectTwo + `","key":"docs","name":"Docs"},` +
			`{"id":"` + envOne + `","key":"prod","name":"Production","project":"docs"}]`
		if len(out.GoesAlong) != 2 || out.GoesAlong[0].What != whatPlaces ||
			string(mustJSON(t, out.GoesAlong[0].Items)) != want {
			t.Errorf("the plan has %+v, want %s", out.GoesAlong, want)
		}
		// It asks for a project once. The others are the member, twice, and the environment.
		if reads, _ := p.sent(); len(reads) != 4 {
			t.Errorf("it read %q", reads)
		}
	})
}

// TestQuestionHasTheAddressOfANewMember checks what no difference of the plan shows.
func TestQuestionHasTheAddressOfANewMember(t *testing.T) {
	t.Parallel()
	got := asks(t, giveAccess, `{"body": {"email": "noa@example.com"}}`, prepared{})
	if !strings.Contains(got, "\nbody.email: \"noa@example.com\"\n") {
		t.Errorf("the question is\n%s", got)
	}
}

// TestPlanTakesAnIDInEachForm sends ids as Permit writes them, which reads show, and with dashes.
func TestPlanTakesAnIDInEachForm(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		guard := asPermit(
			`{"id": "` + guardID + `", "key": "guard", "policy_guard_scope_details": [` +
				`{"project_id": "` + projectOne + `"}]}`,
		)
		asIs := func(text string) string { return text }
		for _, form := range []func(string) string{asPermit, asIs} {
			b, _ := applyBench(t, &permit{now: withPlaces(planned{
				leeAt: leeWith(aGrant("project", "read", projectOne, "")), guardAt: guard,
				rulesAt + "?per_page=100": `[]`,
			})})
			out := b.planInOrg(giveAccess, toLee(form(aGrant("project", "admin", projectOne, ""))))
			wantChanges(t, out.Changes, []change.Difference{
				{Path: "grants.project:" + projectOne, Before: "read", After: "admin"},
			})
			out = b.planInOrg(
				addProject,
				form(`{"policy_guard_scope_id": "guard", "body": {"project_id": "`+
					projectOne+`"}}`),
			)
			if out.Outcome != outcomeUnchanged {
				t.Errorf("a project that is there: %+v", out)
			}
		}
	})
}

// TestNoPlanSwitchesTheRepository sends what says where the policy of a project comes from.
func TestNoPlanSwitchesTheRepository(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b, _ := applyBench(t, &permit{now: withPlaces(planned{})})
		for operation, arguments := range map[string]string{
			"create_project": `{"body": {"key": "new", "name": "New", "active_policy_repo_id": "` +
				projectTwo + `"}}`,
			"update_project": `{"proj_id": "` + projectOne +
				`", "body": {"active_policy_repo_id": null}}`,
		} {
			text, failed := b.call(toolPlan, inOrg(operation, arguments))
			if !failed || !strings.HasPrefix(text, "The arguments do not fit") {
				t.Errorf("%s: %s", operation, text)
			}
		}
	})
}

// TestPlanOfAGuardOverManyProjects: reading each project would take longer than a plan has. The
// others are in the plan by their ids, so one of them that changes is noticed too.
func TestPlanOfAGuardOverManyProjects(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		// Its state is only that list: what it reads about the rule stays the same.
		const arguments = `{"policy_guard_scope_id": "guard", "body": {"is_allowed": false, ` +
			ofViewers + `}}`
		id := func(i int) string { return fmt.Sprintf("10200000-0000-4000-8000-%012d", i) }
		guard := func(last int) string {
			var details []string
			for i := range maxNamed {
				details = append(details, `{"project_id": "`+id(i)+`"}`)
			}
			return asPermit(
				`{"id": "` + guardID + `", "key": "guard", "policy_guard_scope_details": [` +
					`{"project_id": "` + id(last) + `"},` + strings.Join(details, ",") + `]}`,
			)
		}
		now := planned{guardAt: guard(maxNamed), rulesAt: `[]`}
		for i := range maxNamed {
			// Permit does not have the last project here, so a plan that reads it fails.
			now["/v2/projects/"+id(i)] = asPermit(
				`{"id": "` + id(i) + `", "key": "p", "name": "P"}`,
			)
		}
		p := &permit{now: now}
		b, made := applyBench(t, p)
		out := b.planInOrg(createRule, arguments)
		if out.PlanID == "" || out.GoesAlong[0].What != whatGuarded {
			t.Fatalf("the plan is %+v", out)
		}
		p.change(guardAt, guard(maxNamed+1))
		in := inOrg(createRule, arguments)
		in["plan_id"] = out.PlanID
		wantRefusal(t, b, p, made, out.ApplyWith, in,
			refusal{string(errPlanOutdated), audit.InvalidInput}, true)
	})
}

// TestPlanNamesTheGuardedProjects has writes about a policy guard, whose arguments do not say which
// projects it is for. Another project after the plan makes it another write.
func TestPlanNamesTheGuardedProjects(t *testing.T) {
	t.Parallel()
	guard := func(projects ...string) string {
		var details []string
		for _, project := range projects {
			details = append(details, `{"project_id": "`+project+`"}`)
		}
		return asPermit(`{"id": "` + guardID + `", "key": "guard",
			"policy_guard_scope_details": [` + strings.Join(details, ",") + `]}`)
	}
	const (
		rule = `{"policy_guard_scope_id": "guard", "body": {` + ofViewers + `}}`
		shop = `{"id":"` + projectOne + `","key":"shop","name":"Shop"}`
		docs = `{"id":"` + projectTwo + `","key":"docs","name":"Docs"}`
	)
	for operation, tt := range map[string]struct{ arguments, rules string }{
		createRule:  {strings.Replace(rule, `{"res`, `{"is_allowed": false, "res`, 1), `[]`},
		deleteRule:  {rule, "[" + aRule("plain", ofViewers) + "]"},
		deleteGuard: {`{"policy_guard_scope_id": "guard"}`, `[]`},
	} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				p := &permit{now: withPlaces(planned{
					guardAt: guard(projectOne), rulesAt: tt.rules,
				})}
				b, made := applyBench(t, p)
				named := func(want string) planOutput {
					t.Helper()
					out := b.planInOrg(operation, tt.arguments)
					if len(out.GoesAlong) == 0 || out.GoesAlong[0].What != whatGuarded ||
						string(mustJSON(t, out.GoesAlong[0].Items)) != want {
						t.Errorf("the plan has %+v, want %s", out.GoesAlong, want)
					}
					return out
				}
				out := named("[" + shop + "]")
				p.change(guardAt, guard(projectOne, projectTwo))
				in := inOrg(operation, tt.arguments)
				in["plan_id"] = out.PlanID
				wantRefusal(t, b, p, made, out.ApplyWith, in,
					refusal{string(errPlanOutdated), audit.InvalidInput}, true)
				named("[" + shop + "," + docs + "]")
				p.change(guardAt, guard())
				named("[]")
			})
		})
	}
}

// TestPlanNamesWhatItIsAbout has arguments that name what no difference shows.
func TestPlanNamesWhatItIsAbout(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b, _ := applyBench(t, &permit{now: planned{}})
		for _, tt := range []struct {
			operation, arguments string
			want                 map[string]any
		}{
			{
				giveAccess, `{"body": {"email": "noa@example.com", "permissions": [` +
					aGrant("org", "admin", "", "") + `]}}`,
				map[string]any{"body.email": "noa@example.com"},
			},
			{
				"copy_environment_async", `{"proj_id": "shop", "env_id": "prod", "body":` +
					` {"target_env": {"new": {"key": "test", "name": "Test"}}}}`,
				map[string]any{"proj_id": "shop", "env_id": "prod"},
			},
		} {
			if out := b.planInOrg(tt.operation, tt.arguments); !maps.Equal(out.About, tt.want) {
				t.Errorf("%s is about %v, want %v", tt.operation, out.About, tt.want)
			}
		}
	})
}

// TestPlanTakesNoNameBesideAnID sends the name of another project with an id. Permit ignores it.
func TestPlanTakesNoNameBesideAnID(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b, _ := applyBench(t, &permit{now: planned{leeAt: leeWith()}})
		named := strings.Replace(aGrant("project", "read", projectOne, ""), "{",
			`{"project_name": "Sandbox", `, 1)
		for _, operation := range []string{giveAccess, takeAccess} {
			text, failed := b.call(toolPlan, inOrg(operation, toLee(named)))
			if !failed || !strings.HasPrefix(text, "The arguments do not fit") {
				t.Errorf("%s: %s", operation, text)
			}
		}
	})
}

func TestPlanRefusesAccess(t *testing.T) {
	t.Parallel()
	read := aGrant("project", "read", projectOne, "")
	const lee = `"email": "lee@example.com"`
	many := make([]string, maxItems+1)
	for i := range many {
		many[i] = aGrant("project", "read", fmt.Sprintf("10200000-0000-4000-8000-%012d", i), "")
	}
	for name, tt := range map[string]struct {
		operation, arguments string
		want                 inputError
	}{
		"an object twice, in two forms": {
			giveAccess, toLee(read, asPermit(read)), errSameItem,
		},
		"a type without its id": {
			giveAccess, toLee(aGrant("env", "read", projectOne, "")), errObjectID,
		},
		"an object twice": {
			giveAccess, toLee(read, aGrant("project", "admin", projectOne, "")), errSameItem,
		},
		"no such member": {
			giveAccess, strings.Replace(toLee(read), staffID, projectTwo, 1), errGone,
		},
		"an address of a member": {
			giveAccess, `{"body": {` + lee + `, "permissions": [` + read + `]}}`, errNotNew,
		},
		"an id and an address": {
			giveAccess, strings.Replace(toLee(read), `"id"`, lee+`, "id"`, 1), errOneName,
		},
		"an id and no address": {
			giveAccess, strings.Replace(toLee(read), `"id"`, `"email": null, "id"`, 1), errOneName,
		},
		"neither": {giveAccess, `{"body": {"permissions": [` + read + `]}}`, errOneName},
		"an address with a name": {
			giveAccess, `{"body": {"email": "Lee <lee@example.com>", "permissions": [` +
				read + `]}}`,
			errNewAddress,
		},
		"an address after a space": {
			giveAccess, `{"body": {"email": " lee@example.com", "permissions": [` + read + `]}}`,
			errNewAddress,
		},
		"an address with other letters": {
			giveAccess, `{"body": {"email": "lee@ÉXAMPLE.com", "permissions": [` + read + `]}}`,
			errNewAddress,
		},
		"the caller, as a member to change": {
			giveAccess, strings.Replace(toLee(read), staffID, "me", 1), errMe,
		},
		"the caller, as a member to remove": {removeMember, `{"member_id": "me"}`, errMe},
		"an address of null": {
			giveAccess, `{"body": {"email": null, "permissions": [` + read + `]}}`, errOneName,
		},
		"a project by its key": {
			addProject, `{"policy_guard_scope_id": "guard", "body": {"project_id": "shop"}}`,
			errObjectID,
		},
		"a project that is not there": {
			takeAccess, toLee(aGrant("project", "read", staffID, "")), errNoPlace,
		},
		"a project that has the id as its key": {
			giveAccess, toLee(aGrant("project", "read", roleID, "")), errNoPlace,
		},
		"an environment in another project": {
			giveAccess, toLee(aGrant("env", "read", projectOne, envOne)), errNoPlace,
		},
		"an environment without its project": {
			giveAccess, toLee(aGrant("env", "read", "", envOne)), errNoPlace,
		},
		"another organization": {
			giveAccess, toLee(strings.Replace(read, orgA, projectTwo, 1)), errOtherOrganization,
		},
		"no access to give": {
			giveAccess, `{"body": {"email": "noa@example.com", "permissions": []}}`, errNoAccess,
		},
		"more than a call takes": {giveAccess, toLee(many...), errManyItems},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				now := withPlaces(planned{
					leeAt: leeWith(read), "/v2/members/lee@example.com": leeWith(read),
					guardAt: `{"id": "` + projectTwo + `", "key": "guard"}`,
				})
				now["/v2/projects/"+roleID] = now["/v2/projects/"+projectTwo]
				b, _ := applyBench(t, &permit{now: now})
				text, failed := b.call(toolPlan, inOrg(tt.operation, tt.arguments))
				if !failed || text != string(tt.want) {
					t.Errorf("the answer is %q, want %q", text, tt.want)
				}
			})
		})
	}
}

// TestPlanOfAccessNeedsAnswersToCompare has a member whose access Permit describes in a way that
// nobody knows, so that a plan could leave some of it out.
func TestPlanOfAccessNeedsAnswersToCompare(t *testing.T) {
	t.Parallel()
	read := aGrant("project", "read", projectOne, "")
	for name, grant := range map[string]string{
		"another type":  aGrant("team", "read", projectOne, ""),
		"no id":         aGrant("project", "read", "", ""),
		"the same once": read + "," + read,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				b, _ := applyBench(t, &permit{now: withPlaces(planned{leeAt: leeWith(grant)})})
				b.call(toolPlan, inOrg(takeAccess, toLee(read)))
				if got := b.lastRecord()["outcome"]; got != string(audit.Unavailable) {
					t.Errorf("the outcome is %v", got)
				}
				// After a write it says that it could not read what is there.
				p := &permit{
					now:  withPlaces(planned{leeAt: leeWith(read)}),
					then: planned{leeAt: leeWith(grant)},
				}
				b, _ = applyBench(t, p)
				in := inOrg(takeAccess, toLee(read))
				in["plan_id"] = b.planInOrg(takeAccess, toLee(read)).PlanID
				if text, failed := b.call("apply_admin_change", in); failed ||
					!strings.Contains(text, noteNotReadBack) {
					t.Errorf("the result is %s", text)
				}
			})
		})
	}
}

// TestApplyTakesTheLastAccess has a member without any access left, whom Permit then no longer
// finds in the organization.
func TestApplyTakesTheLastAccess(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		read := aGrant("project", "read", projectOne, "")
		p := &permit{now: withPlaces(planned{leeAt: leeWith(read)}), then: planned{}}
		b, _ := applyBench(t, p)
		in := inOrg(takeAccess, toLee(read))
		in["plan_id"] = b.planInOrg(takeAccess, toLee(read)).PlanID
		text, failed := b.call("apply_admin_change", in)
		var out applyOutput
		if err := json.Unmarshal([]byte(text), &out); err != nil || failed {
			t.Fatalf("the result is %s", text)
		}
		if len(out.Changes) != 1 || out.NotConfirmed != nil || out.Note != noteLater {
			t.Errorf("the result is %+v", out)
		}
	})
}

// TestPlanOfARuleIsBoundToTheOthers adds another rule after the plan for one. Permit applies all of
// them again, so the person has to see that one too.
func TestPlanOfARuleIsBoundToTheOthers(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const (
			rules = guardAt + "/rules?per_page=100"
			other = `{"id": "` + roleID + `", "resource_key": "document", "role_key": "admin", ` +
				`"action_key": "delete", "is_allowed": false}`
			arguments = `{"policy_guard_scope_id": "guard", "body": {"resource_key": "document", ` +
				`"role_key": "viewer", "action_key": "read", "is_allowed": true}}`
		)
		p := &permit{now: planned{
			guardAt: asPermit(`{"id": "` + guardID + `", "key": "guard"}`),
			rules:   `[]`, guardAt + "/rules?page=1&per_page=100": `[]`,
		}}
		b, _ := applyBench(t, p)
		in := inOrg(createRule, arguments)
		in["plan_id"] = b.planInOrg(createRule, arguments).PlanID
		p.change(rules, "["+other+"]")
		if text, failed := b.call("apply_admin_change", in); !failed ||
			text != string(errPlanOutdated) {
			t.Errorf("the result is %s", text)
		}
		out := b.planInOrg(createRule, arguments)
		last := out.GoesAlong[len(out.GoesAlong)-1]
		if last.What != whatRules || len(last.Items) != 1 {
			t.Errorf("the plan has %+v", out.GoesAlong)
		}
	})
}

// TestPlanOfARuleWithBothSets has a rule for some users and some resources. Only one that denies
// the action can be planned.
func TestPlanOfARuleWithBothSets(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b, _ := applyBench(t, &permit{now: planned{
			guardAt:                   asPermit(`{"id": "` + guardID + `", "key": "guard"}`),
			rulesAt + "?per_page=100": `[]`, rulesAt + "?page=1&per_page=100": `[]`,
		}})
		const sets = `"user_set": ` + inTheUS + `, "resource_set": ` + inTheEU
		for allowed, want := range map[string]string{"true": string(errBothSets), "false": ""} {
			arguments := `{"policy_guard_scope_id": "guard", "body": {"is_allowed": ` + allowed +
				`, "resource_key": "document", "action_key": "read", ` + sets + `}}`
			text, failed := b.call(toolPlan, inOrg(createRule, arguments))
			if failed != (want != "") || failed && text != want {
				t.Errorf("the plan with is_allowed %s is %q, want %q", allowed, text, want)
			}
		}
	})
}

// TestPlanChecksTheRule has rules that name something by what is no key, ones that are not about
// either a role or a user set, and ones that can be planned.
func TestPlanChecksTheRule(t *testing.T) {
	t.Parallel()
	const (
		oddUsers = `, "user_set": {"key": "us", "attribute": "user.country",` +
			` "operator": "equals", "value": "us"}`
		oddKey = `, "resource_set": {"key": "the eu", "attribute": "country",` +
			` "operator": "equals", "value": "eu"}`
		inAText = `, "user_set": {"key": "us", "attribute": "country",` +
			` "operator": "in", "value": "us"}`
		viewers, inEU = `, "role_key": "viewer"`, `, "resource_set": ` + inTheEU
		inUS          = `, "user_set": ` + inTheUS
	)
	for name, tt := range map[string]struct {
		allowed, names, more string
		want                 error
	}{
		"an attribute with a prefix":    {"true", ofDocuments, oddUsers, errNoKey},
		"one of a rule that denies":     {"false", ofDocuments, oddUsers, errNoKey},
		"a set with a space in its key": {"true", ofDocuments, viewers + oddKey, errNoKey},
		"a role on a resource":          {"true", ofDocuments, `, "role_key": "a:b"`, errNoKey},
		"an empty role":                 {"true", ofDocuments, `, "role_key": ""`, errNoKey},
		"a resource with an instance":   {"true", anOddResource, viewers, errNoKey},
		"an action of a resource":       {"true", anOddAction, viewers, errNoKey},
		"users in a text":               {"true", ofDocuments, inAText, errNoText},
		"one good set of two":           {"false", ofDocuments, inAText + inEU, errNoText},
		"a rule for nobody":             {"true", ofDocuments, "", errOneOfTwo},
		"a role of null":                {"true", ofDocuments, `, "role_key": null`, errOneOfTwo},
		"resources for nobody":          {"true", ofDocuments, inEU, errOneOfTwo},
		"resources denied to nobody":    {"false", ofDocuments, inEU, errOneOfTwo},
		"a role and users":              {"true", ofDocuments, viewers + inUS, errOneOfTwo},
		"denied to a role and users":    {"false", ofDocuments, viewers + inUS, errOneOfTwo},
		"a role":                        {"true", ofDocuments, `, "role_key": "a-Z_0"`, nil},
		"users":                         {"true", ofDocuments, inUS, nil},
		"resources for a role":          {"true", ofDocuments, viewers + inEU, nil},
		"resources denied to a role":    {"false", ofDocuments, viewers + inEU, nil},
		"resources denied to users":     {"false", ofDocuments, inUS + inEU, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				guard := asPermit(`{"id": "` + guardID + `", "key": "guard"}`)
				b, _ := applyBench(t, &permit{now: planned{
					guardAt:                          guard,
					rulesAt + "?per_page=100":        `[]`,
					rulesAt + "?page=1&per_page=100": `[]`,
				}})
				text, failed := b.call(toolPlan, inOrg(createRule,
					`{"policy_guard_scope_id": "guard", "body": {"is_allowed": `+tt.allowed+
						", "+tt.names+tt.more+`}}`))
				if failed != (tt.want != nil) || failed && text != tt.want.Error() {
					t.Errorf("the plan is %q, want %v", text, tt.want)
				}
			})
		})
	}
}

// TestPlanChecksTheConditionOfASet has every operator that Permit knows, and some that it does not,
// with a value that is a text. Permit makes no policy from the conditions that are refused here.
func TestPlanChecksTheConditionOfASet(t *testing.T) {
	t.Parallel()
	const day, second = "2026-01-31", "2026-01-31T10:00:00Z"
	for name, tt := range map[string]struct {
		operators, values []string
		want              error
	}{
		"for texts": {
			[]string{"equals", "not-equals", "contains", "array_contains"},
			[]string{"a", "18", ""},
			nil,
		},
		"an order of dates": {
			[]string{"less-than", "less-than-equals", "greater-than", "greater-than-equals"},
			[]string{day, second},
			nil,
		},
		"an order of others": {
			[]string{"less-than", "less-than-equals", "greater-than", "greater-than-equals"},
			[]string{"18", "b", "", "after " + day},
			errNoText,
		},
		"an order of a date in other digits": {
			[]string{"less-than", "less-than-equals", "greater-than", "greater-than-equals"},
			[]string{"٢٠٢٦-٠١-٣١", "２０２６-０１-３１"},
			errNoText,
		},
		"a pattern": {[]string{"match"}, []string{"a*", "a", day}, errNoText},
		"for lists, numbers and objects": {
			[]string{
				"in", "between", "array_subset", "array_superset", "array_intersect",
				"array_len_equals", "array_len_less_than", "array_len_greater_than",
				"object_match", "all_match", "any_match",
			},
			[]string{"a", "18", day},
			errNoText,
		},
		"none at Permit": {[]string{"is", "Equals", "equals ", ""}, []string{"a", day}, errNoText},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, operator := range tt.operators {
				for _, value := range tt.values {
					set := map[string]any{
						"key": "some", "attribute": "level", "operator": operator, "value": value,
					}
					for _, rule := range []map[string]any{
						{"user_set": set, "is_allowed": true},
						{"user_set": set, "is_allowed": false},
						{"role_key": "viewer", "resource_set": set, "is_allowed": true},
					} {
						rule["resource_key"], rule["action_key"] = "document", "read"
						if err := refusedRule(rule); !errors.Is(err, tt.want) {
							t.Errorf("%v: got %v, want %v", rule, err, tt.want)
						}
					}
				}
			}
		})
	}
}

// TestAnAddressIsOnlyInTheResult plans and applies changes that name a person by the address, and
// has Permit refuse one. The address is personal data.
func TestAnAddressIsOnlyInTheResult(t *testing.T) {
	t.Parallel()
	const address = "lee@example.com"
	read := aGrant("project", "read", projectOne, "")
	at := "/v2/members/" + address
	for name, tt := range map[string]struct {
		operation, arguments string
		now, then            planned
		write                http.HandlerFunc
		outcome              audit.Outcome
	}{
		"an invite": {
			operation: giveAccess,
			arguments: `{"body": {"email": "` + address + `", "permissions": [` + read + `]}}`,
			now:       withPlaces(planned{}), then: planned{at: leeWith(read)}, outcome: audit.OK,
		},
		"a removal": {
			operation: removeMember, arguments: `{"member_id": "` + address + `"}`,
			now: planned{at: leeWith(read)}, then: planned{}, outcome: audit.OK,
		},
		"a removal that Permit refuses": {
			operation: removeMember, arguments: `{"member_id": "` + address + `"}`,
			now: planned{at: leeWith(read)}, write: answering(409, `{"detail": "`+address+`"}`),
			outcome: audit.InvalidInput,
		},
		"a removal that cannot be read back": {
			operation: removeMember, arguments: `{"member_id": "` + address + `"}`,
			now: planned{at: leeWith(read)}, then: planned{at: "500"}, outcome: audit.OK,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				p := &permit{now: tt.now, then: tt.then, write: tt.write}
				b, _ := applyBench(t, p)
				in := inOrg(tt.operation, tt.arguments)
				in["plan_id"] = b.planInOrg(tt.operation, tt.arguments).PlanID
				b.call("apply_admin_change", in)
				if got := b.lastRecord()["outcome"]; got != string(tt.outcome) {
					t.Errorf("the outcome is %v, want %s", got, tt.outcome)
				}
				if _, writes := p.sent(); len(writes) != 1 {
					t.Errorf("it wrote %q", writes)
				}
				// The log has the audit records too.
				if logs := b.logs.String(); logs == "" || strings.Contains(logs, address) ||
					strings.Contains(logs, "lee%40") {
					t.Errorf("the log is %s", logs)
				}
			})
		})
	}
}

const (
	rulesAt = guardAt + "/rules"
	// ofViewers is a rule about viewers who read documents, in a body and in an answer.
	ofViewers     = `"resource_key": "document", "action_key": "read", "role_key": "viewer"`
	ofDocuments   = `"resource_key": "document", "action_key": "read"`
	anOddResource = `"resource_key": "document:1", "action_key": "read"`
	anOddAction   = `"resource_key": "document", "action_key": "document:read"`

	inTheUS = `{"key": "us", "attribute": "country", "operator": "equals", "value": "us"}`
	inTheEU = `{"key": "eu", "attribute": "country", "operator": "equals", "value": "eu"}`
)

// aRule is a policy guard rule in an answer. fields come after those of every rule.
func aRule(id, fields string) string {
	return `{"id": "` + id + `", "is_allowed": true, ` + fields + `}`
}

// TestPlanFindsTheRule has the rules of Permit about what the body names.
func TestPlanFindsTheRule(t *testing.T) {
	t.Parallel()
	plain := aRule("plain", ofViewers+`, "resource_set": null`)
	withUS := aRule("us", ofViewers+`, "resource_set": `+inTheUS)
	withEU := aRule("eu", ofViewers+`, "resource_set": `+inTheEU)
	ofUsers := aRule("users", ofDocuments+`, "user_set": `+inTheUS)
	other := aRule("other", `"resource_key": "folder", "action_key": "read", "role_key": "viewer"`)
	for name, tt := range map[string]struct {
		rules []string
		body  string
		// id is that of the rule that is found, and want the text when there is no plan.
		id   string
		want inputError
	}{
		"one of several": {rules: []string{other, plain, ofUsers}, body: ofViewers, id: "plain"},
		"by its set": {
			rules: []string{plain, withUS, withEU},
			body:  ofViewers + `, "resource_set": ` + inTheEU, id: "eu",
		},
		"one with a set that the body does not name": {
			rules: []string{withUS}, body: ofViewers, id: "us",
		},
		"without a role": {
			rules: []string{plain, ofUsers},
			body:  ofDocuments + `, "user_set": ` + inTheUS, id: "users",
		},
		"with a role of null": {
			rules: []string{plain, ofUsers}, body: ofDocuments + `, "role_key": null`, id: "users",
		},
		"on another page": {
			rules: append(manyRules(maxPageSize), plain), body: ofViewers, id: "plain",
		},
		"several": {rules: []string{plain, withUS}, body: ofViewers, want: errManyMatch},
		"none":    {rules: []string{other}, body: ofViewers, want: errGone},
		"on a page too far": {
			rules: append(manyRules(maxPages*maxPageSize), plain), body: ofViewers,
			want: errLongList,
		},
		"no such scope": {body: ofViewers, want: errGone},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				now := planned{"/v2/policy_guards/scopes": `[]`}
				if tt.rules != nil {
					number := 0
					for page := range slices.Chunk(tt.rules, maxPageSize) {
						number++
						now[pageAt(number)] = "[" + strings.Join(page, ",") + "]"
						if number == 1 {
							now[rulesAt+"?per_page=100"] = now[pageAt(1)]
						}
					}
				}
				b, _ := applyBench(t, &permit{now: now})
				at := `{"policy_guard_scope_id": "guard", "body": {`
				text, failed := b.call(toolPlan, inOrg(deleteRule, at+tt.body+"}}"))
				if tt.want != "" {
					if !failed || text != string(tt.want) {
						t.Errorf("the answer is %q, want %q", text, tt.want)
					}
				} else if !strings.Contains(text, `{"before":"`+tt.id+`","path":"id"}`) {
					t.Errorf("the plan is %s, want one of %s", text, tt.id)
				}

				// Permit creates no rule where it finds one in the same way.
				create := inOrg(createRule, at+`"is_allowed": false, `+tt.body+"}}")
				text, failed = b.call(toolPlan, create)
				want := tt.want
				switch {
				case name == "with a role of null":
					want = errOneOfTwo
				case tt.id != "":
					want = errExists
				case name == "none":
					want = ""
				}
				if failed != (want != "") || failed && text != string(want) {
					t.Errorf("the plan to create it is %q, want %q", text, want)
				}
			})
		})
	}
}

// pageAt is where a plan reads a page of the rules.
func pageAt(number int) string {
	return rulesAt + "?page=" + strconv.Itoa(number) + "&per_page=100"
}

// manyRules returns n rules about other resources.
func manyRules(n int) []string {
	rules := make([]string, n)
	for i := range rules {
		rules[i] = aRule("rule-"+strconv.Itoa(i),
			`"resource_key": "folder", "action_key": "read", "role_key": "viewer"`)
	}
	return rules
}
