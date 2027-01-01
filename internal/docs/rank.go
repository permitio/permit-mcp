package docs

import (
	"cmp"
	"math"
	"slices"
	"strings"
)

const (
	// maxResults is how many pages a search returns.
	maxResults = 5

	// How much a word counts that is in the title of the page, in the headings above the passage or
	// in the path. A word in the text counts 1.
	inTitle, inSection, inPath = 5, 1, 2

	// The two constants of BM25: how soon more of the same word adds nothing, and how much a long
	// passage loses against a short one.
	k1, b = 1.2, 0.75
)

// ranking scores the passages of the pages for a query, with BM25.
type ranking struct {
	passages []passage
	// postings has the passages with a word, in their order.
	postings map[string][]posting
	// words is how many words a passage has on average.
	words float64
}

// posting says how much a word counts in a passage.
type posting struct{ passage, count int32 }

// rank builds the ranking of pages, whose order decides between equal scores.
func rank(pages []page) ranking {
	r := ranking{postings: map[string][]posting{}}
	total := 0
	var next int32
	for n, p := range pages {
		for _, piece := range passages(p) {
			r.add(next, p.title, inTitle)
			r.add(next, piece.section, inSection)
			r.add(next, p.path, inPath)
			piece.page, piece.words = n, r.add(next, piece.text, 1)
			r.passages = append(r.passages, piece)
			total += piece.words
			next++
		}
	}
	// When no passage has a word, none is longer than the others, and nothing is divided by zero.
	r.words = float64(max(total, 1)) / float64(len(r.passages))
	return r
}

// add adds count for each word of a text to the passage, which is the last one that has postings.
// It returns how many words the text has.
func (r *ranking) add(passage int32, text string, count int32) int {
	total := 0
	for word := range words(text) {
		total++
		list := r.postings[word]
		if last := len(list) - 1; last >= 0 && list[last].passage == passage {
			list[last].count += count
			continue
		}
		r.postings[word] = append(list, posting{passage, count})
	}
	return total
}

// scores returns the score of each passage. One without a word of the query has 0.
func (r *ranking) scores(query string) []float64 {
	scores := make([]float64, len(r.passages))
	seen := map[string]bool{}
	for word := range words(query) {
		if seen[word] {
			continue
		}
		seen[word] = true
		list := r.postings[word]
		all, with := float64(len(r.passages)), float64(len(list))
		rarity := math.Log(1 + (all-with+0.5)/(with+0.5))
		for _, p := range list {
			count := float64(p.count)
			length := float64(r.passages[p.passage].words) / r.words
			scores[p.passage] += rarity * count * (k1 + 1) / (count + k1*(1-b+b*length))
		}
	}
	return scores
}

// Search returns the pages that fit the query best, the best one first, and at most five. It
// returns none when no page has a word of the query. The best passage of a page decides its place.
// When that is a list of links to other pages, the result has the best one of the others. Without
// another one the page is no result, unless there would be none at all: then the results are such
// lists, as a link in them is the best answer that there is.
//
// Most topics have a page for each SDK, which would fill the results with copies of one answer. Of
// those pages only the best one is a result: usually the one of the SDK that the query names.
func (x *Index) Search(query string) []Result {
	scores := x.ranking.scores(query)
	// hit is a page with a word of the query. It has the best passage that is no list of links and
	// the best one that is, the first of equal ones, or -1 without one.
	type hit struct {
		page, passage, links int
		score                float64
	}
	var hits []hit
	for n, score := range scores {
		if score == 0 {
			continue
		}
		p := x.ranking.passages[n]
		if len(hits) == 0 || hits[len(hits)-1].page != p.page {
			hits = append(hits, hit{page: p.page, passage: -1, links: -1})
		}
		last := &hits[len(hits)-1]
		last.score = max(last.score, score)
		best := &last.passage
		if p.links {
			best = &last.links
		}
		if *best < 0 || score > scores[*best] {
			*best = n
		}
	}
	if !slices.ContainsFunc(hits, func(h hit) bool { return h.passage >= 0 }) {
		for n := range hits {
			hits[n].passage = hits[n].links
		}
	}
	// Of equal scores the lower path comes first, so that every replica gives the same answer.
	slices.SortFunc(hits, func(a, b hit) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.page, b.page))
	})
	var results []Result
	seen := map[string]bool{}
	for _, found := range hits {
		if len(results) == maxResults {
			break
		}
		if found.passage < 0 {
			continue
		}
		p := x.pages[found.page]
		if topic := sdkTopic(p.path); topic != "" {
			if seen[topic] {
				continue
			}
			seen[topic] = true
		}
		shown := x.ranking.passages[found.passage]
		results = append(results, Result{
			Title:   p.title,
			Section: shown.section,
			Path:    p.path,
			URL:     site + p.path,
			Passage: shown.text,
			Part:    partAt(cutParts(p.text, maxPart), shown.start),
		})
	}
	return results
}

// sdkTopic returns what a page of an SDK is about, and the same for the pages of other SDKs on it.
// Below the language one SDK has role/create, another one role/CreateRole or role/create-role, so
// it is each word of that once. The language does not count there either, as in quickstart-java. A
// page of no SDK, and the first page of one, have none. Pages that the SDKs keep in different
// folders, such as user/assign-role and role/assign-role, count as different topics.
func sdkTopic(path string) string {
	below, isSDK := strings.CutPrefix(path, "/sdk/")
	if !isSDK {
		return ""
	}
	sdk, below, _ := strings.Cut(below, "/")
	language := withoutEnding(sdk)
	var topic []string
	for name := range strings.FieldsFuncSeq(below, isBetweenWords) {
		parts := appendNames(nil, name)
		if len(parts) > 1 {
			parts = parts[1:] // The first one is the whole name.
		}
		for _, part := range parts {
			// The common words count here: a page on getting roles is not one on assigning them.
			word := withoutEnding(strings.ToLower(part))
			if word != language && !slices.Contains(topic, word) {
				topic = append(topic, word)
			}
		}
	}
	return strings.Join(topic, " ")
}
