package eval

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"text/tabwriter"
)

// The assumptions of the estimate, which calls nothing and so cannot know better.
const (
	bytesPerToken = 3
	askTokens     = 100
	// answerTokens is the output of one request, thinking included.
	answerTokens = 500
	// resultTokens is what the result of the calls of one answer adds.
	resultTokens = 1000
)

// requestsPerTask is how many requests a task is assumed to take on each surface: the server
// surface has to find an operation before it runs it.
var requestsPerTask = map[string]int{surfaceServer: 5, surfaceBaseline: 3}

// estimateTrials is what trials of so many requests each are estimated to use and cost, on a
// surface whose tools and instructions are prefix tokens. Those are written to the cache by the
// first trial and read after that. What a request adds is written once and read by the later
// requests of its trial.
func estimateTrials(model string, prefix, requests, trials int) (Usage, float64) {
	var total Usage
	cost := 0.0
	for trial := range trials {
		history := 0
		for request := range requests {
			added := askTokens
			if request > 0 {
				added = answerTokens + resultTokens
			}
			one := Usage{CacheRead: prefix + history, CacheWrite: added, Output: answerTokens}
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

// Estimate says what a run is likely to cost, and what that rests on. It calls nothing and needs
// no key.
func (e *Evaluation) Estimate() string {
	s := e.settings
	var b strings.Builder
	fmt.Fprintf(&b, "Estimate, made without a call to the model API.\n\n"+
		"Model %s, effort %s, %d tasks, %d runs.\n\nAssumptions:\n",
		s.Model, cmp.Or(s.Effort, "default"), len(e.tasks), s.Runs)
	fmt.Fprintf(&b, "- %d bytes of tools and instructions are one token\n", bytesPerToken)
	fmt.Fprintf(&b, "- a task takes %d requests on the server surface and %d on the baseline\n",
		requestsPerTask[surfaceServer], requestsPerTask[surfaceBaseline])
	fmt.Fprintf(&b, "- each request answers with %d output tokens, thinking included,"+
		" whatever the effort\n", answerTokens)
	fmt.Fprintf(&b, "- a request is %d tokens, and the results of its calls add %d\n",
		askTokens, resultTokens)
	b.WriteString("- the tools and instructions are written to the cache once and read after" +
		" that, and what a task adds is written once and read by its later requests\n")
	for _, p := range prices[s.Model] {
		size := ""
		if p.upTo < math.MaxInt {
			size = fmt.Sprintf(" for a request of at most %d input tokens", p.upTo)
		}
		fmt.Fprintf(&b, "- per million tokens%s: input $%.2f, cache write $%.2f, cache read"+
			" $%.2f, output $%.2f\n", size, p.input, p.cacheWrite, p.cacheRead, p.output)
	}
	b.WriteString("\n")

	table := tabwriter.NewWriter(&b, 0, 0, 2, ' ', tabwriter.AlignRight)
	fmt.Fprintln(table,
		"Surface\tTools\tTokens of tool list\tInput tokens\tOutput tokens\tUSD\t")
	total := 0.0
	for _, surface := range e.surfaces {
		// Tools are made of strings and of schemas that are JSON, which can always be written.
		tools, _ := json.Marshal(surface.tools)
		prefix := (len(surface.system) + len(tools)) / bytesPerToken
		usage, cost := estimateTrials(s.Model, prefix, requestsPerTask[surface.name],
			len(e.tasks)*s.Runs)
		total += cost
		fmt.Fprintf(table, "%s\t%d\t%d\t%d\t%d\t%.2f\t\n", surface.name, len(surface.tools),
			prefix, usage.TotalInput(), usage.Output, cost)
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
