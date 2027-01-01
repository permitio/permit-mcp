package docs

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
)

// index returns an Index of the pages, which have to be in the order of their paths.
func index(pages ...page) *Index { return &Index{pages: pages, ranking: rank(pages)} }

// paths returns the paths of the results.
func paths(results []Result) []string {
	found := make([]string, 0, len(results))
	for _, result := range results {
		found = append(found, result.Path)
	}
	return found
}

func TestSearch(t *testing.T) {
	t.Parallel()
	const limits = "At most [ten](/ten/)."
	x := index(
		page{
			"/one/", "Sync users", "# Sync users\n\nBefore.\n\n## Limits\n\n" + limits + "\n",
		},
		page{"/two/", "Roles", "# Roles\n\nA role holds permissions.\n"},
	)
	want := []Result{{
		Title:   "Sync users",
		Section: "Limits",
		Path:    "/one/",
		URL:     "https://docs.permit.io/one/",
		Passage: limits,
		Part:    1,
	}}
	if got := x.Search("the TEN"); !slices.Equal(got, want) {
		t.Errorf("Search = %+v, want %+v", got, want)
	}
}

func TestSearchFindsNothing(t *testing.T) {
	t.Parallel()
	x := index(
		page{"/one/", "How to use it", "# How to use it\n\nWhat you need.\n"},
		page{"/two/", "Roles", "# Roles\n\nA role holds permissions. It's 100% yours.\n"},
	)
	for name, query := range map[string]string{
		"no text":         "",
		"no word":         " ?! ---\n",
		"common words":    "How do I use it?",
		"unknown words":   "kubernetes operator",
		"another script":  "роли 役割 תפקידים",
		"a link's target": "[](/roles/)",
	} {
		if got := x.Search(query); len(got) != 0 {
			t.Errorf("%s: Search(%q) = %+v, want none", name, query, got)
		}
	}
	if got := index().Search("role"); len(got) != 0 {
		t.Errorf("without pages: Search = %+v, want none", got)
	}
}

func TestSearchQueries(t *testing.T) {
	t.Parallel()
	x := index(
		page{"/a/", "Roles", "# Roles\n\nA role holds permissions.\n"},
		page{"/b/", "Tenants", "# Tenants\n\nCall `checkAllTenants` first.\n"},
		page{"/c/", "Роли", "# Роли\n\nРоль даёт права.\n"},
	)
	for query, want := range map[string]string{
		"ROLES":                 "/a/",
		"permission":            "/a/",
		"check all":             "/b/",
		"checkAllTenants":       "/b/",
		"checkalltenants":       "/b/",
		"check_tenants":         "/b/",
		"права":                 "/c/",
		"РОЛЬ":                  "/c/",
		"role unknown":          "/a/",
		"what does a role hold": "/a/",
		"role" + strings.Repeat(" unknown words", 10_000): "/a/",
	} {
		if got := paths(x.Search(query)); !slices.Equal(got, []string{want}) {
			t.Errorf("Search(%.40q) finds %v, want %s", query, got, want)
		}
	}
}

// TestScores compares the scores with ones that were worked out by hand.
func TestScores(t *testing.T) {
	t.Parallel()
	x := index(
		page{"/guide/", "Guide", "# Guide\n\nalpha beta\n\n## Alpha\n\nbeta gamma delta alpha\n"},
		page{"/other/", "Alpha", "# Alpha\n\ngamma delta epsilon\n"},
	)
	// The passages have 2, 4 and 3 words, so 3 on average. alpha is in all three: once, twice as it
	// is in the heading too, and five times as the title counts 5. Its inverse frequency is
	// ln(1 + 0.5/3.5) = 0.1335314. beta is in two, once in each: ln(1 + 1.5/2.5) = 0.4700036.
	// With k = 1.2 * (0.25 + 0.75 * words/3), a word that is there n times adds its inverse
	// frequency * n * 2.2 / (n + k). k is 0.9, 1.5 and 1.2.
	const alpha, beta = 0.1335314, 0.4700036
	want := []float64{
		alpha*1*2.2/1.9 + beta*1*2.2/1.9,
		alpha*2*2.2/3.5 + beta*1*2.2/2.5,
		alpha * 5 * 2.2 / 6.2,
	}
	got := x.ranking.scores("beta alpha beta")
	if !slices.EqualFunc(got, want, func(a, b float64) bool { return math.Abs(a-b) < 1e-6 }) {
		t.Errorf("scores = %v, want %v", got, want)
	}
}

func TestWeights(t *testing.T) {
	t.Parallel()
	x := index(page{
		"/how-to/token/", "A lost secret",
		"# A lost secret\n\nintro\n\n## Audit log\n\nword [link](/address/) word\n",
	})
	last := len(x.ranking.passages) - 1
	for word, want := range map[string]int{
		"lost": 5, "secret": 5, "audit": 1, "token": 2, "word": 2, "link": 1, "address": 0,
	} {
		got := 0
		for _, p := range x.ranking.postings[word] {
			if int(p.passage) == last {
				got = int(p.count)
			}
		}
		if got != want {
			t.Errorf("%q counts %d, want %d", word, got, want)
		}
	}
	if got := x.ranking.passages[last].words; got != 3 {
		t.Errorf("the passage has %d words, want the 3 of its text", got)
	}
}

// TestSearchOrdersEqualScoresByPath has two scores and 20 pages, as Go's sort keeps the order of up
// to twelve equal ones by itself.
func TestSearchOrdersEqualScoresByPath(t *testing.T) {
	t.Parallel()
	var pages []page
	for n := range 20 {
		section := "same\n"
		if n%3 == 0 {
			section = "same same\n"
		}
		pages = append(pages, page{
			path: fmt.Sprintf("/%02d/", n), title: "Page",
			text: "# Page\n\n## A\n" + section + "## B\n" + section,
		})
	}
	x := index(pages...)
	want := []string{"/00/", "/03/", "/06/", "/09/", "/12/"}
	for range 20 {
		results := x.Search("same")
		if got := paths(results); !slices.Equal(got, want) {
			t.Fatalf("Search finds %v, want %v", got, want)
		}
		for _, result := range results {
			if result.Section != "A" {
				t.Fatalf(
					"%s has the passage of section %q, want the first",
					result.Path,
					result.Section,
				)
			}
		}
	}
}

func TestSearchPutsTheBestPageFirst(t *testing.T) {
	t.Parallel()
	x := index(
		page{"/a/", "Other", "# Other\n\nrole and more text that is about something else\n"},
		page{"/b/", "Role", "# Role\n\nsomething else\n\n## Best\n\nrole role role\n"},
		page{"/c/", "Other", "# Other\n\nrole role in some text\n"},
	)
	results := x.Search("role")
	if got, want := paths(results), []string{"/b/", "/c/", "/a/"}; !slices.Equal(got, want) {
		t.Fatalf("Search finds %v, want %v", got, want)
	}
	if results[0].Section != "Best" {
		t.Errorf("the passage is of section %q, want the best one", results[0].Section)
	}
}

func TestSearchInPagesWithoutWords(t *testing.T) {
	t.Parallel()
	x := index(
		page{"/a/", "Key", "# Key\n\n---\n"}, page{"/key/", "Key", "# Key\n\n---\n"},
	)
	if got, want := paths(x.Search("key")), []string{"/key/", "/a/"}; !slices.Equal(got, want) {
		t.Errorf("Search finds %v, want %v", got, want)
	}
}

// TestSearchPart finds a passage that is in the second part of its page.
func TestSearchPart(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("One more line.\n", 1200)
	x := index(
		page{"/a/", "Users", "# Users\n\n" + long + "\n## Limits\n\nTen tenants.\n\n" + long},
	)
	results := x.Search("tenant")
	if len(results) != 1 || results[0].Part != 2 {
		t.Fatalf("Search = %+v, want one result in part 2", results)
	}
	got, err := x.Read(results[0].Path, results[0].Part)
	if err != nil || !strings.Contains(got.Text, results[0].Passage) {
		t.Errorf("Read = %+v, %v, want the part with the passage", got, err)
	}
}

// TestSearchPartOfTwo finds a passage that begins in the first part of its page and ends in the
// second one.
func TestSearchPartOfTwo(t *testing.T) {
	t.Parallel()
	var text strings.Builder
	text.WriteString("# Users\n")
	for n := range 3000 {
		fmt.Fprintf(&text, "Line %d.\n", 1000+n)
	}
	x := index(page{"/a/", "Users", text.String()})
	parts := cutParts(text.String(), maxPart)
	lines := strings.Fields(parts[0])
	results := x.Search(lines[len(lines)-1])
	if len(results) != 1 || results[0].Part != 1 {
		t.Fatalf("Search = %+v, want one result in part 1", results)
	}
	passage := results[0].Passage
	if strings.Contains(parts[0], passage) || !strings.Contains(parts[0]+parts[1], passage) {
		t.Errorf("the passage is %q, want one that ends in part 2", passage)
	}
}

// TestSearchShowsNoLinks has a page whose list of links fits the query best. The list decides the
// place of the page, and the best passage of the text is shown.
func TestSearchShowsNoLinks(t *testing.T) {
	t.Parallel()
	const links = "\n\n## Next steps\n\n- [Tenants](/c/)\n- [Create a tenant](/d/)\n"
	x := index(
		page{"/a/", "Users", "# Users\n\nOne tenant.\n"},
		page{"/b/", "Groups", "# Groups\n\nOne.\n\n## More\n\nA group holds many tenants." + links},
		page{"/c/", "Teams", "# Teams\n\nOne." + links},
	)
	want := []string{"/b/ More", "/a/ "}
	var got []string
	for _, result := range x.Search("tenant") {
		got = append(got, result.Path+" "+result.Section)
	}
	if !slices.Equal(got, want) {
		t.Errorf("Search finds %q, want %q", got, want)
	}
}

// TestSearchShowsLinksLast has words that are only in lists of links. When no page has one in its
// text, the best list of each page is the passage. Else those pages are no results.
func TestSearchShowsLinksLast(t *testing.T) {
	t.Parallel()
	const best = "- [Policies as code (PBAC)](/c/)"
	x := index(
		page{
			"/a/", "Users", "# Users\n\nOne.\n\n## Related\n\n- [Roles](/r/)\n- [Groups](/g/)\n" +
				"- [PBAC and more](/c/)\n\n## Next steps\n\n" + best + "\n",
		},
		page{"/b/", "Groups", "# Groups\n\nOne.\n\n## More\n\nA group holds many tenants.\n"},
	)
	want := []Result{{
		Title:   "Users",
		Section: "Next steps",
		Path:    "/a/",
		URL:     "https://docs.permit.io/a/",
		Passage: best,
		Part:    1,
	}}
	if got := x.Search("PBAC"); !slices.Equal(got, want) {
		t.Errorf("Search = %+v, want %+v", got, want)
	}
	if got := paths(x.Search("PBAC tenants")); !slices.Equal(got, []string{"/b/"}) {
		t.Errorf("Search finds %v, want only the page with a word in its text", got)
	}
}

// TestSearchSDKsWithoutText has the best page of a topic for its list of links only. It is no
// result, so it does not take the place of the page of another SDK.
func TestSearchSDKsWithoutText(t *testing.T) {
	t.Parallel()
	x := index(
		page{
			"/sdk/go/user/sync-user/", "Go",
			"# Go\n\nOne.\n\n## Next steps\n\n- [Tenants](/c/)\n",
		},
		page{
			"/sdk/java/user/sync-user/", "Java",
			"# Java\n\nThis text has a lot of other words before it comes to the tenant.\n",
		},
	)
	if got := paths(x.Search("tenant")); !slices.Equal(got, []string{"/sdk/java/user/sync-user/"}) {
		t.Errorf("Search finds %v, want the page of Java", got)
	}
}

// TestSearchSDKs looks for a topic that each SDK explains on a page of its own. Six pages say the
// same, so without the rule there would be no place for another one.
func TestSearchSDKs(t *testing.T) {
	t.Parallel()
	const text = "\n\nCall it to sync a user.\n"
	x := index(
		page{"/how-to/sync-users/", "Users", "# Users\n\nSync the users that you have.\n"},
		page{"/sdk/go/", "Go SDK", "# Go SDK\n\nInstall it.\n"},
		page{"/sdk/go/user/sync-user/", "Sync User with the Go SDK", "# Go" + text},
		page{"/sdk/java/user/sync-user/", "Sync User with the Java SDK", "# Java" + text},
		page{"/sdk/nodejs/user/SyncUser/", "Sync User with the Node.js SDK", "# Node.js" + text},
		page{"/sdk/php/user/sync-user/", "Sync User with the PHP SDK", "# PHP" + text},
		page{"/sdk/python/", "Python SDK", "# Python SDK\n\nInstall it.\n"},
		page{"/sdk/python/user/sync-user/", "Sync User with the Python SDK", "# Python" + text},
		page{"/sdk/ruby/user/sync-user/", "Sync User with the Ruby SDK", "# Ruby" + text},
	)
	for query, want := range map[string][]string{
		"sync user":        {"/sdk/go/user/sync-user/", "/how-to/sync-users/"},
		"sync user python": {"/sdk/python/user/sync-user/", "/sdk/python/", "/how-to/sync-users/"},
		// The first page of an SDK is no copy of another one.
		"install": {"/sdk/go/", "/sdk/python/"},
	} {
		if got := paths(x.Search(query)); !slices.Equal(got, want) {
			t.Errorf("Search(%q) finds %v, want %v", query, got, want)
		}
	}
}

func TestSDKTopic(t *testing.T) {
	t.Parallel()
	seen := map[string]string{"": "no page"}
	// Each line has the paths of one topic.
	for _, same := range [][]string{
		{
			"/sdk/php/role/create/", "/sdk/dotnet/role/CreateRole/", "/sdk/golang/role/Create/",
			"/sdk/nodejs/role/create-role/",
		},
		{"/sdk/php/role/delete/"},
		{"/sdk/php/user/assign-role/"},
		{"/sdk/php/user/get-assigned-roles/"},
		{"/sdk/php/relationship-tuple/relationship-tuples/", "/sdk/dotnet/relationship-tuple/"},
		{"/sdk/java/quickstart-java/", "/sdk/nodejs/quickstart-nodejs/", "/sdk/python/quickstart/"},
		{"/sdk/python/quickstart_python_sync/"},
	} {
		topic := sdkTopic(same[0])
		if other, isSeen := seen[topic]; isSeen {
			t.Errorf("%s has the topic %q of %s", same[0], topic, other)
		}
		seen[topic] = same[0]
		for _, path := range same[1:] {
			if got := sdkTopic(path); got != topic {
				t.Errorf("%s has the topic %q, and %s has %q", path, got, same[0], topic)
			}
		}
	}
	for _, path := range []string{"/sdk/php/", "/sdk/", "/how-to/role/create/"} {
		if got := sdkTopic(path); got != "" {
			t.Errorf("%s has the topic %q, want none", path, got)
		}
	}
}
