package main

import (
	"bytes"
	"errors"
	"fmt"
	"iter"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// docsHost is the site that the pages come from.
const docsHost = "docs.permit.io"

// minCharacters is the length of the shortest text below a title that can be a page.
const minCharacters = 300

// refusedCharacters are those that a reader does not see or that change the direction of the text
// around them.
var refusedCharacters = []*unicode.RangeTable{
	unicode.Cc, unicode.Cf, unicode.Co, unicode.Zl, unicode.Zp,
	unicode.Other_Default_Ignorable_Code_Point, unicode.Variation_Selector,
}

// colored is the one variation selector that is dropped and not refused. After a sign such as the
// warning sign, it only chooses the colored form.
const colored = "\ufe0f"

// writer writes a page as Markdown.
type writer struct {
	page string // its path
	// links holds the path of each page by its path in lower case, and nothing for a list page.
	links map[string]string
}

// write returns the file of the page with this HTML.
func (w writer) write(content []byte) (string, error) {
	page, err := parse(content)
	if err != nil {
		return "", err
	}
	article, err := articleOf(page)
	if err != nil {
		return "", err
	}
	clean(article)
	if err := w.check(article); err != nil {
		return "", err
	}
	if err := nameTabs(article); err != nil {
		return "", err
	}
	numberSteps(article)
	title := ""
	if heads := all(article, tag("h1")); len(heads) > 0 {
		title = plain(heads[0])
		heads[0].Parent.RemoveChild(heads[0])
	}
	if title == "" {
		return "", errors.New("it has no h1")
	}
	body := withoutSamples(strings.Join(w.blocks(article), "\n\n"))
	if n := utf8.RuneCountInString(body); n < minCharacters {
		return "", fmt.Errorf("it has only %d characters below its title", n)
	}
	text := fmt.Sprintf("path: %s\ntitle: %s\n\n# %s\n\n%s\n", w.page, title, title, body)
	for line := range strings.Lines(text) {
		line = strings.TrimSuffix(line, "\n")
		for _, r := range line {
			if r != '\t' && unicode.In(r, refusedCharacters...) {
				return "", fmt.Errorf("it has the character %U in %q", r, line)
			}
		}
	}
	return text, nil
}

func parse(content []byte) (*html.Node, error) {
	if !utf8.Valid(content) {
		return nil, errors.New("it is not UTF-8")
	}
	return html.Parse(bytes.NewReader(content))
}

// isList reports whether the site generated the page, to list the pages of a category.
func isList(page *html.Node) bool {
	return len(all(page, func(n *html.Node) bool {
		_, is := classWith(n, "generatedIndexPage")
		return is
	})) > 0
}

// articleOf is the element of the page that holds what its source says.
func articleOf(page *html.Node) (*html.Node, error) {
	var found []*html.Node
	for _, a := range all(page, tag("article")) {
		found = append(found, all(a, class("theme-doc-markdown"))...)
	}
	if len(found) != 1 {
		return nil, fmt.Errorf("it has %d articles", len(found))
	}
	return found[0], nil
}

// linkAddress is an address that Markdown takes whole. A space ends one, and so does a bracket that
// none before it opens.
var linkAddress = regexp.MustCompile(`^([^\s()]|\([^\s()]*\))*$`)

// check returns an error for what the Markdown would show as something else.
func (w writer) check(article *html.Node) error {
	for _, link := range all(article, tag("a")) {
		if address := w.address(link); !linkAddress.MatchString(address) {
			return fmt.Errorf("it has a link to %q", address)
		}
	}
	for _, cell := range all(article, tag("td", "th")) {
		for _, name := range []string{"colspan", "rowspan"} {
			if n := attribute(cell, name); n != "" && n != "1" {
				return fmt.Errorf("it has a table cell with %s=%q", name, n)
			}
		}
		if len(all(cell, tag("pre"))) > 0 {
			return errors.New("it has a code block in a table")
		}
	}
	return nil
}

// The functions below look at the elements of a page.

// all is each element below n that matches, in the order of the page.
func all(n *html.Node, match func(*html.Node) bool) []*html.Node {
	var out []*html.Node
	for d := range n.Descendants() {
		if d.Type == html.ElementNode && match(d) {
			out = append(out, d)
		}
	}
	return out
}

func tag(names ...string) func(*html.Node) bool {
	return func(n *html.Node) bool {
		return n.Type == html.ElementNode && slices.Contains(names, n.Data)
	}
}

func role(name string) func(*html.Node) bool {
	return func(n *html.Node) bool { return attribute(n, "role") == name }
}

func class(name string) func(*html.Node) bool {
	return func(n *html.Node) bool {
		return slices.Contains(strings.Fields(attribute(n, "class")), name)
	}
}

// classWith returns the rest of the class of n that begins with prefix, and whether there is one.
func classWith(n *html.Node, prefix string) (string, bool) {
	for name := range strings.FieldsSeq(attribute(n, "class")) {
		if rest, ok := strings.CutPrefix(name, prefix); ok {
			return rest, true
		}
	}
	return "", false
}

func attribute(n *html.Node, name string) string {
	value, _ := lookup(n, name)
	return value
}

func lookup(n *html.Node, name string) (string, bool) {
	for _, a := range n.Attr {
		if a.Key == name {
			return a.Val, true
		}
	}
	return "", false
}

var isBlockTag = tag("address", "article", "aside", "blockquote", "caption", "dd", "details", "div",
	"dl", "dt", "fieldset", "figcaption", "figure", "footer", "form", "h1", "h2", "h3", "h4", "h5",
	"h6", "header", "hr", "li", "main", "ol", "p", "pre", "section", "summary", "table", "ul")

// isBlock reports whether n stands on its own, and is no part of a line of text. An element that is
// not known does when it holds one that does. A link never does: a card is one link.
func isBlock(n *html.Node) bool {
	if n.Type != html.ElementNode || n.Data == "a" {
		return false
	}
	return isBlockTag(n) || slices.ContainsFunc(slices.Collect(n.ChildNodes()), isBlock)
}

// plain is the text in n without any mark, on one line.
func plain(n *html.Node) string {
	var b strings.Builder
	for d := range n.Descendants() {
		switch {
		case d.Type == html.TextNode:
			b.WriteString(d.Data)
		case d.Data == "br":
			b.WriteByte(' ')
		}
	}
	return collapse(spaces(b.String()))
}

// The functions below change a page, so that its elements say what a reader sees.

// clean removes what is no text, what the site hides, and what chooses the color of a sign.
func clean(n *html.Node) {
	for c := n.FirstChild; c != nil; {
		next := c.NextSibling
		switch {
		case isUnseen(c):
			n.RemoveChild(c)
		case c.Type == html.TextNode:
			c.Data = strings.ReplaceAll(c.Data, colored, "")
		default:
			clean(c)
		}
		c = next
	}
}

var isNoText = tag("button", "iframe", "nav", "noscript", "script", "style", "svg", "template",
	"video")

func isUnseen(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return n.Type == html.CommentNode
	}
	if isNoText(n) || role("button")(n) || class("hash-link")(n) {
		return true
	}
	// The site hides the panel of each tab but the first one.
	if _, hidden := lookup(n, "hidden"); hidden && !role("tabpanel")(n) {
		return true
	}
	_, onlyRead := classWith(n, "srOnly")
	style := strings.ReplaceAll(attribute(n, "style"), " ", "")
	return onlyRead || attribute(n, "aria-hidden") == "true" ||
		strings.Contains(style, "display:none") || strings.Contains(style, "visibility:hidden")
}

// nameTabs writes the name of each tab into its panel, and removes the tabs.
func nameTabs(article *html.Node) error {
	named := 0
	for _, list := range all(article, role("tablist")) {
		tabs, panels := all(list, role("tab")), outerPanels(list.Parent)
		if len(tabs) != len(panels) {
			return fmt.Errorf("it has %d tabs and %d tab panels", len(tabs), len(panels))
		}
		for i, panel := range panels {
			name := plain(tabs[i])
			if name == "" {
				return errors.New("it has a tab without a name")
			}
			panel.InsertBefore(bold(name), panel.FirstChild)
		}
		list.Parent.RemoveChild(list)
		named += len(panels)
	}
	if panels := len(all(article, role("tabpanel"))); panels != named {
		return fmt.Errorf("it has %d tabs and %d tab panels", named, panels)
	}
	return nil
}

// outerPanels is the panels in n, but not those of the tabs in another panel.
func outerPanels(n *html.Node) []*html.Node {
	var out []*html.Node
	for c := range n.ChildNodes() {
		if role("tabpanel")(c) {
			out = append(out, c)
		} else {
			out = append(out, outerPanels(c)...)
		}
	}
	return out
}

func bold(text string) *html.Node {
	p := &html.Node{Type: html.ElementNode, Data: "p"}
	strong := &html.Node{Type: html.ElementNode, Data: "strong"}
	strong.AppendChild(&html.Node{Type: html.TextNode, Data: text})
	p.AppendChild(strong)
	return p
}

// numberSteps moves the number of each step into its heading, as the text of a page names a step by
// its number.
func numberSteps(article *html.Node) {
	for _, marker := range all(article, class("pm-timeline__marker")) {
		heads := all(marker.Parent, tag("h1", "h2", "h3", "h4", "h5", "h6"))
		if len(heads) == 0 {
			continue
		}
		number := &html.Node{Type: html.TextNode, Data: plain(marker) + ". "}
		if !strings.HasPrefix(plain(heads[0]), number.Data) {
			heads[0].InsertBefore(number, heads[0].FirstChild)
		}
		marker.Parent.RemoveChild(marker)
	}
}

// The functions below write elements that stand on their own.

// blocks returns each block in n. The text between two of them is a paragraph.
func (w writer) blocks(n *html.Node) []string {
	var out []string
	var line []*html.Node
	paragraph := func() {
		if text := collapse(w.inline(slices.Values(line))); text != "" {
			out = append(out, text)
		}
		line = nil
	}
	for c := range n.ChildNodes() {
		if isBlock(c) {
			paragraph()
			out = append(out, w.block(c)...)
		} else {
			line = append(line, c)
		}
	}
	paragraph()
	return out
}

func (w writer) block(n *html.Node) []string {
	switch n.Data {
	case "h1":
		return w.around("## ", n, "") // The title is the only heading of level 1.
	case "h2", "h3", "h4", "h5", "h6":
		return w.around(strings.Repeat("#", int(n.Data[1]-'0'))+" ", n, "")
	case "pre":
		return []string{fenced(n)}
	case "ol", "ul":
		return w.list(n)
	case "table":
		return w.table(n)
	case "blockquote":
		return quote(w.blocks(n))
	}
	if kind, _ := classWith(n, "theme-admonition-"); kind != "" {
		return w.admonition(n, kind)
	}
	if class("pm-code-block__title")(n) {
		return w.around("**", n, "**")
	}
	return w.blocks(n)
}

// around writes the text of n on a line between two marks, or nothing when it has none.
func (w writer) around(before string, n *html.Node, after string) []string {
	text := w.line(n)
	if text == "" {
		return nil
	}
	return []string{before + text + after}
}

func (w writer) list(n *html.Node) []string {
	number, err := strconv.Atoi(attribute(n, "start"))
	if err != nil {
		number = 1
	}
	var items []string
	for item := range n.ChildNodes() {
		if item.Type != html.ElementNode {
			continue
		}
		mark := "- "
		if n.Data == "ol" {
			mark = strconv.Itoa(number) + ". "
			number++
		}
		between := "\n"
		if slices.ContainsFunc(slices.Collect(item.ChildNodes()), tag("p")) {
			between = "\n\n"
		}
		if text := strings.Join(w.blocks(item), between); text != "" {
			items = append(items, mark+indent(text, len(mark)))
		}
	}
	if len(items) == 0 {
		return nil
	}
	return []string{strings.Join(items, "\n")}
}

// indent puts spaces before each line of the text but the first one.
func indent(text string, width int) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if i > 0 && line != "" {
			lines[i] = strings.Repeat(" ", width) + line
		}
	}
	return strings.Join(lines, "\n")
}

// table writes the first row as the head, and what is no row above the table.
func (w writer) table(n *html.Node) []string {
	var out, rows []string
	for part := range n.ChildNodes() {
		if !tag("thead", "tbody", "tfoot")(part) {
			out = append(out, w.blocks(part)...)
			continue
		}
		for row := range part.ChildNodes() {
			var cells []string
			for cell := range row.ChildNodes() {
				if cell.Type == html.ElementNode {
					cells = append(cells, strings.ReplaceAll(w.line(cell), "|", `\|`))
				}
			}
			if len(cells) == 0 {
				continue
			}
			rows = append(rows, "| "+strings.Join(cells, " | ")+" |")
			if len(rows) == 1 {
				rows = append(rows, "|"+strings.Repeat(" --- |", len(cells)))
			}
		}
	}
	if len(rows) > 0 {
		out = append(out, strings.Join(rows, "\n"))
	}
	return out
}

func quote(blocks []string) []string {
	lines := strings.Split(strings.Join(blocks, "\n\n"), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight("> "+line, " ")
	}
	return []string{strings.Join(lines, "\n")}
}

// admonition writes a note as a quotation, which begins with the kind of the note.
func (w writer) admonition(n *html.Node, kind string) []string {
	kind = strings.ToUpper(kind[:1]) + kind[1:]
	heading := kind // Without a heading of its own, the one on the page only names the kind.
	for _, c := range slices.Collect(n.ChildNodes()) {
		if !class("pm-admonition__heading")(c) {
			continue
		}
		if text := w.line(c); text != "" && !strings.EqualFold(text, kind) {
			heading = kind + ": " + text
		}
		n.RemoveChild(c)
	}
	return quote(append([]string{"**" + heading + "**"}, w.blocks(n)...))
}

// languageName is what the name of a language looks like. A backtick in it would break the fence.
var languageName = regexp.MustCompile(`^[A-Za-z0-9+#.-]*$`)

func fenced(n *html.Node) string {
	var b strings.Builder
	writeCode(&b, n)
	lines := strings.Split(b.String(), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " \t")
	}
	code := strings.TrimRight(strings.Join(lines, "\n"), "\n")
	language, _ := classWith(n, "language-")
	if !languageName.MatchString(language) {
		language = ""
	}
	fence := strings.Repeat("`", max(3, longestTicks(code)+1))
	return fence + language + "\n" + code + "\n" + fence
}

// writeCode writes the text in n as it is. A line can be an element that ends with a line break,
// which is then one line and not two.
func writeCode(b *strings.Builder, n *html.Node) {
	for c := range n.ChildNodes() {
		switch {
		case c.Type == html.TextNode:
			b.WriteString(c.Data)
		case c.Data == "br":
			b.WriteByte('\n')
		case isBlock(c):
			writeCode(b, c)
			if !strings.HasSuffix(b.String(), "\n") {
				b.WriteByte('\n')
			}
		default:
			writeCode(b, c)
		}
	}
}

var ticks = regexp.MustCompile("`+")

// longestTicks is the length of the longest run of backticks.
func longestTicks(code string) int {
	longest := 0
	for _, run := range ticks.FindAllString(code, -1) {
		longest = max(longest, len(run))
	}
	return longest
}

// The functions below write text. In what they return, a line break is a <br>: each other one in
// the HTML is a space.

// line is the text in n on one line.
func (w writer) line(n *html.Node) string {
	return strings.ReplaceAll(collapse(w.inline(n.ChildNodes())), "\n", " ")
}

func (w writer) inline(nodes iter.Seq[*html.Node]) string {
	var b strings.Builder
	var before *html.Node
	for n := range nodes {
		if before != nil && isApart(before, n) {
			b.WriteByte(' ')
		}
		b.WriteString(w.phrase(n))
		before = n
	}
	return b.String()
}

// isApart reports whether the site shows space between two neighbors that have none in the HTML. A
// block is always apart. So are two links, and an element next to an image or a span, as CSS lays
// them out.
func isApart(a, b *html.Node) bool {
	if a.Type != html.ElementNode || b.Type != html.ElementNode {
		return isBlock(a) || isBlock(b)
	}
	link, drawn := tag("a"), tag("img", "span")
	return isBlock(a) || isBlock(b) || drawn(a) || drawn(b) || link(a) && link(b)
}

func (w writer) phrase(n *html.Node) string {
	if n.Type == html.TextNode {
		return spaces(n.Data)
	}
	switch n.Data {
	case "br":
		return "\n"
	case "code":
		return codeSpan(plain(n))
	case "img":
		alt := html.UnescapeString(attribute(n, "alt")) // The site escapes this text twice.
		return mark("(Image: ", spaces(strings.ReplaceAll(alt, colored, "")), ")")
	case "input":
		if attribute(n, "type") != "checkbox" {
			return ""
		}
		if _, checked := lookup(n, "checked"); checked {
			return "[x]"
		}
		return "[ ]"
	}
	text := w.inline(n.ChildNodes())
	switch n.Data {
	case "b", "strong":
		return mark("**", text, "**")
	case "em", "i":
		return mark("*", text, "*")
	case "del", "s":
		return mark("~~", text, "~~")
	case "sup":
		return mark("^", text, "")
	case "sub":
		return mark("_", text, "")
	case "a":
		if address := w.address(n); address != "" {
			return mark("[", strings.ReplaceAll(text, "\n", " "), "]("+address+")")
		}
	}
	return text
}

// address is where the link n leads, or nothing when that is this page or a list page.
func (w writer) address(n *html.Node) string {
	href := attribute(n, "href")
	target, err := (&url.URL{Scheme: "https", Host: docsHost, Path: w.page}).Parse(href)
	if err != nil {
		return href
	}
	page, known := w.links[strings.ToLower(strings.TrimSuffix(target.Path, "/"))+"/"]
	if target.Host != docsHost || !known {
		return target.String()
	}
	if page == w.page || page == "" {
		return ""
	}
	if target.Fragment != "" {
		page += "#" + target.EscapedFragment()
	}
	return page
}

// codeSpan puts code between more backticks than it has in a row.
func codeSpan(code string) string {
	if code == "" {
		return ""
	}
	if strings.HasPrefix(code, "`") || strings.HasSuffix(code, "`") {
		code = " " + code + " "
	}
	fence := strings.Repeat("`", longestTicks(code)+1)
	return fence + code + fence
}

// mark puts the text between two marks, and leaves the space around it outside.
func mark(before, text, after string) string {
	inner := strings.Trim(text, " \n")
	if inner == "" {
		return text
	}
	left, right, _ := strings.Cut(text, inner)
	return left + before + inner + after + right
}

// spaces turns the white space of HTML, and the space at which no line breaks, into spaces.
func spaces(text string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(" \t\n\r\f\u00a0", r) {
			return ' '
		}
		return r
	}, text)
}

var (
	manySpaces = regexp.MustCompile(` {2,}`)
	lineBreaks = regexp.MustCompile(` *\n[ \n]*`)
)

func collapse(text string) string {
	text = manySpaces.ReplaceAllString(text, " ")
	return strings.Trim(lineBreaks.ReplaceAllString(text, "\n"), " \n")
}
