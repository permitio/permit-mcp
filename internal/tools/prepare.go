package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/change"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
	"github.com/permitio/permit-mcp/v2/internal/plan"
)

// Why a write is refused before it is sent.
const (
	errExists = inputError("What this creates is there already. Use an operation that updates it.")
	errGone   = inputError("Permit has nothing there that this could change. Check the ids and" +
		" keys in the arguments.")
	errAmbiguous = inputError("The keys in the arguments fit several objects at Permit. Use ids" +
		" instead of keys.")
	errEmptyValue = inputError("A text in the arguments that says what this is about cannot be" +
		" empty.")
	errPolicyID = inputError("The arguments name a part of the policy, such as a role, a relation" +
		" or a permission, by its id. Name it by its key, so that the plan can say what changes.")
	errNewKey = inputError(`A key that is "." or ".." cannot be looked up, so this cannot be` +
		" planned.")
)

// prepared is what a write would do. It comes from reads alone.
type prepared struct {
	changes []change.Difference
	// unseen are the fields that an update sends and no read shows. What they have now is not
	// known, so they count as changed.
	unseen []string
	along  []alongList
	// state is the digest of all that was read, and binding what a plan for the write is valid for.
	state   plan.Digest
	binding plan.Binding
}

// alongList is a list of what changes along with an object.
type alongList struct {
	what string
	// items are those of the first page, with the fields that a plan shows.
	items []any
	// total is how many there are in all, when Permit says so, and more says that there are, or may
	// be, others than items.
	total *int
	more  bool
}

// prepare finds out what a write would do, and sends nothing but reads. The operation has a Change,
// and the arguments have passed checkArguments.
func prepare(
	ctx context.Context, c *call, session *permitapi.Session,
	operation catalog.Operation, arguments map[string]any,
) (prepared, error) {
	r := reader{c.registry.deps.Catalog, session, operation, arguments}
	write := operation.Change
	body, _ := arguments[bodyInput].(map[string]any)
	for _, path := range write.Keys {
		if hasID(body, strings.Split(path, ".")) {
			return prepared{}, errPolicyID
		}
	}
	before, err := r.object(ctx)
	switch {
	case write.Kind == catalog.KindCreate && errors.Is(err, permitapi.ErrSegment):
		return prepared{}, errNewKey
	case err != nil:
		return prepared{}, err
	case write.Kind != catalog.KindCreate && before == nil:
		return prepared{}, errGone
	case write.Kind == catalog.KindCreate && before != nil && !write.Idempotent:
		return prepared{}, errExists
	}
	paths := r.shown(write.Before)
	shown, data := newFields(paths), dataPaths(paths)
	picked, _ := shown.pick(before)
	known, _ := picked.(map[string]any)
	out := prepared{changes: change.Diff(known, after(write, known, body), data)}
	if write.Kind == catalog.KindUpdate {
		out.unseen = shown.hidden(nil, body)
	}
	// The state is all of the object, with what nobody decided to show, unless parts of it do not
	// matter. It is null when there is none.
	states := []any{nil}
	switch {
	case before == nil:
	case write.Before.Show != nil:
		states[0] = change.State(known, data)
	default:
		states[0] = change.State(before, data)
	}
	for _, along := range write.Along {
		var list alongList
		if list, err = r.along(ctx, along, before); err != nil {
			return prepared{}, err
		}
		out.along = append(out.along, list)
		states = append(states, list.total,
			change.State(list.items, dataPaths(r.shown(along.Lookup))))
	}
	if out.state, err = plan.DigestOf(states); err != nil {
		return prepared{}, err
	}
	out.binding, err = bindingFor(c, session, operation, arguments)
	return out, err
}

// bindingFor returns what a plan of this caller for the write is valid for.
func bindingFor(
	c *call, session *permitapi.Session, operation catalog.Operation, arguments map[string]any,
) (plan.Binding, error) {
	digest, err := plan.DigestOf(arguments)
	return plan.Binding{
		Caller: c.caller.Key(), Organization: session.Organization().ID,
		Operation: operation.ID, Scope: operation.Tier.Scope(), Arguments: digest,
	}, err
}

// hasID reports whether there is an id at the path below value, in any item of the lists there.
func hasID(value any, path []string) bool {
	switch value := value.(type) {
	case []any:
		return slices.ContainsFunc(value, func(item any) bool { return hasID(item, path) })
	case map[string]any:
		for name, field := range value {
			if len(path) > 0 && (path[0] == "*" || path[0] == name) && hasID(field, path[1:]) {
				return true
			}
		}
	case string:
		return len(path) == 0 && isID(value)
	}
	return false
}

// isID reports whether Permit takes a text for an id. It reads every one that Python's UUID does:
// that drops "urn:" and "uuid:", the braces around it and all dashes, and reads the 32 characters
// left as a number.
func isID(text string) bool {
	text = strings.ReplaceAll(strings.ReplaceAll(text, "urn:", ""), "uuid:", "")
	text = strings.ReplaceAll(strings.Trim(text, "{}"), "-", "")
	return utf8.RuneCountInString(text) == 32 && !strings.ContainsFunc(text, func(r rune) bool {
		return !unicode.IsDigit(r) && !unicode.IsSpace(r) && !unicode.IsControl(r) &&
			!strings.ContainsRune("abcdefABCDEFxX_+", r)
	})
}

// after returns the state that a write leaves behind. before is empty when the object is not there.
func after(write *catalog.Change, before, body map[string]any) map[string]any {
	items, _ := body[write.List].([]any)
	switch write.Kind {
	case catalog.KindCreate:
		if len(before) > 0 {
			return before
		}
		return body
	case catalog.KindUpdate:
		return change.Update(before, body,
			change.Rules{Merge: write.Merge, NullKeeps: write.NullKeeps})
	case catalog.KindAdd:
		return change.Add(before, write.List, items)
	case catalog.KindRemove:
		return change.Remove(before, write.List, items)
	case catalog.KindDelete:
	}
	return nil
}

// dataPaths returns the paths of the free data of customers among the Fields of an entry, which are
// those that end in "*".
func dataPaths(fields []string) []string {
	var paths []string
	for _, field := range fields {
		if path, isData := strings.CutSuffix(field, ".*"); isData {
			paths = append(paths, path)
		}
	}
	return paths
}

// reader sends the reads that say what a write would do.
type reader struct {
	catalog   *catalog.Catalog
	session   *permitapi.Session
	write     catalog.Operation
	arguments map[string]any
}

// object returns the object that the write is about as Permit has it, or nil when there is none.
func (r reader) object(ctx context.Context) (map[string]any, error) {
	lookup := r.write.Change.Before
	read, values, err := r.values(lookup, nil)
	if err != nil {
		return nil, err
	}
	value, items, counts, err := r.ask(ctx, read, values)
	status, answered := errors.AsType[*permitapi.StatusError](err)
	switch {
	case answered && status.Code == http.StatusNotFound:
		return nil, nil
	case err != nil:
		return nil, err
	case read.List == catalog.ListNone:
		items = []any{value}
	}
	var found map[string]any
	for _, item := range items {
		object, isObject := item.(map[string]any)
		switch {
		case !isObject:
			return nil, badAnswer(read)
		case slices.ContainsFunc(lookup.Exact, func(name string) bool {
			return values[name] == nil && object[name] != nil
		}):
			continue
		case found != nil:
			return nil, errAmbiguous
		}
		found = object
	}
	// The one that is meant can also be among those that are not on this page.
	if _, more := counted(items, counts); more {
		return nil, errAmbiguous
	}
	return found, nil
}

// along returns a list of what changes along with the object.
func (r reader) along(
	ctx context.Context, along catalog.Along, before map[string]any,
) (alongList, error) {
	read, values, err := r.values(along.Lookup, before)
	if err != nil {
		return alongList{}, err
	}
	_, items, counts, err := r.ask(ctx, read, values)
	if err != nil {
		return alongList{}, err
	}
	total, more := counted(items, counts)
	picked, _ := newFields(r.shown(along.Lookup)).pick(items)
	items, _ = picked.([]any)
	return alongList{what: along.What, items: items, total: total, more: more}, nil
}

// shown returns the paths of what a plan shows of the answer to a read.
func (r reader) shown(lookup catalog.Lookup) []string {
	if lookup.Show != nil {
		return lookup.Show
	}
	read, _ := r.catalog.Operation(lookup.Read)
	return read.Fields
}

// counted returns how many items a list has in all, when Permit says so, and whether there are, or
// may be, more than these.
func counted(items []any, counts map[string]any) (total *int, more bool) {
	if number, ok := count(counts, "total_count"); ok {
		return &number, number > len(items)
	}
	return nil, len(items) >= maxPageSize
}

// values returns a read and the values of its parameters. A filter without a value would match
// everything, so one that has to have a value and does not is an error.
func (r reader) values(lookup catalog.Lookup, before map[string]any) (
	read catalog.Operation, values map[string]any, err error,
) {
	// The gate of the catalog has checked that there is one.
	read, _ = r.catalog.Operation(lookup.Read)
	values = map[string]any{}
	for _, parameter := range read.Parameters {
		value, given := lookup.With[parameter.Name]
		from, isFrom := value.(catalog.From)
		switch {
		case parameter.Name == pageSizeParameter:
			value = json.Number(strconv.Itoa(maxPageSize))
		case isFrom:
			if value, err = r.at(from, before); err != nil {
				return read, nil, err
			}
		case !given:
			value = r.arguments[parameter.Name]
		}
		if value == "" {
			return read, nil, errEmptyValue
		}
		if value != nil {
			values[parameter.Name] = value
		}
	}
	if len(lookup.OneOf) > 0 && !slices.ContainsFunc(lookup.OneOf,
		func(name string) bool { return values[name] != nil }) {
		return read, nil, inputError("One of these needs a value: " +
			strings.Join(lookup.OneOf, ", ") + ".")
	}
	return read, values, nil
}

// at returns the value that from leads to, or nil when the arguments have none. The object always
// has one.
func (r reader) at(from catalog.From, before map[string]any) (any, error) {
	source, path := from.Split()
	value := r.arguments[bodyInput]
	if source == catalog.FromBefore {
		value = before
	}
	for _, name := range path {
		object, _ := value.(map[string]any)
		value = object[name]
	}
	if source == catalog.FromBefore && (value == nil || value == "") {
		return nil, badAnswer(r.write)
	}
	return value, nil
}

// ask sends a read and returns its answer as decodeAnswer does. A list always has items.
func (r reader) ask(ctx context.Context, read catalog.Operation, values map[string]any) (
	value any, items []any, counts map[string]any, err error,
) {
	segments, query, err := request(read, values, r.session.Organization().ID.String())
	if err != nil {
		return nil, nil, nil, err
	}
	var answer json.RawMessage
	if err = r.session.Read(ctx, &answer, query, segments...); err != nil {
		return nil, nil, nil, err
	}
	value, items, counts, err = decodeAnswer(read, answer)
	if err == nil && read.List != catalog.ListNone && items == nil {
		err = badAnswer(read)
	}
	return value, items, counts, err
}

// badAnswer says that Permit answered something that a plan cannot be made from.
func badAnswer(operation catalog.Operation) error {
	return fmt.Errorf("%w: an answer for the plan of %s is not what the specification says",
		permitapi.ErrUnavailable, operation.ID)
}
