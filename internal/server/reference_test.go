package server_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	settings "github.com/permitio/permit-mcp/v2/internal/config"
	"github.com/permitio/permit-mcp/v2/internal/server"
	"github.com/permitio/permit-mcp/v2/internal/tools"
)

// referenceFile is the page that says what an agent can do through the server.
const referenceFile = "../../docs/tools.md"

// The headings of the parts of the page.
const (
	partTools      = "Tools"
	partOperations = "Operations"
	partNotOffered = "What no tool offers"
)

// pageHeader starts the page. The comment does not show where GitHub renders it.
const pageHeader = `<!-- A test writes this page, so do not edit it by hand. To update it:
     go test ./internal/server -run '^TestToolReference$' -update -->

# Tool reference

What an agent can do through Permit MCP: the tools of the server, the operations of the Permit API
that these run, and what no tool offers.
`

// pageTool is what the page says of a tool.
type pageTool struct {
	name, description, scope string
	// callScopes are the other scopes that a call of the tool can need.
	callScopes []string
	// changes is what tools/list says of the tool, and needsChanges says that a server has it only
	// when changes are turned on.
	changes, needsChanges bool
}

// pageTools returns the tools of a server that can change something, in the order in which it
// registers them.
func pageTools(t *testing.T, operations *catalog.Catalog) []pageTool {
	t.Helper()
	sent := toolsSeen(t, connectWithEveryScope(t))
	reading := map[string]bool{}
	for _, tool := range newServer().Tools {
		reading[tool.Name] = true
	}
	deps := writing
	deps.Catalog = operations
	var found []pageTool
	for _, info := range server.New("v9.9.9", deps, slog.New(slog.DiscardHandler)).Tools {
		description, _ := sent[info.Name]["description"].(string)
		annotations, _ := sent[info.Name]["annotations"].(map[string]any)
		readOnly, _ := annotations["readOnlyHint"].(bool)
		found = append(found, pageTool{
			name: info.Name, description: description, scope: info.Scope,
			callScopes: callScopes(t, info, operations),
			changes:    !readOnly, needsChanges: !reading[info.Name],
		})
	}
	return found
}

// callScopes asks a tool what a call for each operation needs of a client that shows forms, and
// returns the scopes that are not the one of the tool.
func callScopes(t *testing.T, info tools.Info, operations *catalog.Catalog) []string {
	t.Helper()
	var scopes []string
	forms := mcp.Meta{
		mcp.MetaKeyProtocolVersion:    latest,
		mcp.MetaKeyClientCapabilities: map[string]any{"elicitation": map[string]any{}},
	}
	for _, operation := range operations.Operations() {
		arguments, err := json.Marshal(map[string]string{"operation": operation.ID})
		if err != nil {
			t.Fatal(err)
		}
		if scope, _ := info.Needs(arguments, forms); scope != info.Scope {
			scopes = append(scopes, scope)
		}
	}
	slices.Sort(scopes)
	return slices.Compact(scopes)
}

// referencePage writes the page of the tools and of the operations, which are in the order of their
// ids.
func referencePage(listed []pageTool, operations []catalog.Operation) []byte {
	page := bytes.NewBufferString(pageHeader)
	writeTools(page, listed)
	heading := headings(operations)
	offered := map[string][]catalog.Operation{} // by heading
	leftOut := map[string][]string{}            // ids by reason
	for _, operation := range operations {
		under := heading[operation.ID]
		if operation.Exposed {
			offered[under] = append(offered[under], operation)
		} else {
			leftOut[operation.Reason] = append(leftOut[operation.Reason], operation.ID)
		}
	}
	writeOperations(page, offered)
	writeNotOffered(page, leftOut)
	return page.Bytes()
}

func writeTools(page *bytes.Buffer, listed []pageTool) {
	fmt.Fprintf(page, "\n## %s\n", partTools)
	for _, tool := range listed {
		scope := code(tool.scope)
		if len(tool.callScopes) > 0 {
			scope += ". A call can need the scope of its operation: " + codes(tool.callScopes)
		}
		changes := "no"
		if tool.changes {
			changes = "yes"
		}
		overHTTP := "over HTTP to a token that grants " + code(tool.scope)
		if tool.needsChanges {
			overHTTP = "over HTTP only when changes are turned on with " + code(settings.PlanKeys) +
				", to a token that grants " + code(tool.scope)
		}
		fmt.Fprintf(page, "\n### %s\n\n- What it does: %s\n- Scope: %s\n- Changes something: %s\n"+
			"- Listed: over stdio always; %s\n",
			tool.name, markdown(tool.description), scope, changes, overHTTP)
	}
}

// writeOperations writes the operations that a tool runs.
func writeOperations(page *bytes.Buffer, offered map[string][]catalog.Operation) {
	fmt.Fprintf(page, "\n## %s\n\n"+
		"The operations of the Permit API that a tool runs. Each has an id, which the tools"+
		" take.\n"+
		"A write takes two tools: the first shows what would change, and the second applies that\n"+
		"plan. [Tools](#%s) says what each of them does.\n",
		partOperations, anchor(partTools))
	sorted := slices.Sorted(maps.Keys(offered))
	links := make([]string, len(sorted))
	for i, heading := range sorted {
		links[i] = fmt.Sprintf("[%s](#%s)", heading, anchor(heading))
	}
	if len(links) > 0 {
		fmt.Fprintf(page, "\n%s\n", strings.Join(links, " ·\n"))
	}
	for _, heading := range sorted {
		fmt.Fprintf(page, "\n### %s\n\n", heading)
		for _, operation := range offered[heading] {
			writeOperation(page, operation)
		}
	}
}

func writeOperation(page *bytes.Buffer, operation catalog.Operation) {
	run, apply := tools.ForOperation(operation, true)
	with := code(run)
	if apply != "" {
		// The link leads to what the tool takes.
		with += fmt.Sprintf(", then [%s](#%s)", code(apply), anchor(apply))
	}
	fmt.Fprintf(page, "- %s: %s\n  - Scope %s. Runs with %s.\n", code(operation.ID),
		markdown(operation.Description), code(operation.Tier.Scope()), with)
	if operation.Effects != "" {
		fmt.Fprintf(page, "  - Side effects: %s\n", markdown(operation.Effects))
	}
	if operation.Change == nil {
		return
	}
	for _, warning := range operation.Change.Warnings {
		when := ""
		if warning.When != "" {
			when = " when " + code(warning.When) + " is given"
		}
		fmt.Fprintf(page, "  - Warning%s: %s\n", when, markdown(warning.Text))
	}
}

func writeNotOffered(page *bytes.Buffer, leftOut map[string][]string) {
	fmt.Fprintf(page, "\n## %s\n\n"+
		"`search_operations` does not find these, and no tool takes their ids. By reason:\n\n",
		partNotOffered)
	for _, reason := range slices.Sorted(maps.Keys(leftOut)) {
		fmt.Fprintf(page, "- %s\n  - %s\n", markdown(reason), codes(leftOut[reason]))
	}
}

// headings returns the heading under which each operation stands, by its id. It goes by the section
// of the path, the part after "/v2/", as the entries of the catalog do. A section of which every
// operation is on something in an environment, such as facts, is split by what that is.
func headings(operations []catalog.Operation) map[string]string {
	sections, things := map[string]string{}, map[string]string{} // by id
	whole := map[string]bool{}                                   // by section
	for _, operation := range operations {
		names := strings.Split(strings.TrimPrefix(operation.Path, "/v2/"), "/")
		sections[operation.ID] = names[0]
		if len(names) > 3 && names[1] == "{proj_id}" && names[2] == "{env_id}" {
			below := names[3:]
			if below[0] == "bulk" && len(below) > 1 {
				below = below[1:]
			}
			if !strings.HasPrefix(below[0], "{") {
				things[operation.ID] = below[0]
				continue
			}
		}
		whole[names[0]] = true
	}
	words := strings.NewReplacer("_", " ", "-", " ", "pdps", "PDPs")
	found := map[string]string{}
	for id, section := range sections {
		heading := words.Replace(section)
		heading = strings.ToUpper(heading[:1]) + heading[1:]
		if !whole[section] {
			heading += ": " + words.Replace(things[id])
		}
		found[id] = heading
	}
	return found
}

// anchor returns the anchor that GitHub gives a heading of letters, spaces, "_" and ":".
func anchor(heading string) string {
	return strings.NewReplacer(" ", "-", ":", "").Replace(strings.ToLower(heading))
}

// code writes a name, such as an id or a scope, which has no "`".
func code(name string) string { return "`" + name + "`" }

func codes(names []string) string {
	written := make([]string, len(names))
	for i, name := range names {
		written[i] = code(name)
	}
	return strings.Join(written, ", ")
}

// marks are what Markdown would read in a text. "_" is not here, see markdown.
var marks = strings.NewReplacer(`\`, `\\`, "`", "\\`", "*", `\*`, "[", `\[`, "]", `\]`,
	"<", "&lt;", "&", "&amp;", "|", `\|`, "~", `\~`)

// markdown writes a text of the code on one line, so that GitHub shows it as it is. It is never
// first on a line, where "#" or "-" would mean something too.
func markdown(text string) string {
	line := marks.Replace(strings.Join(strings.Fields(text), " "))
	inWord := func(i int) bool {
		return i >= 0 && i < len(line) &&
			(unicode.IsLetter(rune(line[i])) || unicode.IsDigit(rune(line[i])))
	}
	written := new(strings.Builder)
	for i, r := range line {
		// Between letters "_" means nothing, and ids such as plan_change stay easy to read.
		if r == '_' && (!inWord(i-1) || !inWord(i+1)) {
			written.WriteByte('\\')
		}
		written.WriteRune(r)
	}
	return written.String()
}

// TestToolReference checks that the committed page is what the registered tools and the catalog say
// now.
func TestToolReference(t *testing.T) {
	operations := defaultCatalog(t)
	got := referencePage(pageTools(t, operations), operations.Operations())
	if *update {
		if err := os.MkdirAll(filepath.Dir(referenceFile), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(referenceFile, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(referenceFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s is out of date (%s).\nUpdate it, check the change in the diff and commit it:"+
			"\n\n\tgo test ./internal/server -run '^TestToolReference$' -update\n",
			referenceFile, firstDifference(got, want))
	}
}

func defaultCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	operations, err := catalog.Default()
	if err != nil {
		t.Fatal(err)
	}
	return operations
}

// parts returns what is under each "## " heading of the page.
func parts(page []byte) map[string]string {
	found := map[string]string{}
	for _, part := range strings.Split(string(page), "\n## ")[1:] {
		heading, rest, _ := strings.Cut(part, "\n")
		found[heading] = "\n" + rest
	}
	return found
}

// TestReferenceNamesEverythingOnce checks that no tool and no operation is left out of the page,
// is there twice or is in the wrong part, which would show in the diff of the page only to someone
// who knows what to look for.
func TestReferenceNamesEverythingOnce(t *testing.T) {
	operations := defaultCatalog(t)
	page := referencePage(pageTools(t, operations), operations.Operations())
	part := parts(page)
	for _, tool := range newWritingServer().Tools {
		heading := "\n### " + tool.Name + "\n"
		if n, all := strings.Count(part[partTools], heading),
			strings.Count(string(page), heading); n != 1 || all != 1 {
			t.Errorf("the tool %s has %d headings under Tools, and %d in all", tool.Name, n, all)
		}
	}
	for _, operation := range operations.Operations() {
		where := partNotOffered
		if operation.Exposed {
			where = partOperations
		}
		id := "`" + operation.ID + "`"
		if n, all := strings.Count(part[where], id),
			strings.Count(string(page), id); n != 1 || all != 1 {
			t.Errorf("%s is %d times under %s, and %d times in all", operation.ID, n, where, all)
		}
	}
}

// TestReferenceKeepsOddTexts checks that no text of a tool or an operation can change the shape of
// the page, and that a tool, an operation and a section that the generator has never seen have
// their places on it.
func TestReferenceKeepsOddTexts(t *testing.T) {
	const odd = "First line.\n\n# <b> | *c* _d_ e_f [g](h) `i` \\ &amp; ~~j~~"
	const shown = "First line. # &lt;b> \\| \\*c\\* \\_d\\_ e_f \\[g\\](h) \\`i\\` \\\\ " +
		"&amp;amp; \\~\\~j\\~\\~"
	operation := func(
		id, method string, entry catalog.Entry,
	) catalog.Operation {
		return catalog.Operation{
			ID: id, Method: method, Path: "/v2/new_thing/{id}", Entry: entry,
		}
	}
	page := string(referencePage(
		[]pageTool{{name: "made_up", description: odd, scope: "permit:read"}},
		[]catalog.Operation{
			operation("odd_read", "GET", catalog.Entry{
				Exposed: true, Tier: catalog.TierRead, Description: odd,
			}),
			operation("odd_write", "POST", catalog.Entry{
				Exposed: true, Tier: catalog.TierAdmin, Description: odd, Effects: odd,
				Change: &catalog.Change{Warnings: []catalog.Warning{
					{Text: odd}, {When: "body.x", Text: odd},
				}},
			}),
			operation("odd_secret", "GET", catalog.Entry{Tier: catalog.TierRead, Reason: odd}),
		}))
	for _, line := range []string{
		"### made_up",
		"- What it does: " + shown,
		"### New thing",
		"- `odd_read`: " + shown,
		"  - Scope `permit:read`. Runs with `read`.",
		"- `odd_write`: " + shown,
		"  - Scope `permit:admin`. Runs with `plan_change`, then" +
			" [`apply_admin_change`](#apply_admin_change).",
		"  - Side effects: " + shown,
		"  - Warning: " + shown,
		"  - Warning when `body.x` is given: " + shown,
		"- " + shown,
		"  - `odd_secret`",
	} {
		if !strings.Contains(page, "\n"+line+"\n") {
			t.Errorf("the page does not have the line %q", line)
		}
	}
	if slices.ContainsFunc(strings.Split(page, "\n"), func(line string) bool {
		return strings.HasPrefix(line, "# <b>")
	}) {
		t.Error("a text started a line of its own")
	}
	if t.Failed() {
		t.Log(page)
	}
}
