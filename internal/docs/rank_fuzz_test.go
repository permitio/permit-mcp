package docs

import (
	"slices"
	"strings"
	"testing"
)

func FuzzSearch(f *testing.F) {
	x := index(
		page{
			"/a/",
			"Sync users",
			"# Sync users\n\nCall `syncUser` for [each](/b/).\n\n## Limits\n\n" +
				strings.Repeat("At most 100 users, größer nicht. ", 200),
		},
		page{"/b/", "Roles", "# Roles\n\nrole user_not_synced\n\n```go\n" +
			strings.Repeat("client.CreateRole(ctx)\n", 200) + "```\n"},
		page{"/c/", "Role", "# Role\n"},
		page{"/d/", "Role", "# Role\n\nrole\n"},
		page{"/e/", "Role", "# Role\n\nrole\n"},
		page{"/f/", "Роли", "# Роли\n\nроль\n"},
		page{"/g/", "Role", "# Role\n\nrole\n"},
	)
	for _, query := range []string{
		"", " ", "role", "How do I sync a user?", "syncUser user_not_synced", "роли", "größer",
		"[a](b", "](", "___", "\xff\xc3", "a\x00b", "PDPUrl", "Aa_Bb__Cc",
	} {
		f.Add(query)
	}
	f.Fuzz(func(t *testing.T, query string) {
		results := x.Search(query)
		if len(results) > 5 {
			t.Fatalf("%d results, want at most 5", len(results))
		}
		seen := map[string]bool{}
		for _, result := range results {
			at := slices.IndexFunc(x.pages, func(p page) bool { return p.path == result.Path })
			switch {
			case at < 0:
				t.Fatalf("there is no page %q", result.Path)
			case seen[result.Path]:
				t.Fatalf("%s is there twice", result.Path)
			case len(result.Passage) > 2000:
				t.Fatalf("a passage of %s has %d bytes", result.Path, len(result.Passage))
			case result.Passage == "" || !strings.Contains(x.pages[at].text, result.Passage):
				t.Fatalf("%q is no passage of %s", result.Passage, result.Path)
			}
			seen[result.Path] = true
		}
		if again := x.Search(query); !slices.Equal(again, results) {
			t.Fatalf("the same query finds %+v and then %+v", results, again)
		}
	})
}
