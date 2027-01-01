package docs

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
)

// linking returns an Index of a page for each path. Its text is the one given.
func linking(t *testing.T, texts map[string]string) *Index {
	t.Helper()
	files := map[string]string{
		"about.json": fmt.Sprintf(`{"date": "2026-12-29", "pages": %d}`, len(texts)),
	}
	for path, text := range texts {
		files[strings.Trim(path, "/")+".md"] = "path: " + path + "\ntitle: A page\n\n" + text + "\n"
	}
	x, err := New(folder(files))
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// linked returns the paths of the pages for an operation.
func linked(x *Index, operation string) []string {
	var found []string
	for _, link := range x.ForOperation(operation) {
		found = append(found, link.Path)
	}
	return found
}

// reference is the address of an operation in the reference of the Permit API, without its id.
const reference = "https://api.permit.io/v2/redoc#tag/Users/operation/"

func TestForOperation(t *testing.T) {
	t.Parallel()
	x := linking(t, map[string]string{
		"/one/": "See [this](" + reference + "get_user) and [again](" + reference + "get_user).",
		"/two/": "No link: get_user.",
	})
	want := []Link{{Title: "A page", Path: "/one/", Part: 1}}
	if got := x.ForOperation("get_user"); !slices.Equal(got, want) {
		t.Errorf("the pages are %+v, want %+v", got, want)
	}
	for _, id := range []string{"", "get", "get_users", "GET_USER", "list_users"} {
		if got := x.ForOperation(id); got != nil {
			t.Errorf("the pages for %q are %+v", id, got)
		}
	}
	if got := new(Index).ForOperation("get_user"); got != nil {
		t.Errorf("an Index without pages has %+v", got)
	}
}

// TestLinksToOperations has the forms of links that the docs have, and what looks like one.
func TestLinksToOperations(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		text string
		want bool
	}{
		"in parentheses": {"(see [it](" + reference + "op)).", true},
		"parentheses in the address": {
			"[it](https://api.permit.io/v2/redoc#tag/Policy-Guards-(EAP)/operation/op)", true,
		},
		"no link text": {"At " + reference + "op.", true},
		"another host": {
			"[it](https://pdp-statistics.api.permit.io/v2/redoc#tag/Messages/operation/op)", false,
		},
		"a host that begins alike": {
			"[it](https://api.permit.io.example.test/v2/redoc#tag/Users/operation/op)", false,
		},
		"another host right after": {
			"[a](https://api.permit.io/v2/redoc),[b](https://example.test/operation/op)", false,
		},
		"a longer id": {"[it](" + reference + "op_more)", false},
		"a page":      {"[it](/operation/op/)", false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			x := linking(t, map[string]string{"/page/": tt.text})
			if got := linked(x, "op"); (got != nil) != tt.want {
				t.Errorf("%q gives the pages %v", tt.text, got)
			}
		})
	}
}

// TestForOperationNamesThePart has a page of three parts. Its first link to an operation counts.
func TestForOperationNamesThePart(t *testing.T) {
	t.Parallel()
	link := func(id string) string { return "[It](" + reference + id + ")\n\n" }
	filler := strings.Repeat("A line.\n\n", maxPart*3/4/len("A line.\n\n"))
	x := linking(t, map[string]string{
		"/page/": link("get_user") + filler +
			"## Two\n\n" + link("create_user") + filler +
			"## Three\n\n" + link("create_user") + link("get_user") + link("delete_user") + filler,
	})
	for id, want := range map[string]int{"get_user": 1, "create_user": 2, "delete_user": 3} {
		got := x.ForOperation(id)
		if len(got) != 1 || got[0].Part != want {
			t.Errorf("the pages for %s are %+v, want one with part %d", id, got, want)
		}
	}
}

// TestForOperationPutsTheBestFirst has pages whose order is not that of their paths. The best one
// has what counts in its middle.
func TestForOperationPutsTheBestFirst(t *testing.T) {
	t.Parallel()
	const link = "\n\n[Reference](" + reference + "create_role)"
	x := linking(t, map[string]string{
		"/a/": "A demo." + link,
		"/b/": "A page.\n\n## Roles\n\nCreate a role, and what a role is." + link +
			"\n\n## More\n\nOther things.",
		"/c/":                          "One role." + link,
		"/d/":                          "Another demo." + link,
		"/sdk/python/role/create/":     "Create a role: create, role, create, role." + link,
		"/sdk/nodejs/role/CreateRole/": "Create a role." + link,
	})
	want := []string{"/b/", "/c/", "/a/"}
	if got := linked(x, "create_role"); !slices.Equal(got, want) {
		t.Errorf("the pages are %v, want %v", got, want)
	}
}

// TestForOperationPutsEqualPagesByPath has pages with two scores, and more of them than the twelve
// that a sort of Go leaves in their order by itself.
func TestForOperationPutsEqualPagesByPath(t *testing.T) {
	t.Parallel()
	texts := map[string]string{}
	for n := range 20 {
		text := "A demo."
		if n%3 == 2 {
			text = "One role."
		}
		texts[fmt.Sprintf("/%02d/", n)] = text + "\n\n[Reference](" + reference + "create_role)"
	}
	want := []string{"/02/", "/05/", "/08/"}
	if got := linked(linking(t, texts), "create_role"); !slices.Equal(got, want) {
		t.Errorf("the pages are %v, want %v", got, want)
	}
}

// TestForOperationNamesOneSDK has the pages of three SDKs, two of them on one topic.
func TestForOperationNamesOneSDK(t *testing.T) {
	t.Parallel()
	const link = "\n\n[Reference](" + reference + "create_role)"
	x := linking(t, map[string]string{
		"/guide/":                  "A demo." + link,
		"/sdk/go/role/get/":        "A demo." + link,
		"/sdk/nodejs/role/create/": "A demo, which shows many other things first." + link,
		"/sdk/python/role/create/": "Create a role." + link,
	})
	want := []string{"/guide/", "/sdk/python/role/create/", "/sdk/go/role/get/"}
	if got := linked(x, "create_role"); !slices.Equal(got, want) {
		t.Errorf("the pages are %v, want %v", got, want)
	}
}

// TestOperationsOfTheAPI checks the pages of every operation in the embedded docs. On 2026-12-29
// there were 88 with one, and no page was the only one of more than 19. So the floor lets a page be
// rewritten, and fails when the docs move to links that do not have the ids of operations. The part
// that a link names has the operation in it.
func TestOperationsOfTheAPI(t *testing.T) {
	t.Parallel()
	x := loaded(t)
	c, err := catalog.Default()
	if err != nil {
		t.Fatal(err)
	}
	with := 0
	for _, operation := range c.Operations() {
		links := x.ForOperation(operation.ID)
		if len(links) > 0 {
			with++
		}
		if len(links) > 3 {
			t.Errorf("%s has %d pages", operation.ID, len(links))
		}
		inPart := regexp.MustCompile(`/operation/` + operation.ID + `\b`)
		for _, link := range links {
			p, err := x.Read(link.Path, link.Part)
			if err != nil || p.Title != link.Title || !inPart.MatchString(p.Text) {
				t.Errorf("%s names %+v, which opens %q without a link to it, or gives %v",
					operation.ID, link, p.Title, err)
			}
		}
	}
	if with < 60 {
		t.Errorf("%d operations have a page, want at least 60. See whether the links of the docs"+
			" to the API reference have another form now. If not, lower the floor", with)
	}
}
