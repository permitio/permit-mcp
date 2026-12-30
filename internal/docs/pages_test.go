package docs

import (
	"errors"
	"math"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// folder returns files with these contents, by their names.
func folder(contents map[string]string) fstest.MapFS {
	files := fstest.MapFS{}
	for name, content := range contents {
		files[name] = &fstest.MapFile{Data: []byte(content)}
	}
	return files
}

func TestReadPages(t *testing.T) {
	t.Parallel()
	date, pages, err := readPages(folder(map[string]string{
		"about.json": `{"date": "2026-12-29", "pages": 5}` + "\n",
		"LICENSE":    "Not a page.\n",
		// The files of a folder come before the file next to it that has its name.
		"sync/users.md":  "path: /sync/users/\ntitle: Users: a guide\n\n# Users\n\nText.\n",
		"sync.md":        "path: /sync/\ntitle: Sync\n\n# Sync\n",
		"sync-all.md":    "path: /sync-all/\ntitle: All\n\n\n  # All\n\n\npath: /x/\n\n",
		"index.md":       "path: /\ntitle: Home\n\nNo line break at the end",
		"sync/SCIM/A.md": "path: /sync/SCIM/A/\ntitle: SCIM\n\n# SCIM\n",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if date != "2026-12-29" {
		t.Errorf("the date is %q", date)
	}
	want := []page{
		{path: "/", title: "Home", text: "No line break at the end"},
		{path: "/sync-all/", title: "All", text: "\n  # All\n\n\npath: /x/\n\n"},
		{path: "/sync/", title: "Sync", text: "# Sync\n"},
		{path: "/sync/SCIM/A/", title: "SCIM", text: "# SCIM\n"},
		{path: "/sync/users/", title: "Users: a guide", text: "# Users\n\nText.\n"},
	}
	if !slices.Equal(pages, want) {
		t.Errorf("pages = %q, want %q", pages, want)
	}
}

func TestReadPagesRefusesAWrongFile(t *testing.T) {
	t.Parallel()
	const (
		about  = `{"date": "2026-12-29", "pages": 1}`
		header = "docs: a/b.md: it does not begin with a line for the path, one for the title " +
			"and an empty line"
	)
	tests := map[string]struct {
		files map[string]string
		want  string
	}{
		"no about.json": {
			map[string]string{"a/b.md": "path: /a/b/\ntitle: B\n\n# B\n"},
			"docs: open about.json: file does not exist",
		},
		"an about.json that is no JSON": {
			map[string]string{"about.json": "2026-12-29"},
			"docs: about.json: invalid character '-' after top-level value",
		},
		"no date": {
			map[string]string{"about.json": `{"pages": 0}`},
			`docs: about.json: the date "" is no day`,
		},
		"a date that is no day": {
			map[string]string{"about.json": `{"date": "2026-02-30", "pages": 0}`},
			`docs: about.json: the date "2026-02-30" is no day`,
		},
		"a date with a time": {
			map[string]string{"about.json": `{"date": "2026-12-29T10:00:00Z", "pages": 0}`},
			`docs: about.json: the date "2026-12-29T10:00:00Z" is no day`,
		},
		"fewer files than pages": {
			map[string]string{"about.json": about, "LICENSE": "Not a page.\n"},
			"docs: about.json: it says 1 pages, but there are 0",
		},
		"more files than pages": {
			map[string]string{
				"about.json": about,
				"a.md":       "path: /a/\ntitle: A\n\n# A\n",
				"b.md":       "path: /b/\ntitle: B\n\n# B\n",
			},
			"docs: about.json: it says 1 pages, but there are 2",
		},
		"an empty file": {
			map[string]string{"about.json": about, "a/b.md": ""},
			header,
		},
		"no header": {
			map[string]string{"about.json": about, "a/b.md": "# B\n\nText.\n"},
			header,
		},
		"no title": {
			map[string]string{"about.json": about, "a/b.md": "path: /a/b/\n\n# B\n"},
			header,
		},
		"a path without its name": {
			map[string]string{"about.json": about, "a/b.md": "/a/b/\ntitle: B\n\n# B\n"},
			header,
		},
		"a title without its name": {
			map[string]string{"about.json": about, "a/b.md": "path: /a/b/\nB\n\n# B\n"},
			header,
		},
		"the title first": {
			map[string]string{"about.json": about, "a/b.md": "title: B\npath: /a/b/\n\n# B\n"},
			header,
		},
		"a third line": {
			map[string]string{
				"about.json": about,
				"a/b.md":     "path: /a/b/\ntitle: B\ndate: today\n\n# B\n",
			},
			header,
		},
		"no empty line": {
			map[string]string{"about.json": about, "a/b.md": "path: /a/b/\ntitle: B\n# B\n"},
			header,
		},
		"a line before the header": {
			map[string]string{"about.json": about, "a/b.md": "\npath: /a/b/\ntitle: B\n\n# B\n"},
			header,
		},
		"line breaks of Windows": {
			map[string]string{
				"about.json": about,
				"a/b.md":     "path: /a/b/\r\ntitle: B\r\n\r\n# B\r\n",
			},
			header,
		},
		"the path of another file": {
			map[string]string{"about.json": about, "a/b.md": "path: /a/c/\ntitle: B\n\n# B\n"},
			`docs: a/b.md: its path is "/a/c/", not "/a/b/"`,
		},
		"a path in another case": {
			map[string]string{"about.json": about, "a/b.md": "path: /a/B/\ntitle: B\n\n# B\n"},
			`docs: a/b.md: its path is "/a/B/", not "/a/b/"`,
		},
		"a path without the last slash": {
			map[string]string{"about.json": about, "a/b.md": "path: /a/b\ntitle: B\n\n# B\n"},
			`docs: a/b.md: its path is "/a/b", not "/a/b/"`,
		},
		"the home page by its name": {
			map[string]string{"about.json": about, "index.md": "path: /index/\ntitle: B\n\n# B\n"},
			`docs: index.md: its path is "/index/", not "/"`,
		},
		"an empty title": {
			map[string]string{"about.json": about, "a/b.md": "path: /a/b/\ntitle:  \n\n# B\n"},
			"docs: a/b.md: its title is empty",
		},
		"an empty text": {
			map[string]string{"about.json": about, "a/b.md": "path: /a/b/\ntitle: B\n\n \n\n"},
			"docs: a/b.md: its text is empty",
		},
		"paths that differ only by case": {
			map[string]string{
				"about.json": `{"date": "2026-12-29", "pages": 2}`,
				"a/B.md":     "path: /a/B/\ntitle: B\n\n# B\n",
				"a/b.md":     "path: /a/b/\ntitle: B\n\n# B\n",
			},
			"docs: a/b.md: its path differs from /a/B/ only by case",
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, pages, err := readPages(folder(test.files))
			if err == nil {
				t.Fatalf("pages = %q, want an error", pages)
			}
			if err.Error() != test.want {
				t.Errorf("the error is %q, want %q", err, test.want)
			}
		})
	}
}

// guide returns an Index of three pages. Their paths have capitals, a folder and nothing at all.
func guide(tb testing.TB) *Index {
	tb.Helper()
	x, err := New(folder(map[string]string{
		"about.json":             `{"date": "2026-12-29", "pages": 3}`,
		"index.md":               "path: /\ntitle: Home\n\n# Home\n",
		"how-to/sync-users.md":   "path: /how-to/sync-users/\ntitle: Sync users\n\n# Sync users\n",
		"integrations/SCIM/a.md": "path: /integrations/SCIM/a/\ntitle: SCIM\n\n# SCIM\n",
	}))
	if err != nil {
		tb.Fatal(err)
	}
	return x
}

func TestReadFindsAPage(t *testing.T) {
	t.Parallel()
	home := Page{
		Title: "Home", Path: "/", URL: "https://docs.permit.io/",
		Text: "# Home\n", Part: 1, Parts: 1,
	}
	users := Page{
		Title: "Sync users", Path: "/how-to/sync-users/",
		URL:  "https://docs.permit.io/how-to/sync-users/",
		Text: "# Sync users\n", Part: 1, Parts: 1,
	}
	scim := Page{
		Title: "SCIM", Path: "/integrations/SCIM/a/",
		URL:  "https://docs.permit.io/integrations/SCIM/a/",
		Text: "# SCIM\n", Part: 1, Parts: 1,
	}
	x := guide(t)
	for path, want := range map[string]Page{
		"/how-to/sync-users/": users,
		"/how-to/sync-users":  users,
		"how-to/sync-users/":  users,
		"how-to/sync-users":   users,

		"/how-to/sync-users/#limits":         users,
		"/how-to/sync-users#limits":          users,
		"/how-to/sync-users/#":               users,
		"/how-to/sync-users/#a#b":            users,
		"/how-to/sync-users/#/integrations/": users,

		"/How-To/SYNC-users/":   users,
		"/integrations/SCIM/a/": scim,
		"/integrations/scim/A":  scim,

		"https://docs.permit.io/how-to/sync-users/":        users,
		"https://docs.permit.io/how-to/sync-users#limits":  users,
		"HTTPS://Docs.Permit.IO/integrations/scim/a/#main": scim,

		"/":                         home,
		"/#start":                   home,
		"https://docs.permit.io":    home,
		"https://docs.permit.io/":   home,
		"https://docs.permit.io#a":  home,
		"https://docs.permit.io/#a": home,
	} {
		got, err := x.Read(path, 1)
		if err != nil {
			t.Errorf("Read(%q): %v", path, err)
		} else if got != want {
			t.Errorf("Read(%q) = %+v, want %+v", path, got, want)
		}
	}
}

func TestReadFindsNoPage(t *testing.T) {
	t.Parallel()
	x := guide(t)
	for _, path := range []string{
		"",
		"#limits",
		" ",
		"/how-to/",
		"/how-to/sync-users/more/",
		"/sync-users/",
		"/how-to/sync-users.md",
		"/index/",
		"/how-to/sync-users/?a=b",
		" /how-to/sync-users/",
		"/how-to/sync-users/ ",
		"/how-to/sync%2Dusers/",

		"..",
		"/../how-to/sync-users/",
		"/how-to/../how-to/sync-users/",
		"/how-to/sync-users/..",
		"/how-to/sync-users/../",
		"/how-to/%2e%2e/how-to/sync-users/",
		`\how-to\..\how-to\sync-users\`,
		"/./how-to/sync-users/",
		"https://docs.permit.io/../how-to/sync-users/",

		"//how-to/sync-users/",
		"/how-to//sync-users/",
		"/how-to/sync-users//",
		"//",
		"https://docs.permit.io//",

		"https://example.com/how-to/sync-users/",
		"https://docs.permit.io.example.com/how-to/sync-users/",
		"https://docs.permit.iohow-to/sync-users/",
		"https://docs.permit.io@example.com/how-to/sync-users/",
		"https://docs.permit.io:443/how-to/sync-users/",
		"https://docs.permit.io?/how-to/sync-users/",
		"https://user@docs.permit.io/how-to/sync-users/",
		"http://docs.permit.io/how-to/sync-users/",
		"http://docs.permit.io",
		"//docs.permit.io/how-to/sync-users/",
		"docs.permit.io/how-to/sync-users/",
		"file:///how-to/sync-users/",
		"https:/docs.permit.io/how-to/sync-users/",
		"https://docs.permit.iohttps://docs.permit.io/how-to/sync-users/",
	} {
		got, err := x.Read(path, 1)
		if !errors.Is(err, ErrNoPage) || got != (Page{}) {
			t.Errorf("Read(%q) = %+v, %v, want no page", path, got, err)
			continue
		}
		// The error is the same for every path, so it holds none.
		if err.Error() != ErrNoPage.Error() {
			t.Errorf("the error of Read(%q) is %q, want %q", path, err, ErrNoPage)
		}
	}
}

func TestReadCutsAPageOver20000Bytes(t *testing.T) {
	t.Parallel()
	text := "# A\n" + strings.Repeat("a", 19_996)
	x, err := New(folder(map[string]string{
		"about.json": `{"date": "2026-12-29", "pages": 2}`,
		"fits.md":    "path: /fits/\ntitle: A\n\n" + text,
		"longer.md":  "path: /longer/\ntitle: A\n\n" + text + "a",
	}))
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]int{"/fits/": 1, "/longer/": 2} {
		if got, err := x.Read(path, 1); err != nil || got.Parts != want {
			t.Errorf("%s has %d parts, want %d; the error is %v", path, got.Parts, want, err)
		}
	}
}

func TestReadReturnsAPart(t *testing.T) {
	t.Parallel()
	first := "# Long\n\n" + strings.Repeat("a", 19_991) + "\n"
	second := "## Two\n" + strings.Repeat("b", 19_992) + "\n"
	third := "## Three\n"
	x, err := New(folder(map[string]string{
		"about.json": `{"date": "2026-12-29", "pages": 1}`,
		"long.md":    "path: /long/\ntitle: Long\n\n" + first + second + third,
	}))
	if err != nil {
		t.Fatal(err)
	}
	for i, text := range []string{first, second, third} {
		got, err := x.Read("/long/", i+1)
		if err != nil {
			t.Fatal(err)
		}
		if got.Text != text {
			t.Errorf("part %d has %d bytes, want the %d of its own", i+1, len(got.Text), len(text))
		}
		got.Text = ""
		want := Page{
			Title: "Long", Path: "/long/", URL: "https://docs.permit.io/long/",
			Part: i + 1, Parts: 3,
		}
		if got != want {
			t.Errorf("part %d is %+v, want %+v", i+1, got, want)
		}
	}
	for _, part := range []int{math.MinInt, -1, 0, 4, math.MaxInt} {
		got, err := x.Read("/long/", part)
		if !errors.Is(err, ErrNoPart) || got != (Page{}) {
			t.Errorf("part %d is %+v, %v, want no part", part, got, err)
		} else if want := "docs: the page has no such part: it has 3 in all"; err.Error() != want {
			t.Errorf("the error of part %d is %q, want %q", part, err, want)
		}
	}
}
