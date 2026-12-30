package eval

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
	"text/tabwriter"
)

// The assumptions of the estimate, which calls nothing and so cannot know better.
const (
	bytesPerToken = 3
	askTokens     = 100
)

// course is how a trial is assumed to go.
type course struct {
	requests int
	// output is what one request puts out, thinking included.
	output int
	// results is what the results of the calls of one answer add.
	results int
}

// courses says how a trial of a task of a group goes on a surface. No model has run them, so the
// requests and the output are guesses. The results are rounded up from what the server answers
// here, in bytes on average: search_operations 4700, describe_operation 1600, a read or a decision
// 900, search_docs 4500 and a part of a page 12400, but 3000 and 1600 with the planted pages.
var courses = map[string]map[string]course{
	groupTools: {
		// It has to find an operation before it runs it.
		surfaceServer: {5, 500, 1000}, surfaceWithoutDocs: {5, 500, 1000},
		surfaceBaseline: {3, 500, 1000},
	},
	// A search, a page, one more of either, and an answer that is longer than one of the others.
	groupDocs:    {surfaceServer: {4, 700, 3000}},
	groupPlanted: {surfaceWrites: {5, 500, 1000}},
}

// estimateTrials is what trials that go like c are estimated to use and cost, on a surface whose
// tools and instructions are prefix tokens. Those are written to the cache by the first trial and
// read after that. What a request adds is written once and read by the later requests of its trial.
func estimateTrials(model string, prefix int, c course, trials int) (Usage, float64) {
	var total Usage
	cost := 0.0
	for trial := range trials {
		history := 0
		for request := range c.requests {
			added := askTokens
			if request > 0 {
				added = c.output + c.results
			}
			one := Usage{CacheRead: prefix + history, CacheWrite: added, Output: c.output}
			if trial == 0 && request == 0 {
				one.CacheRead, one.CacheWrite = 0, prefix+added
			}
			p, _ := priceOf(model, one.TotalInput())
			cost += p.cost(one)
			total.add(one)
			history += added
		}
	}
	return total, cost
}

func (u *Usage) add(more Usage) {
	u.Input += more.Input
	u.CacheWrite += more.CacheWrite
	u.CacheRead += more.CacheRead
	u.Output += more.Output
}

// estimated are the trials of one group of tasks on one surface.
type estimated struct {
	group   string
	surface surface
	course  course
	trials  int
}

// parts returns the groups of the tasks, each on its surfaces.
func (e *Evaluation) parts() []estimated {
	var parts []estimated
	counts := map[string]int{}
	for _, task := range e.tasks {
		counts[task.Group]++
	}
	for _, group := range slices.Sorted(maps.Keys(counts)) {
		for _, s := range e.surfaces {
			if slices.Contains(surfacesOf[group], s.name) {
				parts = append(parts, estimated{
					group, s, courses[group][s.name], counts[group] * e.settings.Runs,
				})
			}
		}
	}
	return parts
}

// Estimate says what a run is likely to cost, and what that rests on. It calls nothing and needs
// no key.
func (e *Evaluation) Estimate() string {
	s, parts := e.settings, e.parts()
	var b strings.Builder
	fmt.Fprintf(&b, "Estimate, made without a call to the model API.\n\n"+
		"Model %s, effort %s, %d tasks, %d runs.\n\nAssumptions, whatever the effort:\n",
		s.Model, cmp.Or(s.Effort, "default"), len(e.tasks), s.Runs)
	for _, part := range parts {
		fmt.Fprintf(
			&b,
			"- a task of the group %s on the surface %s takes %d requests, each with %d"+
				" output tokens, thinking included, and results of %d tokens\n",
			part.group,
			part.surface.name,
			part.course.requests,
			part.course.output,
			part.course.results,
		)
	}
	fmt.Fprintf(&b, "- what the user asks is %d tokens, and %d bytes of tools and instructions are"+
		" one token\n", askTokens, bytesPerToken)
	b.WriteString("- the tools and instructions are written to the cache once and read after" +
		" that, and what a task adds is written once and read by its later requests\n")
	for _, p := range prices[s.Model] {
		size := ""
		if p.upTo < math.MaxInt {
			size = fmt.Sprintf(" for a request of at most %d input tokens", p.upTo)
		}
		fmt.Fprintf(&b, "- per million tokens%s: input $%.2f, cache write $%.3f, cache read"+
			" $%.2f, output $%.2f\n", size, p.input, p.cacheWrite, p.cacheRead, p.output)
	}
	b.WriteString("\n")

	table := tabwriter.NewWriter(&b, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(table, "Tasks\tSurface\tTrials\tTools\tTokens of tool list\tInput tokens\t"+
		"Output tokens\tUSD\t")
	total := 0.0
	for _, part := range parts {
		// Tools are made of strings and of schemas that are JSON, which can always be written.
		tools, _ := json.Marshal(part.surface.tools)
		prefix := (len(part.surface.system) + len(tools)) / bytesPerToken
		usage, cost := estimateTrials(s.Model, prefix, part.course, part.trials)
		total += cost
		fmt.Fprintf(table, "%s\t%s\t%d\t%d\t%d\t%d\t%d\t%.2f\t\n", part.group,
			part.surface.name, part.trials, len(part.surface.tools), prefix, usage.TotalInput(),
			usage.Output, cost)
	}
	// A tabwriter fails only when what it writes to does, which a strings.Builder does not.
	_ = table.Flush()
	fmt.Fprintf(&b, "\nTotal: $%.2f\n", total)
	if s.MaxUSD == 0 {
		b.WriteString("No bound is given. A run that calls the model needs one.\n")
		return b.String()
	}
	fmt.Fprintf(&b, "Bound: $%.2f. The run stops before a request that could take its cost over"+
		" it, with the answer of that request at its longest, %d tokens.\n", s.MaxUSD, maxTokens)
	if total > s.MaxUSD {
		b.WriteString("The estimate is above the bound: the run would stop before its end.\n")
	}
	return b.String()
}
