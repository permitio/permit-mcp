package change

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// Difference is what changes at one path. A list of texts that is no data has the texts that are
// added and removed; everything else has the value before and after, nil where there is nothing. A
// name in data that has a dot or a quote is quoted in the path, so that no other path is the same.
type Difference struct {
	Path    string `json:"path"`
	Before  any    `json:"before,omitempty"`
	After   any    `json:"after,omitempty"`
	Added   []any  `json:"added,omitempty"`
	Removed []any  `json:"removed,omitempty"`
	// Free says that it is in the free data of customers.
	Free bool `json:"-"`
}

// Diff returns the differences between two states, in the order of their paths. data are the paths
// of the free data of customers, where the order of lists counts and nothing is interpreted.
func Diff(before, after map[string]any, data []string) []Difference {
	d := differ{data: data}
	d.fields(nil, before, after, false)
	return d.found
}

// differ collects the differences of two states.
type differ struct {
	data  []string
	found []Difference
}

// fields compares two objects key by key. free says that they are data.
func (d *differ) fields(path []string, before, after map[string]any, free bool) {
	names := slices.AppendSeq(slices.Collect(maps.Keys(before)), maps.Keys(after))
	slices.Sort(names)
	for _, name := range slices.Compact(names) {
		old, now := before[name], after[name]
		if free {
			old, now = orNull(before, name), orNull(after, name)
			if strings.ContainsAny(name, `."`) {
				name = strconv.Quote(name)
			}
		}
		d.values(append(path, name), old, now, free)
	}
}

// null is a null in data. A policy can tell it from a field that is missing, so it is a value.
var null = json.RawMessage("null")

// orNull returns a field of data, which is null when it is there and nil only when it is missing.
func orNull(object map[string]any, name string) any {
	value, there := object[name]
	if there && value == nil {
		return null
	}
	return value
}

// values compares what is at path before and after. A missing value is nil, and so is null outside
// of data.
func (d *differ) values(path []string, before, after any, free bool) {
	if before == nil && after == nil {
		return
	}
	free = free || matches(d.data, path)
	old, wasObject := before.(map[string]any)
	now, isObject := after.(map[string]any)
	switch {
	case wasObject && isObject:
		d.fields(path, old, now, free)
		return
	case len(old) > 0 && after == nil, len(now) > 0 && before == nil:
		count := len(d.found)
		d.fields(path, old, now, free)
		if len(d.found) > count {
			return
		}
		// All its fields are null, so it is like an empty object, which is a change of its own.
	}
	difference := Difference{
		Path: strings.Join(path, "."), Before: before, After: after, Free: free,
	}
	oldTexts, wereTexts := texts(before)
	newTexts, areTexts := texts(after)
	_, wasList := before.([]any)
	_, isList := after.([]any)
	switch {
	case free:
		if reflect.DeepEqual(before, after) {
			return
		}
	case wereTexts && areTexts:
		difference = Difference{
			Path:    difference.Path,
			Added:   without(newTexts, oldTexts),
			Removed: without(oldTexts, newTexts),
		}
		if difference.Added == nil && difference.Removed == nil {
			return
		}
	case wasList || isList:
		// The form of a state sorts lists, so it is the same for the same items in any order.
		if encoded(state(path, before, d.data)) == encoded(state(path, after, d.data)) {
			return
		}
	default:
		if reflect.DeepEqual(before, after) {
			return
		}
	}
	d.found = append(d.found, difference)
}

// texts returns the texts of a list of texts, and false when value is something else. Nothing is
// such a list without texts.
func texts(value any) ([]string, bool) {
	list, isList := value.([]any)
	if !isList {
		return nil, value == nil
	}
	found := make([]string, 0, len(list))
	for _, item := range list {
		text, isText := item.(string)
		if !isText {
			return nil, false
		}
		found = append(found, text)
	}
	return found, true
}

// without returns the texts of list that are not in other, sorted and each once.
func without(list, other []string) []any {
	there := make(map[string]bool, len(other))
	for _, text := range other {
		there[text] = true
	}
	var rest []any
	for _, text := range slices.Compact(slices.Sorted(slices.Values(list))) {
		if !there[text] {
			rest = append(rest, text)
		}
	}
	return rest
}
