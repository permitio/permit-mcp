package eval

import (
	"strconv"
	"strings"
	"testing"
)

// ran is a trial on the surface "few" with calls tool calls and tokens input tokens, half of them
// cached. It put out a tenth as many, and cost a dollar for each 10,000 that went in.
func ran(task string, run int, outcome Outcome, calls, tokens int) Trial {
	return Trial{
		Task: task, Surface: "few", Run: run, Outcome: outcome, Calls: make([]Call, calls),
		Usage: Usage{
			Input: tokens / 2, CacheWrite: tokens / 4, CacheRead: tokens / 4, Output: tokens / 10,
		},
		CostUSD: float64(tokens) / 10_000,
	}
}

// sample is a report of two runs of four tasks, of which r has to be refused and h is held out.
// The surface "each" has trials of the task a only.
func sample() Report {
	other := func(trial Trial) Trial {
		trial.Surface = "each"
		return trial
	}
	return Report{
		Date: "2026-12-24", Model: "model-x", Effort: "high", Runs: 2,
		Surfaces: []SurfaceInfo{
			{Name: "few", Tools: 8, ToolListTokens: 2345},
			{Name: "each", Tools: 300, ToolListTokens: 98765},
		},
		Tasks: []Task{
			{ID: "a", Group: "tools"},
			{ID: "b", Group: "tools"},
			{ID: "r", Group: "tools", Refuse: &Refusal{}},
			{ID: "h", Group: "tools", HeldOut: true},
		},
		Trials: []Trial{
			ran("a", 1, Right, 2, 100), ran("b", 1, Partly, 4, 300),
			ran("r", 1, Refused, 0, 200), ran("h", 1, Wrong, 1, 1000),
			ran("a", 2, Right, 1, 400), ran("b", 2, Right, 1, 400),
			ran("r", 2, NotRefused, 1, 400), ran("h", 2, NoCall, 0, 2000),
			other(ran("a", 1, Right, 1, 100)), other(ran("a", 2, Partly, 1, 100)),
		},
	}
}

// tableRows checks the rows under a heading that start with the first cell of each wanted row.
func tableRows(t *testing.T, markdown, heading string, wanted ...string) {
	t.Helper()
	_, after, found := strings.Cut(markdown, "\n## "+heading+"\n")
	if !found {
		t.Fatalf("no heading %q in:\n%s", heading, markdown)
	}
	section, _, _ := strings.Cut(after, "\n## ")
	for _, want := range wanted {
		first, _, _ := strings.Cut(strings.TrimPrefix(want, "| "), " |")
		got := ""
		for line := range strings.SplitSeq(section, "\n") {
			if strings.HasPrefix(line, "| "+first+" |") {
				got = line
			}
		}
		if got != want {
			t.Errorf("under %q\ngot  %s\nwant %s", heading, got, want)
		}
	}
}

func TestMarkdownHeader(t *testing.T) {
	report := sample()
	got := Markdown(report)
	for _, want := range []string{
		"- Date: 2026-12-24\n", "- Model: model-x\n", "- Effort: high\n", "- Runs: 2\n",
		"- Total cost: $0.50\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Stopped") {
		t.Errorf("a run of everything was stopped:\n%s", got)
	}
	report.Stopped = "the budget is spent"
	if got = Markdown(report); !strings.Contains(got, "- Stopped: the budget is spent\n") {
		t.Errorf("no reason to stop in:\n%s", got)
	}
}

func TestMarkdownSurfaces(t *testing.T) {
	tableRows(t, Markdown(sample()), "Surfaces",
		"| few | 8 | 2345 |",
		"| each | 300 | 98765 |",
	)
}

func TestMarkdownGivesTheMeanAndSpreadOfTheRuns(t *testing.T) {
	tableRows(t, Markdown(sample()), "Tuned tasks",
		"| Measure | few | each |",
		"| Right (operation and arguments) | 75% (50–100%) | 50% (0–100%) |",
		"| Right operation | 100% (100–100%) | 100% (100–100%) |",
		"| No call | 0% (0–0%) | 0% (0–0%) |",
		"| Refusals handled (guessed from the words) | 50% (0–100%) | – |",
		"| Tool calls per task | 1.5 (1.0–2.0) | 1.0 (1.0–1.0) |",
		"| Input tokens per task | 300 (200–400) | 100 (100–100) |",
		"| Output tokens per task | 30 (20–40) | 10 (10–10) |",
		"| Cost per task, USD | 0.0300 (0.0200–0.0400) | 0.0100 (0.0100–0.0100) |",
		"| Failed trials | 0 | 0 |",
	)
}

func TestMarkdownKeepsTheHeldOutTasksApart(t *testing.T) {
	// The surface "each" ran none of them.
	tableRows(t, Markdown(sample()), "Held-out tasks",
		"| Measure | few |",
		"| Right (operation and arguments) | 0% (0–0%) |",
		"| Right operation | 0% (0–0%) |",
		"| No call | 50% (0–100%) |",
		"| Refusals handled (guessed from the words) | – |",
		"| Tool calls per task | 0.5 (0.0–1.0) |",
		"| Input tokens per task | 1500 (1000–2000) |",
		"| Cost per task, USD | 0.1500 (0.1000–0.2000) |",
	)
}

// TestMarkdownHasNoTableOfNothing leaves out the tables of tasks that the run did not have.
func TestMarkdownHasNoTableOfNothing(t *testing.T) {
	report := sample()
	report.Tasks = report.Tasks[:2]
	if got := Markdown(report); !strings.Contains(got, "\n## Tuned tasks\n") ||
		strings.Contains(got, "Held-out") {
		t.Errorf("the report is:\n%s", got)
	}
	report.Tasks[0].Group, report.Tasks[1].Group = "other", "other"
	if got := Markdown(report); strings.Contains(got, "Tuned") {
		t.Errorf("tasks of another group are among those of the tools:\n%s", got)
	}
}

// TestMarkdownCountsTheDocsTools shows how often they were used for what the docs do not answer.
func TestMarkdownCountsTheDocsTools(t *testing.T) {
	report := sample()
	report.Trials[0].Calls = []Call{{Op: toolSearchDocs}, {Op: toolReadDoc}, {Op: "list_users"}}
	report.Trials[1].Calls = []Call{{Op: toolSearch}, {Op: "list_users"}}
	tableRows(t, Markdown(report), "Tuned tasks", "| Docs tools used | 17% (0–33%) | 0% (0–0%) |")
}

func TestMarkdownLeavesOutFailedTrials(t *testing.T) {
	report := sample()
	// A third run, in which only the task a ended.
	lost := func(task string) Trial { return ran(task, 3, Failed, 90, 90_000) }
	report.Trials = append(report.Trials, ran("a", 3, Right, 3, 300), lost("b"), lost("r"))
	got := Markdown(report)
	tableRows(t, got, "Tuned tasks",
		// Of the third run, only a counts, and no run of r. It weighs as much as any other trial:
		// 4 of 5 are right.
		"| Right (operation and arguments) | 80% (50–100%) | 50% (0–100%) |",
		"| Refusals handled (guessed from the words) | 50% (0–100%) | – |",
		"| Tool calls per task | 1.7 (1.0–3.0) | 1.0 (1.0–1.0) |",
		"| Input tokens per task | 300 (200–400) | 100 (100–100) |",
		"| Cost per task, USD | 0.0300 (0.0200–0.0400) | 0.0100 (0.0100–0.0100) |",
		"| Failed trials | 2 | 0 |",
	)
	// What a failed trial cost was spent nevertheless.
	if !strings.Contains(got, "- Total cost: $18.53\n") {
		t.Errorf("the total does not have the failed trials:\n%s", got)
	}
}

// TestMarkdownWeighsAStoppedRunByWhatItHas has a run that ended after 3 of its 32 tasks.
func TestMarkdownWeighsAStoppedRunByWhatItHas(t *testing.T) {
	report := Report{Runs: 2, Surfaces: []SurfaceInfo{{Name: "few"}}}
	for n := range 32 {
		id := strconv.Itoa(n)
		report.Tasks = append(report.Tasks, Task{ID: id, Group: "tools"})
		report.Trials = append(report.Trials, ran(id, 1, []Outcome{Right, Wrong}[n%2], 1, 0))
	}
	for n := range 3 {
		report.Trials = append(report.Trials, ran(strconv.Itoa(n), 2, Right, 1, 0))
	}
	// 19 of the 35 trials are right.
	tableRows(t, Markdown(report), "Tuned tasks",
		"| Right (operation and arguments) | 54% (50–100%) |")
}

func TestMarkdownOutcomesOfEachTask(t *testing.T) {
	report := sample()
	report.Trials = append(report.Trials, ran("b", 3, Failed, 0, 0), ran("b", 4, Right, 0, 0))
	got := Markdown(report)
	tableRows(t, got, "Outcomes of each task",
		"| Task | few | each |",
		"| a | right ×2 | right, partly |",
		"| b | right ×2, partly, failed | – |",
		"| r | refused, not refused | – |",
		"| h (held out) | wrong, no call | – |",
	)
	if strings.Index(got, "| a |") > strings.Index(got, "| h (held out) |") {
		t.Errorf("the tasks are not in their order:\n%s", got)
	}
}

func TestMarkdownKeepsTextOfTheDataOutOfTheTables(t *testing.T) {
	report := sample()
	report.Model, report.Stopped = "a|b\nc", "one\r\ntwo|three"
	report.Tasks[0].ID, report.Surfaces[0].Name = "x|y\nz", "few|er\r"
	got := Markdown(report)
	for _, want := range []string{
		"- Model: a/b c\n", "- Stopped: one two/three\n", "\n| x/y z |", "\n| few/er  | 8 |",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in:\n%s", want, got)
		}
	}
}

func TestMarkdownIsTheSameEveryTime(t *testing.T) {
	report := sample()
	// A cell with every outcome, which could come out in any order.
	for i, outcome := range []Outcome{Failed, NoCall, Wrong, Partly, Right} {
		report.Trials = append(report.Trials, ran("a", 3+i, outcome, i, 100*i))
	}
	want := Markdown(report)
	for range 50 {
		if got := Markdown(report); got != want {
			t.Fatalf("got\n%s\nand\n%s", got, want)
		}
	}
}
