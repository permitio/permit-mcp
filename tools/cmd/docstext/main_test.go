package main

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// writeFiles writes files, by their path below dir, and the folders that they need.
func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// writeDownload writes what the script leaves of a site with these pages, and returns the folder.
func writeDownload(t *testing.T, pages map[string]string) string {
	t.Helper()
	files := map[string]string{
		"date":  "2026-12-29\n",
		"paths": strings.Join(slices.Sorted(maps.Keys(pages)), "\n") + "\n",
	}
	for path, html := range pages {
		name := strings.Trim(path, "/")
		if name == "" {
			name = "index"
		}
		files["pages/"+name+".html"] = html
	}
	dir := t.TempDir()
	writeFiles(t, dir, files)
	return dir
}

// tree is what dir holds: the content of each file, and "folder" for each folder.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := fs.WalkDir(os.DirFS(dir), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || name == "." {
			return err
		}
		if entry.IsDir() {
			out[name] = "folder"
			return nil
		}
		content, err := os.ReadFile(filepath.Join(dir, name))
		out[name] = string(content)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func compareTrees(t *testing.T, got, want map[string]string) {
	t.Helper()
	for name, content := range want {
		if got[name] != content {
			t.Errorf("%s holds %q, want %q", name, got[name], content)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("%s is there", name)
		}
	}
}

// before is a content folder of an older download.
var before = map[string]string{
	"LICENSE":             "The license.\n",
	"about.json":          `{"date":"2026-12-01","pages":3}` + "\n",
	"faq.md":              "path: /faq/\ntitle: FAQ\n\n# FAQ\n\nOld.\n",
	"gone/deep/page.md":   "path: /gone/deep/page/\ntitle: Gone\n\n# Gone\n",
	"how-to/sdlc/note.md": "path: /how-to/sdlc/note/\ntitle: Note\n\n# Note\n",
}

func TestWritesAFileForEachPage(t *testing.T) {
	content := t.TempDir()
	writeFiles(t, content, before)
	download := writeDownload(t, map[string]string{
		"/":                  page("Docs", "<p>"+filler),
		"/category/role/":    listPage,
		"/faq/":              page("FAQ", "<p>"+filler+"<p>See <a href=/category/role/>roles</a>."),
		"/how-to/SDLC/note/": page("Note", "<p>"+filler),
	})
	var stdout, stderr strings.Builder
	if exit := run([]string{download, content}, &stdout, &stderr); exit != exitWritten {
		t.Fatalf("exit %d: %s", exit, stderr.String())
	}
	// The folder SDLC changed its case, and the file system of a Mac takes both names for one.
	below := "\n\n" + filler + "\n"
	compareTrees(t, tree(t, content), map[string]string{
		"LICENSE":             "The license.\n",
		"about.json":          `{"date":"2026-12-29","pages":3}` + "\n",
		"faq.md":              "path: /faq/\ntitle: FAQ\n\n# FAQ" + below + "\nSee roles.\n",
		"how-to":              "folder",
		"how-to/SDLC":         "folder",
		"how-to/SDLC/note.md": "path: /how-to/SDLC/note/\ntitle: Note\n\n# Note" + below,
		"index.md":            "path: /\ntitle: Docs\n\n# Docs" + below,
	})
	if want := "docstext: 3 pages written, 1 list pages left out\n"; stdout.String() != want {
		t.Errorf("it printed %q, want %q", stdout.String(), want)
	}

	first := tree(t, content)
	if exit := run([]string{download, content}, &stdout, &stderr); exit != exitWritten {
		t.Fatalf("the second run: exit %d: %s", exit, stderr.String())
	}
	compareTrees(t, tree(t, content), first)
}

func TestMakesTheContentFolder(t *testing.T) {
	content := filepath.Join(t.TempDir(), "docs", "content")
	download := writeDownload(t, map[string]string{"/faq/": page("FAQ", "<p>"+filler)})
	var stdout, stderr strings.Builder
	exit := run([]string{download, content}, &stdout, &stderr)
	if _, err := os.Stat(filepath.Join(content, "faq.md")); exit != exitWritten || err != nil {
		t.Errorf("exit %d: %s, %v", exit, stderr.String(), err)
	}
}

// refused runs the command, which has to end with exit, print each text of want to stderr and leave
// the content as it is.
func refused(t *testing.T, download string, content map[string]string, exit int, want ...string) {
	t.Helper()
	dir := t.TempDir()
	writeFiles(t, dir, content)
	old := tree(t, dir)
	var stdout, stderr strings.Builder
	if got := run([]string{download, dir}, &stdout, &stderr); got != exit {
		t.Errorf("exit %d, want %d", got, exit)
	}
	for _, text := range want {
		if !strings.Contains(stderr.String(), text) {
			t.Errorf("stderr does not contain %q:\n%s", text, stderr.String())
		}
	}
	compareTrees(t, tree(t, dir), old)
}

func TestWritesNothingWhenAPageFails(t *testing.T) {
	refused(t, writeDownload(t, map[string]string{
		"/faq/":      page("FAQ", "<p>"+filler),
		"/not-html/": "Page not found",
		"/short/":    page("Short", "<p>Soon."),
	}), before, exitRefused, "docstext: /not-html/: ", "docstext: /short/: ")
}

func TestRefusesPathsThatDifferOnlyByCase(t *testing.T) {
	// A Mac cannot hold both pages, so the download names one of them twice.
	download := writeDownload(t, map[string]string{"/faq/": page("FAQ", "<p>"+filler)})
	writeFiles(t, download, map[string]string{
		"paths": "/FAQ/\n/faq/\n", "pages/FAQ.html": page("FAQ", "<p>"+filler),
	})
	refused(t, download, before, exitRefused, "docstext: /faq/: ", "/FAQ/")
}

func TestRefusesNamesOfAgentInstructions(t *testing.T) {
	pages := map[string]string{"/ai-security/claude-code/": page("Claude Code", "<p>"+filler)}
	want := []string{"docstext: 4 pages cannot be converted"}
	for _, path := range []string{"/CLAUDE/", "/claude.local/", "/sdk/AGENTS/", "/how-to/Gemini/"} {
		pages[path] = page("Notes", "<p>"+filler)
		want = append(want, "docstext: "+path+": ")
	}
	refused(t, writeDownload(t, pages), before, exitRefused, want...)
}

func TestKeepsMarkdownOfOthers(t *testing.T) {
	content := maps.Clone(before)
	content["how-to/README.md"] = "# How to\n\npath: /x/\n"
	download := writeDownload(t, map[string]string{"/faq/": page("FAQ", "<p>"+filler)})
	refused(t, download, content, exitDidNotRun, "how-to/README.md")
}

func TestIncompleteDownload(t *testing.T) {
	good := map[string]string{
		"date": "2026-12-29\n", "paths": "/faq/\n", "pages/faq.html": page("FAQ", "<p>"+filler),
	}
	tests := []struct {
		name string
		file string
		text string // nothing for a file that is not there
		want string
	}{
		{name: "no date", file: "date", want: "open date"},
		{name: "a date that is none", file: "date", text: "yesterday\n", want: "yesterday"},
		{name: "no paths", file: "paths", want: "open paths"},
		{name: "an empty list of paths", file: "paths", text: "\n", want: "it names no page"},
		{name: "a page that is not there", file: "pages/faq.html", want: "faq.html"},
		{name: "a path out of the folder", file: "paths", text: "/../faq/\n", want: "/../faq/"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := maps.Clone(good)
			files[tt.file] = tt.text
			if tt.text == "" {
				delete(files, tt.file)
			}
			download := t.TempDir()
			writeFiles(t, download, files)
			refused(t, download, before, exitDidNotRun, "docstext: ", tt.want)
		})
	}
}

func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"one"}, {"one", "two", "three"}} {
		var stdout, stderr strings.Builder
		if exit := run(args, &stdout, &stderr); exit != exitDidNotRun ||
			stderr.String() != "usage: docstext DOWNLOAD CONTENT\n" {
			t.Errorf("run(%q) = %d, %q", args, exit, stderr.String())
		}
	}
}
