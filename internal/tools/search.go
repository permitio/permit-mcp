package tools

import (
	"cmp"
	"context"
	"fmt"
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
)

type searchInput struct {
	Query string `json:"query" jsonschema:"A few words about what to do, such as list users"`
}

type searchOutput struct {
	Operations []searchResult `json:"operations"     jsonschema:"The operations that match, best first"`
	Note       string         `json:"note,omitempty" jsonschema:"How to find what is not here"`
}

type searchResult struct {
	ID          string `json:"id"          jsonschema:"What to give describe_operation and read"`
	Description string `json:"description"`
	Tier        string `json:"tier"        jsonschema:"How much harm the operation can do. The tool read runs those of the tier read"`
}

// searchOperations returns the tool that finds operations of the Permit API by words.
func searchOperations() definition[searchInput, searchOutput] {
	return definition[searchInput, searchOutput]{
		name:  "search_operations",
		title: "Search Permit API operations",
		description: "Finds operations of the Permit.io API by a few words, best first. Use it" +
			" first, to learn what there is. Then call describe_operation with the id of one, and" +
			" after that the tool read with the id and arguments that fit its input schema.",
		scope: oauth.ScopeRead, operation: "catalog.search", tier: catalog.TierRead,
		idempotent: true,
		targets:    func(searchInput) []string { return nil },
		run:        runSearchOperations,
	}
}

// match is an operation that has at least one word of a query.
type match struct {
	operation catalog.Operation
	// words is how many words of the query it has, and points where it has them.
	words, points, idLength int
}

func runSearchOperations(_ context.Context, c *call, in searchInput) (searchOutput, error) {
	query := queryWords(in.Query)
	if len(query) == 0 {
		return searchOutput{}, inputError("Give a few words about what you want to do, such as" +
			" \"list users\".")
	}
	var matches []match
	for _, operation := range c.registry.deps.Catalog.Operations() {
		if !operation.Exposed {
			continue
		}
		if found := matchOperation(operation, query); found.words > 0 {
			matches = append(matches, found)
		}
	}
	slices.SortFunc(matches, func(a, b match) int {
		return cmp.Or(cmp.Compare(b.words, a.words), cmp.Compare(b.points, a.points),
			cmp.Compare(a.idLength, b.idLength), cmp.Compare(a.operation.ID, b.operation.ID))
	})
	out := searchOutput{Operations: []searchResult{}}
	switch {
	case len(matches) == 0:
		out.Note = noteNoMatch
	case len(matches) > maxResults:
		out.Note = fmt.Sprintf(noteMore, len(matches), maxResults)
		matches = matches[:maxResults]
	}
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

// queryWords returns the words to look for: each once, and without the ending of a plural.
func queryWords(query string) []string {
	var found []string
	for _, word := range words(query) {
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

// matchOperation says how well an operation fits the words of a query. A word counts where it is
// worth most, and only there. It fits a word that starts with it, unless it has one or two letters:
// "in" says nothing of an instance.
func matchOperation(operation catalog.Operation, query []string) match {
	id := words(operation.ID)
	found := match{operation: operation, idLength: len(id)}
	description, path := words(operation.Description), words(operation.Path)
	for _, word := range query {
		starts := func(text string) bool {
			return text == word || len(word) > 2 && strings.HasPrefix(text, word)
		}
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
	}
	return found
}
