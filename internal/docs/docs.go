// Package docs holds the public documentation of Permit: it finds the pages for a query and returns
// a page by its path. The text is embedded, so nothing is fetched and no query leaves the process.
package docs

import (
	"errors"
	"io/fs"
)

// site is where the docs are published. The address of a page is site and the path of the page.
const site = "https://docs.permit.io"

// Why Read returns no page. Neither error holds the path, which can hold what a caller typed.
var (
	ErrNoPage = errors.New("docs: there is no such page")
	ErrNoPart = errors.New("docs: the page has no such part")
)

// Index finds and returns the pages of the docs. It is safe for concurrent use.
type Index struct {
	date string
	// pages are in the order of their paths.
	pages   []page
	ranking ranking
	// operations has the first link of each page to an operation, by the id of the operation.
	operations map[string][]firstLink
}

// page is a page of the docs.
type page struct {
	// path begins and ends with a slash, as in /how-to/sync-users/.
	path  string
	title string
	// text is the Markdown of the page, with its title as the first heading.
	text string
}

// Result is a page that Search found, with the passage of it that fits the query best.
type Result struct {
	Title string
	// Section names the headings that the passage is under, below the title: "Limits > Users". It
	// is empty for the text before the first of them.
	Section string
	Path    string
	URL     string
	// Passage is Markdown of at most 2,000 characters.
	Passage string
	// Part is the part of the page in which the passage begins, counted from 1. Read returns it.
	Part int
}

// Page is one part of a page of the docs. The texts of all parts, joined, are the whole page.
type Page struct {
	Title string
	Path  string
	URL   string
	// Text is Markdown of at most 20,000 characters.
	Text string
	// Part counts from 1 to Parts.
	Part  int
	Parts int
}

// New builds an Index of the pages in files, which has them as internal/docs/content does.
func New(files fs.FS) (*Index, error) {
	date, pages, err := readPages(files)
	if err != nil {
		return nil, err
	}
	return &Index{
		date: date, pages: pages, ranking: rank(pages), operations: operationLinks(pages),
	}, nil
}

// Date returns the day on which the text was taken from the docs, such as 2026-12-29.
func (x *Index) Date() string { return x.date }
