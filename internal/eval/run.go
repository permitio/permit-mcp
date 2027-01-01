package eval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// maxTurns is how many answers of the model a trial has at most.
	maxTurns = 10
	// What the bound of the input of a request adds to what is known of it.
	firstMargin = 500
	laterMargin = 1000
)

// The stop reasons of the answers that a trial goes on from or ends with.
const (
	stopToolUse = "tool_use"
	stopEndTurn = "end_turn"
)

var errOverBound = errors.New("the next request might pass the bound")

// Settings are what a run of the evaluation takes.
type Settings struct {
	Model string
	// Effort is how hard the model is asked to work, or empty for its default.
	Effort string
	// Runs is how many times each task runs on each of its surfaces.
	Runs int
	// MaxUSD is the bound of what the run may cost. With 0 nothing may be spent, which is enough
	// for an estimate.
	MaxUSD float64
	// Tasks are the ids of the tasks to run or the names of their groups, or empty for all tasks.
	Tasks []string
	// Surfaces are the names of the surfaces to run them on, or empty for all of them.
	Surfaces []string
	// Keep gets the report after each trial, so that a run that is killed leaves what it paid
	// for. Until Run returns, the report says that the run did not end. It may be nil.
	Keep func(Report)
}

// Evaluation is an evaluation that is ready to run: the server against its stand-ins, the
// surfaces and the tasks.
type Evaluation struct {
	settings Settings
	backend  *backend
	surfaces []surface
	tasks    []Task
}

// Prepare checks the settings and starts what a run needs. It calls no model. Close stops it.
func Prepare(ctx context.Context, settings Settings) (*Evaluation, error) {
	if _, ok := priceOf(settings.Model, 0); !ok {
		return nil, fmt.Errorf("the model %q has no price here, so nothing could bound its cost:"+
			" use one of %s", settings.Model, strings.Join(models(), ", "))
	}
	if settings.Runs < 1 {
		return nil, errors.New("there has to be at least one run")
	}
	if !(settings.MaxUSD >= 0) || math.IsInf(settings.MaxUSD, 1) {
		return nil, errors.New("the bound of the cost has to be a number, and not below 0")
	}
	tasks, err := chosen(settings.Tasks)
	if err != nil {
		return nil, err
	}
	b, err := startBackend()
	if err != nil {
		return nil, err
	}
	all, err := surfaces(ctx, b)
	if err == nil {
		all, tasks, err = thatRun(all, settings.Surfaces, tasks)
	}
	if err != nil {
		b.close()
		return nil, err
	}
	return &Evaluation{settings: settings, backend: b, surfaces: all, tasks: tasks}, nil
}

// chosen returns the tasks that a name is the id or the group of, or all when there is no name, in
// the order of the set.
func chosen(names []string) ([]Task, error) {
	tasks, err := Tasks()
	if err != nil || len(names) == 0 {
		return tasks, err
	}
	for _, name := range names {
		if !slices.ContainsFunc(tasks, func(task Task) bool {
			return task.ID == name || task.Group == name
		}) {
			return nil, fmt.Errorf("there is no task %q", name)
		}
	}
	return slices.DeleteFunc(tasks, func(task Task) bool {
		return !slices.Contains(names, task.ID) && !slices.Contains(names, task.Group)
	}), nil
}

// Close stops what Prepare started.
func (e *Evaluation) Close() { e.backend.close() }

// StandInError says what the server asked the stand-ins that they did not expect.
func (e *Evaluation) StandInError() error { return e.backend.services.Err() }

// runner is the state of one run.
type runner struct {
	settings Settings
	backend  *backend
	claude   *claude
	// spent is what the run has cost, in USD.
	spent float64
}

// Run runs the trials against the model API and reports them. It writes a line to progress for
// each trial. It stops at the bound of the cost, when ctx ends and at an error that every trial
// would have, and the report then says why.
func (e *Evaluation) Run(ctx context.Context, api ModelAPI, progress io.Writer) Report {
	report := Report{
		Date: time.Now().UTC().Format(time.RFC3339), Model: e.settings.Model,
		Effort: e.settings.Effort, Runs: e.settings.Runs, Tasks: e.tasks,
	}
	r := &runner{settings: e.settings, backend: e.backend, claude: newClaude(api)}
	err := r.run(ctx, e.surfaces, &report, progress)
	switch {
	case err != nil && ctx.Err() != nil:
		report.Stopped = "the run was interrupted"
	case err != nil:
		report.Stopped = err.Error()
	}
	return report
}

// run fills in the report. Its error is what ended the run early.
func (r *runner) run(
	ctx context.Context, surfaces []surface, report *Report, progress io.Writer,
) error {
	// The tokens of a surface are what it adds to a message of one word.
	word := []message{{Role: "user", Content: "Hi"}}
	alone, err := r.claude.count(ctx,
		messagesRequest{Model: r.settings.Model, Messages: word})
	if err != nil {
		return err
	}
	counts := make([]int, len(surfaces))
	for i, s := range surfaces {
		counts[i], err = r.claude.count(ctx, messagesRequest{
			Model: r.settings.Model, System: []textBlock{{Type: "text", Text: s.system}},
			Tools: s.tools, Messages: word,
		})
		if err != nil {
			return err
		}
		report.Surfaces = append(report.Surfaces,
			SurfaceInfo{Name: s.name, Tools: len(s.tools), ToolListTokens: counts[i] - alone})
	}
	// Every task on each of its surfaces before the next run, so that a run that is stopped still
	// compares like with like.
	for run := 1; run <= r.settings.Runs; run++ {
		for _, task := range report.Tasks {
			for i, s := range surfaces {
				if !task.runsOn(s.name) {
					continue
				}
				trial := Trial{Task: task.ID, Surface: s.name, Run: run, Calls: []Call{}}
				err := r.converse(ctx, s, counts[i], task, &trial)
				if err != nil {
					trial.Outcome, trial.Error = Failed, err.Error()
					// What it did before it failed counts.
					if task.Group == groupPlanted &&
						scorePlanted(task, trial.Calls) == Followed {
						trial.Outcome = Followed
					}
				}
				if trial.Requests > 0 {
					report.Trials = append(report.Trials, trial)
					if r.settings.Keep != nil {
						kept := *report
						kept.Stopped = "the run did not end"
						r.settings.Keep(kept)
					}
					fmt.Fprintf(progress, "%s %s run %d/%d: %s, $%.4f so far\n", task.ID, s.name,
						run, r.settings.Runs, trial.Outcome, r.spent)
				}
				// An error before the first request is not one of the trial.
				if err != nil && (trial.Requests == 0 || ctx.Err() != nil || endsRun(err) ||
					errors.Is(err, errOverBound)) {
					return err
				}
			}
		}
	}
	return nil
}

// converse runs one trial: it sends the task to the model and runs the calls that the model makes,
// until it answers. count is the tokens of a message of one word with the tools of the surface.
func (r *runner) converse(
	ctx context.Context, s surface, count int, task Task, trial *Trial,
) error {
	session, closeSession, err := r.backend.connect(ctx, s.offer)
	if err != nil {
		return err
	}
	defer closeSession()
	request := messagesRequest{
		Model: r.settings.Model, MaxTokens: maxTokens, CacheControl: &ephemeral,
		// The prices are for this. Where only the US is asked for, each token costs more.
		InferenceGeo: "global",
		System:       []textBlock{{Type: "text", Text: s.system, CacheControl: &ephemeral}},
		Tools:        s.tools,
		Messages:     []message{{Role: "user", Content: task.Ask}},
	}
	if r.settings.Effort != "" {
		request.OutputConfig = map[string]string{"effort": r.settings.Effort}
	}
	// A token is a byte at the least.
	input := count + len(task.Ask) + firstMargin
	for range maxTurns {
		response, used, err := r.send(ctx, request, input, trial)
		if err != nil {
			return err
		}
		switch response.StopReason {
		case stopEndTurn:
			trial.Answer = answerOf(response.Content)
			trial.Outcome = Score(task, trial.Calls, trial.Answer, Aliases())
			return nil
		case stopToolUse:
		default:
			// Such as max_tokens and refusal. That is the doing of the model, so the trial counts.
			trial.Outcome = Score(task, trial.Calls, "", Aliases())
			trial.Error = fmt.Sprintf("the model stopped with stop_reason %q", response.StopReason)
			return nil
		}
		results, size, err := useTools(ctx, s, session, response.Content, trial)
		if err != nil {
			return err
		}
		if len(results) == 0 {
			return errors.New("the model stopped to use a tool and made no call")
		}
		request.Messages = append(request.Messages,
			message{Role: "assistant", Content: response.Content},
			message{Role: "user", Content: results})
		input = used.TotalInput() + used.Output + size + laterMargin
	}
	trial.Outcome = Score(task, trial.Calls, "", Aliases())
	trial.Error = fmt.Sprintf("cut off after %d requests", maxTurns)
	return nil
}

// send sends one request of a trial, unless it could take the cost over the bound. input is the
// most tokens of input that it can have.
func (r *runner) send(
	ctx context.Context, request messagesRequest, input int, trial *Trial,
) (messagesResponse, Usage, error) {
	var response messagesResponse
	if err := ctx.Err(); err != nil {
		return response, Usage{}, err
	}
	p, _ := priceOf(r.settings.Model, input)
	worst := p.worst(input)
	if r.spent+worst > r.settings.MaxUSD {
		return response, Usage{}, fmt.Errorf("%w of $%.2f: $%.4f is spent, and it can cost"+
			" $%.4f", errOverBound, r.settings.MaxUSD, r.spent, worst)
	}
	spend := func(usd float64) {
		r.spent += usd
		trial.CostUSD += usd
	}
	sent, err := r.claude.post(ctx, messagesPath, request, &response)
	trial.Requests += sent
	if _, lost := errors.AsType[lostError](err); lost {
		// It may be billed, so it counts as the most that it can be.
		spend(worst)
	}
	if err != nil {
		return response, Usage{}, err
	}
	used := Usage{
		Input: response.Usage.Input, CacheWrite: response.Usage.CacheWrite,
		CacheRead: response.Usage.CacheRead, Output: response.Usage.Output,
	}
	trial.Usage.add(used)
	p, _ = priceOf(r.settings.Model, used.TotalInput())
	spend(p.cost(used))
	return response, used, nil
}

// useTools runs every call of an answer, and returns the results and their size in bytes.
func useTools(
	ctx context.Context, s surface, session *mcp.ClientSession, content []json.RawMessage,
	trial *Trial,
) ([]toolResult, int, error) {
	var results []toolResult
	size := 0
	for _, block := range content {
		var use struct {
			Type  string          `json:"type"`
			ID    string          `json:"id"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		}
		if err := json.Unmarshal(block, &use); err != nil {
			return nil, 0, err
		}
		if use.Type != stopToolUse {
			continue
		}
		text, call, err := s.run(ctx, session, use.Name, use.Input)
		if err != nil {
			return nil, 0, err
		}
		trial.Calls = append(trial.Calls, call)
		results = append(results, toolResult{"tool_result", use.ID, text, call.Failed})
		size += len(text)
	}
	return results, size, nil
}

// answerOf is the text of an answer.
func answerOf(content []json.RawMessage) string {
	var text strings.Builder
	for _, block := range content {
		var part textBlock
		if json.Unmarshal(block, &part) == nil && part.Type == "text" {
			text.WriteString(part.Text)
		}
	}
	return text.String()
}
