package tools

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/catalog"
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
					Name: "wait", In: "query", Schema: json.RawMessage(`{"type":"number"}`),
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
					{When: "wait", Text: "It waits."},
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
			`{"thing": "a", "wait": 1, "body": {"name": "two"}}`,
			[]string{"Always.", "It waits."},
		},
		"nothing changes": {`{"thing": "a", "body": {"name": "one"}}`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b, _ := adminBench(t, &permit{now: planned{thingAt: aThing}})
			out := b.planThing(tt.arguments)
			if !slices.Equal(out.Warnings, tt.want) {
				t.Errorf("the warnings are %q, want %q", out.Warnings, tt.want)
			}
		})
	}
}

// TestRefusedArgumentsGoNowhere sends a field that this server never sends to Permit.
func TestRefusedArgumentsGoNowhere(t *testing.T) {
	t.Parallel()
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
	}
}

// TestAdminChangeWithoutAPerson has a client that cannot ask anybody. It gets no plan, and neither
// can it apply one that another client got for the same caller.
func TestAdminChangeWithoutAPerson(t *testing.T) {
	t.Parallel()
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
}

func TestAdminChangeForASuperuser(t *testing.T) {
	t.Parallel()
	p := &permit{now: planned{thingAt: aThing}}
	b, made := adminBench(t, p)
	in := adminIn(renameIt)
	in["plan_id"] = b.planThing(renameIt).PlanID
	p.change("/v2/members/me", `{"id": "`+memberID+`", "is_superuser": true, "grants": [`+
		grantOf("org", "admin", orgA, "", "")+`]}`)
	p.change("/v2/projects", `[]`)
	_, want := explain(permitapi.ErrSuperuser, false)
	wantRefusal(t, b, p, made, "apply_admin_change", in, refusal{want, audit.Refused}, true)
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
	}
}

// TestWaitHasALimit has a caller who wants Permit to wait for longer than a request may take.
func TestWaitHasALimit(t *testing.T) {
	t.Parallel()
	p := &permit{now: planned{thingAt: aThing}}
	b, made := adminBench(t, p)
	b.planThing(`{"thing": "a", "wait": 5, "body": {"name": "two"}}`)
	for _, wait := range []string{"5.1", "-1"} {
		wantRefusal(t, b, p, made, toolPlan,
			adminIn(`{"thing": "a", "wait": `+wait+`, "body": {"name": "two"}}`),
			refusal{"The value does not fit: wait.", audit.InvalidInput}, false)
	}
}
