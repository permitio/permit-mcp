package docs

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"
)

// readPages returns the pages in files, in the order of their paths, and the day of the text. It
// accepts nothing that is wrong in a file, and its error names the file.
func readPages(files fs.FS) (date string, pages []page, err error) {
	about, err := fs.ReadFile(files, "about.json")
	if err != nil {
		return "", nil, fmt.Errorf("docs: %w", err)
	}
	var says struct {
		Date  string `json:"date"`
		Pages int    `json:"pages"`
	}
	if err = json.Unmarshal(about, &says); err != nil {
		return "", nil, fmt.Errorf("docs: about.json: %w", err)
	}
	if _, err = time.Parse(time.DateOnly, says.Date); err != nil {
		return "", nil, fmt.Errorf("docs: about.json: the date %q is no day", says.Date)
	}

	// Read finds a page in any case, so it could never return the second of two such paths.
	paths := map[string]string{}
	err = fs.WalkDir(files, ".", func(name string, _ fs.DirEntry, err error) error {
		if err != nil || !strings.HasSuffix(name, ".md") {
			return err
		}
		content, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		p, err := readPage(name, string(content))
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		lower := strings.ToLower(p.path)
		if other, ok := paths[lower]; ok {
			return fmt.Errorf("%s: its path differs from %s only by case", name, other)
		}
		paths[lower] = p.path
		pages = append(pages, p)
		return nil
	})
	if err != nil {
		return "", nil, fmt.Errorf("docs: %w", err)
	}
	if len(pages) != says.Pages {
		return "", nil, fmt.Errorf("docs: about.json: it says %d pages, but there are %d",
			says.Pages, len(pages))
	}
	slices.SortFunc(pages, func(a, b page) int { return strings.Compare(a.path, b.path) })
	return says.Date, pages, nil
}

// readPage returns the page in the file with this name. The file begins with a line for the path,
// one for the title and an empty line. The rest of it is the text.
func readPage(name, content string) (page, error) {
	header, text, _ := strings.Cut(content, "\n\n")
	first, second, _ := strings.Cut(header, "\n")
	path, hasPath := strings.CutPrefix(first, "path: ")
	title, hasTitle := strings.CutPrefix(second, "title: ")
	want := "/" + strings.TrimSuffix(name, ".md") + "/"
	if name == "index.md" {
		want = "/"
	}
	switch {
	case !hasPath || !hasTitle || strings.Contains(title, "\n"):
		return page{}, errors.New(
			"it does not begin with a line for the path, one for the title and an empty line")
	case path != want:
		return page{}, fmt.Errorf("its path is %q, not %q", path, want)
	case strings.TrimSpace(title) == "":
		return page{}, errors.New("its title is empty")
	case strings.TrimSpace(text) == "":
		return page{}, errors.New("its text is empty")
	}
	return page{path: path, title: title, text: text}, nil
}

// Read returns a part of the page at path, counted from 1. The path is one of the docs, such as
// /how-to/sync-users/, and may have the address of the site in front.
func (x *Index) Read(path string, part int) (Page, error) {
	i := x.find(path)
	if i < 0 {
		return Page{}, ErrNoPage
	}
	p := x.pages[i]
	parts := cutParts(p.text, maxPart)
	if part < 1 || part > len(parts) {
		return Page{}, fmt.Errorf("%w: it has %d in all", ErrNoPart, len(parts))
	}
	return Page{
		Title: p.title, Path: p.path, URL: site + p.path,
		Text: parts[part-1], Part: part, Parts: len(parts),
	}, nil
}

// find returns the place in x.pages of the page that path names, or -1. A first or last slash can
// be missing, upper and lower case are the same, and an anchor does not count. Nothing else is made
// to fit: whatever is not the path of a page then, such as one with "..", names none.
func (x *Index) find(path string) int {
	path, _, _ = strings.Cut(path, "#")
	if len(path) >= len(site) && strings.EqualFold(path[:len(site)], site) {
		path = cmp.Or(path[len(site):], "/")
		// An address that goes on without a slash is one of another host.
		if path[0] != '/' {
			return -1
		}
	}
	if path == "" {
		return -1
	}
	if path[0] != '/' {
		path = "/" + path
	}
	if path[len(path)-1] != '/' {
		path += "/"
	}
	return slices.IndexFunc(x.pages, func(p page) bool { return strings.EqualFold(p.path, path) })
}
