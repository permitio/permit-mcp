package tools

import (
	"cmp"
	"context"
	"fmt"
	"math/bits"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

const (
	// maxResults is how many operations one search gives.
	maxResults = 20
	// maxQueryWords is how many different words of a query are looked for, which bounds the work.
	maxQueryWords = 20
)

// The points of a query word, by where it is found.
const (
	pointsID          = 3
	pointsDescription = 2
	pointsPath        = 1
)

// The notes of search_operations. They repeat nothing of the query.
const (
	noteMore = "%d operations match, and these are the best %d. Use more or other words to find" +
		" one that is not here."
	noteNoMatch = "No operation matches. Try other words, such as the name of what you want to" +
		" work with and what to do with it."
	noteNeverRun = "The operation that fits best is %s, which this server never runs. If there is" +
		" no other one for it, leave it to a person: search_docs may say how they do it."
)

type searchInput struct {
	Query string `json:"query" jsonschema:"A few words about what to do, such as list users"`
}

type searchOutput struct {
	Operations []searchResult `json:"operations"     jsonschema:"The operations that match, best first"`
	Note       string         `json:"note,omitempty" jsonschema:"How to find what is not here"`
}

type searchResult struct {
	ID          string `json:"id"          jsonschema:"What to give describe_operation"`
	Description string `json:"description"`
	Tier        string `json:"tier"        jsonschema:"How much harm the operation can do. The tool read runs those of the tier read"`
}

// searchOperations returns the tool that finds operations of the Permit API by words.
func searchOperations() definition[searchInput, searchOutput] {
	return definition[searchInput, searchOutput]{
		name:  "search_operations",
		title: "Search Permit API operations",
		description: "Finds operations of the Permit.io API by a few words, best first. Use it" +
			" first, to learn what there is. Then call describe_operation with the id of one, to" +
			" see its input schema and the tool to call for it. For how Permit works or how to" +
			" use an SDK, use search_docs.",
		scope: oauth.ScopeRead, operation: "catalog.search", tier: catalog.TierRead,
		idempotent: true,
		targets:    func(searchInput) []string { return nil },
		run:        runSearchOperations,
	}
}

// match is an operation that has at least one word of a query.
type match struct {
	operation catalog.Operation
	// words is how many words of the query it has, and points where it has them. Of equal ones,
	// those that read come first: later is 1 for one that needs a plan, and 2 when no tool runs it.
	words, points, later, idLength int
	// said tells that the question has every word of the id, also those that queryWords leaves out.
	said bool
	// fits has a bit for each word of the query, which is 1 when the operation has the word.
	fits uint
}

// compare is above 0 when m fits the query better than other: by how many of its words they have,
// and then by where they have them.
func (m match) compare(other match) int {
	return cmp.Or(cmp.Compare(m.words, other.words), cmp.Compare(m.points, other.points))
}

// covered are operations that are never run while the server has another way to what a question for
// them is about: an operation that it offers, or the tool whoami.
var covered = []string{
	"cancel_invite", "copy_environment", "get_api_key_scope", "get_elements_config",
	"invite_members_to_organization", "update_organization_member",
}

func runSearchOperations(_ context.Context, c *call, in searchInput) (searchOutput, error) {
	query := queryWords(in.Query)
	if len(query) == 0 {
		return searchOutput{}, inputError("Give a few words about what you want to do, such as" +
			" \"list users\".")
	}
	// A set, as nothing limits how long a query is.
	asked := map[string]bool{}
	for _, word := range words(in.Query) {
		asked[word] = true
	}
	// elsewhere are the ones in covered.
	var matches, elsewhere []match
	// never is the one that fits best, of those that are not exposed and that the question names
	// in full. An id that says more is about something else: "list who has access" is no request
	// to list access requests. One that is deprecated has a successor, from which a note about it
	// would lead away, as a note about those in covered would.
	var never match
	// known has a bit for each word of the query that an operation has. The others are names, such
	// as that of an organization, and say nothing of what fits.
	var known uint
	for _, operation := range c.registry.deps.Catalog.Operations() {
		found := matchOperation(operation, query)
		if found.words == 0 {
			continue
		}
		known |= found.fits
		found.said = !slices.ContainsFunc(words(operation.ID), func(word string) bool {
			return !asked[word] && !slices.ContainsFunc(query, func(start string) bool {
				return begins(word, start)
			})
		})
		if !operation.Exposed {
			if slices.Contains(covered, operation.ID) {
				elsewhere = append(elsewhere, found)
			} else if found.said && found.compare(never) > 0 && !operation.Deprecated {
				never = found
			}
			continue
		}
		switch c.registry.toolFor(operation) {
		case toolPlan:
			found.later = 1
		case "":
			found.later = 2
		}
		matches = append(matches, found)
	}
	var notes []string
	// One word is too little to say that nothing else will do. Nor is there a note when one that is
	// offered or covered fits as well, and either the question names it in full too, or the query
	// has a known word that is not in never: "delete an organization invite" is not about the
	// organization. A few words in a long description do not fit as well as an id.
	if never.words > 1 && !slices.ContainsFunc(slices.Concat(matches, elsewhere),
		func(other match) bool {
			return other.compare(never) >= 0 &&
				(other.said || never.words < bits.OnesCount(known))
		}) {
		notes = append(notes, fmt.Sprintf(noteNeverRun, never.operation.ID))
	}
	slices.SortFunc(matches, func(a, b match) int {
		return cmp.Or(b.compare(a), cmp.Compare(a.later, b.later),
			cmp.Compare(a.idLength, b.idLength), cmp.Compare(a.operation.ID, b.operation.ID))
	})
	out := searchOutput{Operations: []searchResult{}}
	switch {
	case len(matches) > maxResults:
		notes = append(notes, fmt.Sprintf(noteMore, len(matches), maxResults))
		matches = matches[:maxResults]
	case len(matches) == 0 && len(notes) == 0:
		notes = append(notes, noteNoMatch)
	}
	out.Note = strings.Join(notes, " ")
	for _, found := range matches {
		out.Operations = append(out.Operations, searchResult{
			ID: found.operation.ID, Description: found.operation.Description,
			Tier: string(found.operation.Tier),
		})
	}
	return out, nil
}

// words returns the words of a text in lower case. Anything but a letter or a digit ends one.
func words(text string) []string {
	return strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

// filler are the words of a question that say nothing of what it is about. Many descriptions have
// them too, and those operations would come before the ones that fit.
var filler = strings.Fields(`
	a about all an and any are as at be been by can could did do does each every find for from get
	give had has have how i in into is it its me my need no not of on or our please see should show
	tell than that the their them there these they this those to us want was we were what when where
	which who will with would you your
`)

// queryWords returns the words to look for: each once, and without the ending of a plural. Filler
// is left out, unless there is nothing else.
func queryWords(query string) []string {
	asked := words(query)
	telling := slices.DeleteFunc(slices.Clone(asked), func(word string) bool {
		return slices.Contains(filler, word)
	})
	if len(telling) > 0 {
		asked = telling
	}
	var found []string
	for _, word := range asked {
		// A short word such as "ids" or "ties" is left as it is, or loses its "s" only.
		length := utf8.RuneCountInString(word)
		if stem, ok := strings.CutSuffix(word, "ies"); ok && length > 5 {
			word = stem
		} else if length > 3 {
			word = strings.TrimSuffix(word, "s")
		}
		if !slices.Contains(found, word) {
			found = append(found, word)
		}
		if len(found) == maxQueryWords {
			break
		}
	}
	return found
}

// begins reports whether a word of an operation fits one of a query, which is the start of it. One
// or two letters have to be the whole word: "in" says nothing of an instance.
func begins(text, word string) bool {
	return text == word || len(word) > 2 && strings.HasPrefix(text, word)
}

// matchOperation says how well an operation fits the words of a query. A word counts where it is
// worth most, and only there.
func matchOperation(operation catalog.Operation, query []string) match {
	id := words(operation.ID)
	found := match{operation: operation, idLength: len(id)}
	description, path := words(operation.Description), words(operation.Path)
	for i, word := range query {
		starts := func(text string) bool { return begins(text, word) }
		var points int
		switch {
		case slices.ContainsFunc(id, starts):
			points = pointsID
		case slices.ContainsFunc(description, starts):
			points = pointsDescription
		case slices.ContainsFunc(path, starts):
			points = pointsPath
		default:
			continue
		}
		found.words++
		found.points += points
		found.fits |= 1 << i
	}
	return found
}
