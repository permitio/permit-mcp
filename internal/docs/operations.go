package docs

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
)

// maxLinks is how many pages ForOperation returns.
const maxLinks = 3

// operationLink is a link to an operation in the reference of the Permit API, with its id. Another
// host, such as pdp-statistics.api.permit.io, has operations of its own. The part before the id can
// have parentheses, but no colon: that is where the next address has begun.
var operationLink = regexp.MustCompile(`https://api\.permit\.io/[^\s:]*?/operation/(\w+)`)

// Link names a page of the docs that links to an operation.
type Link struct {
	Title string
	Path  string
	// Part is the part of the page with its first link to the operation, counted from 1. Read
	// returns it.
	Part int
}

// firstLink is the first link of a page to an operation.
type firstLink struct {
	// page is where the page is in the index, and start is where the link begins in its text.
	page, start int
}

// operationLinks returns the first link of each page to an operation, by the id of the operation.
func operationLinks(pages []page) map[string][]firstLink {
	found := map[string][]firstLink{}
	for n, p := range pages {
		for _, at := range operationLink.FindAllStringSubmatchIndex(p.text, -1) {
			id := p.text[at[2]:at[3]]
			links := found[id]
			if len(links) == 0 || links[len(links)-1].page != n {
				found[id] = append(links, firstLink{page: n, start: at[0]})
			}
		}
	}
	return found
}

// ForOperation returns the pages that link to an operation of the Permit API, the best one first,
// and at most three. Guides come before the pages of SDKs, as they say when to use it. Of the same
// kind, the page that fits the words of the id best comes first. Of the pages of several SDKs on
// one topic only the best one counts, as in Search.
func (x *Index) ForOperation(id string) []Link {
	found := slices.Clone(x.operations[id])
	if len(found) == 0 {
		return nil
	}
	best := map[int]float64{}
	for n, score := range x.ranking.scores(id) {
		place := x.ranking.passages[n].page
		best[place] = max(best[place], score)
	}
	kind := func(place int) int {
		if strings.HasPrefix(x.pages[place].path, "/sdk/") {
			return 1
		}
		return 0
	}
	slices.SortFunc(found, func(a, b firstLink) int {
		return cmp.Or(cmp.Compare(kind(a.page), kind(b.page)),
			cmp.Compare(best[b.page], best[a.page]), cmp.Compare(a.page, b.page))
	})
	var links []Link
	seen := map[string]bool{}
	for _, first := range found {
		p := x.pages[first.page]
		if topic := sdkTopic(p.path); topic != "" {
			if seen[topic] {
				continue
			}
			seen[topic] = true
		}
		links = append(links, Link{
			Title: p.title, Path: p.path, Part: partAt(cutParts(p.text, maxPart), first.start),
		})
		if len(links) == maxLinks {
			break
		}
	}
	return links
}
