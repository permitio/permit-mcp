package tools

import (
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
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
		"no object at all": {[]string{"key"}, `"planted"`, `null`},
		"no fields":        {nil, `{"key": "planted"}`, `null`},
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
	huge := `[{"id": 1, "text": "` + strings.Repeat("x", maxDataBytes) + `"}, {"id": 2}]`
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
				" get the others, call read again with per_page 64, from page 2 on, and the same" +
				" other arguments.",
		},
		"a page in the middle": {
			// The first item that is not shown is 265, and page 5 of 64 items starts at item 257.
			url.Values{"per_page": {"100"}, "page": {"3"}},
			long,
			[3]int{1, 64, 64},
			true,
			"The result is too long, so these are the first 64 of the 100 items of this page. To" +
				" get the others, call read again with per_page 64, from page 5 on, and the same" +
				" other arguments.",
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
				" with per_page 1, from page 22 on, and the same other arguments.",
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
	for list, answer := range map[catalog.List]string{
		catalog.ListNone:  `{"data": ["d"], "total_count": 5}`,
		catalog.ListArray: `{"data": ["d"], "total_count": 5}`,
		catalog.ListPaged: `{"data": "d", "total_count": 5}`,
	} {
		out := shaped(t, catalog.Operation{List: list, Fields: []string{"data"}},
			url.Values{"per_page": {"10"}}, answer)
		if data, ok := out.Data.(map[string]any); !ok || data["data"] == nil ||
			out.TotalCount != nil || out.Page != 0 {
			t.Errorf("a list that is %q gives %+v", list, out)
		}
	}
}
