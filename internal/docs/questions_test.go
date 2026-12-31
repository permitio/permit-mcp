package docs

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// A question is one line of testdata/questions.jsonl.
type question struct {
	ID string `json:"id"`
	// Question is what a person asks, and Query what an assistant searches for to answer it.
	Question string `json:"question"`
	Query    string `json:"query"`
	// Answer tells the person who labels the question again what the page has to say.
	Answer string `json:"answer"`
	// Pages are the labels: the paths of the pages that hold the answer.
	Pages []string `json:"pages"`
}

// firstResults is how many results an assistant is likely to read. A page that slips below them
// shows a search that got worse earlier than one that is no result any more.
const firstResults = 3

// floors are the least numbers of questions for which a labelled page has to be among all results
// of a search, and among the first ones.
type floors struct{ all, first int }

// parseQuestions reads a set of questions, one JSON object on each line.
func parseQuestions(data []byte) ([]question, error) {
	var questions []question
	line := 0
	for text := range bytes.Lines(data) {
		line++
		decoder := json.NewDecoder(bytes.NewReader(text))
		decoder.DisallowUnknownFields()
		var q question
		if err := decoder.Decode(&q); err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		// Decode leaves what comes after the question, which would be one that nobody misses.
		if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("line %d has more than one question", line)
		}
		if q.ID == "" {
			return nil, fmt.Errorf("line %d: the question has no id", line)
		}
		if slices.ContainsFunc(questions, func(other question) bool { return other.ID == q.ID }) {
			return nil, fmt.Errorf("%s is there twice", q.ID)
		}
		for _, field := range []string{q.Question, q.Query, q.Answer} {
			if strings.TrimSpace(field) == "" {
				return nil, fmt.Errorf("%s has no question, no query or no answer", q.ID)
			}
		}
		if len(q.Pages) == 0 {
			return nil, fmt.Errorf("%s has no page", q.ID)
		}
		for i, path := range q.Pages {
			if !strings.HasPrefix(path, "/") || !strings.HasSuffix(path, "/") {
				return nil, fmt.Errorf("%s: %q is not the path of a page", q.ID, path)
			}
			if slices.Contains(q.Pages[:i], path) {
				return nil, fmt.Errorf("%s has %s twice", q.ID, path)
			}
		}
		questions = append(questions, q)
	}
	if len(questions) == 0 {
		return nil, errors.New("there is no question")
	}
	return questions, nil
}

// judge asks a search every question twice, as written and with its query. The search returns the
// paths of the pages that it finds, the best first. The summary has the scores and each question
// without a labelled page among the first results. The faults are the labelled pages that are gone
// and the scores below their floors. A page that is there but lost its answer is no fault.
func judge(
	questions []question, exists func(path string) bool, search func(words string) []string,
	asWritten, withQuery floors,
) (summary string, faults []string) {
	for _, q := range questions {
		for _, path := range q.Pages {
			if !exists(path) {
				faults = append(faults, fmt.Sprintf("%s: the page %s is gone", q.ID, path))
			}
		}
	}
	var lines []string
	for _, way := range []struct {
		name  string
		words func(question) string
		least floors
	}{
		{"as written", func(q question) string { return q.Question }, asWritten},
		{"with the query", func(q question) string { return q.Query }, withQuery},
	} {
		var found floors
		var missed []string
		for _, q := range questions {
			results := search(way.words(q))
			results = results[:min(len(results), maxResults)]
			labelled := func(path string) bool { return slices.Contains(q.Pages, path) }
			place := slices.IndexFunc(results, labelled) + 1
			if place > 0 {
				found.all++
			}
			if place > 0 && place <= firstResults {
				found.first++
				continue
			}
			missed = append(missed, fmt.Sprintf("  %s %q: want %s, got %s", q.ID, way.words(q),
				strings.Join(q.Pages, " or "), cmp.Or(strings.Join(results, ", "), "nothing")))
		}
		score := fmt.Sprintf("%s: %d of %d questions, %d among the first %d results",
			way.name, found.all, len(questions), found.first, firstResults)
		lines = append(append(lines, score), missed...)
		if found.all < way.least.all {
			faults = append(faults, fmt.Sprintf(
				"%s, the search finds a page for %d questions, and the floor is %d",
				way.name, found.all, way.least.all))
		}
		if found.first < way.least.first {
			faults = append(faults, fmt.Sprintf(
				"%s, the first %d results have a page for %d questions, and the floor is %d",
				way.name, firstResults, found.first, way.least.first))
		}
	}
	return strings.Join(lines, "\n"), faults
}

// questionsFile has the questions that the search of the docs has to answer.
var questionsFile = filepath.Join("testdata", "questions.jsonl")

func TestSearchAnswersTheQuestions(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(questionsFile)
	if err != nil {
		t.Fatal(err)
	}
	questions, err := parseQuestions(data)
	if err != nil {
		t.Fatal(err)
	}
	index := loaded(t)
	// Read takes other spellings of a path too. A label has to be the one that a search returns.
	exists := func(path string) bool {
		page, err := index.Read(path, 1)
		return err == nil && page.Path == path
	}
	if exists(strings.ToUpper(questions[0].Pages[0])) {
		t.Error("another spelling of a path is a page")
	}
	search := func(words string) []string { return paths(index.Search(words)) }
	// The floors are two below the scores of the text of 2026-12-29, which are 72 and 64 as
	// written, and 83 and 79 with the query. Raise them when the scores go up or when there are
	// more questions.
	//
	// When a score is below its floor, go test -v on main shows what was missed before. For each
	// new miss, read the pages that came back. One that answers the question is a label that was
	// missing. When none does, the search or the text got worse, and a lower floor would hide it.
	summary, faults := judge(questions, exists, search,
		floors{all: 70, first: 62}, floors{all: 81, first: 77})
	t.Log(summary)
	for _, fault := range faults {
		t.Errorf("%s: %s", questionsFile, fault)
	}
}

const twoQuestions = `{"id":"a01","question":"q one","query":"one","answer":"1","pages":["/one/"]}
{"id":"a02","question":"q two","query":"two","answer":"2","pages":["/two/","/2/"]}
`

func TestParseQuestions(t *testing.T) {
	questions, err := parseQuestions([]byte(twoQuestions))
	if err != nil {
		t.Fatal(err)
	}
	want := question{
		ID: "a02", Question: "q two", Query: "two", Answer: "2", Pages: []string{"/two/", "/2/"},
	}
	if len(questions) != 2 || !slices.Equal(questions[1].Pages, want.Pages) ||
		questions[1].ID != want.ID || questions[1].Question != want.Question ||
		questions[1].Query != want.Query || questions[1].Answer != want.Answer {
		t.Errorf("got %+v, want the second to be %+v", questions, want)
	}
}

func TestParseQuestionsRefusesAFaultySet(t *testing.T) {
	for name, tt := range map[string]struct{ old, new, want string }{
		"two questions with one id": {`"a02"`, `"a01"`, "a01 is there twice"},
		"no id":                     {`"a02"`, `""`, "line 2"},
		"no question":               {`"q two"`, `" "`, "a02"},
		"no query":                  {`"two"`, `""`, "a02"},
		"no answer":                 {`"2"`, `""`, "a02"},
		"no page":                   {`["/two/","/2/"]`, `[]`, "a02"},
		"a page twice":              {`"/2/"`, `"/two/"`, "a02"},
		"no slash at the end":       {`"/2/"`, `"/2"`, `"/2"`},
		"no slash at the beginning": {`"/2/"`, `"2/"`, `"2/"`},
		"a field that is unknown":   {`"answer":"2"`, `"answer":"2","page":"/2/"`, "line 2"},
		"no JSON":                   {`{"id":"a02"`, `"id":"a02"`, "cannot unmarshal"},
		"two questions on one line": {"\n{", "{", "line 1"},
	} {
		t.Run(name, func(t *testing.T) {
			set := strings.Replace(twoQuestions, tt.old, tt.new, 1)
			_, err := parseQuestions([]byte(set))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got %v, want an error with %q", err, tt.want)
			}
		})
	}
	if _, err := parseQuestions(nil); err == nil {
		t.Error("a set without a question is no error")
	}
}

// everyPage says of each page that it exists.
func everyPage(string) bool { return true }

func TestJudgeCountsQuestionsWithALabelledPageAmongTheResults(t *testing.T) {
	asked := question{ID: "a01", Question: "how?", Query: "how to", Pages: []string{"/a/", "/b/"}}
	for name, tt := range map[string]struct {
		results []string
		found   floors
	}{
		"first":              {[]string{"/a/", "/x/"}, floors{1, 1}},
		"another label":      {[]string{"/x/", "/b/"}, floors{1, 1}},
		"third":              {[]string{"/1/", "/2/", "/a/"}, floors{1, 1}},
		"fourth":             {[]string{"/1/", "/2/", "/3/", "/a/"}, floors{1, 0}},
		"fifth":              {[]string{"/1/", "/2/", "/3/", "/4/", "/a/"}, floors{1, 0}},
		"sixth":              {[]string{"/1/", "/2/", "/3/", "/4/", "/5/", "/a/"}, floors{0, 0}},
		"not among them":     {[]string{"/x/", "/y/"}, floors{0, 0}},
		"a page below it":    {[]string{"/a/more/"}, floors{0, 0}},
		"no result at all":   {nil, floors{0, 0}},
		"both labels at one": {[]string{"/a/", "/b/"}, floors{1, 1}},
	} {
		t.Run(name, func(t *testing.T) {
			search := func(string) []string { return tt.results }
			_, faults := judge([]question{asked}, everyPage, search, tt.found, tt.found)
			if len(faults) != 0 {
				t.Errorf("at the floors %+v it has the faults %q", tt.found, faults)
			}
			above := floors{tt.found.all + 1, tt.found.first + 1}
			_, faults = judge([]question{asked}, everyPage, search, above, above)
			if len(faults) != 4 {
				t.Errorf("one below the floors %+v it has the faults %q, want four", above, faults)
			}
		})
	}
}

func TestJudgeScoresTheQuestionAndTheQueryApart(t *testing.T) {
	questions, err := parseQuestions([]byte(twoQuestions))
	if err != nil {
		t.Fatal(err)
	}
	answers := map[string][]string{
		"q one": {"/one/"}, "one": {"/one/"}, "two": {"/w/", "/x/", "/y/", "/2/"},
	}
	search := func(words string) []string { return answers[words] }
	for name, tt := range map[string]struct {
		asWritten, withQuery floors
		want                 []string
	}{
		"all at their floors":    {floors{1, 1}, floors{2, 1}, nil},
		"as written, all":        {floors{2, 1}, floors{2, 1}, []string{"written, the search"}},
		"as written, first ones": {floors{1, 2}, floors{2, 1}, []string{"written, the first 3"}},
		"the query, all":         {floors{1, 1}, floors{3, 1}, []string{"query, the search"}},
		"the query, first ones":  {floors{1, 1}, floors{2, 2}, []string{"query, the first 3"}},
		"far above all of them":  {floors{}, floors{}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			_, faults := judge(questions, everyPage, search, tt.asWritten, tt.withQuery)
			if !slices.EqualFunc(faults, tt.want, strings.Contains) {
				t.Errorf("got %q, want faults about %q", faults, tt.want)
			}
		})
	}
}

func TestJudgeShowsWhatWasMissedAndWhatCameBack(t *testing.T) {
	questions, err := parseQuestions([]byte(twoQuestions))
	if err != nil {
		t.Fatal(err)
	}
	answers := map[string][]string{
		"q one": {"/w/", "/x/", "/y/", "/one/"}, "q two": {"/x/", "/y/"}, "two": {"/2/"},
	}
	search := func(words string) []string { return answers[words] }
	summary, _ := judge(questions, everyPage, search, floors{}, floors{})
	want := `as written: 1 of 2 questions, 0 among the first 3 results
  a01 "q one": want /one/, got /w/, /x/, /y/, /one/
  a02 "q two": want /two/ or /2/, got /x/, /y/
with the query: 1 of 2 questions, 1 among the first 3 results
  a01 "one": want /one/, got nothing`
	if summary != want {
		t.Errorf("got\n%s\nwant\n%s", summary, want)
	}
}

func TestJudgeNamesALabelledPageThatIsGone(t *testing.T) {
	questions, err := parseQuestions([]byte(twoQuestions))
	if err != nil {
		t.Fatal(err)
	}
	exists := func(path string) bool { return path != "/2/" }
	// The other page still answers the question, so no score shows that one is gone.
	search := func(string) []string { return []string{"/one/", "/two/"} }
	_, faults := judge(questions, exists, search, floors{2, 2}, floors{2, 2})
	if len(faults) != 1 || !strings.Contains(faults[0], "a02") ||
		!strings.Contains(faults[0], "/2/") {
		t.Errorf("got %q, want one fault that names a02 and /2/", faults)
	}
}

// ranked returns a search over pages, which has the text of each by its path. It sorts by how many
// words of the query a page has, the most first, or the fewest when reverse is set.
func ranked(pages map[string]string, reverse bool) func(words string) []string {
	return func(words string) []string {
		shared := func(path string) int {
			n := 0
			for word := range strings.FieldsSeq(words) {
				if slices.Contains(strings.Fields(pages[path]), word) {
					n++
				}
			}
			return n
		}
		return slices.SortedFunc(maps.Keys(pages), func(a, b string) int {
			order := cmp.Or(shared(b)-shared(a), strings.Compare(a, b))
			if reverse {
				return -order
			}
			return order
		})
	}
}

func TestJudgeFaultsARankingTheWrongWayRound(t *testing.T) {
	pages := map[string]string{
		"/bulk/": "check many permissions at once", "/helm/": "install the chart",
		"/kong/": "connect a gateway", "/okta/": "provision users with scim",
		"/pdp/": "run the decision point", "/rebac/": "derive roles from relationships",
		"/sync/": "sync users at sign-in", "/tenant/": "isolate each customer",
	}
	var questions []question
	for path, text := range pages {
		questions = append(questions, question{
			ID: path, Question: text, Query: text, Answer: text, Pages: []string{path},
		})
	}
	least := floors{len(pages) - 2, len(pages) - 2}
	summary, faults := judge(questions, everyPage, ranked(pages, false), least, least)
	if len(faults) != 0 {
		t.Errorf("the right way round has the faults %q\n%s", faults, summary)
	}
	summary, faults = judge(questions, everyPage, ranked(pages, true), least, least)
	if len(faults) != 4 {
		t.Errorf("the wrong way round has the faults %q, want four\n%s", faults, summary)
	}
}
