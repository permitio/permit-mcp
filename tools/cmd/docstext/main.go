// Command docstext turns the docs of Permit that .github/scripts/docs-download.sh left in a folder
// into the text that the server searches: a Markdown file for each page.
//
// Usage: docstext DOWNLOAD CONTENT
//
// The script says what is in DOWNLOAD. In CONTENT, the page /how-to/bulk-operations/ becomes
// how-to/bulk-operations.md, and about.json holds the day of the download and the number of pages.
// The same download gives the same files. Every other file in CONTENT stays, but a Markdown file
// that this command did not write stops it. It leaves out the pages that only list others, and
// writes some sample keys and logins differently than the docs: samples.go says which.
//
// Exit codes:
//
//	0  the files were written
//	1  a page cannot be converted, and nothing was written
//	2  it did not run, or did not finish writing
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	exitWritten   = 0
	exitRefused   = 1
	exitDidNotRun = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run converts the download in the first folder that args name into the second one.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) != 2 {
		fmt.Fprintln(stderr, "usage: docstext DOWNLOAD CONTENT")
		return exitDidNotRun
	}
	docs, err := read(os.DirFS(args[0]))
	if err != nil {
		fmt.Fprintf(stderr, "docstext: %v\n", err)
		return exitDidNotRun
	}
	texts, refused := docs.convert()
	if len(refused) > 0 {
		for _, page := range slices.Sorted(maps.Keys(refused)) {
			fmt.Fprintf(stderr, "docstext: %s: %v\n", page, refused[page])
		}
		fmt.Fprintf(stderr, "docstext: %d pages cannot be converted, so nothing was written\n",
			len(refused))
		return exitRefused
	}
	if err := write(args[1], docs.date, texts); err != nil {
		fmt.Fprintf(stderr, "docstext: %v\n", err)
		return exitDidNotRun
	}
	fmt.Fprintf(stdout, "docstext: %d pages written, %d list pages left out\n",
		len(texts), len(docs.pages)-len(texts))
	return exitWritten
}

// download is what the script left: the day, and the HTML of each page by its path.
type download struct {
	date  string
	pages map[string][]byte
}

// pagePath is what the path of a page looks like. It becomes the name of a file.
var pagePath = regexp.MustCompile(`^/([A-Za-z0-9][A-Za-z0-9._-]*/)*$`)

// agentFile is the name of a file that coding agents take for instructions when they work in this
// repository, such as CLAUDE.md and AGENTS.override.md. It is in lower case, as a Mac takes
// claude.md for CLAUDE.md.
var agentFile = regexp.MustCompile(`(^|/)(agents|claude|gemini)(\.[^/]*)?$`)

func read(dir fs.FS) (download, error) {
	docs := download{pages: map[string][]byte{}}
	date, err := fs.ReadFile(dir, "date")
	if err != nil {
		return docs, err
	}
	docs.date = strings.TrimSpace(string(date))
	if _, err = time.Parse(time.DateOnly, docs.date); err != nil {
		return docs, fmt.Errorf("the date of the download: %w", err)
	}
	paths, err := fs.ReadFile(dir, "paths")
	if err != nil {
		return docs, err
	}
	for page := range strings.FieldsSeq(string(paths)) {
		if !pagePath.MatchString(page) {
			return docs, fmt.Errorf("paths: %q is not the path of a page", page)
		}
		if docs.pages[page], err = fs.ReadFile(dir, "pages/"+file(page)+".html"); err != nil {
			return docs, err
		}
	}
	if len(docs.pages) == 0 {
		return docs, errors.New("paths: it names no page")
	}
	return docs, nil
}

// file is the name of the file of a page, without its ending.
func file(page string) string {
	if page == "/" {
		return "index"
	}
	return strings.Trim(page, "/")
}

// convert returns the text of each page but the list pages, by the name of its file, and why a page
// cannot be converted. It reads each page twice, as all of them at once need much memory.
func (d download) convert() (texts map[string]string, refused map[string]error) {
	texts, refused = map[string]string{}, map[string]error{}
	links := map[string]string{}
	files := map[string]string{}
	for _, page := range slices.Sorted(maps.Keys(d.pages)) {
		// The file system of a Mac takes two names that differ only by case for one.
		name := strings.ToLower(file(page))
		if other, taken := files[name]; taken {
			refused[page] = fmt.Errorf("its file would be the one of %s", other)
			continue
		}
		files[name] = page
		if agentFile.MatchString(name) {
			refused[page] = errors.New("coding agents would take its file for instructions")
			continue
		}
		root, err := parse(d.pages[page])
		switch {
		case err != nil:
			refused[page] = err
		case isList(root):
			links[strings.ToLower(page)] = ""
		default:
			links[strings.ToLower(page)] = page
		}
	}
	for _, page := range links {
		if page == "" {
			continue
		}
		text, err := writer{page: page, links: links}.write(d.pages[page])
		if err != nil {
			refused[page] = err
			continue
		}
		texts[file(page)+".md"] = text
	}
	return texts, refused
}

// write replaces the pages in the folder dir with texts.
func write(dir, date string, texts map[string]string) error {
	//nolint:gosec // G703: the folder that the caller names.
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	var old, folders []string
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case entry.IsDir():
			folders = append(folders, name)
		case strings.HasSuffix(name, ".md"):
			content, err := root.ReadFile(name)
			if err != nil {
				return err
			}
			if !bytes.HasPrefix(content, []byte("path: ")) {
				return fmt.Errorf("%s in %s is not a page, so nothing was changed", name, dir)
			}
			old = append(old, name)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, name := range old {
		if err = root.Remove(name); err != nil {
			return err
		}
	}
	// Where the file system ignores case, a folder that stayed would keep its old name.
	for _, name := range slices.Backward(folders) {
		_ = root.Remove(name) // It fails when the folder is not empty, which is right.
	}
	about, err := json.Marshal(struct {
		Date  string `json:"date"`
		Pages int    `json:"pages"`
	}{date, len(texts)})
	if err != nil {
		return err
	}
	if err := root.WriteFile("about.json", append(about, '\n'), 0o600); err != nil {
		return err
	}
	for name, text := range texts {
		if err := root.MkdirAll(path.Dir(name), 0o750); err != nil {
			return err
		}
		if err := root.WriteFile(name, []byte(text), 0o600); err != nil {
			return err
		}
	}
	return nil
}
