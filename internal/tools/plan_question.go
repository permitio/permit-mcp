package tools

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/change"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

// The bounds of what a person is asked.
const (
	// maxQuestion is how many bytes the objects of a write on many may take in the question, what
	// goes along again as many, and a list of it that a person has to see whole as many of its own.
	// The rest of the question is short.
	maxQuestion = 10_000
	// maxChanges is how many bytes what is removed may take, and what is added, what is changed and
	// the free data of customers in all three. So nothing that is long, such as many attributes,
	// takes the place of something else, such as a role.
	maxChanges = 5000
	// maxText is how many characters of a text are there, and maxValue how many bytes of a value
	// that is made of many.
	maxText  = 300
	maxValue = 4000
	// maxAsked is how many items are there of each other list of what goes along.
	maxAsked = 10
)

// The texts of a question that are not always there.
const (
	textNotAll      = "Not all of it fits here. Where something is missing, it says how much."
	textNotLookedUp = "Nobody has looked up what goes along with each object."
	textIDs         = "Some of it is named by an id. Confirm it only if you know what that is."
)

// planQuestion is what a person is asked before the change of a plan is made. All of its text comes
// from what the server has read and what it is about to send, and nothing from what a model says.
type planQuestion struct {
	operation    catalog.Operation
	organization permitapi.Organization
	arguments    map[string]any
	planned      prepared
}

// text returns the question. What is taken away comes first, and then what is given.
func (q planQuestion) text() string {
	var w questionWriter
	w.about(q)
	if items := q.planned.items; items != nil {
		room := maxQuestion
		w.section("Objects", fitting(w.objects(items), &room), len(items), false)
	}
	changes, free := w.changes(q.planned, false), w.changes(q.planned, true)
	roomOfFree := maxChanges
	for i, heading := range []string{"Removed", "Added", "Changed"} {
		if total := len(changes[i]) + len(free[i]); total > 0 {
			room := maxChanges
			shown := fitting(changes[i], &room)
			shown = append(shown, fitting(free[i], &roomOfFree)...)
			w.section(heading, shown, total, false)
		}
	}
	if unseen := q.planned.unseen; len(unseen) > 0 {
		room, shown := maxChanges, entries(&w, unseen)
		body, _ := q.planned.body.(map[string]any)
		for i, field := range unseen {
			value, isSent := body[field]
			object, _ := value.(map[string]any)
			if isSent && (value == nil || object != nil && len(object) == 0) {
				shown[i] += " is cleared" // No change says so, as nothing comes in its place.
			}
		}
		w.section("Replaced, and Permit does not show what is there now",
			fitting(shown, &room), len(unseen), false)
	}
	room := maxQuestion
	for _, list := range q.planned.along {
		total := len(list.items)
		if list.total != nil {
			total = max(total, *list.total)
		}
		asked, left := list.items[:min(maxAsked, len(list.items))], &room
		if list.whole {
			asked, left = list.items, new(maxQuestion)
		}
		w.section("Goes along, "+list.what, fitting(entries(&w, asked), left), total,
			list.more && list.total == nil)
	}
	if q.planned.items != nil && q.operation.Change.Kind == catalog.KindDelete {
		w.body.WriteString("\n" + textNotLookedUp + "\n")
	}
	if q.operation.Effects != "" {
		w.body.WriteString("\nWhat else it does: " + q.operation.Effects)
	}
	var start strings.Builder
	fmt.Fprintf(&start, "Make this change at Permit? %s (%s)\n", q.operation.Summary,
		q.operation.ID)
	for _, warning := range warnings(q.operation.Change, q.arguments) {
		start.WriteString("Warning: " + warning + "\n")
	}
	if w.short {
		start.WriteString(textNotAll + "\n")
	}
	if q.hasIDs(w.short) {
		start.WriteString(textIDs + "\n")
	}
	return start.String() + strings.TrimSuffix(w.body.String(), "\n")
}

// hasIDs reports whether the arguments name something by an id, and nothing here says what it is.
// short says that not all of the question fits, and then nobody knows what of it is there.
func (q planQuestion) hasIDs(short bool) bool {
	organization, _ := idIn(q.organization.ID.String())
	explained := map[string]bool{organization: true}
	// The question has more than the id of these: of the object itself, and of what goes along.
	shown := []any{q.planned.before}
	for _, list := range q.planned.along {
		shown = append(shown, list.items...)
	}
	for _, value := range shown {
		object, _ := value.(map[string]any)
		id, is := idIn(text(object["id"]))
		// A name says less than a key, as two objects can have the same one.
		said := cmp.Or(text(object["key"]), text(object["name"]), text(object["email"]))
		if is && said != "" && !isID(said) && !short {
			explained[strings.ToLower(id)] = true
		}
	}
	return holdsID(q.arguments, explained)
}

// holdsID reports whether a value is an id that is not explained, or has one in it.
func holdsID(value any, explained map[string]bool) bool {
	within := func(value any) bool { return holdsID(value, explained) }
	switch value := value.(type) {
	case string:
		id, is := idIn(value)
		if !is {
			// An instance is "document:report", and Permit takes the id of the type there too.
			kind, _, _ := strings.Cut(value, ":")
			id, is = idIn(kind)
		}
		return is && !explained[strings.ToLower(id)]
	case []any:
		return slices.ContainsFunc(value, within)
	case map[string]any:
		return slices.ContainsFunc(slices.Collect(maps.Values(value)), within)
	}
	return false
}

// questionWriter writes a question and keeps it short.
type questionWriter struct {
	body strings.Builder
	// short says that something did not fit.
	short bool
}

// about writes where the change is made and to what.
func (w *questionWriter) about(q planQuestion) {
	w.body.WriteString("Everything in quotes is data, and not a word of this server.\n\n")
	organization := w.quoted(q.organization.ID)
	if q.organization.Name != "" {
		organization = w.quoted(q.organization.Name) + ", " + organization
	}
	w.line("Organization", organization)
	for _, parameter := range [][2]string{{"proj_id", "Project"}, {"env_id", "Environment"}} {
		if value, isGiven := q.arguments[parameter[0]]; isGiven {
			w.line(parameter[1], w.quoted(value))
		}
	}
	for _, parameter := range q.operation.Parameters {
		value, isGiven := q.arguments[parameter.Name]
		if isGiven && parameter.Name != "proj_id" && parameter.Name != "env_id" {
			w.line(parameter.Name, w.quoted(value))
		}
	}
	if name, value := newName(q.operation.Change, q.arguments); value != nil {
		w.line(name, w.quoted(value))
	}
	w.line("What happens", string(q.planned.outcome))
	if q.planned.outcome != outcomeChanged {
		return // The changes have all of the object.
	}
	// The arguments can name it by an id, in which nobody reads what it is.
	for _, field := range []string{"key", "name", "email"} {
		if value, _ := q.planned.before[field].(string); value != "" {
			w.line("Its "+field+" now", w.quoted(value))
		}
	}
}

func (w *questionWriter) line(name, value string) {
	w.body.WriteString(name + ": " + value + "\n")
}

// objects returns an entry for each object of a write on many, with its place in the list. Those
// that nothing happens to come last.
func (w *questionWriter) objects(items []item) []string {
	var found []string
	for _, wanted := range []outcome{
		outcomeRemoved, outcomeChanged, outcomeCreated, outcomeNotThere, outcomeUnchanged,
	} {
		for i, one := range items {
			if one.outcome == wanted {
				found = append(found, strings.TrimSpace(fmt.Sprintf("%d %s: %s %s", i,
					strings.ReplaceAll(string(wanted), "_", " "), w.quoted(one.names), one.note)))
			}
		}
	}
	return found
}

// changes returns an entry for each value that is taken away, given or replaced, in this order.
// free says whether it is about the free data of customers or about everything else. The ones that
// name an object of a write on many are left out, as objects has them.
func (w *questionWriter) changes(planned prepared, free bool) [3][]string {
	var removed, added, changed []string
	names := map[string]any{}
	for i, one := range planned.items {
		for name, value := range one.names {
			if text, isText := value.(string); isText {
				names[fmt.Sprintf("%d.%s", i, name)] = text
			}
		}
	}
	for _, difference := range planned.changes {
		if difference.Free != free || isNamed(difference, names) {
			continue
		}
		// With words between the two, no language that is written from right to left makes a path
		// and its value, or two values, change places.
		path, before, after := w.quoted(difference.Path), difference.Before, difference.After
		lost, given, moved := difference.Removed, difference.Added, false
		if isLongList(before) || isLongList(after) {
			if lost, given, moved = compareLists(before, after); len(lost)+len(given) > 0 || moved {
				before, after = nil, nil
			}
		}
		switch {
		case before != nil && after != nil:
			changed = append(changed, path+" was "+w.quoted(before)+", will be "+w.quoted(after))
		case before != nil:
			lost = []any{before}
		case after != nil:
			given = []any{after}
		}
		if moved {
			changed = append(changed, path+" gets another order")
		}
		for _, value := range lost {
			removed = append(removed, path+" had "+w.quoted(value))
		}
		for _, value := range given {
			added = append(added, path+" gets "+w.quoted(value))
		}
	}
	return [3][]string{removed, added, changed}
}

// isLongList reports whether a value is a list that nobody reads as one value.
func isLongList(value any) bool {
	list, isList := value.([]any)
	encoded, _ := json.Marshal(list)
	return isList && len(encoded) > maxText
}

// compareLists returns the items that are only in before and only in after, and whether the others
// are in another order. A value that is no list counts as its only item.
func compareLists(before, after any) (lost, given []any, moved bool) {
	will := asList(after)
	stays, last := make([]bool, len(will)), -1
	for _, one := range asList(before) {
		at := 0
		for at < len(will) && (stays[at] || !reflect.DeepEqual(one, will[at])) {
			at++
		}
		if at == len(will) {
			lost = append(lost, one)
			continue
		}
		stays[at], last, moved = true, at, moved || at < last
	}
	for at, one := range will {
		if !stays[at] {
			given = append(given, one)
		}
	}
	return lost, given, moved
}

// asList returns the items of a list, or a value that is none as the only item.
func asList(value any) []any {
	if list, isList := value.([]any); isList || value == nil {
		return list
	}
	return []any{value}
}

// isNamed reports whether a difference is nothing but a name of its object. names are those of all
// objects by their paths.
func isNamed(difference change.Difference, names map[string]any) bool {
	name, found := names[difference.Path]
	return found && (difference.Before == nil && difference.After == name ||
		difference.After == nil && difference.Before == name)
}

// entries returns an entry for each value.
func entries[T any](w *questionWriter, values []T) []string {
	found := make([]string, len(values))
	for i, value := range values {
		found[i] = w.quoted(value)
	}
	return found
}

// fitting returns the first entries that fit into so many bytes of room, and takes these from it.
func fitting(entries []string, room *int) []string {
	shown := 0
	for shown < len(entries) && len(entries[shown]) <= *room {
		*room -= len(entries[shown])
		shown++
	}
	return entries[:shown:shown]
}

// section writes a heading that says how many entries there are in all, and those that are shown.
// more says that there can be others than total, and nobody knows how many.
func (w *questionWriter) section(heading string, entries []string, total int, more bool) {
	shown := len(entries)
	count := strconv.Itoa(total)
	switch {
	case more:
		count = "more than " + count + ", and the rest is not shown here"
	case shown < total:
		count += fmt.Sprintf(", and %d of them are not shown here", total-shown)
	}
	w.short = w.short || more || shown < total
	w.body.WriteString("\n" + heading + " (" + count + ")")
	if shown > 0 {
		w.body.WriteString(":\n- " + strings.Join(entries, "\n- "))
	}
	w.body.WriteString("\n")
}

// quoted returns the start of a value as JSON on one line, and says how much is missing. Each text
// is cut by itself, so that a long one does not take the place of the others.
func (w *questionWriter) quoted(value any) string {
	encoded, _ := json.Marshal(value) // It was read from JSON.
	var shown strings.Builder
	missing := 0
	write := func(piece string) {
		if missing > 0 || shown.Len()+len(piece) > maxValue {
			missing += utf8.RuneCountInString(piece)
			return
		}
		shown.WriteString(piece)
	}
	for rest := string(encoded); rest != ""; {
		start := strings.IndexByte(rest, '"')
		if start < 0 {
			write(rest)
			break
		}
		end := start + 1
		for rest[end] != '"' {
			if rest[end] == '\\' {
				end++
			}
			end++
		}
		var text string
		_ = json.Unmarshal([]byte(rest[start:end+1]), &text) // It is one JSON text.
		write(rest[:start])
		write(w.text(text))
		rest = rest[end+1:]
	}
	if missing == 0 {
		return shown.String()
	}
	w.short = true
	return fmt.Sprintf("%s... (%d more characters)", shown.String(), missing)
}

// text returns the start of a text in quotes, and says how much is missing. Whatever customers
// wrote in it stays between its quotes. A client can show the question as Markdown, so what would
// end the quotes there, or begin a tag, a link, a picture or code, is escaped, like what a person
// could not see and what would change how the rest is read.
func (w *questionWriter) text(value string) string {
	letters := []rune(value)
	var shown strings.Builder
	for _, letter := range letters[:min(maxText, len(letters))] {
		switch {
		case letter == '\n':
			shown.WriteString(`\n`)
		case !unicode.IsPrint(letter), strings.ContainsRune("\"\\<>&[]`\u2800", letter),
			unicode.Is(unicode.Other_Default_Ignorable_Code_Point, letter),
			unicode.Is(unicode.Variation_Selector, letter):
			for _, unit := range utf16.AppendRune(nil, letter) {
				fmt.Fprintf(&shown, `\u%04x`, unit)
			}
		default:
			shown.WriteRune(letter)
		}
	}
	if len(letters) <= maxText {
		return `"` + shown.String() + `"`
	}
	w.short = true
	return fmt.Sprintf(`"%s"... (%d more characters)`, shown.String(), len(letters)-maxText)
}
