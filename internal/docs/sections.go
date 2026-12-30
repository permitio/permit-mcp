package docs

import "strings"

// section is a heading and what follows it, up to the next heading of any level.
type section struct {
	// level is 1 to 6, and 0 for the text before the first heading.
	level   int
	heading string
	// text begins with the line of the heading.
	text string
}

// sections cuts Markdown before each heading. The texts of the sections, joined, are the text.
func sections(text string) []section {
	var all []section
	var next section
	// start is where the text of next begins, and at is where the line begins.
	start, at := 0, 0
	// fence is what the code block began with that the line is in, if any.
	fence := ""
	for line := range strings.Lines(text) {
		after, level, heading := readLine(line, fence)
		fence = after
		if level > 0 {
			if next.text = text[start:at]; next.text != "" {
				all = append(all, next)
			}
			next, start = section{level: level, heading: heading}, at
		}
		at += len(line)
	}
	if next.text = text[start:]; next.text != "" {
		all = append(all, next)
	}
	return all
}

// readLine returns the fence of the code block that goes on after the line, if any, and the heading
// that the line is, with its level. The level of any other line is 0.
func readLine(line, fence string) (after string, level int, heading string) {
	if fence != "" {
		if mark, rest := cutFence(line); strings.HasPrefix(mark, fence) && rest == "" {
			return "", 0, ""
		}
		return fence, 0, ""
	}
	if mark, _ := cutFence(inItem(line)); mark != "" {
		return mark, 0, ""
	}
	hashes := len(line) - len(strings.TrimLeft(line, "#"))
	heading, isHeading := strings.CutPrefix(line[hashes:], " ")
	if !isHeading || hashes > 6 {
		return "", 0, ""
	}
	return "", hashes, strings.TrimSpace(heading)
}

// inItem returns what a line has behind the marks of the list items that begin in it, such as "- "
// or "12. ". A code block can be the first thing in an item, and then its fence is there.
func inItem(line string) string {
	for {
		line = strings.TrimLeft(line, " ")
		mark := "- "
		if number := len(line) - len(strings.TrimLeft(line, "0123456789")); number > 0 {
			mark = line[:number] + ". "
		}
		text, isItem := strings.CutPrefix(line, mark)
		if !isItem {
			return line
		}
		line = text
	}
}

// cutFence returns the backticks or tildes with which a line begins or ends a code block, and what
// is after them. A fence in a list is indented, so its indent does not count. A line that is no
// fence has neither.
func cutFence(line string) (fence, rest string) {
	line = strings.TrimSpace(line)
	for _, mark := range []string{"`", "~"} {
		rest := strings.TrimLeft(line, mark)
		fence := line[:len(line)-len(rest)]
		if len(fence) >= 3 && (mark == "~" || !strings.Contains(rest, mark)) {
			return fence, rest
		}
	}
	return "", ""
}
