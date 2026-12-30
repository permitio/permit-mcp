package docs

import (
	"slices"
	"strings"
	"testing"
)

func TestCut(t *testing.T) {
	t.Parallel()
	// Each text is the pieces that are wanted, joined, and is cut into pieces of at most 20 bytes.
	tests := map[string][]string{
		"no text":                 nil,
		"as long as a piece":      {"0123 5678\n\n1234 678\n"},
		"one more":                {"0123 5678\n\n", "1234 6789\n"},
		"the last blank line":     {"01\n\n01\n\n", "01 34\n01234567890\n"},
		"a blank line at the end": {"012345678901234567\n\n", "0123\n"},
		"a blank line too late":   {"01\n0123456789012345\n", "\n0123\n"},
		"a blank line of spaces":  {"01\n \t\n", "01 34\n01234567890\n"},
		"a blank line in code": {
			"01\n\n", "```\n01\n\n01\n01\n```\n\n", "01\n",
		},
		"a blank line in quoted code": {
			"01\n\n", "> ```\n> 0\n>\n> ```\n",
		},
		"code that is too long": {
			"```\n01\n\n01\n01234\n", "0123456\n\n0\n```\n\n", "0123456789\n",
		},
		"no blank line":          {"01 34\n01 34\n", "01 34 6789\n"},
		"a line that ends there": {"01 34\n0123456789012\n", "01 34\n"},

		"a line that is too long":  {"012 456 89 ", "1234567890 2345\n01\n"},
		"a space at the limit":     {"0123456789012345678 ", "0123\n"},
		"a space after the limit":  {"0123 ", "567890123456789 ", "0123\n"},
		"a long line after a line": {"01 34\n", "0123456789 12345678 ", "01\n"},
		"a word that is too long":  {"01 ", "01234567890123456789", "01234 6789\n"},

		"a character of two bytes at the limit":   {"0123456789012345678", "\u00fc0123"},
		"a character of three bytes at the limit": {"012345678901234567", "\u20ac0123"},
		"a character of four bytes at the limit":  {"01234567890123456", "\U0001f6000123"},
		"a character that ends at the limit":      {"0123456789012345\U0001f600", "0123"},
		"no text in UTF-8":                        {"ab" + strings.Repeat("\x80", 18), "\x80"},

		// A caller that wants to cut before headings does so first.
		"a heading": {"# A\n\n01\n# B\n\n", "01 34\n012345\n"},
	}
	for name, want := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := cut(strings.Join(want, ""), 20); !slices.Equal(got, want) {
				t.Errorf("the pieces are %q, want %q", got, want)
			}
		})
	}
}

func TestCutParts(t *testing.T) {
	t.Parallel()
	// Each text is the parts that are wanted, joined, and is cut into parts of at most 20 bytes.
	// TestCut has more about sections that are too long.
	tests := map[string][]string{
		"as long as a part":        {"# A\n0123456789012345"},
		"one more":                 {"# A\n0123456789\n", "012345"},
		"sections that fit":        {"# A\n012345\n# B\n01234"},
		"a heading at the limit":   {"# A\n012345678901234\n", "# B\n"},
		"a heading over the limit": {"# A\n012345\n", "# B\n012345"},
		"as many sections as fit": {
			"# A\n01\n# B\n01\n", "# C\n01\n# D\n01\n", "# E\n01\n",
		},
		"each level of heading": {
			"# A\n01234\n", "### B\n0123\n", "###### C\n01\n",
		},
		"a heading before a blank line": {
			"# A\n\n01\n", "# B\n\n0123456\n\n", "0123456789",
		},
		"text before the first heading": {"012345678901\n", "# A\n0123456789\n"},

		"a long section":               {"# A\n\n0123\n\n01234\n\n", "012345678901234\n"},
		"a section after a long one":   {"# A\n0123456789\n\n", "01234\n# B\n0123\n", "# C\n01\n"},
		"a long section after a short": {"# A\n01\n", "# B\n0123\n\n", "0123456789 1234\n"},

		"a comment in code that is too long": {
			"```sh\n0123456789\n", "# 1\n01234\n# 2\n```\n", "# A\n012345\n",
		},

		"a line that is too long": {
			"# A\n", "01234567890123456789", "01234567890123456789", "0123\n0123\n", "# B\n0123456",
		},
	}
	for name, want := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := cutParts(strings.Join(want, ""), 20); !slices.Equal(got, want) {
				t.Errorf("the parts are %q, want %q", got, want)
			}
		})
	}
}

func TestPartAt(t *testing.T) {
	t.Parallel()
	parts := []string{"012", "3", "45"}
	for start, want := range []int{1, 1, 1, 2, 3, 3} {
		if got := partAt(parts, start); got != want {
			t.Errorf("partAt(%d) = %d, want %d", start, got, want)
		}
	}
}
