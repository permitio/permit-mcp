package docs

import (
	"regexp"
	"slices"
	"strings"
)

// maxPassage is the size of the longest passage in bytes, so it has at most as many characters.
const maxPassage = 2000

// pointers matches the headings of the lists of links to other pages. Such a list has the words of
// many pages but says nothing on them.
var pointers = regexp.MustCompile(
	`(?i)^(\d+\. )?(next steps?|what's next\?|where to go next|related( .*)?)$`)

// passage is a piece of a page that a search can return.
type passage struct {
	// page is where the page is in the index.
	page int
	// section is what Result says of it.
	section string
	text    string
	// start is where the text begins in the page.
	start int
	// links says that the text is a list of links to other pages. A search shows it only when it
	// would show nothing else.
	links bool
	// words is how many words the text has.
	words int
}

// passages cuts a page at its headings, and what is still too long into pieces. The headings are
// not in the text of a passage. A page of nothing but headings and lists of links to other pages is
// cut as if it had no heading.
func passages(p page) []passage {
	var all []passage
	// above has the last heading of each level above the passage, but for the first level.
	var above [7]string
	end := 0
	for _, s := range sections(p.text) {
		text := s.text
		end += len(text)
		if s.level > 0 {
			clear(above[s.level:])
			_, text, _ = strings.Cut(text, "\n")
		}
		if s.level > 1 {
			above[s.level] = s.heading
		}
		links := s.level > 1 && pointers.MatchString(s.heading)
		for _, piece := range pieces(joined(above[:]), text) {
			piece.start += end - len(text)
			piece.links = links
			all = append(all, piece)
		}
	}
	if !slices.ContainsFunc(all, func(p passage) bool { return !p.links }) {
		return pieces("", p.text)
	}
	return all
}

// pieces cuts the text of a section into passages, which begin where they do in that text. A text
// without anything visible has none.
func pieces(section, text string) []passage {
	var all []passage
	end := 0
	for _, piece := range cut(text, maxPassage) {
		end += len(piece)
		if strings.TrimSpace(piece) != "" {
			piece = strings.TrimLeft(piece, "\n")
			all = append(all, passage{
				section: section, text: strings.TrimRight(piece, "\n"), start: end - len(piece),
			})
		}
	}
	return all
}

// joined joins the headings that are there.
func joined(headings []string) string {
	var there []string
	for _, heading := range headings {
		if heading != "" {
			there = append(there, heading)
		}
	}
	return strings.Join(there, " > ")
}
