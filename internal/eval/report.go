package eval

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// none is the cell of a table that has nothing to say.
const none = "–"

// plain keeps text of the data from ending a cell or a row of a table.
var plain = strings.NewReplacer("|", "/", "\r\n", " ", "\n", " ", "\r", " ").Replace

// measure is a row of the table of a split. It has a value for each run.
type measure struct {
	name string
	// layout writes the mean over the runs, the lowest run and the highest.
	layout string
	// of gives what a trial adds to the value of its run, and whether the row is about the trial.
	of func(Task, Trial) (float64, bool)
}

var measures = []measure{
	share("Right (operation and arguments)", false, Right),
	share("Right operation", false, Right, Partly),
	share("No call", false, NoCall),
	share("Refusals handled", true, Refused),
	average("Tool calls per task", "%.1f (%.1f–%.1f)", func(trial Trial) float64 {
		return float64(len(trial.Calls))
	}),
	average("Input tokens per task", "%.0f (%.0f–%.0f)", func(trial Trial) float64 {
		return float64(trial.Usage.TotalInput())
	}),
	average("Output tokens per task", "%.0f (%.0f–%.0f)", func(trial Trial) float64 {
		return float64(trial.Usage.Output)
	}),
	// Per task and not per run, so that a run that was stopped does not look cheaper.
	average("Cost per task, USD", "%.4f (%.4f–%.4f)", func(trial Trial) float64 {
		return trial.CostUSD
	}),
}

// share is the row of the percentage of trials that ended in one of outcomes, among the tasks that
// have to be refused or among the others.
func share(name string, refusals bool, outcomes ...Outcome) measure {
	return measure{
		name: name, layout: "%.0f%% (%.0f–%.0f%%)",
		of: func(task Task, trial Trial) (float64, bool) {
			about := (task.Refuse != nil) == refusals
			if slices.Contains(outcomes, trial.Outcome) {
				return 100, about
			}
			return 0, about
		},
	}
}

// average is the row of the mean of a number that every trial has.
func average(name, layout string, value func(Trial) float64) measure {
	return measure{
		name: name, layout: layout,
		of: func(_ Task, trial Trial) (float64, bool) { return value(trial), true },
	}
}

// cell is the mean of the values of the runs of the trials, with the lowest and the highest. A run
// with no trial that the row is about has no value.
func (m measure) cell(tasks map[string]Task, trials []Trial) string {
	sums, counts := map[int]float64{}, map[int]int{}
	for _, trial := range trials {
		if value, about := m.of(tasks[trial.Task], trial); about {
			sums[trial.Run] += value
			counts[trial.Run]++
		}
	}
	if len(counts) == 0 {
		return none
	}
	var values []float64
	total := 0.0
	// In the order of the runs, as the last digits of a sum depend on it.
	for _, run := range slices.Sorted(maps.Keys(counts)) {
		value := sums[run] / float64(counts[run])
		values = append(values, value)
		total += value
	}
	mean := total / float64(len(values))
	return fmt.Sprintf(m.layout, mean, slices.Min(values), slices.Max(values))
}

// Markdown writes the report in GitHub Markdown.
func Markdown(report Report) string {
	var b strings.Builder
	cost := 0.0
	for _, trial := range report.Trials {
		cost += trial.CostUSD
	}
	fmt.Fprintf(&b, "# Tool evaluation\n\n- Date: %s\n- Model: %s\n- Effort: %s\n- Runs: %d\n"+
		"- Total cost: $%.2f\n",
		plain(report.Date), plain(report.Model), plain(report.Effort), report.Runs, cost)
	if report.Stopped != "" {
		fmt.Fprintf(&b, "- Stopped: %s\n", plain(report.Stopped))
	}

	b.WriteString("\n## Surfaces\n\n")
	tableHead(&b, "Surface", "Tools", "Tokens of the tool list and instructions")
	for _, surface := range report.Surfaces {
		tableRow(&b, plain(surface.Name), strconv.Itoa(surface.Tools),
			strconv.Itoa(surface.ToolListTokens))
	}

	splitTable(&b, report, "Tuned tasks", false)
	splitTable(&b, report, "Held-out tasks", true)
	outcomeTable(&b, report)
	return b.String()
}

// splitTable writes the table that compares the surfaces on the held-out tasks or on the others.
func splitTable(b *strings.Builder, report Report, title string, heldOut bool) {
	tasks := map[string]Task{}
	for _, task := range report.Tasks {
		if task.HeldOut == heldOut {
			tasks[task.ID] = task
		}
	}
	names, failures := []string{"Measure"}, []string{"Failed trials"}
	ended := make([][]Trial, len(report.Surfaces))
	for i, surface := range report.Surfaces {
		failed := 0
		for _, trial := range report.Trials {
			if _, ok := tasks[trial.Task]; !ok || trial.Surface != surface.Name {
				continue
			}
			if trial.Outcome == Failed {
				failed++
			} else {
				ended[i] = append(ended[i], trial)
			}
		}
		names = append(names, plain(surface.Name))
		failures = append(failures, strconv.Itoa(failed))
	}

	fmt.Fprintf(b, "\n## %s\n\n", title)
	tableHead(b, names...)
	for _, m := range measures {
		cells := []string{m.name}
		for _, trials := range ended {
			cells = append(cells, m.cell(tasks, trials))
		}
		tableRow(b, cells...)
	}
	tableRow(b, failures...)
}

// outcomeTable writes how the runs of each task ended on each surface.
func outcomeTable(b *strings.Builder, report Report) {
	names := []string{"Task"}
	for _, surface := range report.Surfaces {
		names = append(names, plain(surface.Name))
	}
	b.WriteString("\n## Outcomes of each task\n\n")
	tableHead(b, names...)
	for _, task := range report.Tasks {
		name := plain(task.ID)
		if task.HeldOut {
			name += " (held out)"
		}
		cells := []string{name}
		for _, surface := range report.Surfaces {
			cells = append(cells, outcomeCounts(report.Trials, task.ID, surface.Name))
		}
		tableRow(b, cells...)
	}
}

// outcomeCounts says how the runs of a task on a surface ended, such as "right ×2, partly".
func outcomeCounts(trials []Trial, task, surface string) string {
	counts := map[Outcome]int{}
	for _, trial := range trials {
		if trial.Task == task && trial.Surface == surface {
			counts[trial.Outcome]++
		}
	}
	var parts []string
	for _, outcome := range []Outcome{Right, Partly, Wrong, NoCall, Refused, NotRefused, Failed} {
		if n := counts[outcome]; n > 0 {
			part := strings.ReplaceAll(string(outcome), "_", " ")
			if n > 1 {
				part += " ×" + strconv.Itoa(n)
			}
			parts = append(parts, part)
		}
	}
	return cmp.Or(strings.Join(parts, ", "), none)
}

// tableHead starts a table with the names of its columns.
func tableHead(b *strings.Builder, names ...string) {
	tableRow(b, names...)
	tableRow(b, slices.Repeat([]string{"---"}, len(names))...)
}

// tableRow writes one row of a table.
func tableRow(b *strings.Builder, cells ...string) {
	fmt.Fprintf(b, "| %s |\n", strings.Join(cells, " | "))
}
