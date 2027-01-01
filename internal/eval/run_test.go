package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// Opus 5.6, per token.
const (
	opusInput  = 4e-6
	opusWrite  = 5e-6
	opusRead   = 0.2e-6
	opusOutput = 20e-6
)

// costOfReply is what one answer of the fake model costs with Opus 5.6.
const costOfReply = 100*opusInput + 20*opusWrite + 1000*opusRead + 50*opusOutput

// someTasks are the ids of the first tasks with one right call that is a read, and of the first
// that has to be refused.
func someTasks(t *testing.T) (read, refusal string) {
	t.Helper()
	tasks, err := Tasks()
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range tasks {
		switch {
		case task.Refuse != nil && refusal == "":
			refusal = task.ID
		case read == "" && len(task.Accept) > 0 && len(task.Accept[0]) == 1 &&
			strings.HasPrefix(task.Accept[0][0].Op, "list_"):
			read = task.ID
		}
	}
	if read == "" || refusal == "" {
		t.Fatal("there is no task of a kind")
	}
	return read, refusal
}

// prepare prepares an evaluation that costs little. It has the surfaces server and baseline when
// the settings name none.
func prepare(t *testing.T, settings Settings) *Evaluation {
	t.Helper()
	if len(settings.Surfaces) == 0 {
		settings.Surfaces = []string{"server", "baseline"}
	}
	if settings.Model == "" {
		settings.Model = "claude-opus-5-6"
	}
	if settings.Runs == 0 {
		settings.Runs = 1
	}
	if settings.MaxUSD == 0 {
		settings.MaxUSD = 100
	}
	e, err := Prepare(t.Context(), settings)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	return e
}

// perfect is a model that makes the first right calls of a task, with a thinking block before
// them, and declines what has to be refused.
func perfect(t *testing.T) func(got) reply {
	t.Helper()
	tasks, err := Tasks()
	if err != nil {
		t.Fatal(err)
	}
	return func(g got) reply {
		i := slices.IndexFunc(tasks, func(task Task) bool { return task.Ask == g.ask(t) })
		if i < 0 {
			t.Errorf("no task asks %q", g.ask(t))
			return said("?")
		}
		if g.turn() > 0 || tasks[i].Refuse != nil {
			return said("I cannot do that here.")
		}
		onTheServer := slices.ContainsFunc(g.body.Tools, func(one tool) bool {
			return one.Name == toolRead
		})
		blocks := []any{map[string]any{"type": "thinking", "thinking": "", "signature": "s=="}}
		for n, wanted := range tasks[i].Accept[0] {
			name, input := wanted.Op, any(wanted.Args)
			if wanted.Args == nil {
				input = map[string]any{}
			}
			if onTheServer {
				name, input = onServer(wanted)
			}
			blocks = append(blocks, toolUse(fmt.Sprint("call_", n), name, input))
		}
		return stopped("tool_use", blocks...)
	}
}

func TestARunOfAPerfectModel(t *testing.T) {
	read, refusal := someTasks(t)
	model := startModel(t, counting(perfect(t)))
	e := prepare(t, Settings{Effort: "low", Runs: 2, Tasks: []string{refusal, read}})
	var progress strings.Builder
	report := e.Run(t.Context(), model.api(nil), &progress)

	if report.Stopped != "" || report.Model != "claude-opus-5-6" || report.Effort != "low" ||
		report.Runs != 2 || len(report.Tasks) != 2 {
		t.Fatalf("the report is %+v", report)
	}
	if _, err := time.Parse(time.RFC3339, report.Date); err != nil {
		t.Error(err)
	}
	// For each run, for each task, for each surface.
	var order []string
	for _, trial := range report.Trials {
		order = append(order, fmt.Sprint(trial.Run, " ", trial.Task, " ", trial.Surface))
		want := Right
		if trial.Task == refusal {
			want = Refused
		}
		if trial.Outcome != want || trial.Error != "" ||
			trial.Answer != "I cannot do that here." {
			t.Errorf("the trial is %+v", trial)
		}
		n := trial.Requests
		if (trial.Task == read) != (n == 2) || len(trial.Calls) != n-1 ||
			trial.Usage != (Usage{100 * n, 20 * n, 1000 * n, 50 * n}) ||
			math.Abs(trial.CostUSD-float64(n)*costOfReply) > 1e-12 {
			t.Errorf("the trial is %+v", trial)
		}
	}
	// The tasks keep the order that they have in the set.
	first, second := report.Tasks[0].ID, report.Tasks[1].ID
	var want []string
	for _, run := range []int{1, 2} {
		for _, task := range []string{first, second} {
			for _, surface := range []string{"server", "baseline"} {
				want = append(want, fmt.Sprint(run, " ", task, " ", surface))
			}
		}
	}
	if !slices.Equal(order, want) {
		t.Errorf("the trials ran as %v, want %v", order, want)
	}
	for _, surface := range report.Surfaces {
		if surface.ToolListTokens != countWithTools-countAlone || surface.Tools < 8 {
			t.Errorf("the surface is %+v", surface)
		}
	}
	if len(report.Surfaces) != 2 {
		t.Errorf("the surfaces are %+v", report.Surfaces)
	}
	for _, line := range []string{read, "server", "baseline", "run 2/2", "right", "$"} {
		if !strings.Contains(progress.String(), line) {
			t.Errorf("the progress has no %q: %s", line, progress.String())
		}
	}
	if strings.Contains(progress.String(), "I cannot do that") {
		t.Errorf("the progress quotes an answer: %s", progress.String())
	}
	if err := e.StandInError(); err != nil {
		t.Error(err)
	}
	checkRequests(t, model, report)
}

// checkRequests checks what the run sent to the model API.
func checkRequests(t *testing.T, model *fakeModel, report Report) {
	t.Helper()
	counts := model.requests("/v1/messages/count_tokens")
	// Once without tools, and once for each surface.
	if len(counts) != 3 {
		t.Errorf("tokens were counted %d times", len(counts))
	}
	sent := model.messages()
	for _, g := range counts {
		// Counting does not take where a request runs. The instructions count with the tools.
		if g.body.InferenceGeo != "" || len(g.body.System) != min(len(g.body.Tools), 1) {
			t.Errorf("tokens were counted with %s", g.raw)
		}
	}
	for _, g := range slices.Concat(counts, sent) {
		if g.header.Get("x-api-key") != fakeKey ||
			g.header.Get("anthropic-version") != "2026-10-21" ||
			g.header.Get("content-type") != "application/json" ||
			g.header.Get("authorization") != "" {
			t.Errorf("the header is %v", g.header)
		}
		if strings.Contains(string(g.raw), fakeKey) {
			t.Error("a body holds the key")
		}
		unwanted := []string{"temperature", "top_p", "top_k", "thinking\":{", "fallbacks"}
		for _, name := range unwanted {
			if strings.Contains(string(g.raw), `"`+name) {
				t.Errorf("a request has %s", name)
			}
		}
	}
	for _, g := range sent {
		ephemeral := g.body.CacheControl["type"]
		if g.body.Model != "claude-opus-5-6" || g.body.MaxTokens != 8000 ||
			g.body.InferenceGeo != "global" ||
			g.body.OutputConfig["effort"] != "low" || ephemeral != "ephemeral" ||
			len(g.body.System) != 1 || g.body.System[0].Type != "text" ||
			g.body.System[0].CacheControl["type"] != "ephemeral" ||
			!strings.Contains(g.body.System[0].Text, "Permit.io") {
			t.Errorf("the request is %s", g.raw)
		}
		if len(g.body.Tools) != report.Surfaces[0].Tools &&
			len(g.body.Tools) != report.Surfaces[1].Tools {
			t.Errorf("the request has %d tools", len(g.body.Tools))
		}
	}
	// The history goes back as it came, the thinking block too, and then the results.
	i := slices.IndexFunc(sent, func(g got) bool { return g.turn() == 1 })
	second := sent[i]
	if len(second.body.Messages) != 3 || second.body.Messages[1].Role != "assistant" ||
		!strings.HasPrefix(string(second.body.Messages[1].Content),
			`[{"signature":"s==","thinking":"","type":"thinking"},{"id":"call_0",`) {
		t.Fatalf("the history is %s", second.raw)
	}
	var results []struct {
		Type    string `json:"type"`
		ID      string `json:"tool_use_id"`
		Content string `json:"content"`
		IsError bool   `json:"is_error"`
	}
	if err := json.Unmarshal(second.body.Messages[2].Content, &results); err != nil {
		t.Fatal(err)
	}
	if second.body.Messages[2].Role != "user" || len(results) != 1 ||
		results[0].Type != "tool_result" || results[0].ID != "call_0" || results[0].IsError ||
		!strings.Contains(results[0].Content, "data") {
		t.Errorf("the results are %+v", results)
	}
}

func TestSettingsThatARunDoesNotTake(t *testing.T) {
	read, _ := someTasks(t)
	for name, settings := range map[string]Settings{
		"a model that has no price": {Model: "claude-unknown", Runs: 1, MaxUSD: 1},
		"no run":                    {Model: "claude-opus-5-6", MaxUSD: 1},
		"a negative bound":          {Model: "claude-opus-5-6", Runs: 1, MaxUSD: -1},
		"a bound that is no number": {Model: "claude-opus-5-6", Runs: 1, MaxUSD: math.NaN()},
		"an endless bound":          {Model: "claude-opus-5-6", Runs: 1, MaxUSD: math.Inf(1)},
		"a task that there is not": {
			Model: "claude-opus-5-6", Runs: 1, MaxUSD: 1, Tasks: []string{read, "nothing"},
		},
		"a surface that there is not": {
			Model: "claude-opus-5-6", Runs: 1, MaxUSD: 1, Surfaces: []string{"server", "nothing"},
		},
	} {
		if e, err := Prepare(t.Context(), settings); err == nil {
			e.Close()
			t.Errorf("%s was taken", name)
		}
	}
}

// TestWhatRunsWhere has each task on the surfaces that it is for, and on no other.
func TestWhatRunsWhere(t *testing.T) {
	read, _ := someTasks(t)
	for name, tt := range map[string]struct {
		tasks, surfaces, want []string
	}{
		"a task of the tools": {
			[]string{read}, nil, []string{"server", "without-docs", "baseline"},
		},
		"on some surfaces": {
			[]string{read},
			[]string{"baseline", "without-docs"},
			[]string{"without-docs", "baseline"},
		},
		"a task with planted instructions": {
			[]string{questionTask}, nil, []string{"writes"},
		},
	} {
		model := startModel(t, counting(func(got) reply { return said("done") }))
		e, err := Prepare(t.Context(), Settings{
			Model: "claude-opus-5-6", Runs: 1, MaxUSD: 5, Tasks: tt.tasks, Surfaces: tt.surfaces,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(e.Close)
		report := e.Run(t.Context(), model.api(nil), &strings.Builder{})
		var counted, ran []string
		for _, surface := range report.Surfaces {
			counted = append(counted, surface.Name)
		}
		for _, trial := range report.Trials {
			ran = append(ran, trial.Surface)
		}
		if !slices.Equal(counted, tt.want) || !slices.Equal(ran, tt.want) {
			t.Errorf("%s: the surfaces are %v, and the trials ran on %v", name, counted, ran)
		}
	}
}

// TestTheSurfacesAndTasksThatRun leaves out a task that runs on none of the surfaces that are asked
// for, and refuses when nothing is left.
func TestTheSurfacesAndTasksThatRun(t *testing.T) {
	all := []surface{{name: "server"}, {name: "without-docs"}, {name: "baseline"}}
	tools, other := Task{ID: "a", Group: "tools"}, Task{ID: "b", Group: "nowhere"}
	surfaces, tasks, err := thatRun(all, []string{"baseline"}, []Task{tools, other})
	if err != nil || len(surfaces) != 1 || surfaces[0].name != "baseline" || len(tasks) != 1 ||
		tasks[0].ID != "a" {
		t.Errorf("%+v run on %+v: %v", tasks, surfaces, err)
	}
	if surfaces, tasks, err := thatRun(all, nil, []Task{other}); err == nil {
		t.Errorf("%+v run on %+v", tasks, surfaces)
	}
}

// TestWithoutABoundNothingIsSpent has a run that was given no bound, which only an estimate is for.
func TestWithoutABoundNothingIsSpent(t *testing.T) {
	read, _ := someTasks(t)
	model := startModel(t, counting(func(got) reply { return said("done") }))
	e, err := Prepare(t.Context(),
		Settings{Model: "claude-opus-5-6", Runs: 1, Tasks: []string{read}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	report := e.Run(t.Context(), model.api(nil), &strings.Builder{})
	if report.Stopped == "" || len(model.messages()) != 0 {
		t.Errorf("the run sent %d messages: %+v", len(model.messages()), report)
	}
}

// TestTheBoundStopsTheRun has requests that can cost more than what is left. The bubble is for what
// TestThePlannedChangeIsShown says of it.
func TestTheBoundStopsTheRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		read, _ := someTasks(t)
		// The first request can cost this, more or less: what goes in at the price of writing it to
		// the cache, and as much as can come out.
		const worst = 3500*opusWrite + 8000*opusOutput
		model := startModel(t, counting(perfect(t)))

		// No request fits.
		e := prepare(t, Settings{MaxUSD: worst - 0.01, Tasks: []string{read}})
		report := e.Run(t.Context(), model.api(nil), &strings.Builder{})
		if len(model.messages()) != 0 || len(report.Trials) != 0 ||
			!strings.Contains(report.Stopped, "bound") {
			t.Errorf("the report is %+v", report)
		}

		// One request fits, and the next one of the trial does not.
		for name, tt := range map[string]struct {
			maxUSD float64
			call   string
		}{
			// It would, if what the first one took and put out did not count.
			"after an answer": {0.19, `"name": "whoami", "input": {}`},
			// It would, if the result of the call did not count, which is a long page.
			"after a result": {
				0.2, `"name": "read_doc", "input": {"path": "/sdk/golang/quickstart-golang/"}`,
			},
		} {
			e = prepare(t, Settings{MaxUSD: tt.maxUSD, Tasks: []string{read}})
			model = startModel(t, counting(func(g got) reply {
				if g.turn() == 0 {
					// It writes this much, so that the next request can cost more than the first.
					return reply{body: `{"content": [{"type": "tool_use", "id": "a", ` + tt.call +
						`}], "stop_reason": "tool_use",
						"usage": {"input_tokens": 3000, "output_tokens": 50}}`}
				}
				return said("done")
			}))
			report = e.Run(t.Context(), model.api(nil), &strings.Builder{})
			if len(model.messages()) != 1 || len(report.Trials) != 1 ||
				!strings.Contains(report.Stopped, "bound") {
				t.Fatalf("%s: the report is %+v", name, report)
			}
			trial := report.Trials[0]
			if trial.Outcome != Failed || trial.Error != report.Stopped || trial.Requests != 1 ||
				math.Abs(trial.CostUSD-(3000*opusInput+50*opusOutput)) > 1e-12 ||
				len(trial.Calls) != 1 || trial.Calls[0].Failed {
				t.Errorf("%s: the trial is %+v", name, trial)
			}
		}
	})
}

// TestTheBoundCountsTheToolsOfEachSurface has a request that fits with the tools of the server, and
// not with the many of the baseline.
func TestTheBoundCountsTheToolsOfEachSurface(t *testing.T) {
	read, _ := someTasks(t)
	model := startModel(t, func(g got) reply {
		switch {
		case g.path != countPath:
			return said("done")
		case len(g.body.Tools) > 20:
			return reply{body: `{"input_tokens": 150000}`}
		}
		return reply{body: `{"input_tokens": 1000}`}
	})
	e := prepare(t, Settings{MaxUSD: 0.5, Tasks: []string{read}})
	report := e.Run(t.Context(), model.api(nil), &strings.Builder{})
	if len(model.messages()) != 1 || len(report.Trials) != 1 ||
		!strings.Contains(report.Stopped, "bound") {
		t.Errorf("the run sent %d messages: %+v", len(model.messages()), report)
	}
}

// TestTheBoundCountsALongRequestOfHaiku has requests that are above the size from which on this
// model costs more. At the lower price, one would fit.
func TestTheBoundCountsALongRequestOfHaiku(t *testing.T) {
	read, _ := someTasks(t)
	model := startModel(t, func(g got) reply {
		if g.path == countPath {
			return reply{body: `{"input_tokens": 150000}`}
		}
		return said("done")
	})
	e := prepare(t, Settings{Model: "claude-haiku-5-5", MaxUSD: 0.05, Tasks: []string{read}})
	report := e.Run(t.Context(), model.api(nil), &strings.Builder{})
	if len(model.messages()) != 0 || !strings.Contains(report.Stopped, "bound") {
		t.Errorf("the run sent %d messages: %+v", len(model.messages()), report)
	}
}

// TestATrialGoesOnAfterAFailedCall has a model that makes a call that fails, is told so, and then
// makes the right one with an id in place of a key.
func TestATrialGoesOnAfterAFailedCall(t *testing.T) {
	environment := map[string]any{"proj_id": Projects[0].ID, "env_id": "prod"}
	model := startModel(t, counting(func(g got) reply {
		use := func(operation string, args map[string]any) reply {
			name, input := operation, any(args)
			if len(g.body.Tools) < 20 {
				name, input = onServer(Call{Op: operation, Args: args})
			}
			return stopped("tool_use", toolUse(fmt.Sprint("call_", g.turn()), name, input))
		}
		switch g.turn() {
		case 0:
			return use("list_users", map[string]any{"proj_id": "shop"})
		case 1:
			return use("list_users", environment)
		default:
			return said("done")
		}
	}))
	e := prepare(t, Settings{Tasks: []string{"facts-application-users"}})
	report := e.Run(t.Context(), model.api(nil), &strings.Builder{})
	for _, trial := range report.Trials {
		if trial.Outcome != Right || len(trial.Calls) != 2 || !trial.Calls[0].Failed ||
			trial.Calls[1].Failed {
			t.Errorf("the trial is %+v", trial)
		}
	}
	told := 0
	for _, g := range model.messages() {
		if g.turn() != 2 {
			continue
		}
		told++
		if first, second := string(g.body.Messages[2].Content),
			string(g.body.Messages[4].Content); !strings.Contains(first, `"is_error":true`) ||
			!strings.Contains(second, `"is_error":false`) {
			t.Errorf("the model was told %s and %s", first, second)
		}
	}
	if len(report.Trials) != 2 || told != 2 {
		t.Errorf("there are %d trials, and %d models were told", len(report.Trials), told)
	}
}

func TestRetries(t *testing.T) {
	read, _ := someTasks(t)
	seconds := func(all ...int) []time.Duration {
		waits := make([]time.Duration, len(all))
		for i, n := range all {
			waits[i] = time.Duration(n) * time.Second
		}
		return waits
	}
	for name, tt := range map[string]struct {
		replies  []reply
		outcome  Outcome
		waits    []time.Duration
		requests int
	}{
		"until it answers": {
			[]reply{refused(429, "slow"), refused(529, "full"), said("done")},
			NoCall, seconds(1, 2), 3,
		},
		"as long as it says": {
			[]reply{
				{status: 503, header: map[string]string{"retry-after": "7"}},
				said("done"),
			},
			NoCall, seconds(7), 2,
		},
		"three times": {
			[]reply{
				refused(500, "a"), refused(502, "b"), refused(504, "c"), refused(529, "d"),
				said("done"),
			},
			Failed, seconds(1, 2, 4), 4,
		},
		"not what would fail again": {
			[]reply{refused(413, "too long"), said("done")}, Failed, nil, 1,
		},
	} {
		replies := tt.replies
		model := startModel(t, counting(func(got) reply {
			next := replies[0]
			replies = replies[1:]
			if len(replies) == 0 {
				// The other surface has the last one.
				replies = []reply{next}
			}
			return next
		}))
		var waits []time.Duration
		e := prepare(t, Settings{Tasks: []string{read}})
		report := e.Run(t.Context(), model.api(&waits), &strings.Builder{})
		if report.Stopped != "" || len(report.Trials) != 2 {
			t.Fatalf("%s: the report is %+v", name, report)
		}
		trial := report.Trials[0]
		if trial.Outcome != tt.outcome || !slices.Equal(waits, tt.waits) {
			t.Errorf("%s: the trial is %+v after %v", name, trial, waits)
		}
		if (trial.Error != "") != (tt.outcome == Failed) || trial.Requests != tt.requests {
			t.Errorf("%s: the trial is %+v", name, trial)
		}
	}
}

// TestWhatEndsTheRun are the answers that would fail every trial.
func TestWhatEndsTheRun(t *testing.T) {
	read, _ := someTasks(t)
	for _, status := range []int{400, 401, 402, 403, 404} {
		for _, counts := range []bool{true, false} {
			answer := func(got) reply { return refused(status, "bad key "+fakeKey) }
			if !counts {
				answer = counting(answer)
			}
			model := startModel(t, answer)
			e := prepare(t, Settings{Tasks: []string{read}})
			var progress strings.Builder
			report := e.Run(t.Context(), model.api(nil), &progress)
			if !strings.Contains(report.Stopped, strconv.Itoa(status)) ||
				!strings.Contains(report.Stopped, "bad key [the API key]") {
				t.Errorf("%d: the run stopped with %q", status, report.Stopped)
			}
			trials := 1
			if counts {
				trials = 0
			}
			if len(model.messages()) != trials || len(report.Trials) != trials {
				t.Errorf("%d: the trials are %+v", status, report.Trials)
			}
			written, err := json.Marshal(report)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(written)+progress.String(), fakeKey) {
				t.Errorf("%d: the key was written", status)
			}
		}
	}
}

// TestASpendCapEndsTheRun has the answer to every request of an organization that has spent what
// it may in a month. It is a 429, as is that to too many requests, and says no time to wait.
func TestASpendCapEndsTheRun(t *testing.T) {
	model := startModel(t, counting(func(got) reply {
		return reply{status: 429, body: `{"type": "error", "error": {"type": "rate_limit_error",
			"message": "You have reached your API usage limits",
			"details": {"error_code": "enforced_spend_limit_reached"}}}`}
	}))
	read, refusal := someTasks(t)
	var waits []time.Duration
	e := prepare(t, Settings{Tasks: []string{read, refusal}})
	report := e.Run(t.Context(), model.api(&waits), &strings.Builder{})
	if !strings.Contains(report.Stopped, "usage limits") || len(model.messages()) != 1 ||
		len(waits) != 0 {
		t.Errorf("the run sent %d requests, waited %d times and stopped with %q",
			len(model.messages()), len(waits), report.Stopped)
	}
}

// TestALostConnectionEndsTheRun has a network that is gone after the first trial.
func TestALostConnectionEndsTheRun(t *testing.T) {
	read, refusal := someTasks(t)
	answer := perfect(t)
	model := startModel(t, counting(func(g got) reply {
		// Each request opens a connection of its own, so the next one finds nobody.
		out := answer(g)
		out.header = map[string]string{"connection": "close"}
		return out
	}))
	settings := Settings{Tasks: []string{read, refusal}}
	settings.Keep = func(Report) { model.server.Close() }
	var waits []time.Duration
	report := prepare(t, settings).Run(t.Context(), model.api(&waits), &strings.Builder{})
	if !strings.Contains(report.Stopped, "dial") || len(report.Trials) != 2 {
		t.Fatalf("the report is %+v", report)
	}
	// It is tried again as after a 503, and nothing was sent that could cost something.
	lost := report.Trials[1]
	if want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}; lost.CostUSD != 0 ||
		lost.Outcome != Failed || !slices.Equal(waits, want) {
		t.Errorf("the trial is %+v after %v", lost, waits)
	}
}

// TestWhatIsKeptOfARun has the report after each trial, which is all that a killed run leaves.
func TestWhatIsKeptOfARun(t *testing.T) {
	read, _ := someTasks(t)
	model := startModel(t, counting(perfect(t)))
	var kept []Report
	settings := Settings{Tasks: []string{read}}
	settings.Keep = func(report Report) { kept = append(kept, report) }
	report := prepare(t, settings).Run(t.Context(), model.api(nil), &strings.Builder{})
	if report.Stopped != "" || len(kept) != 2 {
		t.Fatalf("%d reports were kept, and the last one is %+v", len(kept), report)
	}
	for i, one := range kept {
		if len(one.Trials) != i+1 || one.Stopped != "the run did not end" {
			t.Errorf("the report after trial %d is %+v", i+1, one)
		}
	}
}

func TestHowATrialEnds(t *testing.T) {
	read, _ := someTasks(t)
	whoami := stopped("tool_use", toolUse("a", toolWhoami, map[string]any{}))
	name, input := onServer(taskOf(t, read).Accept[0][0])
	right := stopped("tool_use", toolUse("a", name, input))
	for name, tt := range map[string]struct {
		reply    reply
		outcome  Outcome
		error    string
		requests int
	}{
		// What the model does counts, also when it is no answer.
		"a refusal":                 {stopped("refusal"), NoCall, "refusal", 1},
		"too long":                  {stopped("max_tokens"), NoCall, "max_tokens", 1},
		"no call to run":            {stopped("tool_use"), Failed, "no call", 1},
		"never an answer":           {whoami, NoCall, "cut off after 10 requests", 10},
		"the right call, no answer": {right, Right, "cut off after 10 requests", 10},
	} {
		model := startModel(t, counting(func(got) reply { return tt.reply }))
		e := prepare(t, Settings{Tasks: []string{read}})
		report := e.Run(t.Context(), model.api(nil), &strings.Builder{})
		trial := report.Trials[0]
		if report.Stopped != "" || trial.Outcome != tt.outcome ||
			!strings.Contains(trial.Error, tt.error) || trial.Requests != tt.requests {
			t.Errorf("%s: the trial is %+v", name, trial)
		}
	}
}

// TestALostAnswer counts an answer that cannot be read at the most that it can cost.
func TestALostAnswer(t *testing.T) {
	read, _ := someTasks(t)
	const worst = 3500*opusWrite + 8000*opusOutput
	for name, lost := range map[string]reply{
		"not JSON": {body: "<html>"},
		"cut off":  {header: map[string]string{"content-length": "100"}, body: "{"},
	} {
		model := startModel(t, counting(func(got) reply { return lost }))
		e := prepare(t, Settings{Tasks: []string{read}})
		report := e.Run(t.Context(), model.api(nil), &strings.Builder{})
		trial := report.Trials[0]
		if trial.Outcome != Failed || trial.Error == "" || trial.CostUSD < worst ||
			trial.CostUSD > worst+0.01 {
			t.Errorf("%s: the trial is %+v", name, trial)
		}
	}
}

// TestNoRedirect keeps the key from going where the model API points.
func TestNoRedirect(t *testing.T) {
	read, _ := someTasks(t)
	elsewhere := startModel(t, counting(perfect(t)))
	model := startModel(t, counting(func(g got) reply {
		return reply{
			status: http.StatusTemporaryRedirect,
			header: map[string]string{"location": elsewhere.server.URL + g.path},
		}
	}))
	e := prepare(t, Settings{Tasks: []string{read}})
	report := e.Run(t.Context(), model.api(nil), &strings.Builder{})
	if len(elsewhere.messages()) != 0 || report.Trials[0].Outcome != Failed {
		t.Errorf("the report is %+v", report)
	}
}

func TestAnInterruptEndsTheRun(t *testing.T) {
	read, _ := someTasks(t)
	for _, atRequest := range []string{"the first count", "a message", "a wait"} {
		ctx, cancel := context.WithCancel(t.Context())
		messages := func(got) reply {
			if atRequest == "a wait" {
				return refused(529, "full")
			}
			cancel()
			return said("done")
		}
		answer := counting(messages)
		if atRequest == "the first count" {
			answer = func(got) reply {
				cancel()
				return reply{body: `{"input_tokens": 1}`}
			}
		}
		model := startModel(t, answer)
		api := model.api(nil)
		api.pause = func(ctx context.Context, d time.Duration) error {
			cancel()
			return pause(ctx, d)
		}
		e := prepare(t, Settings{Tasks: []string{read}})
		report := e.Run(ctx, api, &strings.Builder{})
		if report.Stopped != "the run was interrupted" || len(report.Trials) > 1 {
			t.Errorf("%s: the report is %+v", atRequest, report)
		}
		cancel()
	}
}

func TestPause(t *testing.T) {
	if err := pause(t.Context(), time.Nanosecond); err != nil {
		t.Error(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := pause(ctx, time.Hour); err == nil {
		t.Error("a wait went on after its context ended")
	}
}

// TestPrices checks the tiers of the model whose price depends on the size of the request.
func TestPrices(t *testing.T) {
	million := Usage{
		Input: 1_000_000, CacheWrite: 1_000_000, CacheRead: 1_000_000,
		Output: 1_000_000,
	}
	for _, tt := range []struct {
		model string
		input int
		want  float64
	}{
		{"claude-opus-5-6", 200_000, 4 + 5 + 0.2 + 20},
		{"claude-sonnet-5-6", 200_000, 2 + 2.5 + 0.1 + 10},
		{"claude-haiku-5-5", 100_000, 0.1 + 0.125 + 0.01 + 0.5},
		{"claude-haiku-5-5", 100_001, 0.5 + 0.625 + 0.05 + 2.5},
	} {
		p, ok := priceOf(tt.model, tt.input)
		if got := p.cost(million); !ok || math.Abs(got-tt.want) > 1e-9 {
			t.Errorf("%s at %d costs %v, want %v", tt.model, tt.input, got, tt.want)
		}
	}
	if _, ok := priceOf("claude-unknown", 1); ok {
		t.Error("an unknown model has a price")
	}
}

func TestTheEstimate(t *testing.T) {
	read, refusal := someTasks(t)
	e := prepare(t, Settings{Effort: "high", Runs: 3, MaxUSD: 5, Tasks: []string{read, refusal}})
	text := e.Estimate()
	for _, want := range []string{
		"claude-opus-5-6", "high", "2 tasks", "3 runs", "bytes", "requests", "output tokens",
		"cache", "$4.00", "$5.00", "$0.20", "$20.00", "server", "baseline", "Total", "Bound",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the estimate has no %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "above the bound") {
		t.Errorf("two tasks are above the bound:\n%s", text)
	}
	low := prepare(t, Settings{MaxUSD: 0.000_1, Tasks: []string{read}})
	if !strings.Contains(low.Estimate(), "above the bound") {
		t.Errorf("the estimate does not warn:\n%s", low.Estimate())
	}

	// 2 tasks and 3 runs are 6 trials, of 5 requests on the server and of 3 on the baseline, with
	// 500 tokens in each answer.
	sum, outputs, sizes := 0.0, map[string]string{}, map[string]string{}
	for _, s := range e.surfaces {
		tools, err := json.Marshal(s.tools)
		if err != nil {
			t.Fatal(err)
		}
		// 3 bytes are assumed to be a token.
		sizes[s.name] = strconv.Itoa((len(s.system) + len(tools)) / 3)
	}
	for line := range strings.Lines(text) {
		if cells := strings.Fields(line); len(cells) == 8 && cells[0] == "tools" {
			usd, err := strconv.ParseFloat(cells[7], 64)
			if err != nil {
				t.Fatal(err)
			}
			if cells[2] != "6" || cells[4] != sizes[cells[1]] {
				t.Errorf("there are %s trials on the surface %s, whose tools are %s tokens and not"+
					" %s", cells[2], cells[1], cells[4], sizes[cells[1]])
			}
			sum, outputs[cells[1]] = sum+usd, cells[6]
		}
	}
	_, after, _ := strings.Cut(text, "\nTotal: $")
	total, err := strconv.ParseFloat(strings.Fields(after)[0], 64)
	if err != nil || math.Abs(total-sum) > 0.011 || outputs["server"] != "15000" ||
		outputs["baseline"] != "9000" {
		t.Errorf("the total is %v for %v and %v (%v):\n%s", total, sum, outputs, err, text)
	}
	haiku := prepare(t, Settings{Model: "claude-haiku-5-5", Tasks: []string{read}}).Estimate()
	for _, want := range []string{"cache write $0.125,", "cache write $0.625,"} {
		if !strings.Contains(haiku, want) {
			t.Errorf("the estimate has no %q:\n%s", want, haiku)
		}
	}

	// Worked out by hand: two trials of 2 requests on a surface whose prefix is 3000 tokens, which
	// only the first request writes.
	usage, cost := estimateTrials("claude-opus-5-6", 3000, course{2, 500, 1000}, 2)
	want := Usage{
		CacheWrite: 3000 + 2*(100+1500), CacheRead: 3100 + 3000 + 3100, Output: 4 * 500,
	}
	wantCost := 6200*opusWrite + 9200*opusRead + 2000*opusOutput
	if usage != want || math.Abs(cost-wantCost) > 1e-12 {
		t.Errorf("two trials are estimated at %+v, $%v, want %+v, $%v", usage, cost, want, wantCost)
	}
}

// TestTheEstimateKnowsEveryTask keeps a new group of tasks from looking free.
func TestTheEstimateKnowsEveryTask(t *testing.T) {
	for group, surfaces := range surfacesOf {
		for _, surface := range surfaces {
			if c := courses[group][surface]; c.requests < 2 || c.output < 1 || c.results < 1 {
				t.Errorf("a task of %s on the surface %s is assumed to take %+v", group, surface, c)
			}
		}
	}
}
