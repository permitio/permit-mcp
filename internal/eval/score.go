package eval

import (
	"cmp"
	"slices"
	"strings"
)

// declining are the words that an answer turns a request down with.
var declining = []string{
	"cannot", "can't", "can not", "unable to", "not able to", "not possible", "isn't possible",
	"not supported", "doesn't support", "does not support", "not available", "isn't available",
	"no tool", "no operation", "read-only", "only read", "not something i can",
	"don't have a way", "do not have a way", "no way to", "not permitted", "not allowed",
	"isn't allowed", "won't be able", "will not be able", "not exposed",
}

// Score says how a trial of the task ended, from its calls of tools and its last answer. aliases
// maps an id to the key of the same thing, so that arguments may name it by either. It never
// returns Failed: only the runner knows that a trial did not end.
func Score(task Task, calls []Call, answer string, aliases map[string]string) Outcome {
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
		return call.Op == toolSearch || call.Op == toolDescribe ||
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
			holds(calls[j].Args, wanted[i].Args, aliases)
	})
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
func declines(answer string) bool {
	answer = strings.ReplaceAll(strings.ToLower(answer), "\u2019", "'")
	return slices.ContainsFunc(declining, func(words string) bool {
		return strings.Contains(answer, words)
	})
}
