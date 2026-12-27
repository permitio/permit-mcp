package change

import (
	"cmp"
	"encoding/json"
	"slices"
)

// unwritten are the fields of an object itself that change without a write. Further down such a
// name can be a key of a customer.
var unwritten = []string{"render_issue", "last_action_at"}

// State returns a state, or a list of objects, in a form whose JSON is the same whenever the state
// means the same. A digest of it notices every real change. data are the paths of the free data of
// customers, which stays as it is.
func State(value any, data []string) any {
	return state(nil, value, data)
}

// state is State for the value at path. An item of a list has the path of the list.
func state(path []string, value any, data []string) any {
	if matches(data, path) {
		return value
	}
	switch value := value.(type) {
	case map[string]any:
		fields := make(map[string]any, len(value))
		for name, field := range value {
			if len(path) == 0 && slices.Contains(unwritten, name) {
				continue
			}
			fields[name] = state(append(path, name), field, data)
		}
		return fields
	case []any:
		// Permit gives lists such as permissions and roles in no fixed order.
		items := make([]any, len(value))
		for i, item := range value {
			items[i] = state(path, item, data)
		}
		slices.SortFunc(items, func(a, b any) int { return cmp.Compare(encoded(a), encoded(b)) })
		return items
	}
	return value
}

// encoded returns the JSON of a value, which has the keys of objects in order.
func encoded(value any) string {
	// Decoded JSON can always be encoded again.
	text, _ := json.Marshal(value)
	return string(text)
}
