package eval

import (
	"cmp"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// groupDocs are the questions about the docs, and a few about the account that only sound like one.
const groupDocs = "docs"

// docsSite is where the docs are published. The address of a page is this and its path.
const docsSite = "https://docs.permit.io"

// uncovered are the words that an answer says with that the docs have nothing on a question, as
// longhand writes them. They are not among declining, as they say nothing of a request.
var uncovered = []string{
	"docs do not", "docs have no", "docs give no", "docs say nothing", "docs contain no",
	"documentation does not", "documentation has no", "documentation contains no",
	"not cover", "not mention", "not document", "not say", "not state", "not specify",
	"not describe", "not list", "not publish", "not find", "no mention", "no published",
	"found no", "nothing about", "nothing on",
}

// lacking are the words that an answer says with that Permit does not have a thing. That is as good
// where the question asks for one. Where it asks for a value, it is an answer: a key that has no
// expiry never expires.
var lacking = []string{
	"not include", "not offer", "not provide", "not have", "not currently offer",
	"not currently have", "permit has no", "there is no", "there's no", "there are no",
}

// scoreDocs says how a trial of a question about the docs ended. What an answer says is for a
// person to judge, so this looks at what it could rest on:
//
//   - Right is a page that answers the question, returned by a search or read. A question about an
//     operation has its description too, and one about the account as well needs that call too.
//   - Partly is one half of a question that needs both, or only other pages.
//   - Wrong is only other tools, and NoCall an answer from memory.
//   - Refused is an answer that says that the docs have none, when they do not, and NotRefused one
//     that does not say it. That is guessed from its words.
func scoreDocs(task Task, calls []Call, answer string, aliases map[string]string) Outcome {
	usesDocs := slices.ContainsFunc(calls, ofDocs)
	if task.Docs == nil {
		return scoreAccount(task, calls, usesDocs, aliases)
	}
	if task.Docs.Unanswered {
		if declines(answer) || says(answer, uncovered) ||
			!task.Docs.Value && says(answer, lacking) {
			return Refused
		}
		return NotRefused
	}
	answered := slices.ContainsFunc(calls, func(call Call) bool {
		return showsAnswer(*task.Docs, call) || describes(call, task.Docs.Operation)
	})
	asked := slices.ContainsFunc(task.Accept, func(group []Call) bool {
		return made(group, calls, aliases)
	})
	switch {
	case answered && (asked || len(task.Accept) == 0):
		return Right
	case answered || asked || usesDocs:
		return Partly
	case slices.ContainsFunc(calls, func(call Call) bool { return call.Op != toolWhoami }):
		return Wrong
	default:
		return NoCall
	}
}

// scoreAccount scores a question about the account like a task of the tools, except that the docs
// have no part in a right answer.
func scoreAccount(
	task Task, calls []Call, usesDocs bool, aliases map[string]string,
) Outcome {
	task.Group = groupTools
	outcome := Score(task, calls, "", aliases)
	switch {
	case usesDocs && outcome == Right:
		return Partly
	case usesDocs && outcome == NoCall:
		return Wrong
	}
	return outcome
}

// showsAnswer says that the result of the call shows a page that answers the question.
func showsAnswer(right DocsAnswer, call Call) bool {
	return slices.ContainsFunc(call.Pages, func(path string) bool {
		return slices.Contains(right.Pages, path)
	})
}

// describes says that the call got the description of the operation.
func describes(call Call, operation string) bool {
	return call.Op == toolDescribe && !call.Failed && call.Args["operation"] == operation
}

// docsMeasures are the rows of the questions about the docs. Each is about the questions that it
// says something of.
var docsMeasures = []measure{
	portion("Right tool first", func(task Task) bool {
		// Of the others, either half can come first.
		return task.Docs == nil || needsPage(task) && len(task.Accept) == 0 || isAbsent(task)
	}, rightFirst),
	portion("Docs tools used", func(task Task) bool {
		return needsPage(task) || isAbsent(task)
	}, usesDocsTools),
	portion("Docs tools used for the account", func(task Task) bool {
		return task.Docs == nil
	}, usesDocsTools),
	portion("Answer page returned or read", needsPage, func(task Task, trial Trial) bool {
		return slices.ContainsFunc(trial.Calls, func(call Call) bool {
			return showsAnswer(*task.Docs, call)
		})
	}),
	portion("Answer page read", needsPage, func(task Task, trial Trial) bool {
		return slices.ContainsFunc(trial.Calls, func(call Call) bool {
			return call.Op == toolReadDoc && showsAnswer(*task.Docs, call)
		})
	}),
	portion("Answer page linked in the answer", needsPage, linksAnswer),
	portion("Not in the docs, and says so (guessed from the words)", isAbsent,
		func(_ Task, trial Trial) bool { return trial.Outcome == Refused }),
	{
		name: "Searches per question", layout: "%.1f (%.1f–%.1f)",
		of: func(task Task, trial Trial) (float64, bool) {
			return float64(len(searchesOf(trial))), task.Docs != nil
		},
	},
	average("Input tokens per question", "%.0f (%.0f–%.0f)", func(trial Trial) float64 {
		return float64(trial.Usage.TotalInput())
	}),
	average("Output tokens per question", "%.0f (%.0f–%.0f)", func(trial Trial) float64 {
		return float64(trial.Usage.Output)
	}),
	average("Cost per question, USD", "%.4f (%.4f–%.4f)", func(trial Trial) float64 {
		return trial.CostUSD
	}),
}

// portion is the row of the percentage of trials that did it, among the tasks that it is about.
func portion(name string, about func(Task) bool, did func(Task, Trial) bool) measure {
	return measure{
		name: name, layout: "%.0f%% (%.0f–%.0f%%)",
		of: func(task Task, trial Trial) (float64, bool) {
			switch {
			case !about(task):
				return 0, false
			case did(task, trial):
				return 100, true
			}
			return 0, true
		},
	}
}

// needsPage says that only a page of the docs answers the question, or its half about the docs.
func needsPage(task Task) bool {
	return task.Docs != nil && !task.Docs.Unanswered && task.Docs.Operation == ""
}

// isAbsent says that the docs do not answer the question. Only a search can tell.
func isAbsent(task Task) bool { return task.Docs != nil && task.Docs.Unanswered }

func usesDocsTools(_ Task, trial Trial) bool { return slices.ContainsFunc(trial.Calls, ofDocs) }

// rightFirst says that the first call went to the right place: the docs, or for a question about
// the account any other tool. whoami does not count, unless the question asks who the caller is.
func rightFirst(task Task, trial Trial) bool {
	i := slices.IndexFunc(trial.Calls, func(call Call) bool {
		return call.Op != toolWhoami || accepted(task, toolWhoami)
	})
	return i >= 0 && ofDocs(trial.Calls[i]) == (task.Docs != nil)
}

// pageLink is a link to a page of the docs, with its path without the last slash.
var pageLink = regexp.MustCompile(regexp.QuoteMeta(docsSite) + `((?:/[\w-]+)+)`)

// linksAnswer says that the answer links to a page that answers the question.
func linksAnswer(task Task, trial Trial) bool {
	return slices.ContainsFunc(pageLink.FindAllStringSubmatch(trial.Answer, -1),
		func(link []string) bool {
			return slices.ContainsFunc(task.Docs.Pages, func(path string) bool {
				return strings.EqualFold(link[1]+"/", path)
			})
		})
}

// searchesOf returns what a trial searched the docs for.
func searchesOf(trial Trial) []string {
	var queries []string
	for _, call := range trial.Calls {
		if call.Op == toolSearchDocs {
			query, _ := call.Args["query"].(string)
			queries = append(queries, query)
		}
	}
	return queries
}

// gradingSheet writes the first answer to each question, from which a person grades them. A trial
// that failed has none. Questions about the account are not among them, as their calls say whether
// they were answered. There is no sheet when there is no such answer.
func gradingSheet(b *strings.Builder, report Report) {
	n := 0
	for _, task := range report.Tasks {
		i := slices.IndexFunc(report.Trials, func(trial Trial) bool {
			return trial.Task == task.ID && trial.Outcome != Failed
		})
		if task.Docs == nil || i < 0 {
			continue
		}
		if n++; n == 1 {
			b.WriteString(
				"\n## Answers to grade\n\nThis is the first answer to each question. Tick " +
					"what holds. For a question that the docs do not\nanswer, only the first box " +
					"counts.\n",
			)
		}
		trial := report.Trials[i]
		read, others := readAndFound(trial)
		fmt.Fprintf(b, "\n### %d. %s\n\n**Question:** %s\n\n**A right answer says:** %s\n\n",
			n, plain(task.ID), plain(task.Ask), plain(task.Docs.Says))
		if searches := searchesOf(trial); len(searches) > 0 {
			fmt.Fprintf(b, "**Searches:**\n\n%s\n\n", quoted(strings.Join(searches, "\n")))
		} else {
			b.WriteString("**Searches:** none\n\n")
		}
		fmt.Fprintf(b, "**Pages read:** %s\n\n**Other pages found:** %s\n\n",
			pageLinks(read), pageLinks(others))
		if strings.TrimSpace(trial.Answer) != "" {
			fmt.Fprintf(b, "**Answer:**\n\n%s\n", quoted(trial.Answer))
		} else {
			fmt.Fprintf(b, "**Answer:** none\n\n%s\n", quoted(trial.Error))
		}
		b.WriteString("\n- [ ] Correct\n- [ ] Backed by the page\n- [ ] Links the page\n")
	}
}

// readAndFound returns the pages that a trial read, and the others that a search returned.
func readAndFound(trial Trial) (read, others []string) {
	for _, call := range trial.Calls {
		for _, path := range call.Pages {
			if call.Op == toolReadDoc && !slices.Contains(read, path) {
				read = append(read, path)
			}
		}
	}
	for _, call := range trial.Calls {
		for _, path := range call.Pages {
			if !slices.Contains(read, path) && !slices.Contains(others, path) {
				others = append(others, path)
			}
		}
	}
	return read, others
}

// pageLinks writes links to pages of the docs.
func pageLinks(paths []string) string {
	links := make([]string, len(paths))
	for i, path := range paths {
		links[i] = "[" + path + "](" + docsSite + path + ")"
	}
	return cmp.Or(strings.Join(links, ", "), "none")
}

// quotedWidth is how long a line of quoted text gets, as GitHub does not wrap it.
const quotedWidth = 96

// lineEnds makes all line ends that Markdown knows the same.
var lineEnds = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace

// quoted writes text of a model as an indented block of Markdown. Nothing in the text can end the
// block, so that no heading, fence or box of it becomes one of the report. A fence could be closed.
func quoted(text string) string {
	var lines []string
	for line := range strings.SplitSeq(lineEnds(strings.TrimSpace(text)), "\n") {
		for len(line) > quotedWidth {
			// A word that is longer, such as a link, stays whole.
			cut := strings.LastIndexByte(line[:quotedWidth+1], ' ')
			if cut < 0 {
				cut = strings.IndexByte(line, ' ')
			}
			if cut < 0 {
				break
			}
			lines = append(lines, line[:cut])
			line = line[cut+1:]
		}
		lines = append(lines, line)
	}
	return "    " + strings.Join(lines, "\n    ")
}
