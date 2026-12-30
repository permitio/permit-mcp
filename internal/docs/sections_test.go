package docs

import (
	"slices"
	"strings"
	"testing"
)

func TestSections(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		text string
		want []section
	}{
		"no text": {"", nil},
		"no heading": {
			"Just text.\n",
			[]section{{text: "Just text.\n"}},
		},
		"text before the first heading": {
			"Before.\n\n## One\n\nText.\n",
			[]section{{text: "Before.\n\n"}, {level: 2, heading: "One", text: "## One\n\nText.\n"}},
		},
		"each level": {
			"# A\n## B\n### C\n#### D\n##### E\n###### F\n",
			[]section{
				{level: 1, heading: "A", text: "# A\n"},
				{level: 2, heading: "B", text: "## B\n"},
				{level: 3, heading: "C", text: "### C\n"},
				{level: 4, heading: "D", text: "#### D\n"},
				{level: 5, heading: "E", text: "##### E\n"},
				{level: 6, heading: "F", text: "###### F\n"},
			},
		},
		"no line break at the end": {
			"# A",
			[]section{{level: 1, heading: "A", text: "# A"}},
		},
		"what is no heading": {
			"#tag\n####### seven\n#\n\\# escaped\ntext # A\n",
			[]section{{text: "#tag\n####### seven\n#\n\\# escaped\ntext # A\n"}},
		},
		"a comment in code": {
			"# A\n```sh\n# B\n```\n# C\n",
			[]section{
				{level: 1, heading: "A", text: "# A\n```sh\n# B\n```\n"},
				{level: 1, heading: "C", text: "# C\n"},
			},
		},
		"code in a list": {
			"# A\n- one\n\n      ```sh\n      # B\n# C\n      ```\n# D\n",
			[]section{
				{
					level:   1,
					heading: "A",
					text:    "# A\n- one\n\n      ```sh\n      # B\n# C\n      ```\n",
				},
				{level: 1, heading: "D", text: "# D\n"},
			},
		},
		"code in a quote": {
			"# A\n> ```sh\n> # B\n>\n> # C\n> ```\n# D\n",
			[]section{
				{level: 1, heading: "A", text: "# A\n> ```sh\n> # B\n>\n> # C\n> ```\n"},
				{level: 1, heading: "D", text: "# D\n"},
			},
		},
		"code that begins an item of a list": {
			"- ```sh\n  a\n  ```\n# A\n12. ```\n    b\n    ```\n# B\n",
			[]section{
				{text: "- ```sh\n  a\n  ```\n"},
				{level: 1, heading: "A", text: "# A\n12. ```\n    b\n    ```\n"},
				{level: 1, heading: "B", text: "# B\n"},
			},
		},
		"code that begins an item of a list in a list": {
			"- 1. - ```sh\n       a\n       ```\n# A\n",
			[]section{
				{text: "- 1. - ```sh\n       a\n       ```\n"},
				{level: 1, heading: "A", text: "# A\n"},
			},
		},
		"a fence behind the mark of an item does not end a fence": {
			"```\n- ```\n# A\n```\n# B\n",
			[]section{
				{text: "```\n- ```\n# A\n```\n"},
				{level: 1, heading: "B", text: "# B\n"},
			},
		},
		"no mark of an item": {
			"-```\n# A\n1.```\n# B\n1 ```\n# C\n",
			[]section{
				{text: "-```\n"},
				{level: 1, heading: "A", text: "# A\n1.```\n"},
				{level: 1, heading: "B", text: "# B\n1 ```\n"},
				{level: 1, heading: "C", text: "# C\n"},
			},
		},
		"a fence in a longer fence": {
			"````md\n```\n# A\n```\n# B\n````\n# C\n",
			[]section{
				{text: "````md\n```\n# A\n```\n# B\n````\n"},
				{level: 1, heading: "C", text: "# C\n"},
			},
		},
		"another kind of fence": {
			"~~~\n```\n# A\n~~~\n# B\n",
			[]section{
				{text: "~~~\n```\n# A\n~~~\n"},
				{level: 1, heading: "B", text: "# B\n"},
			},
		},
		"a fence with a language does not end a fence": {
			"```\n```sh\n# A\n```\n# B\n",
			[]section{
				{text: "```\n```sh\n# A\n```\n"},
				{level: 1, heading: "B", text: "# B\n"},
			},
		},
		"code within a line": {
			"```a``` text\n# A\n",
			[]section{
				{text: "```a``` text\n"},
				{level: 1, heading: "A", text: "# A\n"},
			},
		},
		"code that does not end": {
			"# A\n```\n# B\n",
			[]section{{level: 1, heading: "A", text: "# A\n```\n# B\n"}},
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := sections(test.text)
			if !slices.Equal(got, test.want) {
				t.Errorf("sections = %+v, want %+v", got, test.want)
			}
			var joined strings.Builder
			for _, s := range got {
				joined.WriteString(s.text)
			}
			if joined.String() != test.text {
				t.Errorf("the sections join to %q, not to the text", joined.String())
			}
		})
	}
}
