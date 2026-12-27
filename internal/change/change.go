// Package change computes what a write would do to an object, without sending it: the state after
// the write, the differences to the state before, and a form of a state to take a digest of.
//
// The values are decoded JSON whose numbers are json.Number. No function changes an argument, and
// what one returns can share the parts that stay the same with its arguments.
package change

import (
	"maps"
	"slices"
	"strings"
)

// Rules says where an update does something else than to replace each field that is sent.
type Rules struct {
	// Merge are the paths of the objects whose fields an update replaces one by one, so that those
	// it does not send stay. Everywhere else a sent object takes the place of the whole one.
	Merge []string
	// NullKeeps are the paths of the fields that null does not clear but leaves as they are.
	NullKeeps []string
}

// Update returns the state after an update that sends body.
func Update(before, body map[string]any, rules Rules) map[string]any {
	// The top level always merges.
	return rules.apply(nil, before, body, true)
}

// apply returns the object at path after body was sent to it.
func (r Rules) apply(path []string, before, body map[string]any, merge bool) map[string]any {
	after := map[string]any{}
	if merge {
		maps.Copy(after, before)
	}
	for name, sent := range body {
		at := append(path, name)
		old, had := before[name]
		switch object, isObject := sent.(map[string]any); {
		case sent == nil && matches(r.NullKeeps, at):
			if had {
				after[name] = old
			}
		case isObject:
			// Also an object that takes the place of the old one can have objects that merge.
			oldObject, wasObject := old.(map[string]any)
			after[name] = r.apply(at, oldObject, object, wasObject && matches(r.Merge, at))
		default:
			after[name] = sent
		}
	}
	return after
}

// matches reports whether one of the rules is the path. The names are compared one by one, because
// a key of a customer can have dots in it.
func matches(rules []string, path []string) bool {
	return slices.ContainsFunc(rules, func(rule string) bool {
		return slices.EqualFunc(strings.Split(rule, "."), path, func(wanted, name string) bool {
			return wanted == "*" || wanted == name
		})
	})
}

// Add returns the state after the items are added to the list of texts field.
func Add(before map[string]any, field string, items []any) map[string]any {
	list, _ := before[field].([]any)
	added, there := slices.Clone(list), textSet(list)
	for _, item := range items {
		if text, isText := item.(string); isText && !there[text] {
			added, there[text] = append(added, item), true
		}
	}
	return with(before, field, added, len(added) != len(list))
}

// Remove returns the state after the items are removed from the list of texts field.
func Remove(before map[string]any, field string, items []any) map[string]any {
	list, _ := before[field].([]any)
	gone := textSet(items)
	kept := slices.DeleteFunc(slices.Clone(list), func(item any) bool {
		text, isText := item.(string)
		return isText && gone[text]
	})
	return with(before, field, kept, len(kept) != len(list))
}

// with returns a copy of a state, with the list in field when that changed. A write that changes
// nothing must not turn a missing list into an empty one.
func with(before map[string]any, field string, list []any, changed bool) map[string]any {
	after := map[string]any{}
	maps.Copy(after, before)
	if changed {
		after[field] = list
	}
	return after
}

// textSet returns the texts of a list. A client can send thousands, so nothing here compares each
// with each.
func textSet(list []any) map[string]bool {
	set := make(map[string]bool, len(list))
	for _, item := range list {
		if text, isText := item.(string); isText {
			set[text] = true
		}
	}
	return set
}
