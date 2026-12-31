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
		// Only their descriptions speak of invites. The list of open ones may come first.
		"invite a team member": {"create_organization_members", 2},
		"cancel an invite":     {"delete_organization_member", 1},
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

// neverRuns is the note of search_operations about an operation that is not exposed.
func neverRuns(id string) string {
	return "The operation that fits best is " + id + ", which this server never runs. If there is" +
		" no other one for it, leave it to a person: search_docs may say how they do it."
}

// TestSearchSaysWhatIsNeverRun has operations that are not exposed. The note names one if the
// question has all words of its id, and no other operation fits as well. No list has one.
func TestSearchSaysWhatIsNeverRun(t *testing.T) {
	old := hidden("list_groups", "/b")
	old.definition.Deprecated = true
	for name, tt := range map[string]struct {
		offered catalogOperation
		never   []catalogOperation
		query   string
		want    []string
		note    string
	}{
		"nothing else matches": {
			offered: shown("list_users", "/a", "Lists."),
			never:   []catalogOperation{hidden("get_secret_key", "/b")},
			query:   "get the secret key",
			note:    neverRuns("get_secret_key"),
		},
		"it has more words of the query": {
			offered: shown("create_tag", "/a", "Adds."),
			never:   []catalogOperation{hidden("create_api_key", "/b")},
			query:   "create an API key",
			want:    []string{"create_tag"},
			note:    neverRuns("create_api_key"),
		},
		"it has the words in its id": {
			offered: shown("tag", "/a", "Adds a key."),
			never:   []catalogOperation{hidden("add_a_key", "/b")},
			query:   "add a key",
			want:    []string{"tag"},
			note:    neverRuns("add_a_key"),
		},
		"its id has fewer words": {
			offered: shown("end_shop_member", "/a", "Ends."),
			never:   []catalogOperation{hidden("end_shop", "/b")},
			query:   "end shop",
			want:    []string{"end_shop_member"},
			note:    neverRuns("end_shop"),
		},
		"its id has more words of the question": {
			offered: shown("add_api_key", "/a", "Adds."),
			never:   []catalogOperation{hidden("get_api_key", "/b")},
			query:   "how do I get an API key",
			want:    []string{"add_api_key"},
			note:    neverRuns("get_api_key"),
		},
		"it fits best of those that are never run": {
			offered: shown("list_users", "/a", "Lists."),
			never: []catalogOperation{
				hidden("add_api_key", "/b"), hidden("get_api_key", "/c"),
				hidden("set_api_key", "/d"),
			},
			query: "get my API key",
			note:  neverRuns("get_api_key"),
		},
		"the question has another form of a word": {
			offered: shown("end_shop_member", "/a", "Ends."),
			never:   []catalogOperation{hidden("end_shop", "/b")},
			query:   "end shops",
			want:    []string{"end_shop_member"},
			note:    neverRuns("end_shop"),
		},
		"it fits only a part of the question, and no other one fits more": {
			offered: shown("create_shop", "/a", "Adds."),
			never:   []catalogOperation{hidden("create_api_key", "/b")},
			query:   "create an API key for the shop",
			want:    []string{"create_shop"},
			note:    neverRuns("create_api_key"),
		},
		// The question does not say that it is about requests. A tool answers it: who_can.
		"its id says more than the question": {
			offered: shown("list_roles", "/a", "Lists what gives rights."),
			never:   []catalogOperation{hidden("list_access_requests", "/b")},
			query:   "list who has access",
			want:    []string{"list_roles"},
		},
		"another one has the word that it lacks": {
			offered: shown("delete_shop_invite", "/a", "Ends."),
			never:   []catalogOperation{hidden("delete_shop", "/b")},
			query:   "delete an invite of the shop",
			want:    []string{"delete_shop_invite"},
		},
		"the question has a name that no operation has": {
			offered: shown("delete_shop_member", "/a", "Ends."),
			never:   []catalogOperation{hidden("delete_shop", "/b")},
			query:   "delete my shop acme",
			want:    []string{"delete_shop_member"},
			note:    neverRuns("delete_shop"),
		},
		"another one has as many words of the query, but in its description": {
			offered: shown("create_rule", "/a", "Adds a rule. Its names are keys of a shop."),
			never:   []catalogOperation{hidden("create_api_key", "/b")},
			query:   "create an API key for the shop",
			want:    []string{"create_rule"},
			note:    neverRuns("create_api_key"),
		},
		"another one has as many words of the query": {
			offered: shown("list_shop_invites", "/a", "Lists."),
			never:   []catalogOperation{hidden("delete_shop", "/b")},
			query:   "delete shop invite",
			want:    []string{"list_shop_invites"},
		},
		"the question names another one in full too": {
			offered: shown("add_key", "/a", "Adds."),
			never:   []catalogOperation{hidden("add_a_key", "/b")},
			query:   "add a key",
			want:    []string{"add_key"},
		},
		"there is another way to it": {
			offered: shown("copy_environment_async", "/a", "Copies."),
			never:   []catalogOperation{hidden("copy_environment", "/b")},
			query:   "copy environment",
			want:    []string{"copy_environment_async"},
		},
		"there is another way to what fits better": {
			offered: shown("list_api_tags", "/a", "Lists."),
			never: []catalogOperation{
				hidden("get_api_key", "/b"), hidden("get_api_key_scope", "/c"),
			},
			query: "get the scope of my API key",
			want:  []string{"list_api_tags"},
		},
		"the question names two in full": {
			offered: shown("list_users", "/a", "Lists."),
			never: []catalogOperation{
				hidden("add_shop_key", "/b"), hidden("shop_key", "/c"),
			},
			query: "add a shop key",
			note:  neverRuns("add_shop_key"),
		},
		"two in full, and one has a word in its path only": {
			offered: shown("list_users", "/a", "Lists."),
			never: []catalogOperation{
				hidden("get_shop_key", "/tag"), hidden("get_shop_key_tag", "/b"),
			},
			query: "get the tag of a shop key",
			note:  neverRuns("get_shop_key_tag"),
		},
		"another one fits as well": {
			offered: shown("set_api_key", "/a", "Sets."),
			never:   []catalogOperation{hidden("add_api_key", "/b")},
			query:   "API key",
			want:    []string{"set_api_key"},
		},
		// Two words in an id are worth as much as three in a description.
		"another one has more words of the query": {
			offered: shown("get_people_of_tenant", "/a", "Lists the members of a shop."),
			never:   []catalogOperation{hidden("list_shops", "/b")},
			query:   "list shop members",
			want:    []string{"get_people_of_tenant"},
		},
		"another one fits better": {
			offered: shown("add_key", "/a", "Adds."),
			never:   []catalogOperation{hidden("add_key_to_all", "/b")},
			query:   "add key",
			want:    []string{"add_key"},
		},
		"it is deprecated": {
			offered: shown("list_direct_groups", "/a", "Lists."),
			never:   []catalogOperation{old},
			query:   "list groups",
			want:    []string{"list_direct_groups"},
		},
		"it has one word of the query": {
			offered: shown("list_roles", "/a", "Lists the data of roles."),
			never:   []catalogOperation{hidden("get_all_data", "/b")},
			query:   "get all data",
			want:    []string{"list_roles"},
		},
		"it does not match": {
			offered: shown("list_users", "/a", "Lists."),
			never:   []catalogOperation{hidden("get_secret", "/b")},
			query:   "users",
			want:    []string{"list_users"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := catalogBench(t, nil, append(tt.never, tt.offered)...)
			got, note := search(t, b, tt.query)
			if !slices.Equal(got, tt.want) || note != tt.note {
				t.Errorf("found %v with the note %q, want %v with %q", got, note, tt.want, tt.note)
			}
		})
	}
}

// TestSearchSaysBoth has more matches than one search gives, and one that is never run.
func TestSearchSaysBoth(t *testing.T) {
	operations := []catalogOperation{hidden("add_thing", "/a")}
	for i := range 21 {
		operations = append(operations,
			shown(fmt.Sprintf("add_thing_%02d", i), "/a", "Does a thing."))
	}
	got, note := search(t, catalogBench(t, nil, operations...), "add thing")
	want := neverRuns("add_thing") + " 21 operations match, and these are the best 20. Use" +
		" more or other words to find one that is not here."
	if len(got) != 20 || note != want {
		t.Errorf("found %d with the note %q, want %q", len(got), note, want)
	}
}

// TestSearchForEveryOperation searches the catalog of the Permit API for the words of each id. A
// note for one that is offered would keep an agent from what it can run. One that is never run has
// a note that names it, unless it is deprecated, there is another way or its id says too little.
func TestSearchForEveryOperation(t *testing.T) {
	c, err := defaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range covered {
		if operation, ok := c.Operation(id); !ok || operation.Exposed {
			t.Errorf("%s is no operation that is never run", id)
		}
	}
	for _, operation := range c.Operations() {
		query := strings.ReplaceAll(operation.ID, "_", " ")
		want := ""
		if !operation.Exposed && !operation.Deprecated && len(queryWords(query)) > 1 &&
			!slices.Contains(covered, operation.ID) {
			want = operation.ID
		}
		if operation.ID == "list_activity_types_v2_deprecated_activity_types_get" {
			want = "list_activity_types" // It replaces this one, and is never run either.
		}
		if got := noted(t, c, query); got != want {
			t.Errorf("the note for the words of %s names %q, want %q", operation.ID, got, want)
		}
	}
}

// TestSearchKeepsWhatTheServerDoes asks the catalog of the Permit API what people ask. The first
// questions are for what an operation or a tool of this server does, so no note may say that it is
// for a person. The others have a note.
func TestSearchKeepsWhatTheServerDoes(t *testing.T) {
	c, err := defaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]string{
		"list who has access":                 "", // who_can
		"list what a user can access":         "", // what_can
		"what is the scope of my api key":     "", // whoami
		"get the scope of my api key":         "", // whoami
		"get api key scope in an environment": "", // whoami
		"create a policy":                     "",
		"update the policy":                   "",
		"assign a role to a user":             "",
		"invite a team member":                "",
		"invite members to my organization":   "",
		"cancel an invite":                    "",
		"delete an organization invite":       "",
		"update member permissions":           "",
		"update an organization member":       "",
		"copy an environment":                 "",
		"update pdp config":                   "",
		"validate an api key":                 "",
		"how do I delete my organization":     "delete_organization",
		"delete my organization acme":         "delete_organization",
		"create an api key":                   "create_api_key",
		"create an api key for a project":     "create_api_key",
		"list the api keys":                   "list_api_keys",
		"list the api keys of my project":     "list_api_keys",
		"rotate the api key":                  "rotate_api_key",
		"approve an access request of a user": "approve_access_request",
	} {
		if got := noted(t, c, query); got != want {
			t.Errorf("the note for %q names %q, want %q", query, got, want)
		}
	}
}

// noted returns the operation that the note of a search says is never run, or "".
func noted(t *testing.T, c *catalog.Catalog, query string) string {
	t.Helper()
	asked := &call{registry: &registry{deps: Deps{Catalog: c}}}
	out, err := runSearchOperations(t.Context(), asked, searchInput{Query: query})
	if err != nil {
		t.Fatal(err)
	}
	_, after, _ := strings.Cut(out.Note, "The operation that fits best is ")
	id, _, _ := strings.Cut(after, ", which this server never runs.")
	return id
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
