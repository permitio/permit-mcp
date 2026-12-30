package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

const (
	// maxPageSize is how many items are shown of a list that has no pages.
	maxPageSize = 100
	// maxDataBytes is the size of the longest data, as JSON. A model has to read all of it.
	maxDataBytes = 64 << 10
)

// The notes of read. They are fixed texts with numbers: nothing that Permit or the client sent has
// a place in them.
const (
	noteNextPage = "There may be more. Call read again with page %d and the same other arguments."
	noteLimited  = "Permit lists only the first %d of these %d results. Narrow the request by the" +
		" filters of the operation to get to the others."
	noteCutPage = "The result is too long, so these are the first %d of the %d items of this" +
		" page."
	noteLongItem = "The first item of this page is too long to show."
	noteOthers   = " To get the others, call read again with per_page %d, pages %d to %d, and the" +
		" same other arguments."
	noteThen    = " Then go on with page %d and per_page %d."
	noteNoPages = "These are the first %d of %d items. This operation has no pages, so the others" +
		" cannot be shown."
	noteTooLong = "The result is too long to show."
)

// page says which part of a list a request asks for.
type page struct {
	// number starts at 1, and size is how many items a page has at most.
	number, size int
	// only says that the operation has no pages, so that there is no other to ask for.
	only bool
}

// pageOf returns the page that the query of a request asks for.
func pageOf(query url.Values) (page, error) {
	if !query.Has(pageSizeParameter) {
		return page{number: 1, size: maxPageSize, only: true}, nil
	}
	size, err := strconv.Atoi(query.Get(pageSizeParameter))
	if err != nil {
		return page{}, fmt.Errorf("the size of the page: %w", err)
	}
	if !query.Has(pageParameter) {
		return page{number: 1, size: size}, nil
	}
	// The input schema has no maximum for it. With 32 bits the number of an item fits an int.
	number, err := strconv.ParseInt(query.Get(pageParameter), 10, 32)
	if err != nil {
		return page{}, inputError("There is no page with a number that large.")
	}
	return page{number: int(number), size: size}, nil
}

// shape returns the result of read for the answer of Permit to an operation. An answer that is no
// list where the operation gives one, or no object, is an error: a result without data would say
// that there is nothing.
func shape(
	operation catalog.Operation, asked page, answer json.RawMessage,
) (readOutput, error) {
	if items, counts := splitAnswer(operation, answer); items != nil {
		return shapeList(operation, asked, items, counts)
	}
	value, err := decode(answer)
	if err != nil {
		return readOutput{}, fmt.Errorf("the answer to %s: %w", operation.ID, err)
	}
	if _, isObject := value.(map[string]any); !isObject || operation.List != catalog.ListNone {
		return readOutput{}, fmt.Errorf("%w: the answer to %s has another shape than its schema",
			permitapi.ErrUnavailable, operation.ID)
	}
	data, _ := newFields(operation.Fields).pick(value)
	encoded, err := json.Marshal(data)
	if err != nil {
		return readOutput{}, fmt.Errorf("the data of %s: %w", operation.ID, err)
	}
	if len(encoded) > maxDataBytes {
		return readOutput{Note: noteTooLong}, nil
	}
	return readOutput{Data: data}, nil
}

// decode returns the value of a JSON text. A number stays as it is written, because one of a
// customer can be too long for a float.
func decode(text json.RawMessage) (value any, err error) {
	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.UseNumber()
	err = decoder.Decode(&value)
	return value, err
}

// splitAnswer returns the items of a list, and the rest of the object that they came in, or nil
// when they came as an array. The items are nil when the answer is no list. They are not decoded,
// because that can take fifty times the memory of the text, and most of a long list is not shown.
func splitAnswer(operation catalog.Operation, answer json.RawMessage) (
	items []json.RawMessage, counts map[string]any,
) {
	if json.Unmarshal(answer, &items) == nil && items != nil {
		return items, nil
	}
	var parts map[string]json.RawMessage
	if operation.List != catalog.ListPaged && operation.List != catalog.ListEither ||
		json.Unmarshal(answer, &parts) != nil || json.Unmarshal(parts["data"], &items) != nil {
		return nil, nil
	}
	delete(parts, "data")
	counts = map[string]any{}
	for name, part := range parts {
		counts[name], _ = decode(part)
	}
	return items, counts
}

// shapeList is shape for the items of a list. counts is the object that they came in, which says
// how many there are. It is nil when they came as an array.
func shapeList(
	operation catalog.Operation, asked page, items []json.RawMessage, counts map[string]any,
) (readOutput, error) {
	var out readOutput
	if !asked.only {
		out.Page, out.PerPage = asked.number, asked.size
	}
	total, counted := count(counts, "total_count")
	if operation.Whole {
		total, counted = len(items), true
	}
	if counted {
		out.TotalCount = &total
	}
	// Permit can count more results than it has pages for.
	reachable, limited := count(counts, "pagination_count")
	if !limited {
		reachable = total
	}
	pages, paged := count(counts, "page_count")
	all, before := len(items), (asked.number-1)*asked.size
	switch {
	case operation.Whole, all > asked.size:
		// Permit did not keep to the page, so these are the items of all pages.
		start := min(before, all)
		items = items[start:min(start+asked.size, all)]
		out.More = start+len(items) < all
	case asked.only:
		// All are here.
	case paged:
		out.More = asked.number < pages
		// Permit gives only the pages that end within its limit. It counts none past the last one.
		if pages > 0 {
			reachable = min(reachable, pages*asked.size)
		}
	case counted || limited:
		out.More = before+asked.size < reachable
	default:
		// Nothing says how many there are, and a full page can be the last one.
		out.More = all == asked.size
	}
	data, fit, err := newFields(operation.Fields).fit(items)
	if err != nil {
		return readOutput{}, err
	}
	out.Data = data
	cut, follows := fit < len(items), out.More
	out.More = follows || cut
	switch {
	case cut && fit == 0 && asked.only:
		out.Note = noteTooLong
	case asked.only && fit < all:
		out.Note = fmt.Sprintf(noteNoPages, fit, all)
	case cut:
		out.Note = noteRest(asked, fit, len(items), follows)
	case out.More:
		out.Note = fmt.Sprintf(noteNextPage, asked.number+1)
	case reachable < total:
		out.Note = fmt.Sprintf(noteLimited, reachable, total)
	}
	return out, nil
}

// noteRest returns the note for a page that shows only the first of its items. It leads to the
// others in smaller pages, and then back to the pages that were asked for when any follow.
func noteRest(asked page, shown, items int, follows bool) string {
	note, size := fmt.Sprintf(noteCutPage, shown, items), shown
	if shown == 0 {
		note, size = noteLongItem, 1
	}
	before := (asked.number - 1) * asked.size
	// The first of the smaller pages starts at the first item that is not shown, or at one before
	// it. An item that is too long to show is skipped, and can be the only one of its page.
	first, last := before/size+2, (before+items+size-1)/size
	if first <= last {
		note += fmt.Sprintf(noteOthers, size, first, last)
	}
	if follows {
		note += fmt.Sprintf(noteThen, asked.number+1, asked.size)
	}
	return note
}

// count returns a number of an answer that counts something, and false when it has none.
func count(answer map[string]any, name string) (int, bool) {
	number, _ := answer[name].(json.Number)
	found, err := strconv.Atoi(number.String())
	if err != nil || found < 0 {
		return 0, false
	}
	return found, true
}

// fields says which parts of a value a caller gets to see. It is a tree of the paths in the Fields
// of an entry, and everything that no path leads to is left out.
type fields struct {
	// value says that a path ends here, at a value that is no object.
	value bool
	// all says that a path ends here in "*", which takes whatever there is.
	all bool
	// below has the names that go on from here. "*" is for every key without a name of its own.
	below map[string]*fields
}

func newFields(paths []string) *fields {
	root := new(fields)
	for _, path := range paths {
		at, last := root, ""
		for name := range strings.SplitSeq(path, ".") {
			if at.below == nil {
				at.below = map[string]*fields{}
			}
			if at.below[name] == nil {
				at.below[name] = new(fields)
			}
			at, last = at.below[name], name
		}
		if last == "*" {
			at.all = true
		} else {
			at.value = true
		}
	}
	return root
}

// pick returns the parts of value that f has, and false when that is nothing. An object in the
// place of a value is nothing: the catalog did not expect it, so nobody decided to show it.
func (f *fields) pick(value any) (any, bool) {
	if f.all {
		return value, true
	}
	switch value := value.(type) {
	case nil:
		return nil, true
	case []any:
		picked := []any{}
		for _, item := range value {
			if part, ok := f.pick(item); ok {
				picked = append(picked, part)
			}
		}
		return picked, true
	case map[string]any:
		if f.below == nil {
			return nil, false
		}
		picked := map[string]any{}
		for key, item := range value {
			below := f.at(key)
			if below == nil {
				continue
			}
			if part, ok := below.pick(item); ok {
				picked[key] = part
			}
		}
		return picked, true
	}
	if !f.value {
		return nil, false
	}
	return value, true
}

// at returns the fields below the key of an object, or nil when none of them is seen.
func (f *fields) at(key string) *fields {
	if below, named := f.below[key]; named {
		return below
	}
	return f.below["*"]
}

// hidden returns the paths in value that f does not have, each once. path is that of value.
func (f *fields) hidden(path []string, value any) []string {
	if f == nil {
		return []string{strings.Join(path, ".")}
	}
	var found []string
	if f.all {
		return nil
	}
	switch value := value.(type) {
	case []any:
		for _, item := range value {
			found = append(found, f.hidden(path, item)...)
		}
	case map[string]any:
		for key, item := range value {
			found = append(found, f.at(key).hidden(append(path, key), item)...)
		}
	}
	slices.Sort(found)
	return slices.Compact(found)
}

// fit picks from the items of a list, from the first one on, as many as fit into the data. It also
// returns how many items that covers. One that is no object has no fields and is left out.
func (f *fields) fit(items []json.RawMessage) (data []any, covered int, err error) {
	data = []any{}
	size := len("[")
	for i, item := range items {
		value, err := decode(item)
		if err != nil {
			return nil, 0, fmt.Errorf("an item of the answer: %w", err)
		}
		object, isObject := value.(map[string]any)
		picked, ok := f.pick(object)
		if !isObject || !ok {
			continue
		}
		encoded, err := json.Marshal(picked)
		if err != nil {
			return nil, 0, fmt.Errorf("an item of the data: %w", err)
		}
		// A comma or the closing bracket comes after it.
		size += len(encoded) + 1
		if size > maxDataBytes {
			return data, i, nil
		}
		data = append(data, picked)
	}
	return data, len(items), nil
}
