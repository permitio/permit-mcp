package tools

import (
	"maps"
	"slices"
	"strings"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
)

// placed returns a write whose body is something further down in the object as the update of the
// object that does the same. See Change.At. known is the object as a plan shows it. Any other write
// comes back as it is.
func placed(
	write *catalog.Change, known, body map[string]any,
) (*catalog.Change, map[string]any, error) {
	if write.At == "" {
		return write, body, nil
	}
	update := *write
	update.Kind, update.At = catalog.KindUpdate, ""
	// What the object has next to it stays, on each level above.
	for i, char := range write.At {
		if char == '.' {
			update.Merge = append(update.Merge, write.At[:i])
		}
	}
	if write.Kind == catalog.KindUpdate {
		whole := map[string]any{}
		maps.Copy(whole, write.Resets)
		maps.Copy(whole, body)
		return &update, within(write.At, whole), nil
	}
	named := map[string]any{}
	for _, key := range write.Keys {
		named[key] = body[key]
	}
	list, _ := at(known, write.At).([]any)
	i := slices.IndexFunc(list, func(item any) bool { return covers(item, named, false) })
	switch {
	case write.Kind == catalog.KindAdd && i >= 0:
		return nil, nil, errExists
	case write.Kind == catalog.KindAdd:
		list = append(slices.Clone(list), named)
	case i < 0:
		return nil, nil, errGone
	default:
		list = slices.Delete(slices.Clone(list), i, i+1)
	}
	return &update, within(write.At, list), nil
}

// within returns an object that has a value at a path and nothing else.
func within(path string, value any) map[string]any {
	name, below, further := strings.Cut(path, ".")
	if further {
		value = within(below, value)
	}
	return map[string]any{name: value}
}
