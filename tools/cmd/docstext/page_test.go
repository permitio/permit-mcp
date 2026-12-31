package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// filler is a paragraph that is long enough for a page.
var filler = strings.TrimSpace(strings.Repeat("Permit checks each call. ", 13))

// page is a page as the site builds it: body is what the source of the page holds below its title.
func page(title, body string) string {
	return `<!doctype html><html lang=en><head><title>` + title + ` | Permit.io</title></head>` +
		`<body><nav class=navbar><a href=/>Home</a></nav><main><article>` +
		`<nav class=theme-doc-breadcrumbs><ul><li>Breadcrumb</ul></nav>` +
		`<div class="theme-doc-markdown markdown"><header><h1>` + title + `</h1></header>` + body +
		`</div><footer class=theme-doc-footer>Edit this page</footer></article></main></body>` +
		`</html>`
}

// listPage is a page that the site generates for a category.
const listPage = `<!doctype html><html lang=en><head><title>Role</title></head><body><main>` +
	`<div class=generatedIndexPage__d63><header><h1 class=title_rMrL>Role</h1></header>` +
	`<article class=margin-top--lg><section class=row><article class=col>` +
	`<a class="card theme-doc-card-container" href=/sdk/nodejs/role/assign-permissions/>` +
	`<h2 class=theme-doc-card-title>Assign permissions</h2></a></article></section></article>` +
	`</div></main></body></html>`

// tabs are tabs as the site builds them: only the first one is not hidden.
func tabs(names []string, panels ...string) string {
	var b strings.Builder
	b.WriteString(`<div class="theme-tabs-container tabs-container tabList_2XTg">` +
		`<ul role=tablist aria-orientation=horizontal class=tabs>`)
	for _, name := range names {
		b.WriteString(`<li role=tab tabindex=-1 class="tabs__item tabItem_oBd4">` + name)
	}
	b.WriteString(`</ul><div class=margin-top--md>`)
	hidden := ""
	for _, panel := range panels {
		b.WriteString(`<div role=tabpanel class=tabItem_ZTkF` + hidden + `>` + panel + `</div>`)
		hidden = " hidden"
	}
	b.WriteString(`</div></div>`)
	return b.String()
}

// converted runs the command on a download in which the page /page/ has the given HTML, and returns
// its exit code, the text of the page and what it printed to stderr.
func converted(t *testing.T, html string) (int, string, string) {
	t.Helper()
	content := t.TempDir()
	download := writeDownload(t, map[string]string{
		"/category/role/":              listPage,
		"/how-to/SDLC/CI-CD/":          page("CI/CD", "<p>"+filler),
		"/how-to/sync-users/":          page("Sync users", "<p>"+filler),
		"/page/":                       html,
		"/sdk/dotnet/role/AssignRole/": page("Assign a role", "<p>"+filler),
	})
	var stdout, stderr strings.Builder
	code := run([]string{download, content}, &stdout, &stderr)
	if code != exitWritten {
		return code, "", stderr.String()
	}
	text, err := os.ReadFile(filepath.Join(content, "page.md"))
	if err != nil {
		t.Fatal(err)
	}
	return code, string(text), stderr.String()
}

// TestEachKindOfContent converts each fragment of testdata/content.txt, which are cut from pages of
// the site. There, the name of a test comes after ===, and the Markdown after ==>.
func TestEachKindOfContent(t *testing.T) {
	content, err := os.ReadFile("testdata/content.txt")
	if err != nil {
		t.Fatal(err)
	}
	tests := strings.Split("\n"+string(content), "\n=== ")[1:]
	if len(tests) == 0 {
		t.Fatal("it holds no test")
	}
	for _, test := range tests {
		name, fragments, _ := strings.Cut(test, "\n")
		html, markdown, ok := strings.Cut(fragments, "\n==>\n")
		t.Run(name, func(t *testing.T) {
			if !ok {
				t.Fatal("it has no ==>")
			}
			exit, got, stderr := converted(t, page("Title", html+"<p>"+filler))
			want := "path: /page/\ntitle: Title\n\n# Title\n\n" +
				strings.TrimRight(markdown, "\n") + "\n\n" + filler + "\n"
			if exit != exitWritten || got != want {
				t.Errorf("exit %d, %s\ngot:\n%s\nwant:\n%s", exit, stderr, got, want)
			}
		})
	}
}

func TestEachKindOfLink(t *testing.T) {
	const reference = "https://api.permit.io/v2/redoc#tag/Guards-(EAP)/operation/create_guard"
	tests := []struct {
		name string
		href string
		want string // where the link leads in the text, or nothing when it is no link there
	}{
		{name: "a page", href: "/how-to/sync-users/", want: "/how-to/sync-users/"},
		{name: "a page without the slash", href: "/how-to/sync-users", want: "/how-to/sync-users/"},
		{name: "a page in another case", href: "/how-to/sdlc/ci-cd/", want: "/how-to/SDLC/CI-CD/"},
		{name: "a relative link", href: "../how-to/sync-users/", want: "/how-to/sync-users/"},
		{
			name: "a page with a query", href: "/how-to/sync-users/?sdk=go",
			want: "/how-to/sync-users/",
		},
		{
			name: "a page by its whole address", href: "https://docs.permit.io/how-to/sync-users",
			want: "/how-to/sync-users/",
		},
		{
			name: "a section", href: "/sdk/dotnet/role/AssignRole/#payload",
			want: "/sdk/dotnet/role/AssignRole/#payload",
		},
		{
			name: "a section of a page without the slash", href: "/how-to/sdlc/ci-cd#Set-up",
			want: "/how-to/SDLC/CI-CD/#Set-up",
		},
		{
			name: "a section with an escaped name", href: "/how-to/sync-users/#a%20b",
			want: "/how-to/sync-users/#a%20b",
		},
		{name: "a section of the same page", href: "#next-steps"},
		{name: "a section of the same page by its path", href: "/page/#next-steps"},
		{name: "the same page", href: "/page"},
		{name: "a list page", href: "/category/role/"},
		{name: "a section of a list page", href: "/category/role/#more"},
		{name: "no address"},
		{
			name: "a docs address that is no page", href: "/files/policy.zip",
			want: "https://docs.permit.io/files/policy.zip",
		},
		{
			name: "another site", href: "https://github.com/permitio/opal?tab=readme#install",
			want: "https://github.com/permitio/opal?tab=readme#install",
		},
		{
			name: "another site with the path of a page",
			href: "https://permit.io/how-to/sync-users/",
			want: "https://permit.io/how-to/sync-users/",
		},
		{name: "the API reference", href: reference, want: reference},
		{name: "mail", href: "mailto:support@permit.io", want: "mailto:support@permit.io"},
		{
			name: "not an address", href: "http://localhost:<port>/",
			want: "http://localhost:<port>/",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exit, got, stderr := converted(t, page("Title",
				`<p>See <a href="`+tt.href+`" class="">the <code>x</code> docs</a>.</p><p>`+filler))
			link := "the `x` docs"
			if tt.want != "" {
				link = "[" + link + "](" + tt.want + ")"
			}
			if exit != exitWritten || !strings.Contains(got, "\n\nSee "+link+".\n\n") {
				t.Errorf("exit %d, %s\ngot:\n%s\nwant: %s", exit, stderr, got, link)
			}
		})
	}
}

func TestTitle(t *testing.T) {
	html := page("Use\n<code>permit.check()</code><br/>&amp; more", "<p>"+filler)
	exit, got, stderr := converted(t, html)
	want := "path: /page/\ntitle: Use permit.check() & more\n\n# Use permit.check() & more\n\n" +
		filler + "\n"
	if exit != exitWritten || got != want {
		t.Errorf("exit %d, %s\ngot:\n%s\nwant:\n%s", exit, stderr, got, want)
	}
}

func TestRefusedPages(t *testing.T) {
	const long = "<p>Permit checks each call, and here is a text that is long enough for a page. "
	enough := strings.Repeat(long, 5)
	tests := []struct {
		name string
		html string
		want string
	}{
		{
			name: "without an article", html: "<!doctype html><title>x</title><p>Page not found",
			want: "it has 0 articles",
		},
		{
			name: "with the text outside an article",
			html: `<div class="theme-doc-markdown markdown"><h1>T</h1>` + enough + `</div>`,
			want: "it has 0 articles",
		},
		{
			name: "with a hidden article before its own",
			html: strings.Replace(page("T", enough), "<article>",
				"<article hidden><div class=theme-doc-markdown><h1>X</h1>"+enough+
					"</div></article><article>", 1),
			want: "it has 2 articles",
		},
		{
			name: "without a title", html: strings.Replace(page("T", enough), "<h1>T</h1>", "", 1),
			want: "it has no h1",
		},
		{name: "with an empty title", html: page("", enough), want: "it has no h1"},
		{
			name: "with 299 characters", html: page("T", "<p>"+strings.Repeat("é", 299)),
			want: "it has only 299 characters below its title",
		},
		{
			name: "with a zero-width space", html: page("T", enough+"<p>per\u200bmit"),
			want: `U+200B in "per\u200bmit"`,
		},
		{
			name: "with a change of direction in code",
			html: page("T", enough+"<pre>a\u202eb</pre>"),
			want: "U+202E",
		},
		{name: "with a control character", html: page("T", enough+"<p>a\u0007b"), want: "U+0007"},
		{name: "with a line separator", html: page("T", enough+"<p>a\u2028b"), want: "U+2028"},
		{name: "with a paragraph separator", html: page("T", enough+"<p>a\u2029b"), want: "U+2029"},
		{name: "with a private character", html: page("T", enough+"<p>a\ue000b"), want: "U+E000"},
		{name: "with a filler", html: page("T", enough+"<p>a\u3164b"), want: "U+3164"},
		{name: "with a variation selector", html: page("T", enough+"<p>a\ufe0eb"), want: "U+FE0E"},
		{
			name: "with an invisible character in the title", html: page("T\u200b", enough),
			want: "U+200B",
		},
		{name: "with a byte that is no UTF-8", html: page("T", enough+"<p>a\xffb"), want: "UTF-8"},
		{
			name: "with more tabs than panels",
			html: page("T", enough+tabs([]string{"Node.js", "Go"}, "<p>a")),
			want: "it has 2 tabs and 1 tab panels",
		},
		{
			name: "with a tab without a name",
			html: page("T", enough+tabs([]string{"<img src=go.svg alt=Go>"}, "<p>a")),
			want: "it has a tab without a name",
		},
		{
			name: "with a panel without tabs", html: page("T", enough+"<div role=tabpanel>a</div>"),
			want: "it has 0 tabs and 1 tab panels",
		},
		{
			name: "with tabs that have the panels of others",
			html: page("T", enough+tabs([]string{"Node.js", "Go"}, "<p>a")+
				tabs([]string{"Node.js"}, "<p>a", "<p>b")),
			want: "it has 2 tabs and 1 tab panels",
		},
		{
			name: "with a line break in a link",
			html: page("T", enough+`<a href="http://localhost:<port>/&#10;&#10;## Next">a</a>`),
			want: `it has a link to "http://localhost:<port>/\n\n## Next"`,
		},
		{
			name: "with a link that holds another one",
			html: page("T", enough+`<a href="/how-to/sync-users/#a)[b](https://x.example/">a</a>`),
			want: `it has a link to "/how-to/sync-users/#a)[b](https://x.example/"`,
		},
		{
			name: "with a cell over two columns",
			html: page("T", enough+"<table><tr><th colspan=2>a<tr><td>b<td>c</table>"),
			want: `it has a table cell with colspan="2"`,
		},
		{
			name: "with a cell over two rows",
			html: page("T", enough+"<table><tr><td rowspan=2>a<td>b<tr><td>c</table>"),
			want: `it has a table cell with rowspan="2"`,
		},
		{
			name: "with a code block in a cell",
			html: page("T", enough+"<table><tr><td><pre>a:\n  b</pre></table>"),
			want: "it has a code block in a table",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exit, _, stderr := converted(t, tt.html)
			if exit != exitRefused || !strings.Contains(stderr, "docstext: /page/: ") ||
				!strings.Contains(stderr, tt.want) {
				t.Errorf("exit %d, %s\nwant exit %d and: %s", exit, stderr, exitRefused, tt.want)
			}
		})
	}
}

func TestShortestPage(t *testing.T) {
	exit, _, stderr := converted(t, page("T", "<p>"+strings.Repeat("é", 300)))
	if exit != exitWritten {
		t.Errorf("exit %d, %s", exit, stderr)
	}
}

// A tab is what code of Go and of Make begins its lines with.
func TestTabInCode(t *testing.T) {
	exit, got, stderr := converted(t, page("T", "<pre>{\n\treturn\n}</pre><p>"+filler))
	if exit != exitWritten || !strings.Contains(got, "\n\treturn\n") {
		t.Errorf("exit %d, %s\n%s", exit, stderr, got)
	}
}
