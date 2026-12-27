package tools

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/change"
)

// The notes of an apply that made its change. They are fixed texts, as those of read are.
const (
	noteLater = "Permit made the change. Decisions can still come from the old data for a short" +
		" time, because the PDP gets a change a little later."
	noteNotConfirmed = "What Permit shows now at the paths in not_confirmed is not what was" +
		" planned. Somebody may have changed it since. Look at it with read."
	noteNotCompared = "Permit does not show the fields in not_compared, so nobody can tell from" +
		" here what they have now."
	noteNotReadBack = "What is there now could not be read, so it is not shown here. Look at it" +
		" with read, and do not repeat this call."
)

// readBack returns what an apply shows of the planned changes, by what Permit has now that it made
// them. They are there, so nothing that goes wrong here is an error of the call.
func (r reader) readBack(ctx context.Context, planned []change.Difference) applyOutput {
	now, err := r.object(ctx)
	if err == nil {
		var out applyOutput
		if out, err = r.compare(planned, now); err == nil {
			// The SDK refuses a result with a number that no float64 holds.
			_, err = withFloats(map[string]any{"result": out})
		}
		if err == nil {
			return out
		}
	}
	return applyOutput{Changes: []change.Difference{}, Note: noteLater + " " + noteNotReadBack}
}

// compare says of each planned change whether now, which is the object after the write or nil when
// there is none, has it. It does not compare the whole object with one that was planned: Permit
// adds an id, times and defaults of its own.
func (r reader) compare(
	planned []change.Difference, now map[string]any,
) (applyOutput, error) {
	write := r.write.Change
	paths := r.shown(write.Before)
	visible := newFields(paths)
	picked, _ := visible.pick(now)
	state, _ := picked.(map[string]any)
	out := applyOutput{Changes: []change.Difference{}}
	if write.Kind != catalog.KindDelete {
		out.NotCompared = visible.hidden(nil, r.arguments[bodyInput])
	}
	missing := map[string]bool{}
	// The paths of what is missing come first, so that they are not what is left out when the
	// result is too long.
	var result prepared
	var made []change.Difference
	for _, difference := range planned {
		value := at(state, difference.Path)
		switch {
		case overlaps(out.NotCompared, difference.Path):
		case !r.has(now, value, difference, visible.isData(difference.Path)):
			missing[difference.Path] = true
			result.changes = append(result.changes, change.Difference{Path: difference.Path})
		default:
			if difference.After != nil && value != nil {
				difference.After = value
			}
			made = append(made, difference)
		}
	}
	if write.Kind == catalog.KindCreate {
		made = slices.DeleteFunc(change.Diff(nil, state, dataPaths(paths)),
			func(difference change.Difference) bool { return missing[difference.Path] })
	}
	result.changes = append(result.changes, made...)
	short, _, err := result.show()
	if err != nil {
		return applyOutput{}, err
	}
	for _, difference := range short.Changes {
		if missing[difference.Path] {
			out.NotConfirmed = append(out.NotConfirmed, difference.Path)
		} else {
			out.Changes = append(out.Changes, difference)
		}
	}
	notes := []string{noteLater}
	if len(missing) > 0 {
		notes = append(notes, noteNotConfirmed)
	}
	if len(out.NotCompared) > 0 {
		notes = append(notes, noteNotCompared)
	}
	if short.Note != "" {
		notes = append(notes, short.Note)
	}
	out.Note = strings.Join(notes, " ")
	return out, nil
}

// has reports whether now has a planned change, at whose path it shows value.
func (r reader) has(
	now map[string]any, value any, planned change.Difference, isData bool,
) bool {
	if planned.Added != nil || planned.Removed != nil {
		there := map[any]bool{}
		texts, _ := value.([]any)
		for _, text := range texts {
			if text, isText := text.(string); isText {
				there[text] = true
			}
		}
		return !slices.ContainsFunc(planned.Removed, func(text any) bool { return there[text] }) &&
			!slices.ContainsFunc(planned.Added, func(text any) bool { return !there[text] })
	}
	if covers(value, planned.After, isData) {
		return true
	}
	// Permit takes an id where it shows a key, or an object with both. What it found the object by
	// is there in one of these forms.
	for _, by := range r.write.Change.Before.With {
		if by == any(catalog.From(catalog.FromBody+"."+planned.Path)) {
			return now != nil
		}
	}
	id, isText := planned.After.(string)
	return isText && now[planned.Path+"_id"] == any(id)
}

// at returns what is at the path of a Difference, or nil when nothing is there.
func at(value any, path string) any {
	for more := true; more; {
		var name string
		if quoted, err := strconv.QuotedPrefix(path); err == nil && path[0] == '"' {
			// It is quoted, so there is no error.
			name, _ = strconv.Unquote(quoted)
			path, more = strings.CutPrefix(path[len(quoted):], ".")
		} else {
			name, path, more = strings.Cut(path, ".")
		}
		object, _ := value.(map[string]any)
		value = object[name]
	}
	return value
}

// covers reports whether value is what was planned. An object can have more fields than planned,
// and what is empty is the same as nothing. Outside of data, a list can have another order.
func covers(value, planned any, isData bool) bool {
	switch planned := planned.(type) {
	case nil, json.RawMessage:
		// The other one is a null in data.
		return isEmpty(value)
	case map[string]any:
		object, _ := value.(map[string]any)
		for name, field := range planned {
			if !covers(object[name], field, isData) {
				return false
			}
		}
		return true
	case []any:
		items, _ := value.([]any)
		if len(items) != len(planned) {
			return false
		}
		left := slices.Clone(items)
		for _, item := range planned {
			among := left
			if isData {
				among = left[:1]
			}
			i := slices.IndexFunc(
				among,
				func(other any) bool { return covers(other, item, isData) },
			)
			if i < 0 {
				return false
			}
			left[i] = left[0]
			left = left[1:]
		}
		return true
	case json.Number:
		number, _ := value.(json.Number)
		return sameNumber(number.String(), planned.String())
	}
	return reflect.DeepEqual(value, planned)
}

// isEmpty reports whether there is nothing in value.
func isEmpty(value any) bool {
	object, isObject := value.(map[string]any)
	list, isList := value.([]any)
	return value == nil || isObject && len(object) == 0 || isList && len(list) == 0
}

// sameNumber reports whether two texts are the same number. Permit can write one in another way
// than it was sent. Two whole numbers are only the same as texts, as a float has no room for all.
func sameNumber(one, other string) bool {
	if one == other {
		return true
	}
	if !strings.ContainsAny(one+other, ".eE") {
		return false
	}
	first, errFirst := strconv.ParseFloat(one, 64)
	second, errSecond := strconv.ParseFloat(other, 64)
	return errFirst == nil && errSecond == nil && first == second
}

// overlaps reports whether path is one of paths, or above or below one.
func overlaps(paths []string, path string) bool {
	return slices.ContainsFunc(paths, func(other string) bool {
		return path == other || strings.HasPrefix(path, other+".") ||
			strings.HasPrefix(other, path+".")
	})
}

// isData reports whether the path of a Difference is in free data of customers.
func (f *fields) isData(path string) bool {
	for name := range strings.SplitSeq(path, ".") {
		if f = f.at(name); f == nil || f.all {
			return f != nil
		}
	}
	return false
}
