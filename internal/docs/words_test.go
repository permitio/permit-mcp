package docs

import (
	"slices"
	"testing"
)

func TestWords(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		text string
		want []string
	}{
		"no text":           {"", nil},
		"no word":           {" -> ... ___ {}\n|--|", nil},
		"case":              {"Tenant TENANT tenant", []string{"tenant", "tenant", "tenant"}},
		"numbers":           {"HTTP 403, v2", []string{"http", "403", "v2"}},
		"common words":      {"How do I get the tenant that I need?", []string{"tenant"}},
		"common and ending": {"it needs, uses, used and wants; does, did", nil},
		"short forms of common words": {
			"What's, where\u2019s, I'm, it'd, we've, you're, that'll; don't, doesn't, didn't," +
				" isn't, aren't, wasn't, can't, couldn't, won't, wouldn't, shouldn't," +
				" hasn't, haven't, hadn't",
			nil,
		},
		"an apostrophe": {"the user's tenant", []string{"user", "tenant"}},
		"camel case": {
			"checkAllTenants", []string{"checkalltenant", "check", "all", "tenant"},
		},
		"capitals in camel case": {
			"PDPUrl HTTPClient APIs",
			[]string{"pdpurl", "pdp", "url", "httpclient", "http", "client", "api"},
		},
		"a plural in camel case": {
			"listAPIsFirst", []string{"listapisfirst", "list", "api", "first"},
		},
		"a number in camel case": {"sha256Sum", []string{"sha256sum", "sha256", "sum"}},
		"languages": {
			"c# C# C++17, c++ JavaScript",
			[]string{"csharp", "csharp", "cpp", "17", "cpp", "javascript"},
		},
		"no language": {"doc#editor abc++", []string{"doc", "editor", "abc"}},
		"snake case": {
			"user_not_synced", []string{"user_not_sync", "user", "not", "sync"},
		},
		"both":             {"get_userKey", []string{"get_userkey", "user", "key"}},
		"underscores":      {"__init__ _id", []string{"init", "id"}},
		"other characters": {"a-b/c.f:e", []string{"b", "c", "f", "e"}},
		"another script":   {"Роли किताब Größen", []string{"роли", "किताब", "größen"}},
		"broken text":      {"user\xff\xfetenant", []string{"user", "tenant"}},
		"a link": {
			"See [sync users](/how-to/bulk/#limits), then.", []string{"see", "sync", "user"},
		},
		"two links": {
			"[user](https://example.com/two) [key](/four/) six", []string{"user", "key", "six"},
		},
		"parentheses in an address": {
			"[one](https://example.com/a-(b)/two) ([six](/c/)) ten", []string{"one", "six", "ten"},
		},
		"no link": {"list[0](\nuser)", []string{"list", "0", "user"}},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := slices.Collect(words(test.text)); !slices.Equal(got, test.want) {
				t.Errorf("words = %q, want %q", got, test.want)
			}
		})
	}
}

func TestEndings(t *testing.T) {
	t.Parallel()
	for _, same := range [][]string{
		{"role", "roles"},
		{"policy", "policies"},
		{"class", "classes"},
		{"match", "matches", "matching", "matched"},
		{"sync", "syncs", "syncing", "synced"},
		{"create", "creates", "creating", "created"},
		{"name", "names", "naming", "named"},
		{"mapping", "mappings"},
		{"ID", "IDs"},
	} {
		for _, word := range same {
			got, want := slices.Collect(words(word)), slices.Collect(words(same[0]))
			if len(got) != 1 || !slices.Equal(got, want) {
				t.Errorf("%s is compared as %q, and %s as %q", word, got, same[0], want)
			}
		}
	}
	for _, other := range [][2]string{
		{"ring", "r"}, {"bed", "b"}, {"pass", "pas"}, {"gas", "ga"}, {"AWS", "AW"},
	} {
		got, want := slices.Collect(words(other[0])), slices.Collect(words(other[1]))
		if slices.Equal(got, want) {
			t.Errorf("%s and %s are compared as the same word, %q", other[0], other[1], got)
		}
	}
}
