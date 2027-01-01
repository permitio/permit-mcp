package tools

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
)

// catalogOperation is an operation of a test with the decision about it.
type catalogOperation struct {
	definition catalog.Definition
	entry      catalog.Entry
}

// shown is an exposed operation that writes, which needs no fields.
func shown(id, path, description string) catalogOperation {
	return catalogOperation{
		catalog.Definition{ID: id, Method: "POST", Path: path},
		catalog.Entry{Exposed: true, Tier: catalog.TierDataWrite, Description: description},
	}
}

// hidden is an operation that is not exposed.
func hidden(id, path string) catalogOperation {
	return catalogOperation{
		catalog.Definition{ID: id, Method: "POST", Path: path},
		catalog.Entry{Tier: catalog.TierDataWrite, Reason: "It returns a secret."},
	}
}

// catalogBench returns a bench with the tools search_operations and describe_operation over a
// catalog of the operations. Neither tool may send a request to the Permit API.
func catalogBench(
	t *testing.T, schemas map[string]json.RawMessage, operations ...catalogOperation,
) *bench {
	t.Helper()
	file := catalog.File{Schemas: schemas}
	entries := map[string]catalog.Entry{}
	for _, operation := range operations {
		file.Operations = append(file.Operations, operation.definition)
		entries[operation.definition.ID] = operation.entry
	}
	c, err := catalog.New(file, entries)
	if err != nil {
		t.Fatal(err)
	}
	b := newBench(t, false, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("a request arrived at %q", r.URL.Path)
		http.NotFound(w, r)
	})
	b.registry.deps.Catalog = c
	add(b.registry, searchOperations())
	add(b.registry, describeOperation())
	return b
}

// search calls search_operations and returns the ids that it found, and its note.
func search(t *testing.T, b *bench, query string) (ids []string, note string) {
	t.Helper()
	text, failed := b.call("search_operations", searchInput{Query: query})
	var out searchOutput
	if err := json.Unmarshal([]byte(text), &out); failed || err != nil {
		t.Fatalf("the answer to %q is %q", query, text)
	}
	for _, operation := range out.Operations {
		ids = append(ids, operation.ID)
	}
	return ids, out.Note
}

func TestSearchRanks(t *testing.T) {
	operations := []catalogOperation{
		shown("users_list", "/a", "Does a thing."),
		shown("list_users", "/b", "Does a thing."),
		shown("list_all_users", "/c", "Does a thing."),
		shown("get_user", "/d", "Lists one."),
		shown("fetch", "/list/users", "Does a thing."),
		shown("users", "/e", "Does a thing."),
		shown("create_role", "/f", "Does a thing."),
	}
	// Both words in the id, then one there and one in the description, both in the path, and last
	// the operation that has only one of the words, though that is in its id.
	want := []string{"list_users", "users_list", "list_all_users", "get_user", "fetch", "users"}
	for range 2 {
		got, note := search(t, catalogBench(t, nil, operations...), "List USERS!")
		if !slices.Equal(got, want) || note != "" {
			t.Errorf("found %v with the note %q, want %v", got, note, want)
		}
		slices.Reverse(operations)
	}
}

// TestSearchFindsWhatAQuestionIsAbout has queries of the words that people use, on the catalog of
// the Permit API, of a server that only reads and of one that can write.
func TestSearchFindsWhatAQuestionIsAbout(t *testing.T) {
	reads, writes := newBench(t, false, nil), newBench(t, false, nil)
	c, err := catalog.Default()
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range []*bench{reads, writes} {
		b.registry.deps.Catalog = c
		add(b.registry, searchOperations())
	}
	writes.registry.deps.Changes = &Changes{}
	for query, tt := range map[string]struct {
		want   string
		within int
	}{
		"get all users":               {"list_users", 5},
		"show me the projects":        {"list_projects", 5},
		"what roles does a user have": {"get_user", 5},
		// Others match as well as this one, but they change something.
		"show a tenant": {"get_tenant", 1},
		// The best match comes first, although read does not run it.
		"how do I delete a user": {"delete_user", 1},
	} {
		for _, b := range []*bench{reads, writes} {
			ids, _ := search(t, b, query)
			if !slices.Contains(ids[:min(len(ids), tt.within)], tt.want) {
				t.Errorf("%q finds %q, want %s in the first %d", query, ids, tt.want, tt.within)
			}
		}
	}
}

// TestSearchPrefersWhatAToolRuns has three operations that match a query equally well, on a server
// that can write: one that no tool runs, one that needs a plan and one that reads.
func TestSearchPrefersWhatAToolRuns(t *testing.T) {
	stuck := shown("tag", "/a", "Does a thing.")
	read := shown("tag_other", "/b", "Does a thing.")
	read.definition.Method, read.entry.Tier = http.MethodGet, catalog.TierRead
	read.definition.Response = json.RawMessage(
		`{"type":"object","properties":{"id":{"type":"string"}}}`)
	read.entry.Fields = []string{"id"}
	planned := shown("tag_one", "/b", "Does a thing.")
	planned.definition.Method, planned.entry.Tier = http.MethodDelete, catalog.TierDelete
	planned.entry.Change = &catalog.Change{
		Kind: catalog.KindDelete, Before: catalog.Lookup{Read: "tag_other"},
	}
	b := catalogBench(t, nil, stuck, planned, read)
	b.registry.deps.Changes = &Changes{}
	want := []string{"tag_other", "tag_one", "tag"}
	if ids, _ := search(t, b, "tag"); !slices.Equal(ids, want) {
		t.Errorf("found %q, want %q", ids, want)
	}
}

// TestSearchFindsFillerWhenThereIsNothingElse has queries without a word that says more.
func TestSearchFindsFillerWhenThereIsNothingElse(t *testing.T) {
	b := catalogBench(t, nil,
		shown("list_all", "/a", "Does a thing."), shown("add_role", "/b", "Does a thing."))
	for query, want := range map[string]string{
		"get all": "list_all", "all of the roles": "add_role",
	} {
		if got, _ := search(t, b, query); !slices.Equal(got, []string{want}) {
			t.Errorf("%q found %v, want %s", query, got, want)
		}
	}
}

func TestSearchCountsARepeatedWordOnce(t *testing.T) {
	b := catalogBench(t, nil,
		shown("list_it", "/a", "Does a thing."), shown("add_role", "/b", "Does a thing."))
	// Were "list" counted three times, list_it would come first.
	got, _ := search(t, b, "list list lists role")
	if want := []string{"add_role", "list_it"}; !slices.Equal(got, want) {
		t.Errorf("found %v, want %v", got, want)
	}
}

func TestSearchMatchesStartsOfWords(t *testing.T) {
	b := catalogBench(t, nil,
		shown("rotate_api_key", "/a", "Does a thing."), shown("get_id", "/b", "Does a thing."),
		shown("add_policy", "/c", "Does a thing."))
	for query, want := range map[string][]string{
		"keys": {"rotate_api_key"}, // The plural is dropped.
		"rot":  {"rotate_api_key"},
		"ey":   nil,
		"ids":  nil, // A short word keeps its "s".
		"id":   {"get_id"},
		// The plural of a word that ends in "y".
		"policies": {"add_policy"},
		// A word this short says nothing as the start of another one, such as "in" of "instance".
		"ap": nil,
	} {
		if got, _ := search(t, b, query); !slices.Equal(got, want) {
			t.Errorf("%q found %v, want %v", query, got, want)
		}
	}
}

func TestSearchGivesAtMostTwenty(t *testing.T) {
	var operations []catalogOperation
	for i := range 25 {
		operations = append(operations,
			shown(fmt.Sprintf("thing_%02d", i), "/a", "Does a thing."))
	}
	got, note := search(t, catalogBench(t, nil, operations...), "thing")
	if len(got) != 20 || got[0] != "thing_00" || got[19] != "thing_19" {
		t.Errorf("found %v", got)
	}
	if !strings.Contains(note, "25 operations") || !strings.Contains(note, "other words") {
		t.Errorf("the note is %q", note)
	}
	got, note = search(t, catalogBench(t, nil, operations[:20]...), "thing")
	if len(got) != 20 || note != "" {
		t.Errorf("found %d with the note %q", len(got), note)
	}
}

func TestSearchFindsNothing(t *testing.T) {
	b := catalogBench(t, nil,
		shown("list_users", "/a", "Does a thing."), hidden("list_secrets", "/secrets"))
	for _, query := range []string{"zebra", "secrets"} {
		text, failed := b.call("search_operations", searchInput{Query: query})
		if failed || !strings.Contains(text, `"operations":[]`) ||
			!strings.Contains(text, "other words") || strings.Contains(text, query) {
			t.Errorf("the answer to %q is %q", query, text)
		}
	}
	for _, record := range b.records() {
		if record["operation"] != "catalog.search" || record["outcome"] != "ok" {
			t.Errorf("the record is %v", record)
		}
	}
	if logs := b.logs.String(); strings.Contains(logs, "zebra") {
		t.Errorf("the log has the query: %s", logs)
	}
}

func TestSearchUsesTwentyWords(t *testing.T) {
	b := catalogBench(t, nil, shown("list_users", "/a", "Does a thing."))
	words := make([]string, 19)
	for i := range words {
		words[i] = fmt.Sprintf("z%d", i)
	}
	// A word that is repeated takes no room of another.
	nineteen := strings.Join(words, " ") + " z0 z0"
	if got, _ := search(t, b, nineteen+" users"); len(got) != 1 {
		t.Errorf("the 20th word found %v", got)
	}
	if got, _ := search(t, b, nineteen+" z19 users"); len(got) != 0 {
		t.Errorf("the 21st word found %v", got)
	}
}

func TestSearchNeedsAWord(t *testing.T) {
	b := catalogBench(t, nil, shown("list_users", "/a", "Does a thing."))
	for _, query := range []string{"", " ?! _ "} {
		text, failed := b.call("search_operations", searchInput{Query: query})
		if !failed || !strings.Contains(text, `"list users"`) {
			t.Errorf("the answer to %q is %q", query, text)
		}
	}
	if records := b.records(); len(records) != 2 || records[0]["outcome"] != "invalid_input" {
		t.Errorf("the records are %v", records)
	}
}
