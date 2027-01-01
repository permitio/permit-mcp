// Package docs_test checks the Markdown pages of the repository: that their links lead somewhere,
// and that their JSON examples and settings are ones that work. It knows only the Markdown that the
// pages use, and opens no link to another site.
package docs_test

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"unicode"

	"github.com/permitio/permit-mcp/v2/internal/config"
)

// block is a fenced code block. line is that of its opening fence.
type block struct {
	line           int
	language, text string
}

var (
	codeSpan = regexp.MustCompile("`(?:[^`\n]|\n[^`\n])+`")
	link     = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	scheme   = regexp.MustCompile(`^[a-z]+:`)
	// exampleKey is a value of PERMIT_API_KEY that an example may have.
	exampleKey = regexp.MustCompile(`^(permit_key_FAKE\w*|\$\{(env:)?PERMIT_API_KEY\})$`)
	setting    = regexp.MustCompile(`^([A-Z_]+)=(\S*)$`)
	comment    = regexp.MustCompile(`(?m)(^|\s)#`)
	// spaced is a setting that neither a shell nor Docker takes.
	spaced = regexp.MustCompile(`^PERMIT_\w*(\s+=|=\s)`)
)

// split returns the lines of a page, with those of its code blocks left empty, and the blocks. A
// block that is not closed goes on to the end of the page, as on GitHub.
func split(page string) ([]string, []block) {
	lines := strings.Split(page, "\n")
	var blocks []block
	inBlock := false
	for i, line := range lines {
		language, fence := strings.CutPrefix(strings.TrimSpace(line), "```")
		switch {
		case fence && !inBlock:
			blocks = append(blocks, block{line: i + 1, language: language})
		case !fence && inBlock:
			blocks[len(blocks)-1].text += line + "\n"
		}
		if fence || inBlock {
			lines[i] = ""
		}
		inBlock = inBlock != fence
	}
	return lines, blocks
}

// anchors returns the anchors that GitHub gives the headings of a page. It numbers repeated ones.
func anchors(page string) []string {
	lines, _ := split(page)
	var found []string
	seen := map[string]int{}
	for _, line := range lines {
		heading := strings.TrimLeft(line, "#")
		if heading == line || !strings.HasPrefix(heading, " ") {
			continue
		}
		anchor := strings.Map(func(r rune) rune {
			switch {
			case r == ' ':
				return '-'
			case r == '-', r == '_', unicode.IsLetter(r), unicode.IsDigit(r):
				return unicode.ToLower(r)
			}
			return -1
		}, strings.TrimSpace(heading))
		seen[anchor]++
		if n := seen[anchor]; n > 1 {
			anchor = fmt.Sprintf("%s-%d", anchor, n-1)
		}
		found = append(found, anchor)
	}
	return found
}

// checkLinks returns what is wrong with the links of a page to files and headings.
func checkLinks(repo fs.FS, name, page string) []string {
	lines, _ := split(page)
	// A link in code is text. Its lines stay, so that the numbers of the others are right.
	text := codeSpan.ReplaceAllStringFunc(strings.Join(lines, "\n"), func(code string) string {
		return strings.Repeat("\n", strings.Count(code, "\n"))
	})
	var found []string
	for _, m := range link.FindAllStringSubmatchIndex(text, -1) {
		target := text[m[2]:m[3]]
		if scheme.MatchString(target) {
			continue
		}
		line := 1 + strings.Count(text[:m[2]], "\n")
		file, anchor, hasAnchor := strings.Cut(target, "#")
		other := page
		if file != "" {
			file = path.Join(path.Dir(name), file)
			if _, err := fs.Stat(repo, file); err != nil {
				found = append(found, fmt.Sprintf("%s:%d: nothing is at %q", name, line, target))
				continue
			}
			if hasAnchor {
				data, err := fs.ReadFile(repo, file)
				if err != nil {
					found = append(found, fmt.Sprintf("%s:%d: %v", name, line, err))
					continue
				}
				other = string(data)
			}
		}
		if hasAnchor && !slices.Contains(anchors(other), anchor) {
			found = append(found, fmt.Sprintf("%s:%d: no heading has the anchor of %q",
				name, line, target))
		}
	}
	return found
}

// stdioNames returns the variables that the stdio mode reads.
func stdioNames() []string {
	var names []string
	_, _ = config.Stdio(func(name string) string { // It fails, as it gets no key.
		names = append(names, name)
		return ""
	})
	return names
}

// checkJSON returns what is wrong with a JSON example. When it has an MCP client start a server,
// that has to be permit-mcp stdio, with variables that it reads and no key that may be a real one.
func checkJSON(text string) []string {
	var example any
	if err := json.Unmarshal([]byte(text), &example); err != nil {
		return []string{"this is not one JSON value: " + err.Error()}
	}
	if object, ok := example.(map[string]any); !ok || object["mcpServers"] == nil {
		return nil
	}
	var client struct {
		Servers map[string]struct {
			Command string            `json:"command"`
			URL     string            `json:"url"`
			Args    []string          `json:"args"`
			Env     map[string]string `json:"env"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(text), &client); err != nil {
		return []string{"this configures no MCP client: " + err.Error()}
	}
	var found []string
	for _, server := range client.Servers {
		if server.Command == "" {
			if server.URL == "" { // Otherwise it runs elsewhere.
				found = append(found, "a server has neither a command nor a url")
			}
			continue
		}
		if !slices.Equal(server.Args, []string{"stdio"}) {
			found = append(found, "the client starts the server not with stdio alone")
		}
		for name := range server.Env {
			if !slices.Contains(stdioNames(), name) {
				found = append(found, "permit-mcp stdio does not read "+name)
			}
		}
		if !exampleKey.MatchString(server.Env[config.APIKey]) {
			found = append(found, config.APIKey+" is neither permit_key_FAKE... nor a reference"+
				" to the variable of that name")
		}
	}
	return found
}

// base is a complete set of settings for permit-mcp http.
var base = map[string]string{
	config.APIAudience:  "permit-api",
	config.MCPURL:       "https://mcp.example.com/mcp",
	config.Issuer:       "https://auth.example.com",
	config.JWKSURL:      "https://auth.example.com/jwks",
	config.Algorithms:   "RS256",
	config.TokenURL:     "https://auth.example.com/token",
	config.ClientID:     "permit-mcp",
	config.ClientSecret: "secret",
}

// checkSettings returns what is wrong with a block of NAME=value lines for permit-mcp http, and
// nothing for any other block. One with neither the URL nor the secret of the server has only some
// settings, and is read over the base.
func checkSettings(text string) []string {
	settings := map[string]string{}
	var found []string
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if spaced.MatchString(line) {
			found = append(found, "a setting has a space beside its =: "+line)
			continue
		}
		m := setting.FindStringSubmatch(line)
		if m == nil {
			return nil
		}
		settings[m[1]] = m[2]
	}
	names := slices.Sorted(maps.Keys(settings))
	if !slices.ContainsFunc(names, isPermit) {
		return found
	}
	if key := settings[config.PlanKeys]; key != "" {
		// Whoever forgets to replace it must not run a server whose key everyone can read.
		if len(key) >= 32 {
			found = append(found, "the server accepts the plan key of this page")
		}
		settings[config.PlanKeys] = strings.Repeat("k", 32)
	}
	if settings[config.MCPURL] == "" && settings[config.ClientSecret] == "" {
		all := maps.Clone(base)
		maps.Copy(all, settings)
		settings = all
	}
	read := map[string]bool{}
	_, err := config.HTTP(func(name string) string {
		read[name] = true
		return settings[name]
	})
	if err != nil {
		found = append(found, "the server refuses these settings: "+err.Error())
	}
	for _, name := range names {
		if isPermit(name) && !read[name] {
			found = append(found, "permit-mcp http does not read "+name)
		}
	}
	return found
}

func isPermit(name string) bool { return strings.HasPrefix(name, "PERMIT_") }

// check returns what is wrong with a page.
func check(repo fs.FS, name string) ([]string, error) {
	page, err := fs.ReadFile(repo, name)
	if err != nil {
		return nil, err
	}
	found := checkLinks(repo, name, string(page))
	_, blocks := split(string(page))
	for _, b := range blocks {
		wrong := checkSettings(b.text)
		switch {
		case b.language == "json":
			wrong = checkJSON(b.text)
		case b.language == "sh" && comment.MatchString(b.text):
			wrong = append(wrong, "zsh, the shell of a Mac, takes no comment that is pasted")
		}
		for _, what := range wrong {
			found = append(found, fmt.Sprintf("%s:%d: %s", name, b.line, what))
		}
	}
	return found, nil
}

// pages returns the Markdown pages of the repository, also those that nobody has committed yet. Git
// knows what is not a part of it, such as the notes that somebody keeps in an ignored folder. The
// copy of Permit's docs is left out: its links are paths of the docs site, which checks them.
func pages(t *testing.T) []string {
	t.Helper()
	list := exec.CommandContext(t.Context(), "git", "ls-files", "--cached", "--others",
		"--exclude-standard", "--", "*.md", ":!internal/docs/content/")
	list.Dir = ".."
	names, err := list.Output()
	if err != nil {
		t.Fatalf("git ls-files: %v", err)
	}
	return strings.Fields(string(names))
}

func TestPages(t *testing.T) {
	repo := os.DirFS("..")
	checked := pages(t)
	for _, name := range checked {
		found, err := check(repo, name)
		if err != nil {
			t.Error(err)
		}
		for _, what := range found {
			t.Error(what)
		}
	}
	for _, page := range []string{"README.md", "docs/tools.md", "deploy/keycloak/README.md"} {
		if !slices.Contains(checked, page) {
			t.Errorf("%s is not among the pages %q", page, checked)
		}
	}
}

// TestCheck shows that each check fails when it should, and only then.
func TestCheck(t *testing.T) {
	client := func(arg, env string) string {
		return "```json\n" + `{"mcpServers": {"permit": {"command": "/a", "args": ["` + arg +
			`"], "env": {` + env + "}}}}\n```"
	}
	for name, tt := range map[string]struct{ page, want string }{
		"file":             {"[a](other.md) [b](../LICENSE) [c](../docs)", ""},
		"missing file":     {"\n[a](missing.md)", `docs/page.md:2: nothing is at "missing.md"`},
		"outside":          {"[a](../../other/x.md)", "nothing is at"},
		"site":             {"[a](https://example.com/x#y)", ""},
		"anchor":           {"# It's `a_b`, or C-d\n[a](#its-a_b-or-c-d) [b](other.md#two)", ""},
		"missing anchor":   {"# One\n[a](#two)", `docs/page.md:2: no heading has the anchor`},
		"anchor elsewhere": {"# One\n[a](other.md#one)", "no heading has the anchor"},
		"repeated heading": {"# One\n## One\n[a](#one) [b](#one-1)", ""},
		"not repeated":     {"# One\n[a](#one-1)", "no heading has the anchor"},
		"heading in code":  {"```sh\n# one\n```\n[a](#one)", "no heading has the anchor"},
		"link in code":     {"`[a](x.md)` `b\n[c](x.md)`\n```\n[d](x.md)\n```", ""},
		"link after code":  {"`a\nb`\n```\nc\n```\n[d](x.md)", "docs/page.md:6: nothing is at"},

		"JSON":             {"```json\n[1]\n```", ""},
		"broken JSON":      {"\n```json\n{\"a\": 1,}\n```", "docs/page.md:2: this is not one JSON"},
		"two values":       {"```json\n{}\n{}\n```", "not one JSON value"},
		"fake key":         {client("stdio", `"PERMIT_API_KEY": "permit_key_FAKE1"`), ""},
		"reference":        {client("stdio", `"PERMIT_API_KEY": "${env:PERMIT_API_KEY}"`), ""},
		"literal key":      {client("stdio", `"PERMIT_API_KEY": "permit_key_1"`), "nor a ref"},
		"unknown variable": {client("stdio", `"PERMIT_KEY": "a"`), "does not read PERMIT_KEY"},
		"other reference":  {client("stdio", `"PERMIT_API_KEY": "${PERMIT_KEY}"`), "nor a ref"},
		"no key":           {client("stdio", ""), "PERMIT_API_KEY is neither"},
		"other command":    {client("http", `"PERMIT_API_KEY": "permit_key_FAKE"`), "not with"},
		"over HTTP":        {"```json\n{\"mcpServers\": {\"a\": {\"url\": \"b\"}}}\n```", ""},
		"no way to it": {
			"```json\n{\"mcpServers\": {\"a\": {\"cmd\": \"b\"}}}\n```", "neither a command",
		},

		"some settings":    {"```sh\nPERMIT_MCP_LISTEN=0.0.0.0:8080\n```", ""},
		"refused setting":  {"```sh\nPERMIT_MCP_ISSUER=a\n```", "refuses these settings"},
		"unknown setting":  {"```sh\nPERMIT_MCP_HOST=a\n```", "does not read PERMIT_MCP_HOST"},
		"not all settings": {"```sh\nPERMIT_MCP_URL=https://a.example/mcp\n```", "is not set"},
		"without the URL":  {"```sh\nPERMIT_MCP_CLIENT_SECRET=a\n```", "PERMIT_MCP_URL is not set"},
		"with a comment":   {"```sh\n# a\n\nPERMIT_MCP_HOST=\n```", "not read PERMIT_MCP_HOST"},
		"with a space":     {"```sh\nPERMIT_MCP_LISTEN = a\n```", "a space beside its ="},
		"a script":         {"```sh\nPERMIT_MCP_ISSUER=a\necho done\n```", ""},
		"comment of shell": {"```sh\necho ${#a}\necho a  # b\n```", "docs/page.md:1: zsh"},
		"a plan key": {
			"```sh\nPERMIT_MCP_VALKEY_URL=valkeys://a.example:6379\n" +
				"PERMIT_MCP_PLAN_KEYS=replace-me\n```", "",
		},
		"a plan key that works": {
			"```sh\nPERMIT_MCP_VALKEY_URL=valkeys://a.example:6379\n" +
				"PERMIT_MCP_PLAN_KEYS=replace-me-with-what-openssl-rand-prints\n```",
			"accepts the plan key",
		},
	} {
		t.Run(name, func(t *testing.T) {
			found, err := check(fstest.MapFS{
				"LICENSE":       {},
				"docs/other.md": {Data: []byte("# Two")},
				"docs/page.md":  {Data: []byte(tt.page)},
			}, "docs/page.md")
			if err != nil {
				t.Fatal(err)
			}
			all := strings.Join(found, "\n")
			if (tt.want == "") != (all == "") || !strings.Contains(all, tt.want) {
				t.Errorf("want %q, got %q", tt.want, all)
			}
		})
	}
}

// TestSettingsTable checks that the table of settings has every variable that the server reads, and
// no other one of Permit.
func TestSettingsTable(t *testing.T) {
	page, err := os.ReadFile("operating.md")
	if err != nil {
		t.Fatal(err)
	}
	var listed []string
	for _, m := range regexp.MustCompile("(?m)^\\| `(PERMIT_\\w+)` \\|").
		FindAllStringSubmatch(string(page), -1) {
		listed = append(listed, m[1])
	}
	read := stdioNames()
	_, _ = config.HTTP(func(name string) string { // It fails, as it gets no settings.
		read = append(read, name)
		return ""
	})
	slices.Sort(listed)
	slices.Sort(read)
	if read = slices.Compact(read); !slices.Equal(listed, read) {
		t.Errorf("the table has %q, and the server reads %q", listed, read)
	}
}
