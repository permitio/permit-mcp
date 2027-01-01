package docs

import (
	"slices"
	"strings"
	"testing"
)

func TestPassages(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("One more line.\n", 100)
	code := "```go\n" + strings.Repeat("client.Check(ctx)\n", 200) + "```"
	tests := map[string]struct {
		text string
		want []passage
	}{
		"a page without a section": {
			"# Title\n\nIntro.\n", []passage{{text: "Intro."}},
		},
		"the headings above a passage": {
			"# Title\n## A\none\n### B\n\ntwo\n\n#### C\nthree\n### D\nfour\n## E\nfive\n",
			[]passage{
				{section: "A", text: "one"},
				{section: "A > B", text: "two"},
				{section: "A > B > C", text: "three"},
				{section: "A > D", text: "four"},
				{section: "E", text: "five"},
			},
		},
		"a level that is left out": {
			"# Title\n## A\n#### B\none\n### C\ntwo\n",
			[]passage{{section: "A > B", text: "one"}, {section: "A > C", text: "two"}},
		},
		"a heading without text": {
			"# Title\n\n## A\n\n### B\n\none\n\n## C\n", []passage{{section: "A > B", text: "one"}},
		},
		"a page of headings only": {
			"# Title\n\n## A\n\n## B\n", []passage{{text: "# Title\n\n## A\n\n## B"}},
		},
		"sections that point to other pages": {
			"# Related pages\none\n## Next steps\n- [B](/b/)\n### C\ntwo\n" +
				"## 5. next step\n- [B](/b/)\n" +
				"## Related\n- [B](/b/)\n## Related role methods\n- [B](/b/)\n" +
				"## What's next?\n- [B](/b/)\n## Where to go next\n- [B](/b/)\n",
			[]passage{
				{text: "one"},
				{section: "Next steps", text: "- [B](/b/)", links: true},
				{section: "Next steps > C", text: "two"},
				{section: "5. next step", text: "- [B](/b/)", links: true},
				{section: "Related", text: "- [B](/b/)", links: true},
				{section: "Related role methods", text: "- [B](/b/)", links: true},
				{section: "What's next?", text: "- [B](/b/)", links: true},
				{section: "Where to go next", text: "- [B](/b/)", links: true},
			},
		},
		"headings that are nearly the same": {
			"# Title\n## Next steps of a review\none\n## Relatedness\ntwo\n" +
				"## Read the related pages\nthree\n",
			[]passage{
				{section: "Next steps of a review", text: "one"},
				{section: "Relatedness", text: "two"},
				{section: "Read the related pages", text: "three"},
			},
		},
		"a page that only points to other pages": {
			"# Title\n## Related\n- [B](/b/)\n",
			[]passage{{text: "# Title\n## Related\n- [B](/b/)"}},
		},
		"a long section": {
			"# Title\n\n## A\n\n" + long + "\n" + long + "\nEnd.\n",
			[]passage{
				{section: "A", text: strings.TrimSpace(long)},
				{section: "A", text: long + "\nEnd."},
			},
		},
		"a long code block": {
			"# Title\n\n" + code + "\n",
			[]passage{{text: code[:1985]}, {text: code[1986:]}},
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := passages(page{text: test.text})
			for i, p := range got {
				if !strings.HasPrefix(test.text[p.start:], p.text) {
					t.Errorf("passage %d does not begin at %d", i, p.start)
				}
				got[i].start = 0
			}
			if !slices.Equal(got, test.want) {
				t.Errorf("passages = %+v, want %+v", got, test.want)
			}
		})
	}
}
