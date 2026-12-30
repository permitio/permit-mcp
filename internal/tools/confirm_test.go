package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/plan"
)

// The versions of the protocol. The server asks in the result of a call in the new one, and within
// the call in the old one.
const (
	newProtocol = "2026-07-28"
	oldProtocol = "2025-11-25"
)

var protocols = []string{newProtocol, oldProtocol}

// asked has a person who gives answer, and returns the questions that they get.
func (b *bench) asked(
	answer func(*mcp.ElicitParams) (*mcp.ElicitResult, error),
) *[]*mcp.ElicitParams {
	questions := new([]*mcp.ElicitParams)
	b.person = func(question *mcp.ElicitParams) (*mcp.ElicitResult, error) {
		*questions = append(*questions, question)
		return answer(question)
	}
	return questions
}

// outcomes returns the outcome and the confirmation of each call so far.
func (b *bench) outcomes() []string {
	b.t.Helper()
	var found []string
	for _, record := range b.records() {
		found = append(found, strings.TrimSpace(
			fmt.Sprint(record["outcome"], " ", record["confirmation"])))
	}
	return found
}

// wantNothingWritten checks that no write was sent and no plan used up.
func wantNothingWritten(t *testing.T, p *permit, made *claims) {
	t.Helper()
	if _, written := p.sent(); len(written) > 0 || made.count() > 0 {
		t.Errorf("it wrote %q and claimed %d plans", written, made.count())
	}
}

// TestApprovalOf has every tier with and without a client that can ask.
func TestApprovalOf(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		tier         catalog.Tier
		access       bool
		can, without approval
	}{
		{catalog.TierDataWrite, false, approvalNotNeeded, approvalNotNeeded},
		{catalog.TierDataWrite, true, approvalAsked, approvalMissing},
		{catalog.TierPolicyWrite, false, approvalAsked, approvalMissing},
		{catalog.TierDelete, false, approvalAsked, approvalRefused},
		{catalog.TierAdmin, false, approvalAsked, approvalRefused},
	} {
		write := catalog.Operation{
			Tier: tt.tier, Change: &catalog.Change{Access: tt.access},
		}
		if can, without := approvalOf(write, true), approvalOf(write, false); can != tt.can ||
			without != tt.without {
			t.Errorf("%s (access: %t) has %d and %d, want %d and %d",
				tt.tier, tt.access, can, without, tt.can, tt.without)
		}
	}
}

// TestApplyAsksAPerson has one question for each kind of change that matters, in both versions of
// the protocol.
func TestApplyAsksAPerson(t *testing.T) {
	t.Parallel()
	const (
		assign = `{"body": {"user": "dana", "role": "editor", "tenant": "acme"}}`
		remove = `{"role_id": "editor"}`
	)
	for _, protocol := range protocols {
		for operation, arguments := range map[string]string{
			"assign_permissions_to_role": share, "delete_role": remove, "assign_role": assign,
		} {
			t.Run(protocol+" "+operation, func(t *testing.T) {
				t.Parallel()
				p := &permit{now: roleAnswers(aRole)}
				b, made := applyBench(t, p)
				b.protocol = protocol
				questions := b.asked(func(q *mcp.ElicitParams) (*mcp.ElicitResult, error) {
					wantNothingWritten(t, p, made)
					return agrees(q)
				})
				planned := b.plan(operation, arguments)
				if planned.Confirmation != noteWillAsk || planned.PlanID == "" {
					t.Errorf("the plan is %+v", planned)
				}
				b.apply(planned, arguments)
				if _, written := p.sent(); len(written) != 1 || made.count() != 1 {
					t.Errorf("it wrote %q and claimed %d plans", written, made.count())
				}
				if len(*questions) != 1 {
					t.Fatalf("the person got %d questions", len(*questions))
				}
				checkForm(t, (*questions)[0], operation)
				want := []string{"ok", "asked asked", "ok person"}
				if protocol == oldProtocol {
					want = []string{"ok", "ok person"}
				}
				if got := b.outcomes(); !slices.Equal(got, want) {
					t.Errorf("the records are %q, want %q", got, want)
				}
			})
		}
	}
}

// TestEveryChangeFindsItsProject has a caller who names the project by its id, before each write
// that can be planned. Without its name and key, a person could not tell from the question where
// the change is made.
func TestEveryChangeFindsItsProject(t *testing.T) {
	t.Parallel()
	b, _ := applyBench(t, &permit{now: planned{
		"/v2/projects/shop": `{"id": "` + shopID + `", "organization_id": "` + orgA + `",
			"key": "shop", "name": "The shop"}`,
	}})
	session, err := b.registry.deps.API.Open(t.Context(), b.caller, orgA)
	if err != nil {
		t.Fatal(err)
	}
	for _, write := range b.registry.deps.Catalog.Operations() {
		if write.Change == nil {
			continue
		}
		arguments := map[string]any{"proj_id": shopID, "env_id": prodID}
		r := newReader(&call{registry: b.registry, caller: b.caller}, session, write, arguments)
		if _, at, err := r.pin(t.Context(), true); err != nil || at.project["key"] != "shop" {
			t.Errorf("%s: the project is %v, with the error %v", write.ID, at.project, err)
		}
	}
}

// TestTheQuestionSaysWhere has the project and the environment by their keys and by their ids, in
// which no person reads what they are.
func TestTheQuestionSaysWhere(t *testing.T) {
	t.Parallel()
	const (
		projectAt = "/v2/projects/shop"
		aProject  = `{"id": "` + shopID + `", "organization_id": "` + orgA + `",
			"key": "shop", "name": "The shop"}`
	)
	ids := strings.NewReplacer(`"shop"`, `"`+shopID+`"`, `"prod"`, `"`+prodID+`"`)
	for name, tt := range map[string]struct {
		operation, arguments string
		byID                 bool
		project              string
		// want is what the question says of the project, or nothing when nobody is asked.
		want string
		// looked is how often the project is read.
		looked int
		// unread says that the question warns of an id that nobody can read.
		unread bool
	}{
		"by their keys": {"update_role", rename, false, aProject, `"shop"`, 0, false},
		"by their ids":  {"update_role", rename, true, aProject, `"The shop", "shop"`, 1, false},
		"a project that they cannot see": {
			"update_role", rename, true, "404", `"` + shopID + `"`, 1, true,
		},
		"without a question": {"create_tenant", newTenant, true, aProject, "", 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			answers := roleAnswers(aRole)
			answers[projectAt] = tt.project
			p := &permit{now: answers}
			b, _ := applyBench(t, p)
			questions := b.asked(agrees)
			in := planIn(tt.operation, tt.arguments)
			if sent, _ := in["arguments"].(json.RawMessage); tt.byID {
				in["arguments"] = json.RawMessage(ids.Replace(string(sent)))
			}
			var planned planOutput
			text, failed := b.call(toolPlan, in)
			if err := json.Unmarshal([]byte(text), &planned); failed || err != nil {
				t.Fatalf("the plan is %q", text)
			}
			in["plan_id"] = planned.PlanID
			if text, failed = b.call(planned.ApplyWith, in); failed {
				t.Fatalf("the answer is %q", text)
			}
			read, _ := p.sent()
			looked := slices.DeleteFunc(read, func(path string) bool {
				return byKeys.Replace(path) != projectAt
			})
			if len(looked) != tt.looked {
				t.Errorf("it read the project %d times, want %d", len(looked), tt.looked)
			}
			if tt.want == "" {
				if len(*questions) > 0 {
					t.Errorf("somebody was asked %q", (*questions)[0].Message)
				}
				return
			}
			question := (*questions)[0].Message
			if !strings.Contains(question, "\nProject: "+tt.want+
				"\nEnvironment: \"Production\", \"prod\"\n") ||
				strings.Contains(question, "\n"+textIDs+"\n") != tt.unread {
				t.Errorf("the question is\n%s", question)
			}
		})
	}
}

// checkForm checks that a question is about the operation and has one field to fill in, which has
// no value before that.
func checkForm(t *testing.T, form *mcp.ElicitParams, operation string) {
	t.Helper()
	if form.Mode != "form" ||
		!strings.HasPrefix(form.Message, "Make this change at Permit? ") ||
		!strings.Contains(form.Message, "("+operation+")\n") ||
		!strings.Contains(form.Message, `"editor"`) {
		t.Errorf("the question is %+v", form)
	}
	got, err := json.Marshal(form.RequestedSchema)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"properties":{"confirm":{"title":"Make this change","type":"boolean"}},` +
		`"required":["confirm"],"type":"object"}`
	if string(got) != want {
		t.Errorf("the form is %s, want %s", got, want)
	}
}

// TestApplyWithoutAYes has every answer but a yes.
func TestApplyWithoutAYes(t *testing.T) {
	t.Parallel()
	declined := refusal{textDeclined, audit.Declined}
	dismissed := refusal{textDismissed, audit.Dismissed}
	yes := map[string]any{"confirm": true}
	for name, tt := range map[string]struct {
		action  string
		content map[string]any
		want    refusal
	}{
		"a no":                          {"decline", nil, declined},
		"a no with a yes":               {"decline", yes, declined},
		"a yes that is false":           {"accept", map[string]any{"confirm": false}, declined},
		"a closed form":                 {"cancel", nil, dismissed},
		"a closed form with a yes":      {"cancel", yes, dismissed},
		"a yes to nothing":              {"accept", nil, dismissed},
		"a yes to something else":       {"accept", map[string]any{"other": true}, dismissed},
		"a yes in words":                {"accept", map[string]any{"confirm": "true"}, dismissed},
		"an action that does not exist": {"planted", yes, dismissed},
		"an action in capitals":         {"ACCEPT", yes, dismissed},
	} {
		for _, protocol := range protocols {
			t.Run(name+" "+protocol, func(t *testing.T) {
				t.Parallel()
				p := &permit{now: roleAnswers(aRole)}
				b, made := applyBench(t, p)
				b.protocol = protocol
				answer := answersWith(tt.action, tt.content)
				questions := b.asked(answer)
				if protocol == newProtocol {
					// The client of the SDK sends no answer that does not fit the form.
					questions = b.asked(agrees)
					b.alter = func(params *mcp.CallToolParamsRaw) {
						if params.RequestState != "" {
							params.InputResponses[confirmKey], _ = answer(nil)
						}
					}
				}
				planned := b.plan("update_role", rename)
				wantRefusal(t, b, p, made, planned.ApplyWith, applyIn(planned, rename),
					tt.want, true)
				if len(*questions) != 1 || b.lastRecord()["confirmation"] != "asked" {
					t.Errorf("the person got %d questions, and the record is %v",
						len(*questions), b.lastRecord())
				}
			})
		}
	}
}

// TestAClientThatCannotAnswer has a client that says that it can ask, and then does not.
func TestAClientThatCannotAnswer(t *testing.T) {
	t.Parallel()
	p := &permit{now: roleAnswers(aRole)}
	b, made := applyBench(t, p)
	b.protocol = oldProtocol
	b.person = func(*mcp.ElicitParams) (*mcp.ElicitResult, error) {
		return nil, errors.New("planted")
	}
	planned := b.plan("update_role", rename)
	wantRefusal(t, b, p, made, planned.ApplyWith, applyIn(planned, rename),
		refusal{textDismissed, audit.Dismissed}, true)
}

// TestAClientThatNamesNoKindOfQuestion has a client that says that it can ask, and not how. That
// means a form.
func TestAClientThatNamesNoKindOfQuestion(t *testing.T) {
	t.Parallel()
	for _, protocol := range protocols {
		t.Run(protocol, func(t *testing.T) {
			t.Parallel()
			b, _ := applyBench(t, &permit{now: roleAnswers(aRole)})
			b.protocol = protocol
			b.capabilities = &mcp.ClientCapabilities{Elicitation: &mcp.ElicitationCapabilities{}}
			questions := b.asked(agrees)
			planned := b.plan("update_role", rename)
			b.apply(planned, rename)
			if planned.Confirmation != noteWillAsk || len(*questions) != 1 {
				t.Errorf("the plan says %q, and the person got %d questions",
					planned.Confirmation, len(*questions))
			}
		})
	}
}

// TestAClientThatCannotAsk makes a change of each tier with a client that shows no form.
func TestAClientThatCannotAsk(t *testing.T) {
	t.Parallel()
	onlyURL := &mcp.ClientCapabilities{Elicitation: &mcp.ElicitationCapabilities{
		URL: &mcp.URLElicitationCapabilities{},
	}}
	for name, capabilities := range map[string]*mcp.ClientCapabilities{
		"nothing": {}, "only addresses": onlyURL,
	} {
		for _, protocol := range protocols {
			t.Run(name+" "+protocol, func(t *testing.T) {
				t.Parallel()
				p := &permit{now: roleAnswers(aRole)}
				p.change(factsAt+"/tenants/acme", `{"key": "acme", "name": "Acme"}`)
				b, made := applyBench(t, p)
				b.protocol, b.capabilities, b.person = protocol, capabilities, nil

				planned := b.plan("assign_permissions_to_role", share)
				if planned.Confirmation != noteWillNotAsk {
					t.Errorf("the plan of a policy change is %+v", planned)
				}
				b.apply(planned, share)
				if _, written := p.sent(); !slices.Equal(written, []string{shared}) {
					t.Errorf("it wrote %q", written)
				}
				const user = `{"body": {"key": "dana", "attributes": {"level": 1}}}`
				if planned = b.plan("create_user", user); planned.Confirmation != noteWillNotAsk {
					t.Errorf("the plan of a change of access is %+v", planned)
				}
				b.apply(planned, user)

				// An update can take away permissions of a role, or attributes of a user, so it is
				// refused like a delete.
				p.change(factsAt+"/users/dana", `{"key": "dana", "attributes": {"level": 1}}`)
				for operation, arguments := range map[string]string{
					"delete_role": `{"role_id": "editor"}`, "update_role": rename,
					"update_user": `{"user_id": "dana", "body": {"attributes": {}}}`,
				} {
					planned = b.plan(operation, arguments)
					if planned.Confirmation != textCannotAsk || planned.PlanID != "" ||
						planned.ApplyWith != "" || len(planned.Changes) == 0 {
						t.Errorf("the plan of %s is %+v", operation, planned)
					}
					in := applyIn(planned, arguments)
					in["plan_id"] = b.sign(in, plan.Ticket{Expires: time.Now().Add(plan.Lifetime)})
					p.sent()
					before := made.count()
					text, failed := b.call("apply_delete", in)
					if read, written := p.sent(); !failed || text != textCannotAsk ||
						len(read) > 0 || len(written) != 2 || made.count() != before {
						t.Errorf("%s ends with %q, after it read %q and wrote %q",
							operation, text, read, written)
					}
				}
				want := []string{
					"ok", "ok cannot_ask", "ok", "ok cannot_ask",
					"ok", "refused cannot_ask", "ok", "refused cannot_ask",
					"ok", "refused cannot_ask",
				}
				if got := b.outcomes(); !slices.Equal(got, want) {
					t.Errorf("the records are %q, want %q", got, want)
				}
			})
		}
	}
}

// TestNobodyIsAskedForData has a change that gives and takes no access.
func TestNobodyIsAskedForData(t *testing.T) {
	t.Parallel()
	p := &permit{}
	b, _ := applyBench(t, p)
	questions := b.asked(agrees)
	const arguments = `{"body": {"operations": [{"key": "acme", "name": "Acme"}]}}`
	planned := b.plan("bulk_create_tenants", arguments)
	b.apply(planned, arguments)
	if planned.Confirmation != "" || len(*questions) != 0 ||
		!slices.Equal(b.outcomes(), []string{"ok", "ok"}) {
		t.Errorf("the plan is %+v, with %d questions and the records %q",
			planned, len(*questions), b.outcomes())
	}
}

// TestAForgedAnswer has a yes with a request state that is not that of the question about the plan.
func TestAForgedAnswer(t *testing.T) {
	t.Parallel()
	invalid := refusal{string(errAnswerInvalid), audit.InvalidInput}
	for name, tt := range map[string]struct {
		// alter changes the second call. id is the id of the plan, and state what the server gave.
		alter func(b *bench, params *mcp.CallToolParamsRaw, id, state string)
		want  refusal
		// again says that the person is asked once more, after which they decline.
		again bool
	}{
		"garbage": {
			alter: func(_ *bench, params *mcp.CallToolParamsRaw, _, _ string) {
				params.RequestState = "planted"
			},
			want: invalid,
		},
		"a state with another end": {
			alter: func(_ *bench, params *mcp.CallToolParamsRaw, _, state string) {
				params.RequestState = state[:len(state)-4] + "AAAA"
			},
			want: invalid,
		},
		"the plan id": {
			alter: func(_ *bench, params *mcp.CallToolParamsRaw, id, _ string) {
				params.RequestState = id
			},
			want: invalid,
		},
		"the state in place of the plan id": {
			alter: func(_ *bench, params *mcp.CallToolParamsRaw, id, state string) {
				params.Arguments = json.RawMessage(
					strings.ReplaceAll(string(params.Arguments), id, state))
			},
			want: refusal{string(errPlanInvalid), audit.InvalidInput},
		},
		"no state": {
			alter: func(_ *bench, params *mcp.CallToolParamsRaw, _, _ string) {
				params.RequestState = ""
			},
			want: refusal{textDeclined, audit.Declined}, again: true,
		},
		"other arguments": {
			alter: func(_ *bench, params *mcp.CallToolParamsRaw, _, _ string) {
				params.Arguments = json.RawMessage(
					strings.ReplaceAll(string(params.Arguments), "Writer", "Owner"))
			},
			want: refusal{string(errPlanInvalid), audit.InvalidInput},
		},
		"another caller": {
			alter: func(b *bench, _ *mcp.CallToolParamsRaw, _, _ string) {
				b.caller = member("lee", allScopes...)
			},
			want: refusal{string(errPlanInvalid), audit.InvalidInput},
		},
		"no answer": {
			alter: func(_ *bench, params *mcp.CallToolParamsRaw, _, _ string) {
				params.InputResponses = nil
			},
			want: refusal{textDismissed, audit.Dismissed},
		},
		"the answer to another question": {
			alter: func(_ *bench, params *mcp.CallToolParamsRaw, _, _ string) {
				params.InputResponses = mcp.InputResponseMap{
					"other": params.InputResponses[confirmKey],
				}
			},
			want: refusal{textDismissed, audit.Dismissed},
		},
		"an answer of another kind": {
			alter: func(_ *bench, params *mcp.CallToolParamsRaw, _, _ string) {
				//nolint:staticcheck // SA1019: a deprecated answer that is no answer of a person.
				params.InputResponses = mcp.InputResponseMap{confirmKey: &mcp.ListRootsResult{}}
			},
			want: refusal{textDismissed, audit.Dismissed},
		},
		"the question about another plan for the same change": {
			alter: func(b *bench, params *mcp.CallToolParamsRaw, _, state string) {
				b.alter = nil
				in := applyIn(b.plan("update_role", rename), rename)
				encoded, err := json.Marshal(in)
				if err != nil {
					b.t.Error(err)
				}
				params.Arguments, params.RequestState = encoded, state
			},
			want: invalid,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &permit{now: roleAnswers(aRole)}
			b, made := applyBench(t, p)
			answers := 0
			questions := b.asked(func(q *mcp.ElicitParams) (*mcp.ElicitResult, error) {
				if answers++; answers > 1 {
					return answersWith("decline", nil)(q)
				}
				return agrees(q)
			})
			planned := b.plan("update_role", rename)
			b.alter = func(params *mcp.CallToolParamsRaw) {
				if params.RequestState != "" && len(*questions) == 1 {
					tt.alter(b, params, planned.PlanID, params.RequestState)
				}
			}
			wantRefusal(t, b, p, made, planned.ApplyWith, applyIn(planned, rename), tt.want, true)
			if want := map[bool]int{false: 1, true: 2}[tt.again]; len(*questions) != want {
				t.Errorf("the person got %d questions, want %d", len(*questions), want)
			}
		})
	}
}

// TestAnAnswerInTheFirstCall has a client that agrees before anybody was asked.
func TestAnAnswerInTheFirstCall(t *testing.T) {
	t.Parallel()
	for _, protocol := range protocols {
		p := &permit{now: roleAnswers(aRole)}
		b, made := applyBench(t, p)
		b.protocol = protocol
		questions := b.asked(answersWith("decline", nil))
		planned := b.plan("update_role", rename)
		b.alter = func(params *mcp.CallToolParamsRaw) {
			if params.RequestState == "" {
				yes, _ := agrees(nil)
				params.InputResponses = mcp.InputResponseMap{confirmKey: yes}
			}
		}
		wantRefusal(t, b, p, made, planned.ApplyWith, applyIn(planned, rename),
			refusal{textDeclined, audit.Declined}, true)
		if len(*questions) != 1 {
			t.Errorf("%s: the person got %d questions", protocol, len(*questions))
		}
	}
}

// TestAClientThatChangesWhatItCanDo plans as a client that can ask and applies as one that cannot,
// and the other way round. The change is one that would go on without a question.
func TestAClientThatChangesWhatItCanDo(t *testing.T) {
	t.Parallel()
	for name, cannotPlan := range map[string]bool{
		"it cannot any more": false, "it can now": true,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &permit{now: roleAnswers(aRole)}
			b, made := applyBench(t, p)
			questions := b.asked(agrees)
			answers := b.person
			if cannotPlan {
				b.person = nil
			}
			planned := b.plan("assign_permissions_to_role", share)
			b.connected, b.person = nil, answers
			if !cannotPlan {
				b.person = nil
			}
			wantRefusal(t, b, p, made, "apply_policy_change", applyIn(planned, share),
				refusal{string(errPlanInvalid), audit.InvalidInput}, false)
			if len(*questions) > 0 {
				t.Errorf("the person got %d questions", len(*questions))
			}
		})
	}
}

// TestACallThatDeniesItsClient has calls that say of their client that it can do nothing. What it
// said when it connected counts, so the person is asked about a change that would go on without.
func TestACallThatDeniesItsClient(t *testing.T) {
	t.Parallel()
	for _, protocol := range protocols {
		p := &permit{now: roleAnswers(aRole)}
		b, made := applyBench(t, p)
		b.protocol = protocol
		questions := b.asked(answersWith("decline", nil))
		b.alter = func(params *mcp.CallToolParamsRaw) {
			params.Meta = mcp.Meta{
				"io.modelcontextprotocol/protocolVersion":    newProtocol,
				"io.modelcontextprotocol/clientCapabilities": map[string]any{},
			}
		}
		planned := b.plan("assign_permissions_to_role", share)
		wantRefusal(t, b, p, made, "apply_policy_change", applyIn(planned, share),
			refusal{textDeclined, audit.Declined}, true)
		if planned.Confirmation != noteWillAsk || len(*questions) != 1 {
			t.Errorf("%s: the plan says %q, and the person got %d questions", protocol,
				planned.Confirmation, len(*questions))
		}
	}
}

// TestACallThatSaysWhatItsClientCan has a client that said nothing of forms when it connected, and
// says with each call that it can show them. In the newer version each request stands for itself.
func TestACallThatSaysWhatItsClientCan(t *testing.T) {
	t.Parallel()
	p := &permit{now: roleAnswers(aRole)}
	b, made := applyBench(t, p)
	b.protocol, b.person = newProtocol, nil
	b.alter = func(params *mcp.CallToolParamsRaw) {
		params.Meta["io.modelcontextprotocol/clientCapabilities"] = map[string]any{
			"elicitation": map[string]any{"form": map[string]any{}},
		}
	}
	planned := b.plan("update_role", rename)
	b.call(planned.ApplyWith, applyIn(planned, rename))
	wantNothingWritten(t, p, made)
	got := b.outcomes()
	if planned.Confirmation != noteWillAsk || !slices.Equal(got, []string{"ok", "asked asked"}) {
		t.Errorf("the plan says %q, and the records are %q", planned.Confirmation, got)
	}
}

// TestTheStateAfterTheAnswer changes what Permit has while a person reads the question. What they
// confirm is what they saw.
func TestTheStateAfterTheAnswer(t *testing.T) {
	t.Parallel()
	for _, protocol := range protocols {
		p := &permit{now: roleAnswers(aRole)}
		b, made := applyBench(t, p)
		b.protocol = protocol
		b.person = func(q *mcp.ElicitParams) (*mcp.ElicitResult, error) {
			p.change(schemaAt+"/roles/editor", strings.Replace(aRole, "doc:edit", "doc:own", 1))
			return agrees(q)
		}
		planned := b.plan("update_role", rename)
		wantRefusal(t, b, p, made, planned.ApplyWith, applyIn(planned, rename),
			refusal{string(errPlanOutdated), audit.InvalidInput}, true)
		// The log has that a person was asked, and no yes, as theirs was not to this state.
		want := []string{"ok", "asked asked", "invalid_input"}
		if protocol == oldProtocol {
			want = []string{"ok", "invalid_input asked"}
		}
		if got := b.outcomes(); !slices.Equal(got, want) {
			t.Errorf("the records are %q, want %q", got, want)
		}
	}
}

// TestAnAnswerCountsOnce sends the call with the answer again. The state is the same, so nothing
// but the claim stops it. Another server that shares the keys and the claims takes the first one.
func TestAnAnswerCountsOnce(t *testing.T) {
	t.Parallel()
	p := &permit{now: roleAnswers(aRole)}
	first, made := applyBench(t, p)
	var answered *mcp.CallToolParamsRaw
	first.alter = func(params *mcp.CallToolParamsRaw) {
		if params.RequestState != "" {
			copied := *params
			answered = &copied
			params.InputResponses = nil // This server never gets the answer.
		}
	}
	planned := first.plan("update_role", rename)
	first.call(planned.ApplyWith, applyIn(planned, rename))
	wantNothingWritten(t, p, made)
	if answered == nil {
		t.Fatal("nobody was asked")
	}

	second, _ := applyBench(t, p)
	second.registry.deps.Changes.Claims = made
	questions := second.asked(agrees)
	for i, want := range []string{"", string(errPlanUsed)} {
		result, err := second.session().CallTool(t.Context(), &mcp.CallToolParams{
			Name: answered.Name, Arguments: answered.Arguments,
			InputResponses: answered.InputResponses, RequestState: answered.RequestState,
		})
		if err != nil {
			t.Fatal(err)
		}
		text, _ := onlyText(result)
		if result.IsError != (want != "") || want != "" && text != want {
			t.Errorf("call %d answers %q", i+1, text)
		}
	}
	if _, written := p.sent(); !slices.Equal(written, []string{renamed}) || made.count() != 1 ||
		len(*questions) > 0 {
		t.Errorf("it wrote %q, claimed %d plans and asked %d times",
			written, made.count(), len(*questions))
	}
	if got := second.outcomes(); !slices.Equal(got, []string{"ok person", "invalid_input person"}) {
		t.Errorf("the records are %q", got)
	}
}

// TestAPersonTakesTheirTime has a person who takes longer for the answer than a call may otherwise
// take, in the version of the protocol that waits for them within the call.
func TestAPersonTakesTheirTime(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		takes   time.Duration
		text    string
		outcome string
	}{
		"in time": {plan.Lifetime - time.Second, "", "ok person"},
		"too late": {
			plan.Lifetime + time.Second, string(errPlanExpired), "invalid_input asked",
		},
		"never at all": {24 * time.Hour, textDismissed, "dismissed asked"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &permit{now: roleAnswers(aRole)}
			b, _ := applyBench(t, p)
			b.protocol = oldProtocol
			synctest.Test(t, func(t *testing.T) {
				b.t = t
				b.through(subjects{}, inProcess{p})
				b.person = func(q *mcp.ElicitParams) (*mcp.ElicitResult, error) {
					select {
					case <-time.After(tt.takes):
					case <-t.Context().Done():
					}
					return agrees(q)
				}
				planned := b.plan("update_role", rename)
				text, failed := b.call(planned.ApplyWith, applyIn(planned, rename))
				if failed != (tt.text != "") || failed && text != tt.text ||
					b.outcomes()[1] != tt.outcome {
					t.Errorf("the answer is %q, and the records are %q", text, b.outcomes())
				}
			})
		})
	}
}

// TestAClientThatGivesUpTheQuestion cancels the call while a person reads the question.
func TestAClientThatGivesUpTheQuestion(t *testing.T) {
	t.Parallel()
	p := &permit{now: roleAnswers(aRole)}
	b, made := applyBench(t, p)
	b.protocol = oldProtocol
	ctx, cancel := context.WithCancel(t.Context())
	recorded := make(chan struct{})
	defer close(recorded)
	b.person = func(q *mcp.ElicitParams) (*mcp.ElicitResult, error) {
		cancel()
		<-recorded
		return agrees(q)
	}
	planned := b.plan("update_role", rename)
	if _, err := b.session().CallTool(ctx, &mcp.CallToolParams{
		Name: planned.ApplyWith, Arguments: applyIn(planned, rename),
	}); !errors.Is(err, context.Canceled) {
		t.Errorf("the error is %v", err)
	}
	b.wantRecords(2)
	if got := b.outcomes(); !slices.Equal(got, []string{"ok", "canceled asked"}) {
		t.Errorf("the records are %q", got)
	}
	wantNothingWritten(t, p, made)
}

// TestTheTicketOfAQuestion checks what the state of a request holds, and what it is for: the
// project and the environment with these ids, and no other that has their keys by the time of the
// answer.
func TestTheTicketOfAQuestion(t *testing.T) {
	t.Parallel()
	p := &permit{now: roleAnswers(aRole)}
	b, _ := applyBench(t, p)
	var state string
	b.alter = func(params *mcp.CallToolParamsRaw) { state = params.RequestState }
	planned := b.plan("update_role", rename)
	b.apply(planned, rename)
	want := b.ticket(planned, rename)
	planned.PlanID = state
	arguments := json.RawMessage(`{"proj_id": "` + shopID + `", "env_id": "` + prodID + `", ` +
		strings.TrimPrefix(rename, "{"))
	got, err := ticketFor(plan.PurposeConfirm, state, arguments, b.binding(planned))
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("the ticket is %+v (%v), want that of the plan, %+v", got, err, want)
	}
}
