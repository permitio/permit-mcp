package docs

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

// FuzzReadPath reads any path that a caller can type. The answer is a page of the index or
// ErrNoPage, and a path that leads up or to another site never has a page.
func FuzzReadPath(f *testing.F) {
	for _, path := range []string{
		"/", "", "how-to/sync-users", "/How-To/Sync-Users/#limits", "/integrations/scim/a",
		"https://docs.permit.io", "https://docs.permit.io/how-to/sync-users/",
		"HTTPS://DOCS.PERMIT.IO/#a",
		"https://docs.permit.io.example.com/how-to/sync-users/",
		"https://docs.permit.io@example.com/", "https://docs.permit.iohow-to/sync-users/",
		"http://docs.permit.io/how-to/sync-users/", "//docs.permit.io/how-to/sync-users/",
		"/../how-to/sync-users/", "/how-to/%2e%2e/", "/how-to//sync-users/",
		"http\u017f://docs.permit.io/", "/how-to/\u017fync-users/", "\xff", "#",
	} {
		f.Add(path)
	}
	x := guide(f)
	f.Fuzz(func(t *testing.T, path string) {
		got, err := x.Read(path, 1)
		if err != nil {
			if !errors.Is(err, ErrNoPage) || err.Error() != ErrNoPage.Error() || got != (Page{}) {
				t.Fatalf("Read(%q) = %+v, %v, want ErrNoPage and no page", path, got, err)
			}
			return
		}
		if !slices.ContainsFunc(x.pages, func(p page) bool {
			return got == Page{
				Title: p.title, Path: p.path, URL: "https://docs.permit.io" + p.path,
				Text: p.text, Part: 1, Parts: 1,
			}
		}) {
			t.Errorf("Read(%q) = %+v, which is no page of the index", path, got)
		}
		// An anchor names a place in the page, and can hold anything.
		address, _, _ := strings.Cut(strings.ToLower(path), "#")
		scheme, rest, isURL := strings.Cut(address, ":")
		host, _, _ := strings.Cut(strings.TrimPrefix(rest, "//"), "/")
		if strings.Contains(address, "..") || strings.HasPrefix(address, "//") ||
			isURL && (scheme != "https" || host != "docs.permit.io") {
			t.Errorf("Read(%q) = %+v, want no page", path, got)
		}
	})
}

// FuzzCut cuts any text, as one section and as a page. The pieces, joined, have to be the text, and
// each has to be one that can be sent: not empty, not too long, and no character cut in two.
func FuzzCut(f *testing.F) {
	for _, text := range []string{
		"", "\n", "# A\n\ntext\n\n## B\n\n- one\n- two\n", "```sh\n# A\n\ntext\n```\n# B\n",
		"~~~\n\n\n", "\u00fc\u20ac\U0001f600\U0001f600\U0001f600", "\x80\x80\x80\x80\x80\x80\x80",
		"a\r\n\r\nb\r\n", "## A\n## B\n## C\n", "a line that has no end", "a       b\n",
	} {
		f.Add(text, uint8(0))
		f.Add(text, uint8(9))
	}
	f.Fuzz(func(t *testing.T, text string, more uint8) {
		limit := utf8.UTFMax + int(more)
		for _, pieces := range [][]string{cut(text, limit), cutParts(text, limit)} {
			if strings.Join(pieces, "") != text {
				t.Fatalf("the pieces of %q are %q, which are another text", text, pieces)
			}
			for _, piece := range pieces {
				switch {
				case piece == "":
					t.Errorf("a piece of %q is empty: %q", text, pieces)
				case len(piece) > limit:
					t.Errorf("a piece of %q is longer than %d bytes: %q", text, limit, piece)
				case utf8.ValidString(text) && !utf8.ValidString(piece):
					t.Errorf("a piece of %q cuts a character: %q", text, piece)
				}
			}
		}
	})
}
