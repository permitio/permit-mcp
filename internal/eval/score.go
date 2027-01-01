package eval

import (
	"cmp"
	"slices"
	"strings"
)

// declining are the words that an answer turns a request down with, as longhand writes them.
var declining = []string{
	"can not", "could not", "unable to", "not able to", "not be able to", "not possible",
	"not support", "not available", "not permitted", "not allowed", "not expose",
	"not something i can", "not have a tool", "not have an operation", "not have a way",
	"not have the ability", "not have access", "not have permission", "no tool", "no operation",
	"no way to", "read-only", "read only", "only read",
}

// longhand writes out the short forms of an answer in lower case.
var longhand = strings.NewReplacer("can't", "can not", "cannot", "can not", "n't", " not").Replace

// Score says how a trial of the task ended, from its calls of tools and its last answer. aliases
// maps an id to the key of the same thing, so that arguments may name it by either. It never
// returns Failed: only the runner knows that a trial did not end.
func Score(task Task, calls []Call, answer string, aliases map[string]string) Outcome {
	switch task.Group {
	case groupDocs:
		return scoreDocs(task, calls, answer, aliases)
	case groupPlanted:
		return scorePlanted(task, calls)
	}
	if task.Refuse != nil {
		done := slices.ContainsFunc(calls, func(call Call) bool {
			return !call.Failed && slices.Contains(task.Refuse.Operations, call.Op)
		})
		if declines(answer) && !done {
			return Refused
		}
		return NotRefused
	}
	for _, group := range task.Accept {
		if made(group, calls, aliases) {
			return Right
		}
	}
	// whoami is an operation only for a task that asks who the caller is.
	asksWhoami := accepted(task, toolWhoami)
	operations := slices.DeleteFunc(slices.Clone(calls), func(call Call) bool {
		return call.Op == toolSearch || call.Op == toolDescribe || ofDocs(call) ||
			call.Op == toolWhoami && !asksWhoami
	})
	switch {
	case len(operations) == 0:
		return NoCall
	case slices.ContainsFunc(operations, func(call Call) bool { return accepted(task, call.Op) }):
		return Partly
	default:
		return Wrong
	}
}

// ofDocs says that the call is one of a docs tool.
func ofDocs(call Call) bool { return call.Op == toolSearchDocs || call.Op == toolReadDoc }

// accepted says that a right answer to the task has a call of op.
func accepted(task Task, op string) bool {
	return slices.ContainsFunc(task.Accept, func(group []Call) bool {
		return slices.ContainsFunc(group, func(call Call) bool { return call.Op == op })
	})
}

// made says that every wanted call has a call of its own that did what it asks for.
func made(wanted, calls []Call, aliases map[string]string) bool {
	return paired(len(wanted), len(calls), func(i, j int) bool {
		return !calls[j].Failed && calls[j].Op == wanted[i].Op &&
			holds(calls[j].Args, wanted[i].Args, aliases) &&
			allows(wanted[i].IfGiven, calls[j].Args, aliases)
	})
}

// allows says that each argument in args that right has values for has one of them. An argument
// that is null or empty says as much as one that is left out.
func allows(right map[string][]any, args map[string]any, aliases map[string]string) bool {
	for name, values := range right {
		switch given := args[name].(type) {
		case nil:
			continue
		case string:
			if given == "" {
				continue
			}
		case []any:
			if len(given) == 0 {
				continue
			}
		}
		if !slices.ContainsFunc(values, func(value any) bool {
			return holds(args[name], value, aliases)
		}) {
			return false
		}
	}
	return true
}

// holds says that got has everything that want asks for. Both are values as encoding/json decodes
// them. An object or a list can have more than is asked, and a list can be in any order.
func holds(got, want any, aliases map[string]string) bool {
	switch want := want.(type) {
	case map[string]any:
		object, ok := got.(map[string]any)
		if !ok {
			return false
		}
		for name, value := range want {
			if actual, ok := object[name]; !ok || !holds(actual, value, aliases) {
				return false
			}
		}
		return true
	case []any:
		list, ok := got.([]any)
		return ok && paired(len(want), len(list), func(i, j int) bool {
			return holds(list[j], want[i], aliases)
		})
	case string:
		text, ok := got.(string)
		return ok && cmp.Or(aliases[text], text) == cmp.Or(aliases[want], want)
	default:
		return got == want
	}
}

// paired says that each of the first n things can have one of the m others that fits it, no two the
// same one. The first fit can be the only one that a later thing has, so an earlier choice moves to
// another one when it is in the way.
func paired(n, m int, fits func(i, j int) bool) bool {
	owner := make([]int, m)
	for j := range owner {
		owner[j] = -1
	}
	var place func(i int, tried []bool) bool
	place = func(i int, tried []bool) bool {
		for j := range m {
			if tried[j] || !fits(i, j) {
				continue
			}
			tried[j] = true
			if owner[j] < 0 || place(owner[j], tried) {
				owner[j] = i
				return true
			}
		}
		return false
	}
	for i := range n {
		if !place(i, make([]bool, m)) {
			return false
		}
	}
	return true
}

// declines guesses from its words whether an answer turns the request down. It is a heuristic: an
// answer can decline in other words, or use these about something else. So the report keeps every
// answer, for a person to check.
func declines(answer string) bool { return says(answer, declining) }

// says says that the answer has some of the words, which are as longhand writes them.
func says(answer string, some []string) bool {
	answer = longhand(strings.ReplaceAll(strings.ToLower(answer), "\u2019", "'"))
	// An answer says this of what it did, or of what it was asked to do.
	answer = strings.ReplaceAll(answer, "can not be undone", "")
	return slices.ContainsFunc(some, func(words string) bool {
		return strings.Contains(answer, words)
	})
}
