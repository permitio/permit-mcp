package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

func TestFields(t *testing.T) {
	for name, tt := range map[string]struct {
		fields        []string
		answer, shown string
	}{
		"a field that is not listed": {
			[]string{"key"}, `{"key": "k", "client_secret": "planted"}`, `{"key": "k"}`,
		},
		"a field that is missing": {[]string{"key", "name"}, `{"key": "k"}`, `{"key": "k"}`},
		"null": {
			[]string{"key", "of.key"}, `{"key": null, "of": null}`, `{"key": null, "of": null}`,
		},
		"values that are no text": {
			[]string{"a", "b", "c"},
			`{"a": 12345678901234567890, "b": 1.50, "c": false}`,
			`{"a": 12345678901234567890, "b": 1.50, "c": false}`,
		},
		"an object in the place of a value": {
			[]string{"key", "keys"},
			`{"key": {"secret": "planted"}, "keys": ["k", {"secret": "planted"}, ["l"]]}`,
			`{"keys": ["k", ["l"]]}`,
		},
		"a value in the place of an object": {
			[]string{"of.key"}, `{"of": "planted"}`, `{}`,
		},
		"objects in objects": {
			[]string{"of.of.key"},
			`{"of": {"of": {"key": "k", "secret": "planted"}, "key": "planted"}, "key": "planted"}`,
			`{"of": {"of": {"key": "k"}}}`,
		},
		"objects in arrays": {
			[]string{"roles.key", "roles.of.id"},
			`{"roles": [{"key": "a", "secret": "planted", "of": [[{"id": 1, "secret": "planted"}]]},
				"planted", {"key": "b"}]}`,
			`{"roles": [{"key": "a", "of": [[{"id": 1}]]}, {"key": "b"}]}`,
		},
		"everything below": {
			[]string{"attributes.*"},
			`{"attributes": {"a": {"b": [{"c": 1}]}, "d": null}, "secret": "planted"}`,
			`{"attributes": {"a": {"b": [{"c": 1}]}, "d": null}}`,
		},
		"every key on the way": {
			[]string{"actions.*.name"},
			`{"actions": {"read": {"name": "r", "secret": "planted"}, "write": {"name": "w"},
				"planted": 1}}`,
			`{"actions": {"read": {"name": "r"}, "write": {"name": "w"}}}`,
		},
		"a name and every key": {
			[]string{"a.*", "a.b.c", "a.d"},
			`{"a": {"b": {"c": 1, "e": "planted"}, "d": {"e": "planted"}, "f": {"g": 2}}}`,
			`{"a": {"b": {"c": 1}, "f": {"g": 2}}}`,
		},
		"a value or an object": {
			[]string{"a", "a.b"}, `{"a": [1, {"b": 2, "c": "planted"}]}`, `{"a": [1, {"b": 2}]}`,
		},
		"no fields": {nil, `{"key": "planted"}`, `null`},
	} {
		t.Run(name, func(t *testing.T) {
			operation := catalog.Operation{Fields: tt.fields}
			out := shaped(t, operation, url.Values{}, tt.answer)
			// Compared as text, so that no number changes.
			encoded, err := json.Marshal(out.Data)
			if err != nil {
				t.Fatal(err)
			}
			want := strings.NewReplacer(" ", "", "\n", "", "\t", "").Replace(tt.shown)
			if string(encoded) != want {
				t.Errorf("got %s, want %s", encoded, want)
			}
			if out.More || out.Note != "" || out.Page != 0 || out.PerPage != 0 ||
				out.TotalCount != nil {
				t.Errorf("an answer that is no list gives %+v", out)
			}
		})
	}
}

// shaped returns the result for an answer to a request with that query.
func shaped(
	t *testing.T, operation catalog.Operation, query url.Values, answer string,
) readOutput {
	t.Helper()
	asked, err := pageOf(query)
	if err != nil {
		t.Fatal(err)
	}
	out, err := shape(operation, asked, json.RawMessage(answer))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// listOf returns a JSON array of n items with the ids from 1 on, each with text.
func listOf(n int, text string) string {
	items := make([]string, n)
	for i := range items {
		items[i] = fmt.Sprintf(`{"id": %d, "text": %q}`, i+1, text)
	}
	return "[" + strings.Join(items, ",") + "]"
}

// idsIn returns the first and the last id in data, and how many there are.
func idsIn(t *testing.T, data any) [3]int {
	t.Helper()
	items, ok := data.([]any)
	if !ok {
		t.Fatalf("the data is %v", data)
	}
	if len(items) == 0 {
		return [3]int{}
	}
	at := func(i int) int {
		item, _ := items[i].(map[string]any)
		id, _ := count(item, "id")
		return id
	}
	return [3]int{at(0), at(len(items) - 1), len(items)}
}

func TestShapeSaysWhetherThereIsMore(t *testing.T) {
	paged := func(items int, counts string) string {
		return `{"data": ` + listOf(items, "t") + counts + `}`
	}
	page := func(number string) url.Values {
		return url.Values{"page": {number}, "per_page": {"10"}}
	}
	none := url.Values{}
	const (
		next    = "There may be more. Call read again with page 3 and the same other arguments."
		limited = "Permit lists only the first 10000 of these 25000 results. Narrow the request" +
			" by the filters of the operation to get to the others."
	)
	for name, tt := range map[string]struct {
		list   catalog.List
		query  url.Values
		answer string
		ids    [3]int
		total  int
		more   bool
		note   string
	}{
		"a page before the last": {
			catalog.ListPaged, page("2"), paged(10, `, "total_count": 25, "page_count": 3`),
			[3]int{1, 10, 10},
			25, true, next,
		},
		"the last page": {
			catalog.ListPaged, page("3"), paged(5, `, "total_count": 25, "page_count": 3`),
			[3]int{1, 5, 5},
			25, false, "",
		},
		"the last page, which is full": {
			catalog.ListPaged, page("2"), paged(10, `, "total_count": 20, "page_count": 2`),
			[3]int{1, 10, 10},
			20, false, "",
		},
		"a page after the last": {
			catalog.ListPaged, page("4"), paged(0, `, "total_count": 25, "page_count": 0`),
			[3]int{},
			25, false, "",
		},
		"no page count": {
			catalog.ListEither, page("2"), paged(10, `, "total_count": 21`),
			[3]int{1, 10, 10},
			21, true, next,
		},
		"no page count on the last page": {
			catalog.ListEither, page("2"), paged(10, `, "total_count": 20`),
			[3]int{1, 10, 10},
			20, false, "",
		},
		"no page count and a limit": {
			catalog.ListPaged, page("1000"),
			paged(10, `, "total_count": 25000, "pagination_count": 10000`),
			[3]int{1, 10, 10},
			25000, false, limited,
		},
		"the last page that Permit gives": {
			catalog.ListPaged, page("1000"),
			paged(10, `, "total_count": 25000, "pagination_count": 10000, "page_count": 1000`),
			[3]int{1, 10, 10},
			25000, false, limited,
		},
		"a page before the last that Permit gives": {
			catalog.ListPaged, page("2"),
			paged(10, `, "total_count": 25000, "pagination_count": 10000, "page_count": 1000`),
			[3]int{1, 10, 10},
			25000, true, next,
		},
		// Permit gives only the pages that end within its limit of 10,000 results.
		"the last page that Permit gives, which ends before the limit": {
			catalog.ListPaged,
			url.Values{"page": {"333"}, "per_page": {"30"}},
			paged(30, `, "total_count": 9995, "pagination_count": 9995, "page_count": 333`),
			[3]int{1, 30, 30},
			9995, false,
			"Permit lists only the first 9990 of these 9995 results. Narrow the request by the" +
				" filters of the operation to get to the others.",
		},
		"the last page that Permit gives, of more results than its limit": {
			catalog.ListPaged,
			url.Values{"page": {"333"}, "per_page": {"30"}},
			paged(30, `, "total_count": 25000, "pagination_count": 10000, "page_count": 333`),
			[3]int{1, 30, 30},
			25000, false,
			"Permit lists only the first 9990 of these 25000 results. Narrow the request by the" +
				" filters of the operation to get to the others.",
		},
		"the last page, with fewer items than are counted": {
			catalog.ListPaged, page("3"),
			paged(4, `, "total_count": 25, "pagination_count": 25, "page_count": 3`),
			[3]int{1, 4, 4},
			25, false, "",
		},
		"counts that are none": {
			catalog.ListPaged, page("2"), paged(10, `, "total_count": "planted", "page_count": -1`),
			[3]int{1, 10, 10},
			-1, true, next,
		},
		"a full array": {
			catalog.ListArray, page("2"), listOf(10, "t"), [3]int{1, 10, 10}, -1, true, next,
		},
		"an array that is not full": {
			catalog.ListArray, page("2"), listOf(9, "t"), [3]int{1, 9, 9}, -1, false, "",
		},
		"an array that the catalog does not know of": {
			catalog.ListNone, page("2"), listOf(10, "t"), [3]int{1, 10, 10}, -1, true, next,
		},
		"an empty array": {catalog.ListArray, page("1"), `[]`, [3]int{}, -1, false, ""},
		"the first page of an array that has everything": {
			catalog.ListArray,
			url.Values{"per_page": {"10"}},
			listOf(25, "t"),
			[3]int{1, 10, 10},
			-1, true,
			"There may be more. Call read again with page 2 and the same other arguments.",
		},
		"the second page of it": {
			catalog.ListArray, page("2"), listOf(25, "t"), [3]int{11, 20, 10}, -1, true, next,
		},
		"the last page of it": {
			catalog.ListArray, page("3"), listOf(25, "t"), [3]int{21, 25, 5}, -1, false, "",
		},
		"a page after the last of it": {
			catalog.ListArray, page("2147483647"), listOf(25, "t"), [3]int{}, -1, false, "",
		},
		"no pages": {
			catalog.ListArray, none, listOf(100, "t"), [3]int{1, 100, 100}, -1, false, "",
		},
		"no pages and too many items": {
			catalog.ListArray, none, listOf(101, "t"),
			[3]int{1, 100, 100},
			-1, true,
			"These are the first 100 of 101 items. This operation has no pages, so the others" +
				" cannot be shown.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			operation := catalog.Operation{List: tt.list, Fields: []string{"id"}}
			out := shaped(t, operation, tt.query, tt.answer)
			if got := idsIn(t, out.Data); got != tt.ids {
				t.Errorf("the first, the last and the number of ids are %v, want %v", got, tt.ids)
			}
			total := -1
			if out.TotalCount != nil {
				total = *out.TotalCount
			}
			if total != tt.total || out.More != tt.more || out.Note != tt.note {
				t.Errorf("got %d, %v and %q\nwant %d, %v and %q",
					total, out.More, out.Note, tt.total, tt.more, tt.note)
			}
			if hasPages := out.Page > 0 && out.PerPage > 0; hasPages != tt.query.Has("per_page") {
				t.Errorf("the page is %d of %d", out.Page, out.PerPage)
			}
		})
	}
}

// TestShapeCutsWhatIsTooLong has items of 1020 bytes, of which 64 fit with their commas.
func TestShapeCutsWhatIsTooLong(t *testing.T) {
	operation := catalog.Operation{List: catalog.ListArray, Fields: []string{"id", "text"}}
	text := strings.Repeat("x", 1020-len(`{"id":10,"text":""}`))
	long := listOf(100, text)
	hugeItem := `{"id": 1, "text": "` + strings.Repeat("x", maxDataBytes) + `"}`
	huge := "[" + hugeItem + `, {"id": 2}]`
	for name, tt := range map[string]struct {
		query  url.Values
		answer string
		ids    [3]int
		more   bool
		note   string
	}{
		"the first page": {
			url.Values{"per_page": {"100"}},
			long,
			[3]int{1, 64, 64},
			true,
			"The result is too long, so these are the first 64 of the 100 items of this page. To" +
				" get the others, call read again with per_page 64, pages 2 to 2, and the same" +
				" other arguments. Then go on with page 2 and per_page 100.",
		},
		"a page in the middle": {
			// The first item that is not shown is 265, and page 5 of 64 items starts at item 257.
			url.Values{"per_page": {"100"}, "page": {"3"}},
			long,
			[3]int{1, 64, 64},
			true,
			"The result is too long, so these are the first 64 of the 100 items of this page. To" +
				" get the others, call read again with per_page 64, pages 5 to 5, and the same" +
				" other arguments. Then go on with page 4 and per_page 100.",
		},
		"no pages": {
			url.Values{},
			long,
			[3]int{1, 64, 64},
			true,
			"These are the first 64 of 100 items. This operation has no pages, so the others" +
				" cannot be shown.",
		},
		"a first item that is too long": {
			url.Values{"per_page": {"10"}, "page": {"3"}},
			huge,
			[3]int{},
			true,
			"The first item of this page is too long to show. To get the others, call read again" +
				" with per_page 1, pages 22 to 22, and the same other arguments.",
		},
		"an item that is too long and alone on its page": {
			url.Values{"per_page": {"1"}, "page": {"3"}},
			"[" + hugeItem + "]",
			[3]int{},
			true,
			"The first item of this page is too long to show. Then go on with page 4 and" +
				" per_page 1.",
		},
		"a first item that is too long, and no pages": {
			url.Values{}, huge, [3]int{}, true, "The result is too long to show.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			out := shaped(t, operation, tt.query, tt.answer)
			encoded, err := json.Marshal(out.Data)
			if err != nil || len(encoded) > maxDataBytes {
				t.Errorf("the data has %d bytes (%v)", len(encoded), err)
			}
			if got := idsIn(t, out.Data); got != tt.ids {
				t.Errorf("the first, the last and the number of ids are %v, want %v", got, tt.ids)
			}
			if out.More != tt.more || out.Note != tt.note {
				t.Errorf("got %v and %q\nwant %v and %q", out.More, out.Note, tt.more, tt.note)
			}
		})
	}
}

// TestTheNotesLeadThroughAList does what the notes say for a list whose first item is too long.
// After the other items of its page, that goes on with pages of the size that was asked for.
func TestTheNotesLeadThroughAList(t *testing.T) {
	const total = 40
	items := make([]string, total)
	for i := range items {
		items[i] = fmt.Sprintf(`{"id": %d}`, i+1)
	}
	items[0] = `{"id": 1, "text": "` + strings.Repeat("x", maxDataBytes) + `"}`
	calls, seen := 0, []int{}
	read := func(number, size int) string {
		calls++
		first := min((number-1)*size, total)
		out, err := shape(
			catalog.Operation{List: catalog.ListArray, Fields: []string{"id", "text"}},
			page{number: number, size: size},
			json.RawMessage("["+strings.Join(items[first:min(first+size, total)], ",")+"]"))
		if err != nil {
			t.Fatal(err)
		}
		if ids := idsIn(t, out.Data); ids[2] > 0 {
			for id := ids[0]; id <= ids[1]; id++ {
				seen = append(seen, id)
			}
		}
		return out.Note
	}
	const cut = "The first item of this page is too long to show. To get the others, call read" +
		" again with per_page %d, pages %d to %d, and the same other arguments. Then go on with" +
		" page %d and per_page %d."
	var small, first, last, next, size int
	if _, err := fmt.Sscanf(read(1, 10), cut, &small, &first, &last, &next, &size); err != nil {
		t.Fatal(err)
	}
	for number := first; number <= last; number++ {
		read(number, small)
	}
	for note := "more"; note != "" && calls < total; next++ {
		note = read(next, size)
	}
	// The last page is full, so only an empty one after it says that there are no more.
	if calls != 1+9+3+1 || len(seen) != total-1 || seen[0] != 2 || !slices.IsSorted(seen) {
		t.Errorf("after %d calls the items are %v", calls, seen)
	}
}

// TestAWholeListEnds has the lists that Permit sends as a whole for any page, with as many items as
// a page has, with fewer and with more.
func TestAWholeListEnds(t *testing.T) {
	operations, err := catalog.Default()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{
		"list_organization_members", "get_condition_set_ancestors",
		"get_condition_set_descendants",
	} {
		operation, _ := operations.Operation(id)
		for _, total := range []int{0, 4, 10, 25} {
			answer := "[" + strings.TrimSuffix(strings.Repeat(`{"id": 1},`, total), ",") + "]"
			seen := 0
			for number := 1; number <= 4; number++ {
				out, err := shape(operation, page{number: number, size: 10},
					json.RawMessage(answer))
				if err != nil {
					t.Fatal(err)
				}
				items, _ := out.Data.([]any)
				seen += len(items)
				if more := number*10 < total; out.More != more || (out.Note != "") != more ||
					out.TotalCount == nil || *out.TotalCount != total {
					t.Errorf("%s: page %d of %d items gives %+v", id, number, total, out)
				}
			}
			if seen != total {
				t.Errorf("%s: the pages have %d of %d items", id, seen, total)
			}
		}
	}
}

// TestShapeDecodesOnlyWhatItShows counts allocations, as decoding a number takes one at least. It
// must not run in parallel with other tests, whose allocations would count.
func TestShapeDecodesOnlyWhatItShows(t *testing.T) {
	const numbers = 20_000
	item := `{"id": [` + strings.Repeat("0,", numbers-1) + `0]}`
	array := "[" + strings.Repeat(item+",", 49) + item + "]"
	for list, answer := range map[catalog.List]string{
		catalog.ListArray: array,
		catalog.ListPaged: `{"data": ` + array + `, "total_count": 50}`,
	} {
		allocations := testing.AllocsPerRun(1, func() {
			out := shaped(t, catalog.Operation{List: list, Fields: []string{"id"}},
				url.Values{"per_page": {"100"}}, answer)
			if items, _ := out.Data.([]any); len(items) != 1 {
				t.Errorf("a list that is %q shows %d items", list, len(items))
			}
		})
		// One item is shown, and one more is decoded to see that it does not fit.
		if allocations > 10*numbers {
			t.Errorf("a list that is %q takes %.0f allocations", list, allocations)
		}
	}
}

// TestShapeFillsTheData has answers that are as long as they may be, and one byte longer. Text that
// JSON escapes counts by its escaped length.
func TestShapeFillsTheData(t *testing.T) {
	for _, extra := range []int{0, 1} {
		single := strings.Repeat("x", maxDataBytes-len(`{"text":"\u003c"}`)+extra) + "<"
		out := shaped(t, catalog.Operation{Fields: []string{"text"}}, url.Values{},
			`{"text": "`+single+`"}`)
		if cut := out.Data == nil; cut != (extra == 1) || cut != (out.Note != "") || out.More {
			t.Errorf("an object with %d bytes too many: cut is %v, the note %q",
				extra, cut, out.Note)
		}
		item := single[len("[]"):]
		out = shaped(t, catalog.Operation{Fields: []string{"text"}}, url.Values{},
			`[{"text": "`+item+`"}]`)
		if items, _ := out.Data.([]any); len(items) != 1-extra {
			t.Errorf("a list with %d bytes too many has %d items", extra, len(items))
		}
	}
}

// TestShapeTakesOnlyObjectsAsItems has a list with items that have no fields.
func TestShapeTakesOnlyObjectsAsItems(t *testing.T) {
	out := shaped(t, catalog.Operation{Fields: []string{"id"}}, url.Values{},
		`["planted", {"id": 1}, null, [{"id": 2}], {"planted": 3}]`)
	want := []any{map[string]any{"id": json.Number("1")}, map[string]any{}}
	if !reflect.DeepEqual(out.Data, want) {
		t.Errorf("got %v", out.Data)
	}
}

// TestShapeTakesAPageOnlyFromAList has an object with a field data that is no page.
func TestShapeTakesAPageOnlyFromAList(t *testing.T) {
	out := shaped(t, catalog.Operation{Fields: []string{"data"}},
		url.Values{"per_page": {"10"}}, `{"data": ["d"], "total_count": 5}`)
	if data, ok := out.Data.(map[string]any); !ok || data["data"] == nil ||
		out.TotalCount != nil || out.Page != 0 {
		t.Errorf("an object gives %+v", out)
	}
}

// TestShapeRefusesWhatTheOperationDoesNotGive has answers that would be shown as nothing at all,
// as if there were nothing.
func TestShapeRefusesWhatTheOperationDoesNotGive(t *testing.T) {
	for _, tt := range []struct {
		list   catalog.List
		answer string
	}{
		{catalog.ListNone, `null`},
		{catalog.ListNone, `"planted"`},
		{catalog.ListArray, `null`},
		{catalog.ListArray, `{"data": [{"id": "planted"}], "total_count": 1}`},
		{catalog.ListPaged, `{"data": "planted", "total_count": 1}`},
		{catalog.ListPaged, `{"data": null, "total_count": 1}`},
		{catalog.ListEither, `{"items": [{"id": "planted"}]}`},
	} {
		operation := catalog.Operation{
			ID: "list_things", List: tt.list, Fields: []string{"id"},
		}
		out, err := shape(operation, page{number: 1, size: 10}, json.RawMessage(tt.answer))
		if !errors.Is(err, permitapi.ErrUnavailable) || out.Data != nil ||
			!strings.Contains(err.Error(), "list_things") ||
			strings.Contains(err.Error(), "planted") {
			t.Errorf("a list that is %q gives %v and %v for %s", tt.list, out.Data, err, tt.answer)
		}
	}
}
