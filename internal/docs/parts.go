package docs

import (
	"strings"
	"unicode/utf8"
)

// maxPart is the length of the longest part of a page. It is counted in bytes, so that a part never
// has more characters than that.
const maxPart = 20_000

// cutParts cuts the text of a page into parts of at most limit bytes, each with as many whole
// sections as fit. Only a section that is longer than a part is cut itself, and the end of it
// shares its part with the sections after it. The parts, joined, are the text.
func cutParts(text string, limit int) []string {
	var parts []string
	// The next part is text[start:end] so far.
	start, end := 0, 0
	for _, s := range sections(text) {
		fits := end-start+len(s.text) <= limit
		for _, piece := range cut(s.text, limit) {
			if !fits && end > start {
				parts = append(parts, text[start:end])
				start = end
			}
			end += len(piece)
		}
	}
	if end > start {
		parts = append(parts, text[start:end])
	}
	return parts
}

// partAt returns which of the parts of a text the byte at start of it is in, counted from 1.
func partAt(parts []string, start int) int {
	number, end := 0, 0
	for _, part := range parts {
		if start < end {
			break
		}
		number++
		end += len(part)
	}
	return number
}

// cut cuts text into pieces of at most limit bytes, which has to be room for any character. A piece
// ends after the last blank line outside code that fits, else after the last line, else after the
// last space, else after the last character. The pieces, joined, are the text, so one can be blank.
func cut(text string, limit int) []string {
	var pieces []string
	// start is where the next piece begins, at is where the line begins, and blank is the end of
	// the last blank line outside code.
	start, at, blank := 0, 0, 0
	// fence is what the code block began with that the line is in, if any.
	fence := ""
	for line := range strings.Lines(text) {
		end := at + len(line)
		for end-start > limit {
			next := at
			switch {
			case blank > start:
				next = blank
			case at <= start:
				next = start + cutLine(text[start:end], limit)
			}
			pieces = append(pieces, text[start:next])
			start = next
		}
		fence, _, _ = readLine(line, fence)
		if fence == "" && strings.TrimSpace(line) == "" {
			blank = end
		}
		at = end
	}
	if start < len(text) {
		pieces = append(pieces, text[start:])
	}
	return pieces
}

// cutLine returns where to cut a line that is longer than limit: after the last space that fits,
// else after the last whole character. In a line that is not UTF-8 it can return limit.
func cutLine(line string, limit int) int {
	if space := strings.LastIndexByte(line[:limit], ' '); space >= 0 {
		return space + 1
	}
	for n := limit; n > limit-utf8.UTFMax; n-- {
		if utf8.RuneStart(line[n]) {
			return n
		}
	}
	return limit
}
