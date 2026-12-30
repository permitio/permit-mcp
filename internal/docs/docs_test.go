package docs

import (
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestNew(t *testing.T) {
	t.Parallel()
	x, err := New(folder(map[string]string{
		"about.json": `{"date": "2026-12-29", "pages": 2}`,
		"b.md":       "path: /b/\ntitle: Roles\n\n# Roles\n\nA role.\n",
		"a.md":       "path: /a/\ntitle: Tenants\n\n# Tenants\n\nA tenant.\n",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got := x.Date(); got != "2026-12-29" {
		t.Errorf("the date is %q", got)
	}
	if got := paths(x.Search("roles")); !slices.Equal(got, []string{"/b/"}) {
		t.Errorf("Search finds %v, want /b/", got)
	}
	if got, err := x.Read("/a/", 1); err != nil || got.Text != "# Tenants\n\nA tenant.\n" {
		t.Errorf("Read = %+v, %v", got, err)
	}
	if x, err := New(folder(nil)); err == nil || x != nil {
		t.Errorf("without files New returns %v, %v, want an error", x, err)
	}
}

// TestLoad loads the docs twice. Building the Index takes a while, so there is only one.
func TestLoad(t *testing.T) {
	t.Parallel()
	first := loaded(t)
	if second := loaded(t); first != second {
		t.Error("Load has built a second Index")
	}
}

// loaded returns the Index of the embedded docs.
func loaded(t *testing.T) *Index {
	t.Helper()
	x, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// TestTitles searches for the title of each page. When more pages are missed than here, the search
// or the text got worse.
func TestTitles(t *testing.T) {
	t.Parallel()
	x := loaded(t)
	var missed []string
	for _, p := range x.pages {
		if !slices.Contains(paths(x.Search(p.title)), p.path) {
			missed = append(missed, p.path)
		}
	}
	if found := len(x.pages) - len(missed); found*100 < len(x.pages)*97 {
		t.Errorf("a search for its own title finds %d of %d pages, want 97%%; it misses %v",
			found, len(x.pages), missed)
	}
}

// TestPages reads every page in all its parts.
func TestPages(t *testing.T) {
	t.Parallel()
	x := loaded(t)
	for _, p := range x.pages {
		first, err := x.Read(p.path, 1)
		if err != nil {
			t.Errorf("%s: %v", p.path, err)
			continue
		}
		var text strings.Builder
		text.WriteString(first.Text)
		for n := 2; n <= first.Parts; n++ {
			next, err := x.Read(p.path, n)
			if err != nil {
				t.Errorf("%s: %v", p.path, err)
			}
			text.WriteString(next.Text)
		}
		if text.String() != p.text {
			t.Errorf("the %d parts of %s are not the page", first.Parts, p.path)
		}
	}
}

// TestCode finds a page in which this package takes other lines for the ends of code than the
// converter wrote. It would lose the headings there.
func TestCode(t *testing.T) {
	t.Parallel()
	for _, p := range loaded(t).pages {
		fence := ""
		for line := range strings.Lines(p.text) {
			// The fence of code that has backticks is longer than they are, so none begins in code.
			mark, rest := cutFence(inItem(line))
			if fence != "" && rest != "" && strings.HasPrefix(mark, fence) {
				t.Errorf("%s: a code block begins inside another one, with %q", p.path, line)
			}
			fence, _, _ = readLine(line, fence)
		}
		if fence != "" {
			t.Errorf("%s ends inside a code block", p.path)
		}
	}
}

// TestPart looks for each passage that a search can show in the part of its page that the result
// names. The part has the beginning of it, and the next one has what is missing.
func TestPart(t *testing.T) {
	t.Parallel()
	x := loaded(t)
	read, parts := -1, []string(nil)
	later := 0
	for _, passage := range x.ranking.passages {
		path := x.pages[passage.page].path
		if passage.page != read {
			read, parts = passage.page, nil
			for page, err := x.Read(path, 1); err == nil; page, err = x.Read(path, len(parts)+1) {
				parts = append(parts, page.Text)
			}
		}
		number := partAt(parts, passage.start)
		if number > 1 {
			later++
		}
		text := parts[number-1]
		beginning, _, _ := strings.Cut(passage.text, "\n")
		if !strings.Contains(text, beginning) {
			t.Errorf("%s: part %d does not have %.60q", path, number, beginning)
		}
		if strings.Contains(text, passage.text) {
			continue
		}
		if number == len(parts) || !strings.Contains(text+parts[number], passage.text) {
			t.Errorf(
				"%s: %.60q is neither in part %d nor in it and the next",
				path,
				beginning,
				number,
			)
		}
	}
	if later == 0 {
		t.Error("no passage is in a later part, want some")
	}
}

// TestCheckPermissions looks for the page of permit.check(). Many pages fit nearly as well, and its
// list of links to other pages puts it among the first ones.
func TestCheckPermissions(t *testing.T) {
	t.Parallel()
	const want = "/how-to/enforce-permissions/check/"
	for _, query := range []string{"check permissions", "how do I check a permission"} {
		if got := paths(loaded(t).Search(query)); !slices.Contains(got, want) {
			t.Errorf("Search(%q) finds %v, want %s among them", query, got, want)
		}
	}
}

// TestSearchShowsText searches for each title. No result is a list of links to other pages.
func TestSearchShowsText(t *testing.T) {
	t.Parallel()
	x := loaded(t)
	for _, p := range x.pages {
		for _, result := range x.Search(p.title) {
			heading := result.Section[strings.LastIndex(result.Section, "> ")+1:]
			if pointers.MatchString(strings.TrimSpace(heading)) {
				t.Errorf("Search(%q) shows %q of %s", p.title, result.Section, result.Path)
			}
		}
	}
}

// TestPointers finds a section that is more than a list of links but has the heading of one. Nearly
// no search would show its text.
func TestPointers(t *testing.T) {
	t.Parallel()
	found := 0
	for _, p := range loaded(t).pages {
		for _, s := range sections(p.text) {
			if s.level < 2 || !pointers.MatchString(s.heading) {
				continue
			}
			found++
			lines, links := 0, 0
			_, text, _ := strings.Cut(s.text, "\n")
			for line := range strings.Lines(text) {
				if strings.TrimSpace(line) != "" {
					lines++
				}
				if strings.Contains(line, "](") {
					links++
				}
			}
			if links*2 < lines {
				t.Errorf("%s: %d of %d lines under %q have a link", p.path, links, lines, s.heading)
			}
		}
	}
	if found == 0 {
		t.Error("no page has such a section")
	}
}

// TestSDKTopics finds two pages of one SDK that have the same topic. Search would return only one
// of them, also when the query names the SDK.
func TestSDKTopics(t *testing.T) {
	t.Parallel()
	type key struct{ sdk, topic string }
	paths := map[key]string{}
	for _, p := range loaded(t).pages {
		topic := sdkTopic(p.path)
		if topic == "" {
			continue
		}
		sdk, _, _ := strings.Cut(strings.TrimPrefix(p.path, "/sdk/"), "/")
		if other := paths[key{sdk, topic}]; other != "" {
			t.Errorf("%s and %s are both on %q", other, p.path, topic)
		}
		paths[key{sdk, topic}] = p.path
	}
	if len(paths) == 0 {
		t.Error("no page has the path of a page of an SDK")
	}
}

// TestQuickstarts looks for a topic whose pages have the language in their names.
func TestQuickstarts(t *testing.T) {
	t.Parallel()
	var found []string
	for _, path := range paths(loaded(t).Search("Java SDK quickstart")) {
		if strings.HasPrefix(path, "/sdk/") && strings.Contains(path, "/quickstart") {
			found = append(found, path)
		}
	}
	if want := []string{"/sdk/java/quickstart-java/"}; !slices.Equal(found, want) {
		t.Errorf("Search finds the quickstarts %v, want %v", found, want)
	}
}

// TestLanguages names an SDK by a language whose name is cut into other words. The first page of an
// SDK among the results is one of that language.
func TestLanguages(t *testing.T) {
	t.Parallel()
	for query, want := range map[string]string{
		"C# SDK sync user":         "/sdk/dotnet/",
		"JavaScript SDK sync user": "/sdk/nodejs/",
	} {
		got := paths(loaded(t).Search(query))
		first := slices.IndexFunc(
			got,
			func(path string) bool { return strings.HasPrefix(path, "/sdk/") },
		)
		if first < 0 || !strings.HasPrefix(got[first], want) {
			t.Errorf("Search(%q) finds %v, want a page below %s", query, got, want)
		}
	}
}

// TestUse searches and reads from many goroutines at once, for the race detector.
func TestUse(t *testing.T) {
	t.Parallel()
	x := loaded(t)
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			results := x.Search("how do I sync users")
			if len(results) != maxResults {
				t.Errorf("Search finds %d pages, want %d", len(results), maxResults)
			}
			for _, result := range results {
				page, err := x.Read(result.URL, 1)
				if err != nil || !strings.HasPrefix(page.Text, "# ") {
					t.Errorf("Read(%q) = %+v, %v", result.URL, page, err)
				}
			}
		})
	}
	group.Wait()
}
