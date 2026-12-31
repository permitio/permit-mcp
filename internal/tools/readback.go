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
	// noteProcessing takes the place of noteLater and of noteNotConfirmed.
	noteProcessing = "Permit took the change and is still working on it, so it is not done. What" +
		" is in not_confirmed is not there yet. Look with read later whether it is, as Permit can" +
		" still fail, and do not repeat this call."
	// noteCopying takes the place of noteProcessing for a copy of an environment, the one task that
	// can be asked for its end. That the environment is there does not say so.
	noteCopying = "Permit took the change and is still working on it, so it is not done and can" +
		" still fail. Call read with get_copy_environment_async_result and this task_id later: it" +
		" says whether the copy has ended. The new environment is there before that. Do not" +
		" repeat this call."
	noteNotConfirmed = "What Permit shows now at the paths in not_confirmed is not what was" +
		" planned. Permit may show it a little later, or somebody may have changed it since. Look" +
		" at it with read."
	noteNotCompared = "Permit does not show the fields in not_compared, so nobody can tell from" +
		" here what they have now."
	noteItemsNotConfirmed = "Permit does not show the items in items_not_confirmed as they were" +
		" planned, or not yet, or they could not be read. Look at them with read, and do not" +
		" repeat this call."
	noteNotReadBack = "What is there now could not be read, so it is not shown here. Look at it" +
		" with read, and do not repeat this call."
)

// noteItemNotRead is the note of an item.
const noteItemNotRead = "What is there now could not be read."

// applyItem is what a write on many objects did to one of them.
type applyItem struct {
	planItem

	NotConfirmed []string `json:"not_confirmed,omitempty" jsonschema:"The paths of its planned changes that Permit does not show as they were planned"`
}

// readBack returns what an apply shows of what was planned, by what Permit has now that it made the
// change, or has taken it and goes on with it. The change is there, so nothing that goes wrong here
// is an error of the call.
func (r reader) readBack(ctx context.Context, planned prepared, goesOn bool) applyOutput {
	first := noteLater
	switch {
	case goesOn && r.write.ID == copyEnvironment:
		first = noteCopying
	case goesOn:
		first = noteProcessing
	}
	read := r.readOne
	if planned.items != nil {
		read = r.readEach
	}
	out, err := read(ctx, planned, first)
	if err == nil {
		// The SDK refuses a result with a number that no float64 holds.
		_, err = withFloats(map[string]any{"result": out})
	}
	if err != nil {
		return applyOutput{Changes: []change.Difference{}, Note: first + " " + noteNotReadBack}
	}
	return out
}

// readOne reads back a write on one object. first is what the note starts with.
func (r reader) readOne(
	ctx context.Context, planned prepared, first string,
) (applyOutput, error) {
	r = r.forItem(planned.body)
	now, err := r.object(ctx)
	if err != nil {
		return applyOutput{}, err
	}
	found, err := r.compare(planned.outcome, planned.changes, now)
	if err != nil {
		return applyOutput{}, err
	}
	short, _, err := prepared{changes: found.changes}.show()
	if err != nil {
		return applyOutput{}, err
	}
	out := applyOutput{NotCompared: found.unseen}
	out.Changes, out.NotConfirmed = found.split(short.Changes)
	out.Note = notes(first, short.Note, map[string]bool{
		// The other two say it in their own way.
		noteNotConfirmed: len(found.missing) > 0 && first == noteLater,
		noteNotCompared:  len(found.unseen) > 0,
	})
	return out, nil
}

// readEach reads back a write on many objects, each as a write on one. What it left as it was is
// not read again. An object that cannot be read does not keep the others from being shown.
func (r reader) readEach(
	ctx context.Context, planned prepared, first string,
) (applyOutput, error) {
	bodies := itemsOf(r.write, r.arguments)
	found := make([]compared, len(bodies))
	shown := prepared{items: make([]item, len(bodies))}
	err := atOnce(ctx, len(bodies), func(ctx context.Context, i int) error {
		one := planned.items[i]
		after := item{outcome: one.outcome, unseen: one.unseen, names: one.names}
		if len(one.changes) > 0 {
			of := r.forItem(bodies[i])
			now, err := of.object(ctx)
			if err == nil {
				found[i], err = of.compare(one.outcome, one.changes, now)
			}
			if err != nil {
				after.note = noteItemNotRead
			} else {
				after.changes, after.unseen = found[i].changes, found[i].unseen
			}
		}
		shown.items[i] = after
		return nil
	})
	if err != nil {
		return applyOutput{}, err
	}
	short, _, err := shown.show()
	if err != nil {
		return applyOutput{}, err
	}
	out := applyOutput{Changes: []change.Difference{}, Items: make([]applyItem, len(short.Items))}
	unseen := false
	for i, one := range shown.items {
		// All of them are named here, also those that there is no room for.
		if len(found[i].missing) > 0 || one.note != "" {
			out.ItemsNotConfirmed = append(out.ItemsNotConfirmed, i)
		}
		unseen = unseen || len(one.unseen) > 0
	}
	for i, one := range short.Items {
		next := applyItem{planItem: one}
		next.Changes, next.NotConfirmed = found[i].split(one.Changes)
		out.Items[i] = next
	}
	out.Note = notes(first, short.Note, map[string]bool{
		noteItemsNotConfirmed: len(out.ItemsNotConfirmed) > 0, noteNotCompared: unseen,
	})
	return out, nil
}

// notes returns the note of an apply that made its change: first, those of the others that hold,
// and rest.
func notes(first, rest string, hold map[string]bool) string {
	all := []string{first}
	for _, note := range []string{noteNotConfirmed, noteItemsNotConfirmed, noteNotCompared} {
		if hold[note] {
			all = append(all, note)
		}
	}
	if rest != "" {
		all = append(all, rest)
	}
	return strings.Join(all, " ")
}

// compared is what Permit shows after a write of what was planned for one object.
type compared struct {
	// changes are those that Permit made, after the paths of the ones in missing. These come first
	// so that they are not what is left out when the result is too long.
	changes []change.Difference
	// missing are the paths of what was planned and is not there.
	missing map[string]bool
	// unseen are the fields that were sent and that no read shows.
	unseen []string
}

// split tells apart what was made and the paths of what is missing.
func (c compared) split(changes []change.Difference) (made []change.Difference, missing []string) {
	made = []change.Difference{}
	for _, difference := range changes {
		if c.missing[difference.Path] {
			missing = append(missing, difference.Path)
		} else {
			made = append(made, difference)
		}
	}
	return made, missing
}

// compare says of each planned change whether now, which is the object after the write or nil when
// there is none, has it. It does not compare the whole object with one that was planned: Permit
// adds an id, times and defaults of its own. what says whether the object is new.
func (r reader) compare(
	what outcome, planned []change.Difference, now map[string]any,
) (compared, error) {
	write := r.write.Change
	paths := r.shown(write.Before)
	visible := newFields(paths)
	picked, _ := visible.pick(now)
	state, _ := picked.(map[string]any)
	state, err := r.inState(state)
	if err != nil {
		return compared{}, err
	}
	out := compared{missing: map[string]bool{}}
	// Of an add or a remove with Objects, a read shows all that counts.
	if body, isObject := r.arguments[bodyInput].(map[string]any); isObject &&
		write.Kind != catalog.KindDelete &&
		(write.Objects == nil || write.Kind == catalog.KindCreate) {
		// What the object was found by is there, also when it has another name in the object.
		out.unseen = slices.DeleteFunc(visible.hidden(nil, nested(write, body)),
			func(path string) bool { return isMatched(write.Before, path) })
	}
	if now == nil && what == outcomeCreated && write.Task {
		// Permit creates it later, or could not. Until it is there, nothing of it is, also not
		// what a read would not show.
		out.unseen = nil
	}
	// Permit no longer finds a member in the organization who has no access left.
	gone := write.Kind == catalog.KindDelete ||
		write.Kind == catalog.KindRemove && write.Objects != nil && write.Objects.Value != ""
	var made []change.Difference
	for _, difference := range planned {
		value := at(state, difference.Path)
		switch {
		case overlaps(out.unseen, difference.Path):
		// An update that takes something away is not made when all of the object is gone.
		case now == nil && !gone,
			!r.has(now, value, difference, visible.isData(difference.Path)):
			out.missing[difference.Path] = true
			out.changes = append(out.changes, change.Difference{Path: difference.Path})
		default:
			if difference.After != nil && value != nil {
				difference.After = value
			}
			made = append(made, difference)
		}
	}
	if what == outcomeCreated {
		made = slices.DeleteFunc(change.Diff(nil, state, dataPaths(paths)),
			func(difference change.Difference) bool { return out.missing[difference.Path] })
	}
	out.changes = append(out.changes, made...)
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
	// A setting that is left out is off, and Permit shows it as false.
	if planned.Before == true && planned.After == nil && value == false && !isData {
		return true
	}
	// Permit takes an id where it shows a key, or an object with both. What it found the object by
	// is there in one of these forms.
	for _, by := range r.write.Change.Before.With {
		if by == any(catalog.From(catalog.FromBody+"."+planned.Path)) {
			return now != nil
		}
	}
	if isMatched(r.write.Change.Before, planned.Path) {
		return now != nil
	}
	sent, _ := idIn(text(planned.After))
	shown, isID := idIn(text(now[planned.Path+"_id"]))
	return isID && strings.EqualFold(shown, sent)
}

// isMatched reports whether Match has the value at a path of the body.
func isMatched(lookup catalog.Lookup, path string) bool {
	for _, by := range lookup.Match {
		if by == catalog.From(catalog.FromBody+"."+path) {
			return true
		}
	}
	return false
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
