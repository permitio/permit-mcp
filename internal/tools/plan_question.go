package tools

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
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
	// maxChanges is how many bytes what is removed may take, what is added and what is changed, and
	// the free data of customers in each of them as many again. So nothing that is long takes the
	// place of something else: many attributes not that of a role, and old conditions not that of
	// the new ones.
	maxChanges = 5000
	// maxText is how many characters are written of a text, where one that is escaped takes up to
	// twelve, and maxValue how many bytes of a value that is made of many.
	maxText  = 300
	maxValue = 4000
	// maxAsked is how many items are there of each other list of what goes along.
	maxAsked = 10
)

// The texts of a question that are not always there.
const (
	textNotAll      = "Not all of it fits here. Where something is missing, it says so."
	textNotLookedUp = "Nobody has looked up what goes along with each object."
	textIDs         = "Some of it is named by an id. Confirm it only if you know what that is."
)

// planQuestion is what a person is asked before the change of a plan is made. All of its text comes
// from what the server has read and what it is about to send, and nothing from what a model says.
type planQuestion struct {
	operation    catalog.Operation
	organization permitapi.Organization
	at           location
	arguments    map[string]any
	planned      prepared
}

// text returns the question. What is taken away comes first, and then what is given.
func (q planQuestion) text() string {
	var w questionWriter
	w.about(q)
	if items := q.planned.items; items != nil {
		room := maxQuestion
		w.section("Objects", fitInto(w.objects(items), &room), len(items), false)
	}
	changes, free := w.changes(q.planned, false), w.changes(q.planned, true)
	for i, heading := range []string{"Removed", "Added", "Changed"} {
		if total := len(changes[i]) + len(free[i]); total > 0 {
			room, roomOfFree := maxChanges, maxChanges
			shown := fitInto(changes[i], &room)
			shown = append(shown, fitInto(free[i], &roomOfFree)...)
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
		w.section("Replaced, and what is there now is not shown here",
			fitInto(shown, &room), len(unseen), false)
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
		heading := "Goes along, " + list.what
		if list.explains {
			heading = strings.ToUpper(list.what[:1]) + list.what[1:]
		}
		w.section(heading, fitInto(entries(&w, asked), left), total,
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
	// The question has more than the id of these: of where it is, of the object itself, and of what
	// goes along.
	shown := []any{q.at.project, q.at.environment, q.planned.before}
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
	w.line("Organization", w.named(q.organization.Name, q.organization.ID))
	for _, one := range []struct {
		parameter, title string
		found            map[string]any
	}{{"proj_id", "Project", q.at.project}, {"env_id", "Environment", q.at.environment}} {
		value, isGiven := q.arguments[one.parameter]
		if key := text(one.found["key"]); key != "" {
			value = key
		}
		if isGiven {
			w.line(one.title, w.named(text(one.found["name"]), value))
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
	// The arguments can name it by an id, in which nobody reads what it is. The key of an instance
	// says nothing without its type and tenant.
	for _, field := range []string{"key", "name", "email", "resource", "tenant"} {
		if value, _ := q.planned.before[field].(string); value != "" {
			w.line("Its "+field+" now", w.quoted(value))
		}
	}
}

// named returns the name of something, when it has one, before its key or id.
func (w *questionWriter) named(name string, value any) string {
	if name == "" {
		return w.quoted(value)
	}
	return w.quoted(name) + ", " + w.quoted(value)
}

func (w *questionWriter) line(name, value string) {
	w.body.WriteString(name + ": " + value + "\n")
}

// objects returns an entry for each object of a write on many, with its place in the list, with
// which the paths of its changes begin. Those that nothing happens to come last.
func (w *questionWriter) objects(items []item) []string {
	var found []string
	for _, wanted := range []outcome{
		outcomeRemoved, outcomeChanged, outcomeCreated, outcomeNotThere, outcomeUnchanged,
	} {
		for i, one := range items {
			if one.outcome == wanted {
				found = append(found, strings.TrimSpace(fmt.Sprintf("object %d is %s: %s %s", i,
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
	byRank := func(a, b change.Difference) int { return rank(a) - rank(b) }
	for _, difference := range slices.SortedStableFunc(slices.Values(planned.changes), byRank) {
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

// accessFields are those that say who can do what, or what a policy guard covers.
var accessFields = []string{
	"associated_tenants", "extends", "granted_to", "grants", "permissions",
	"policy_guard_scope_details", "relations", "role_assignments", "roles",
}

// keyPaths are those that say which object is meant, also when a call names it by its id.
var keyPaths = []string{
	"key", "object", "resource_instance.key", "subject", "target_env.new.key", "tenant.key",
	"user.key",
}

// rank returns when a difference comes in a question, as not all of them have to fit: first what
// the object is called, then who can do what, and then the rest.
func rank(difference change.Difference) int {
	// The path of one object of many begins with its place in the list.
	path := strings.TrimLeft(difference.Path, "0123456789.")
	field, _, _ := strings.Cut(path, ".")
	switch {
	case slices.Contains(keyPaths, path), difference.Path == "name", difference.Path == "email":
		return 0
	case slices.Contains(accessFields, field):
		return 1
	}
	return 2
}

// isLongList reports whether a value is a list that nobody reads as one value.
func isLongList(value any) bool {
	list, isList := value.([]any)
	encoded, _ := json.Marshal(list)
	return isList && len(encoded) > maxText
}

// compareLists returns the items that are only in before and only in after, and whether the others
// are in another order. A value that is no list counts as its only item. There can be thousands, so
// nothing here compares each with each.
func compareLists(before, after any) (lost, given []any, moved bool) {
	will := asList(after)
	places := map[string][]int{} // where after has an item, by its JSON
	for at, one := range will {
		encoded, _ := json.Marshal(one)
		places[string(encoded)] = append(places[string(encoded)], at)
	}
	stays, last := make([]bool, len(will)), -1
	for _, one := range asList(before) {
		encoded, _ := json.Marshal(one)
		same := places[string(encoded)]
		if len(same) == 0 {
			lost = append(lost, one)
			continue
		}
		at := same[0]
		places[string(encoded)] = same[1:]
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

// fitInto returns the entries that fit into so many bytes of room, and takes these from it. One
// that does not fit hides nothing that comes after it.
func fitInto(entries []string, room *int) []string {
	var shown []string
	for _, entry := range entries {
		if len(entry) <= *room {
			*room -= len(entry)
			shown = append(shown, entry)
		}
	}
	return shown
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
	write := func(piece, whole string) {
		if missing > 0 || shown.Len()+len(piece) > maxValue {
			missing += utf8.RuneCountInString(whole)
			return
		}
		shown.WriteString(piece)
	}
	for rest := string(encoded); rest != ""; {
		start := strings.IndexByte(rest, '"')
		if start < 0 {
			write(rest, rest)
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
		write(rest[:start], rest[:start])
		write(w.text(text), rest[start:end+1])
		rest = rest[end+1:]
	}
	if missing == 0 {
		return shown.String()
	}
	w.short = true
	return fmt.Sprintf("%s... (%d more characters)", shown.String(), missing)
}

const (
	// escaped are the marks that text escapes, wherever they are: those with a meaning in JSON,
	// HTML, Markdown or a formula, a letter that looks empty, and the quotation marks that look
	// like the ones of text.
	escaped = "\"\\<>&[]`~$\u2800" +
		"\u201c\u201d\u201e\u201f\u2033\u2036\u02ba\u02dd\u02ee\u05f4\u275d\u275e" +
		"\u301d\u301e\u301f\u3003\uff02"
	// halves are the single ones, of which two look like one of these.
	halves = "'\u00b4\u2018\u2019\u201a\u201b\u2032\u2035\u02b9\u02bb\u02bc\u05f3" +
		"\u275b\u275c\uff07"
)

// follows reports whether the letter at i is one of marks, right after another one of them.
func follows(letters []rune, i int, marks string) bool {
	return i > 0 && strings.ContainsRune(marks, letters[i]) &&
		strings.ContainsRune(marks, letters[i-1])
}

// text returns the start of a text in quotes, and says how much is missing. Whatever customers
// wrote in it stays between its quotes. A client can show the question as Markdown, so what would
// end the quotes there or look like their end, or begin a tag, a picture, code, a line through the
// text, a formula or a link with a text of its own, is escaped, like what a person could not see
// and what would change how the rest is read. So is a mark that would join the first quote, as an
// accent does, and so are the spaces after a space, which could move the rest to a line that looks
// like one of the server. An address can still become a link there, and then says itself where it
// leads.
func (w *questionWriter) text(value string) string {
	letters, count := []rune(value), 0
	var shown []rune
	for ; count < len(letters) && len(shown) < maxText; count++ {
		switch letter := letters[count]; {
		case letter == '\n':
			shown = append(shown, '\\', 'n')
		case !unicode.IsPrint(letter), strings.ContainsRune(escaped, letter),
			count == 0 && unicode.IsMark(letter),
			follows(letters, count, " "), follows(letters, count, halves),
			unicode.Is(unicode.Other_Default_Ignorable_Code_Point, letter),
			unicode.Is(unicode.Variation_Selector, letter):
			for _, unit := range utf16.AppendRune(nil, letter) {
				shown = append(shown, []rune(fmt.Sprintf(`\u%04x`, unit))...)
			}
		default:
			shown = append(shown, letter)
		}
	}
	if count == len(letters) {
		return `"` + string(shown) + `"`
	}
	w.short = true
	return fmt.Sprintf(`"%s"... (%d more characters)`, string(shown), len(letters)-count)
}
