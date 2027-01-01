package tools

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"testing/synctest"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/docs"
	"github.com/permitio/permit-mcp/v2/internal/limits"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// marker is what the callers of these tests ask for, which has no place in a log or a span. It is
// an id, as the record keeps the targets of a call that are ids and drops all others.
const marker = "5e4c0b1d-7a92-4f36-8d15-c09a3b6e2f74"

// The answers of the docs tools that are no page of the docs.
const (
	saysNothingFound = `{"results": [], "docs_date": "2026-12-29", "note": "No page of the docs` +
		` matches. Try other words in English, or say that the docs do not cover it."}`
	saysQueryLimits = "query has to have 1 to 200 characters. Give a few keywords."
	saysNoPage      = "The docs have no page at this path. Call search_docs to find the path of" +
		" one."
	saysNoPart = "The page has no such part. Parts count from 1, and its last one is 3."
)

// saysSyncUsers is the page /how-to/sync-users/ of docsPages as read_doc shows it.
const saysSyncUsers = `{"title": "Sync Users", "path": "/how-to/sync-users/",
	"url": "https://docs.permit.io/how-to/sync-users/", "part": 1, "parts": 1,
	"text": "# Sync Users\n\nAdd users to Permit.\n\n## In code\n\n### Node.js\n\nCall it.\n",
	"docs_date": "2026-12-29"}`

// longSections are the three sections of the page /long/. Two of them do not fit into one part.
func longSections() [3]string {
	var sections [3]string
	for i, name := range []string{"One", "Two", "Three"} {
		sections[i] = "## " + name + "\n\n" + strings.Repeat("word ", 3000) + "\n"
	}
	return sections
}

// docsPages returns an index of two pages.
func docsPages(t *testing.T) *docs.Index {
	t.Helper()
	long := longSections()
	index, err := docs.New(fstest.MapFS{
		"about.json": {Data: []byte(`{"date": "2026-12-29", "pages": 2}`)},
		"how-to/sync-users.md": {Data: []byte("path: /how-to/sync-users/\ntitle: Sync Users\n\n" +
			"# Sync Users\n\nAdd users to Permit.\n\n## In code\n\n### Node.js\n\nCall it.\n")},
		"long.md": {Data: []byte("path: /long/\ntitle: Long\n\n# Long\n\n" +
			strings.Join(long[:], ""))},
	})
	if err != nil {
		t.Fatal(err)
	}
	return index
}

// docsBench is a server with the tools search_docs and read_doc.
type docsBench struct {
	*bench

	spans *tracetest.SpanRecorder
}

// newDocsBench returns one over docsPages. Its Permit API is down, and no tool may ask it anything.
func newDocsBench(t *testing.T, apiKey bool) *docsBench {
	t.Helper()
	b := &docsBench{
		bench: newBench(t, apiKey, func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("a request arrived at %q", r.URL.Path)
			w.WriteHeader(http.StatusServiceUnavailable)
		}),
		spans: tracetest.NewSpanRecorder(),
	}
	if apiKey {
		b.caller = nil
	}
	b.registry.deps.Docs = docsPages(t)
	b.registry.deps.Audit = audit.New(slog.New(slog.NewJSONHandler(b.logs, nil)),
		sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(b.spans)))
	add(b.registry, searchDocs())
	add(b.registry, readDoc())
	return b
}

// recorded checks the records of the calls so far, which are given as their operations and
// outcomes, and that neither the log nor a span has what was asked for.
func (b *docsBench) recorded(want ...string) {
	b.t.Helper()
	var got []string
	for _, record := range b.records() {
		got = append(got, fmt.Sprint(record["operation"], " ", record["outcome"]))
		if targets := fmt.Sprint(record["target_ids"]); record["tier"] != "read" ||
			record["organization"] != "" || targets != "[]" {
			b.t.Errorf("the record is %v", record)
		}
	}
	ended := b.spans.Ended()
	if !slices.Equal(got, want) || len(ended) != len(want) {
		b.t.Errorf("there are %d spans and the records %q, want %q", len(ended), got, want)
	}
	var spans strings.Builder
	for _, span := range ended {
		_, _ = fmt.Fprint(&spans, span.Name(), span.Attributes(), span.Events(), span.Status())
	}
	for where, text := range map[string]string{
		"the log": b.logs.String(), "a span": spans.String(),
	} {
		if strings.Contains(text, marker) {
			b.t.Errorf("%s has what was asked for: %s", where, text)
		}
	}
}

func TestSearchDocs(t *testing.T) {
	b := newDocsBench(t, false)
	for query, want := range map[string]string{
		"add users": `{"title": "Sync Users", "section": "", "path": "/how-to/sync-users/",
			"url": "https://docs.permit.io/how-to/sync-users/",
			"passage": "Add users to Permit.", "part": 1}`,
		"node.js": `{"title": "Sync Users", "section": "In code > Node.js",
			"path": "/how-to/sync-users/", "url": "https://docs.permit.io/how-to/sync-users/",
			"passage": "Call it.", "part": 1}`,
	} {
		text, failed := b.call("search_docs", map[string]any{"query": query})
		if failed {
			t.Fatalf("the answer to %q is %q", query, text)
		}
		sameJSON(t, text, `{"results": [`+want+`], "docs_date": "2026-12-29"}`)
	}
}

// TestReadDocOpensAResult gives read_doc the path and the part of a result, whose passage is in the
// last part of its page.
func TestReadDocOpensAResult(t *testing.T) {
	b := newDocsBench(t, false)
	text, failed := b.call("search_docs", map[string]any{"query": "three"})
	var found struct{ Results []map[string]any }
	if err := json.Unmarshal([]byte(text), &found); failed || err != nil ||
		len(found.Results) != 1 {
		t.Fatalf("the answer is %.200q (failed: %v)", text, failed)
	}
	result := found.Results[0]
	text, failed = b.call(
		"read_doc",
		map[string]any{"path": result["path"], "part": result["part"]},
	)
	var page readDocOutput
	if err := json.Unmarshal([]byte(text), &page); failed || err != nil {
		t.Fatalf("the answer is %.200q (failed: %v)", text, failed)
	}
	passage, _ := result["passage"].(string)
	if page.Part != 3 || page.Text != longSections()[2] || passage == "" ||
		!strings.Contains(page.Text, passage) {
		t.Errorf("the result %.200v opens part %d, with the text %.40q",
			result, page.Part, page.Text)
	}
}

func TestSearchDocsFindsNothing(t *testing.T) {
	b := newDocsBench(t, false)
	for _, query := range []string{marker, "  ", "what is the"} {
		text, failed := b.call("search_docs", map[string]any{"query": query})
		if failed || !strings.Contains(text, `"results":[]`) {
			t.Fatalf("the answer to %q is %q", query, text)
		}
		sameJSON(t, text, saysNothingFound)
	}
	b.recorded("docs.search ok", "docs.search ok", "docs.search ok")
}

// TestSearchDocsLimitsTheQuery counts characters and not bytes.
func TestSearchDocsLimitsTheQuery(t *testing.T) {
	for name, tt := range map[string]struct {
		query   string
		refused bool
	}{
		"nothing":                         {"", true},
		"one character":                   {"a", false},
		"200 characters":                  {strings.Repeat("a", 200), false},
		"201 characters":                  {strings.Repeat("a", 201), true},
		"200 characters of four bytes":    {strings.Repeat("\U0001F511", 200), false},
		"201 characters of several bytes": {strings.Repeat("é", 201), true},
	} {
		t.Run(name, func(t *testing.T) {
			b := newDocsBench(t, false)
			text, failed := b.call("search_docs", map[string]any{"query": tt.query})
			if failed != tt.refused || failed && text != saysQueryLimits {
				t.Errorf("the answer is %q (failed: %v)", text, failed)
			}
			outcome := "docs.search ok"
			if tt.refused {
				outcome = "docs.search invalid_input"
			}
			b.recorded(outcome)
		})
	}
}

func TestReadDocFindsThePage(t *testing.T) {
	b := newDocsBench(t, false)
	for _, path := range []string{
		"/how-to/sync-users/",
		"how-to/sync-users",
		"/how-to/sync-users/#in-code",
		"https://docs.permit.io/how-to/sync-users/",
		"https://docs.permit.io/how-to/sync-users/#in-code",
	} {
		text, failed := b.call("read_doc", map[string]any{"path": path})
		if failed {
			t.Errorf("%s: the answer is %q", path, text)
			continue
		}
		sameJSON(t, text, saysSyncUsers)
	}
}

func TestReadDocHasNoOtherPage(t *testing.T) {
	for name, path := range map[string]string{
		"nothing":                  "",
		"an unknown path":          "/" + marker + "/",
		"another host":             "https://example.test/how-to/sync-users/",
		"a host that begins alike": "https://docs.permit.io.example.test/how-to/sync-users/",
		"a way up":                 "/how-to/../how-to/sync-users/",
		"a way out":                "../../about.json",
		"a file":                   "about.json",
	} {
		t.Run(name, func(t *testing.T) {
			b := newDocsBench(t, false)
			for _, part := range []int{0, 7} {
				text, failed := b.call("read_doc", map[string]any{"path": path, "part": part})
				if !failed || text != saysNoPage {
					t.Errorf("with the part %d the answer is %q (failed: %v)", part, text, failed)
				}
			}
			b.recorded("docs.read invalid_input", "docs.read invalid_input")
		})
	}
}

func TestReadDocParts(t *testing.T) {
	sections := longSections()
	for name, tt := range map[string]struct {
		arguments map[string]any
		// part is the one in the answer, or 0 when the call is refused.
		part int
	}{
		"left out":       {map[string]any{"path": "/long/"}, 1},
		"zero":           {map[string]any{"path": "/long/", "part": 0}, 1},
		"the first":      {map[string]any{"path": "/long/", "part": 1}, 1},
		"the last":       {map[string]any{"path": "/long/", "part": 3}, 3},
		"one after that": {map[string]any{"path": "/long/", "part": 4}, 0},
		"a negative one": {map[string]any{"path": "/long/", "part": -1}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			b := newDocsBench(t, false)
			text, failed := b.call("read_doc", tt.arguments)
			if tt.part == 0 {
				if !failed || text != saysNoPart {
					t.Errorf("the answer is %q (failed: %v)", text, failed)
				}
				b.recorded("docs.read invalid_input")
				return
			}
			var got readDocOutput
			if err := json.Unmarshal([]byte(text), &got); failed || err != nil {
				t.Fatalf("the answer is %.200q (failed: %v)", text, failed)
			}
			want := sections[tt.part-1]
			if tt.part == 1 {
				want = "# Long\n\n" + want
			}
			if got.Part != tt.part || got.Parts != 3 || got.Text != want {
				t.Errorf("the answer is part %d of %d, with the text %.40q",
					got.Part, got.Parts, got.Text)
			}
			b.recorded("docs.read ok")
		})
	}
}

// TestTheDocsToolsRecordNoInput has calls that the tools serve, that they refuse and that the SDK
// refuses before them. An answer of the SDK can repeat the input to its client, and nothing else.
func TestTheDocsToolsRecordNoInput(t *testing.T) {
	page := "/how-to/sync-users/#" + marker
	for name, tt := range map[string]struct {
		tool      string
		arguments any
		scope     string
		record    string
	}{
		"a search": {
			tool: "search_docs", arguments: map[string]any{"query": "users " + marker},
			record: "docs.search ok",
		},
		"a query that is too long": {
			tool: "search_docs", arguments: map[string]any{"query": strings.Repeat(marker, 20)},
			record: "docs.search invalid_input",
		},
		"a query of another type": {
			tool: "search_docs", arguments: map[string]any{"query": []string{marker}},
			record: "docs.search invalid_input",
		},
		"a search with an unknown field": {
			tool: "search_docs", arguments: map[string]any{"query": "users", marker: marker},
			record: "docs.search invalid_input",
		},
		"a search without the scope": {
			tool: "search_docs", arguments: map[string]any{"query": marker},
			scope: oauth.ScopeAdmin, record: "docs.search missing_scope",
		},
		"a page": {
			tool: "read_doc", arguments: map[string]any{"path": page}, record: "docs.read ok",
		},
		"an unknown path": {
			tool: "read_doc", arguments: map[string]any{"path": "/" + marker + "/"},
			record: "docs.read invalid_input",
		},
		"a path that is an id": {
			tool: "read_doc", arguments: map[string]any{"path": marker},
			record: "docs.read invalid_input",
		},
		"another host": {
			tool: "read_doc", arguments: map[string]any{"path": "https://" + marker + ".test/"},
			record: "docs.read invalid_input",
		},
		"a part that is not there": {
			tool: "read_doc", arguments: map[string]any{"path": page, "part": 9},
			record: "docs.read invalid_input",
		},
		"a path of another type": {
			tool: "read_doc", arguments: map[string]any{"path": []string{marker}},
			record: "docs.read invalid_input",
		},
		"a part of another type": {
			tool: "read_doc", arguments: map[string]any{"path": page, "part": marker},
			record: "docs.read invalid_input",
		},
		"a read with an unknown field": {
			tool: "read_doc", arguments: map[string]any{"path": page, marker: marker},
			record: "docs.read invalid_input",
		},
		"a read without the scope": {
			tool: "read_doc", arguments: map[string]any{"path": page},
			scope: oauth.ScopeAdmin, record: "docs.read missing_scope",
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newDocsBench(t, false)
			if tt.scope != "" {
				b.caller = member("dana", tt.scope)
			}
			text, failed := b.call(tt.tool, tt.arguments)
			if served := strings.HasSuffix(tt.record, " ok"); failed == served {
				t.Errorf("the answer is %q (failed: %v)", text, failed)
			}
			b.recorded(tt.record)
		})
	}
}

// TestTheDocsToolsNeedNothingOfPermit has a Permit API that is down. The docs are public, so a
// member of an organization that the server is not open to can read them too.
func TestTheDocsToolsNeedNothingOfPermit(t *testing.T) {
	for name, tt := range map[string]struct {
		apiKey   bool
		switches Switches
	}{
		"a member":                         {},
		"a server open to no organization": {switches: &switches{}},
		"an API key":                       {apiKey: true},
	} {
		t.Run(name, func(t *testing.T) {
			b := newDocsBench(t, tt.apiKey)
			b.registry.deps.Switches = tt.switches
			for tool, arguments := range map[string]map[string]any{
				"search_docs": {"query": "sync users"},
				"read_doc":    {"path": "/how-to/sync-users/"},
			} {
				if text, failed := b.call(tool, arguments); failed ||
					!strings.Contains(text, `"url":"https://docs.permit.io/how-to/sync-users/"`) {
					t.Errorf("%s answers %q", tool, text)
				}
			}
		})
	}
}

func TestTheDocsToolsCountForTheCaller(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newDocsBench(t, false)
		b.registry.caller = limits.NewShared(
			"caller", limits.Limit{PerMinute: 1, Burst: 2}, nil, b.registry.deps.Logger)
		for _, want := range []string{
			"docs_date", "You make too many calls. Try again in 60 seconds.",
		} {
			for _, call := range []struct{ tool, field, input string }{
				{"search_docs", "query", marker}, {"read_doc", "path", "/long/#" + marker},
			} {
				text, _ := b.call(call.tool, map[string]any{call.field: call.input})
				if !strings.Contains(text, want) {
					t.Errorf("%s answers %.200q, want %q", call.tool, text, want)
				}
			}
		}
		b.recorded("docs.search ok", "docs.read ok", "docs.search limited", "docs.read limited")
	})
}

// TestOnlyTheDocsToolsAreClosed checks which tools say that they work with nothing outside the
// server. A client takes a tool that says nothing of it for one that does.
func TestOnlyTheDocsToolsAreClosed(t *testing.T) {
	s := mcp.NewServer(&mcp.Implementation{Name: "test"}, nil)
	Register(s, Deps{APIKey: true, Changes: &Changes{}})
	listed, err := (&bench{t: t, server: s}).session().ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	closed := 0
	for _, tool := range listed.Tools {
		switch hint := tool.Annotations.OpenWorldHint; {
		case tool.Name != "search_docs" && tool.Name != "read_doc":
			if hint != nil {
				t.Errorf("%s says that openWorldHint is %t", tool.Name, *hint)
			}
		case hint == nil || *hint:
			t.Errorf("%s does not say that it is closed", tool.Name)
		default:
			closed++
		}
	}
	if closed != 2 {
		t.Errorf("%d of the two docs tools are closed", closed)
	}
}

// TestWithoutDocsThereAreNoPages has a server that was given no docs, as most tests have.
func TestWithoutDocsThereAreNoPages(t *testing.T) {
	s := mcp.NewServer(&mcp.Implementation{Name: "test"}, nil)
	Register(s, Deps{APIKey: true, Logger: slog.New(slog.DiscardHandler)})
	b := &bench{t: t, server: s}
	text, failed := b.call("search_docs", map[string]any{"query": "users"})
	if failed || !strings.Contains(text, `"results":[]`) {
		t.Errorf("search_docs answers %q", text)
	}
	text, failed = b.call("read_doc", map[string]any{"path": "/"})
	if !failed || text != saysNoPage {
		t.Errorf("read_doc answers %q", text)
	}
}
