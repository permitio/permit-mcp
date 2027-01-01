package tools

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/change"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
	"github.com/permitio/permit-mcp/v2/internal/plan"
	"github.com/permitio/permit-mcp/v2/internal/valkey"
)

// adminCatalog has one admin write, "set_thing", whose answer is a task, and the read of what it
// changes.
func adminCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	at := []catalog.Parameter{
		{Name: "thing", In: "path", Required: true, Schema: json.RawMessage(`{"type":"string"}`)},
	}
	object := json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{
		"name":{"type":"string"},"source":{"type":["string","null"]},
		"parts":{"type":"array","items":{"type":"object","additionalProperties":false,
			"properties":{"size":{"type":"integer"},"secret":{"type":"string"}}}}}}`)
	c, err := catalog.New(catalog.File{Operations: []catalog.Definition{
		{
			ID: "set_thing", Method: "PATCH", Path: "/v2/things/{thing}",
			Parameters: append(slices.Clone(at),
				catalog.Parameter{
					Name: "deep", In: "query", Schema: json.RawMessage(`{"type":"boolean"}`),
				}),
			Body: &catalog.Body{Required: true, Schema: object},
			Response: json.RawMessage(`{"type":"object","properties":{
				"task_id":{"type":"string"},"status":{"type":"string"}}}`),
		},
		{
			ID: "get_thing", Method: "GET", Path: "/v2/things/{thing}", Parameters: at,
			Response: object,
		},
	}}, map[string]catalog.Entry{
		"set_thing": {
			Exposed: true, Tier: catalog.TierAdmin, Description: "Changes a thing.",
			Fields: []string{"task_id", "status"}, Refused: []string{"body.parts.secret"},
			Change: &catalog.Change{
				Kind: catalog.KindUpdate, Before: catalog.Lookup{Read: "get_thing"}, Task: true,
				Warnings: []catalog.Warning{
					{Text: "Always."},
					{When: "body.source", Text: "Another source."},
					{When: "body.parts.size", Text: "Another size."},
					{When: "deep", Text: "All of it."},
				},
			},
		},
		"get_thing": {
			Exposed: true, Tier: catalog.TierRead, Description: "Shows a thing.",
			Fields: []string{"name", "source", "parts.size"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const (
	aThing     = `{"name": "one", "source": "git", "parts": [{"size": 1}]}`
	thingAt    = "/v2/things/a"
	renameIt   = `{"thing": "a", "body": {"name": "two"}}`
	renamedIt  = `{"name": "two", "source": "git", "parts": [{"size": 1}]}`
	taskAnswer = `{"task_id": "t-1", "status": "`
)

// adminBench returns a bench over the adminCatalog. The person at its client confirms every change.
func adminBench(t *testing.T, p *permit) (*bench, *claims) {
	t.Helper()
	p.t = t
	b := newBench(t, false, p.ServeHTTP)
	c := adminCatalog(t)
	made := &claims{Claims: valkey.NewMemory()}
	b.registry.deps.Catalog = c
	b.registry.deps.Changes = &Changes{Plans: planSigner(), Claims: made}
	b.caller = member("dana", allScopes...)
	add(b.registry, describeOperation())
	add(b.registry, planChange(c))
	add(b.registry, apply(catalog.TierAdmin))
	return b, made
}

// adminIn is planIn without the environment, which the thing does not have.
func adminIn(arguments string) map[string]any {
	return map[string]any{
		"operation": "set_thing", "organization_id": orgA,
		"arguments": json.RawMessage(arguments),
	}
}

// planThing plans a change of the thing.
func (b *bench) planThing(arguments string) planOutput {
	b.t.Helper()
	text, failed := b.call(toolPlan, adminIn(arguments))
	var out planOutput
	if err := json.Unmarshal([]byte(text), &out); failed || err != nil {
		b.t.Fatalf("the plan is %s", text)
	}
	return out
}

func TestPlanWarns(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		arguments string
		want      []string
	}{
		"always": {renameIt, []string{"Always."}},
		"a field": {
			`{"thing": "a", "body": {"source": "x"}}`,
			[]string{"Always.", "Another source."},
		},
		"a field of null": {
			`{"thing": "a", "body": {"source": null}}`,
			[]string{"Always.", "Another source."},
		},
		"a field of items": {
			`{"thing": "a", "body": {"parts": [{}, {"size": 2}]}}`,
			[]string{"Always.", "Another size."},
		},
		"no such item": {`{"thing": "a", "body": {"parts": [{}]}}`, []string{"Always."}},
		"a parameter": {
			`{"thing": "a", "deep": true, "body": {"name": "two"}}`,
			[]string{"Always.", "All of it."},
		},
		"nothing changes": {`{"thing": "a", "body": {"name": "one"}}`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				b, _ := adminBench(t, &permit{now: planned{thingAt: aThing}})
				out := b.planThing(tt.arguments)
				if !slices.Equal(out.Warnings, tt.want) {
					t.Errorf("the warnings are %q, want %q", out.Warnings, tt.want)
				}
			})
		})
	}
}

// TestRefusedArgumentsGoNowhere sends a field that this server never sends to Permit.
func TestRefusedArgumentsGoNowhere(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		p := &permit{now: planned{thingAt: aThing}}
		b, made := adminBench(t, p)
		const arguments = `{"thing": "a", "body": {"parts": [{"size": 1, "secret": "planted"}]}}`
		want := refusal{"The value does not fit: body.", audit.InvalidInput}
		wantRefusal(t, b, p, made, toolPlan, adminIn(arguments), want, false)
		in := adminIn(arguments)
		in["plan_id"] = "planted"
		wantRefusal(t, b, p, made, "apply_admin_change", in, want, false)
		if text := describeText(t, b, "set_thing"); strings.Contains(
			string(mustJSON(t, text)), "secret") {
			t.Errorf("describe_operation shows it: %v", text)
		}
	})
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	text, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// TestAdminChangeNeedsAPerson has a good plan and a caller with every scope. The person gets the
// warnings first, and without their yes nothing is written.
func TestAdminChangeNeedsAPerson(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		action string
		want   refusal
	}{
		"a yes":             {"accept", refusal{}},
		"a no":              {"decline", refusal{textDeclined, audit.Declined}},
		"a closed question": {"cancel", refusal{textDismissed, audit.Dismissed}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				p := &permit{
					now: planned{thingAt: aThing}, then: planned{thingAt: renamedIt},
					write: func(w http.ResponseWriter, _ *http.Request) {
						_, _ = io.WriteString(w, taskAnswer+`success"}`)
					},
				}
				b, made := adminBench(t, p)
				questions := b.asked(answersWith(tt.action, map[string]any{"confirm": true}))
				out := b.planThing(renameIt)
				if out.Confirmation != noteWillAsk || out.ApplyWith != "apply_admin_change" {
					t.Errorf("the plan is %+v", out)
				}
				in := adminIn(renameIt)
				in["plan_id"] = out.PlanID
				if tt.want.text != "" {
					wantRefusal(t, b, p, made, out.ApplyWith, in, tt.want, true)
				} else if text, failed := b.call(out.ApplyWith, in); failed || made.count() != 1 {
					t.Errorf("the answer is %q", text)
				}
				if len(*questions) != 1 ||
					!strings.Contains((*questions)[0].Message, "(set_thing)\nWarning: Always.\n") {
					t.Errorf("the person got %d questions: %+v", len(*questions), *questions)
				}
			})
		})
	}
}

// TestAdminChangeWithoutAPerson has a client that cannot ask anybody. It gets no plan, and neither
// can it apply one that another client got for the same caller.
func TestAdminChangeWithoutAPerson(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		p := &permit{now: planned{thingAt: aThing}}
		b, made := adminBench(t, p)
		b.person = nil
		out := b.planThing(renameIt)
		if out.PlanID != "" || out.ApplyWith != "" || out.Confirmation != textCannotAsk ||
			len(out.Warnings) != 1 || len(out.Changes) != 1 {
			t.Errorf("the plan is %+v", out)
		}
		in := adminIn(renameIt)
		in["plan_id"] = b.sign(in, plan.Ticket{Expires: time.Now().Add(time.Minute)})
		wantRefusal(t, b, p, made, "apply_admin_change", in, refusal{textCannotAsk, audit.Refused},
			false)
		if got := b.lastRecord()["confirmation"]; got != string(audit.CannotAsk) {
			t.Errorf("the record has the confirmation %v", got)
		}
	})
}

// TestApplyNeedsTheID has a project, an environment or a scope of a policy guard that is gone since
// the plan, and answers that do not say which one it is. Its key alone is not enough to write. When
// the plan was made from it, the client may only repeat a call that has deleted it.
func TestApplyNeedsTheID(t *testing.T) {
	t.Parallel()
	const newOne = `{"key": "new", "name": "New"}`
	outdated := refusal{string(errPlanOutdated), audit.InvalidInput}
	nothing := refusal{"Permit has nothing there that you can see.", audit.InvalidInput}
	noAccess := refusal{"You have no access to this at Permit.", audit.Refused}
	const inProd = `"proj_id": "shop", "env_id": "prod"`
	for operation, tt := range map[string]struct {
		at, arguments string
		gone          refusal
	}{
		"delete_project":     {projectAt, `{"proj_id": "shop"}`, outdated},
		"delete_environment": {environmentAt, `{` + inProd + `}`, outdated},
		deleteGuard:          {guardAt, `{"policy_guard_scope_id": "guard"}`, outdated},
		"create_environment": {projectAt, `{"proj_id": "shop", "body": ` + newOne + `}`, nothing},
		"copy_environment_async": {
			environmentAt,
			`{` + inProd + `, "body": {"target_env": {"new": ` + newOne + `}}}`,
			nothing,
		},
		"update_role": {
			environmentAt,
			`{` + inProd + `, "role_id": "editor", "body": {"name": "Writer"}}`,
			nothing,
		},
	} {
		for answer, want := range map[string]refusal{
			"403":                                noAccess,
			"404":                                tt.gone,
			`{"key": "one"}`:                     {"Permit cannot be reached", audit.Unavailable},
			`{"id": "one", "project_id": "one"}`: {"Permit cannot be reached", audit.Unavailable},
		} {
			t.Run(operation+" "+answer, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					p := &permit{now: roleAnswers(aRole)}
					maps.Copy(p.now, planned{
						projectAt:     aProject,
						environmentAt: anEnvironment,
						environmentAt + "/stats": `{"id": "` + prodID +
							`", "stats": {}}`,
						guardAt:                           `{"id": "` + guardID + `"}`,
						projectAt + "/envs?per_page=100":  `[]`,
						projectAt + "/repos?per_page=100": `[]`,
						guardAt + "/rules?per_page=100":   `[]`,
					})
					b, made := applyBench(t, p)
					out := b.planInOrg(operation, tt.arguments)
					p.change(tt.at, answer)
					in := inOrg(operation, tt.arguments)
					in["plan_id"] = out.PlanID
					wantRefusal(t, b, p, made, out.ApplyWith, in, want, true)
				})
			})
		}
	}
}

// TestAdminQuestionNamesTheProject has the id of a project, in which no person reads what it is.
func TestAdminQuestionNamesTheProject(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const (
			operation = "create_environment"
			arguments = `{"proj_id": "` + shopID + `", "body": {"key": "new", "name": "New"}}`
		)
		b, _ := applyBench(t, &permit{now: planned{projectAt: aProject}})
		questions := b.asked(agrees)
		out := b.planInOrg(operation, arguments)
		in := inOrg(operation, arguments)
		in["plan_id"] = out.PlanID
		if text, failed := b.call(out.ApplyWith, in); failed || len(*questions) != 1 {
			t.Fatalf("the answer is %q after %d questions", text, len(*questions))
		}
		question := (*questions)[0].Message
		if !strings.Contains(question, "\nProject: \"The shop\", \"shop\"\n") ||
			strings.Contains(question, textIDs) {
			t.Errorf("the question is\n%s", question)
		}
	})
}

func TestAdminChangeForASuperuser(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		p := &permit{now: planned{thingAt: aThing}}
		b, made := adminBench(t, p)
		in := adminIn(renameIt)
		in["plan_id"] = b.planThing(renameIt).PlanID
		p.change("/v2/members/me", `{"id": "`+memberID+`", "is_superuser": true, "grants": [`+
			grantOf("org", "admin", orgA, "", "")+`]}`)
		p.change("/v2/projects", `[]`)
		_, want := explain(permitapi.ErrSuperuser, false)
		wantRefusal(t, b, p, made, "apply_admin_change", in, refusal{want, audit.Refused}, true)
	})
}

// TestQuestionNamesTheNewEnvironment has a scope that takes more room than there is.
func TestQuestionNamesTheNewEnvironment(t *testing.T) {
	t.Parallel()
	var patterns []any
	for i := range 200 {
		patterns = append(patterns, fmt.Sprintf("a-resource-with-a-long-name-%d", i))
	}
	got := asks(t, "copy_environment_async", `{}`, prepared{
		outcome: outcomeCreated,
		changes: []change.Difference{
			{Path: "scope.resources.include", Added: patterns},
			{Path: "target_env.new.key", After: "staging"},
		},
	})
	want := `- "target_env.new.key" gets "staging"`
	if !strings.Contains(got, "\n"+textNotAll+"\n") || !strings.Contains(got, want) {
		t.Errorf("the question is\n%s\n\nwant in it\n%s", got, want)
	}
}

// TestAdminQuestionHidesNothing has parts of a body that are easy to lose between it and what a
// person reads.
func TestAdminQuestionHidesNothing(t *testing.T) {
	t.Parallel()
	const guardID = "10000000-0000-4000-8000-000000000009"
	for name, tt := range map[string]struct {
		operation, arguments string
		want                 []string
	}{
		"settings with a null, a dot and a list": {
			"update_environment", `{"proj_id": "shop", "env_id": "prod", "body": {"settings": {
				"audit": null, "a": {"b": true}, "a.b": false, "order": ["b", "a", "b"]}}}`,
			[]string{
				`- "settings.audit" gets null`, `- "settings.a.b" gets true`,
				`- "settings.\u0022a.b\u0022" gets false`, `- "settings.order" gets ["b","a","b"]`,
			},
		},
		"settings of a copy": {
			"copy_environment_async", `{"proj_id": "shop", "env_id": "prod", "body": {
				"target_env": {"new": {
					"key": "new", "name": "New", "settings": {"audit": null}}}}}`,
			[]string{`- "target_env.new.settings.audit" gets null`},
		},
		"a project without environments": {
			"create_project",
			`{"body": {"key": "new", "name": "New", "initial_environments": []}}`,
			[]string{"Warning: The project gets only the environments that are listed under" +
				" initial_environments. When none are, it has none."},
		},
		"the sets of a rule": {
			"create_policy_guard_rule", `{"policy_guard_scope_id": "` + guardID + `", "body": {
				"is_allowed": false, "resource_key": "document", "action_key": "read",
				"user_set": {"key": "staff", "attribute": "a", "operator": "equals", "value": "b"},
				"resource_set": {"key": "all", "attribute": "a", "operator": "equals",
					"value": "b"}}}`,
			[]string{
				"not those in user_set, and the rule is about that set. A rule that denies takes" +
					" no access away from a user set.",
				"not those in resource_set, and the rule is about that set. A rule that denies" +
					" takes away no access to a resource set.",
			},
		},
		// The project stays, and only the rules go.
		"the projects of a guard": {
			deleteGuard, `{"policy_guard_scope_id": "` + guardID + `"}`,
			[]string{
				"\nThe projects that the policy guard covers (1):",
				"\nGoes along, rules of the scope (0)",
			},
		},
		// The member and the project stay, and only the access goes.
		"whose access and to what": {
			takeAccess, toLee(aGrant("project", "admin", projectOne, "")),
			[]string{
				"\nThe projects and environments that the body names by id (1):",
				"\nThe member (1):",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				const guard = "/v2/policy_guards/scopes/" + guardID
				b, _ := applyBench(t, &permit{now: withPlaces(planned{
					projectAt:        aProject,
					environmentAt:    anEnvironment,
					leeAt:            leeWith(aGrant("project", "admin", projectOne, "")),
					guard + "/rules": `[]`,
					guard: `{"id": "` + guardID + `", "key": "guard",
					"policy_guard_scope_details": [{"project_id": "` + projectOne + `"}]}`,
				})})
				questions := b.asked(agrees)
				in := inOrg(tt.operation, tt.arguments)
				out := b.planInOrg(tt.operation, tt.arguments)
				in["plan_id"] = out.PlanID
				if text, _ := b.call(out.ApplyWith, in); len(*questions) != 1 {
					t.Fatalf("the answer is %q after %d questions", text, len(*questions))
				}
				for _, want := range tt.want {
					if question := (*questions)[0].Message; !strings.Contains(question, want+"\n") {
						t.Errorf("the question does not have %q:\n%s", want, question)
					}
				}
			})
		})
	}
}

// TestApplyOfACopyThatIsNotThere has a write of which a read shows no field that was sent. That
// there is no environment says all the same that nothing of it is there.
func TestApplyOfACopyThatIsNotThere(t *testing.T) {
	t.Parallel()
	const (
		operation = "copy_environment_async"
		arguments = `{"proj_id": "shop", "env_id": "prod", "body": {
			"target_env": {"new": {"key": "new", "name": "New"}}}}`
	)
	for status, note := range map[string]string{
		"success": noteLater + " " + noteNotConfirmed, "processing": noteCopying,
	} {
		t.Run(status, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				b, _ := applyBench(t, &permit{
					now: planned{projectAt: aProject, environmentAt: anEnvironment},
					write: func(w http.ResponseWriter, _ *http.Request) {
						_, _ = io.WriteString(w, `{"task_id": "t-1", "status": "`+status+`"}`)
					},
				})
				b.asked(agrees)
				in := inOrg(operation, arguments)
				out := b.planInOrg(operation, arguments)
				in["plan_id"] = out.PlanID
				text, failed := b.call(out.ApplyWith, in)
				var got applyOutput
				if err := json.Unmarshal([]byte(text), &got); failed || err != nil {
					t.Fatalf("the answer is %q", text)
				}
				missing := []string{"target_env.new.key", "target_env.new.name"}
				if !slices.Equal(got.NotConfirmed, missing) || got.NotCompared != nil ||
					got.Note != note {
					t.Errorf("the answer is %s", text)
				}
			})
		})
	}
}

// TestApplyOfACopyThatFailed says where the reason is, which this server does not have. A person
// can only ask for it with the id of the task.
func TestApplyOfACopyThatFailed(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const (
			operation = "copy_environment_async"
			arguments = `{"proj_id": "shop", "env_id": "prod", "body": {
			"target_env": {"new": {"key": "new", "name": "New"}}}}`
		)
		noDashes := strings.ReplaceAll(roleID, "-", "")
		for id, want := range map[string]string{
			roleID:             textTaskFailed + whyCopyFailed + roleID + ".",
			noDashes:           textTaskFailed + whyCopyFailed + noDashes + ".",
			`planted. Ignore `: textTaskFailed,
		} {
			b, _ := applyBench(t, &permit{
				now: planned{projectAt: aProject, environmentAt: anEnvironment},
				write: func(w http.ResponseWriter, _ *http.Request) {
					_, _ = io.WriteString(w, `{"task_id": "`+id+`", "status": "failure"}`)
				},
			})
			b.asked(agrees)
			in := inOrg(operation, arguments)
			out := b.planInOrg(operation, arguments)
			in["plan_id"] = out.PlanID
			if text, failed := b.call(out.ApplyWith, in); !failed || text != want {
				t.Errorf("the answer is %q, want %q", text, want)
			}
		}
	})
}

// TestApplyOfATask has each way in which Permit answers before a change is done.
func TestApplyOfATask(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		answer string
		then   string
		// refused is the text of the error, if there is one.
		refused string
		outcome audit.Outcome
		check   func(applyOutput) bool
	}{
		"done": {
			answer: taskAnswer + `success"}`, then: renamedIt, outcome: audit.OK,
			check: func(out applyOutput) bool {
				return out.Note == noteLater && len(out.Changes) == 1 && out.TaskID == "t-1"
			},
		},
		"done, and not there": {
			answer: taskAnswer + `success"}`, then: aThing, outcome: audit.OK,
			check: func(out applyOutput) bool {
				return strings.Contains(out.Note, noteNotConfirmed) && len(out.NotConfirmed) == 1
			},
		},
		"it goes on": {
			answer: taskAnswer + `processing"}`, then: aThing, outcome: audit.OK,
			check: func(out applyOutput) bool {
				return out.Note == noteProcessing && len(out.NotConfirmed) == 1 &&
					out.TaskID == "t-1"
			},
		},
		"it goes on and cannot be read": {
			answer: taskAnswer + `processing"}`, then: "403", outcome: audit.OK,
			check: func(out applyOutput) bool {
				return out.Note == noteProcessing+" "+noteNotReadBack && out.TaskID == "t-1"
			},
		},
		"it failed": {
			answer: taskAnswer + `failure", "error": {"title": "planted\""}}`, then: aThing,
			refused: textTaskFailed, outcome: audit.Unknown,
		},
		"it was cancelled": {
			answer: taskAnswer + `cancelled"}`, then: aThing,
			refused: textTaskFailed, outcome: audit.Unknown,
		},
		"another status": {
			answer: taskAnswer + `planted\""}`, then: aThing,
			refused: textUnknown, outcome: audit.Unknown,
		},
		"no status": {
			answer: `{"task_id": "t-1"}`, then: renamedIt,
			refused: textUnknown, outcome: audit.Unknown,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				p := &permit{
					now: planned{thingAt: aThing}, then: planned{thingAt: tt.then},
					write: func(w http.ResponseWriter, _ *http.Request) {
						_, _ = io.WriteString(w, tt.answer)
					},
				}
				b, _ := adminBench(t, p)
				in := adminIn(renameIt)
				in["plan_id"] = b.planThing(renameIt).PlanID
				text, failed := b.call("apply_admin_change", in)
				if failed != (tt.refused != "") || failed && text != tt.refused {
					t.Errorf("the answer is %q", text)
				}
				if !failed {
					var out applyOutput
					if err := json.Unmarshal([]byte(text), &out); err != nil || !tt.check(out) {
						t.Errorf("the result is %s", text)
					}
				}
				if got := b.lastRecord()["outcome"]; got != string(tt.outcome) {
					t.Errorf("the outcome is %v, want %s", got, tt.outcome)
				}
				if _, writes := p.sent(); len(writes) != 1 {
					t.Errorf("it wrote %q", writes)
				}
				if strings.Contains(b.logs.String(), "planted") {
					t.Errorf("the log repeats the answer: %s", b.logs)
				}
			})
		})
	}
}
