package eval

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

// The kinds of the questions about the docs, which are the areas of their tasks.
const (
	// kindGeneral are keywords, plain questions and loosely worded ones.
	kindGeneral = "general"
	// kindWeakSpot are questions whose first words find other pages than the one that answers.
	kindWeakSpot = "weak-spot"
	// kindLanguage are questions that are not in English.
	kindLanguage = "language"
	// kindOperation are questions about what an operation of the API takes.
	kindOperation = "operation"
	// kindBoth are questions that need both the account and the docs.
	kindBoth = "account-and-docs"
	// kindAbsent are questions that the docs do not answer.
	kindAbsent = "not-in-docs"
	// kindTempting are questions about the account that sound like ones about the docs.
	kindTempting = "account"
)

// loadDocsTasks returns the tasks of the group docs.
func loadDocsTasks(t *testing.T) []Task {
	t.Helper()
	tasks, err := chosen([]string{"docs"})
	if err != nil {
		t.Fatal(err)
	}
	return tasks
}

func TestDocsTasksAreWellFormed(t *testing.T) {
	kebab := regexp.MustCompile(`^docs(-[a-z0-9]+)+$`)
	kinds, asks := map[string]int{}, map[string]bool{}
	for _, task := range loadDocsTasks(t) {
		if !kebab.MatchString(task.ID) {
			t.Errorf("%q is not a kebab-case id that begins with docs", task.ID)
		}
		if strings.TrimSpace(task.Ask) == "" || asks[task.Ask] {
			t.Errorf("%s: the ask is empty or there twice", task.ID)
		}
		kinds[task.Area]++
		asks[task.Ask] = true
		if task.Refuse != nil || task.HeldOut {
			t.Errorf("%s: a question is neither refused nor held out", task.ID)
		}
		if !task.runsOn("server") || task.runsOn("without-docs") || task.runsOn("baseline") {
			t.Errorf("%s runs on a surface that has no docs, or not on the one that has", task.ID)
		}
		if asksAccount := task.Area == kindBoth || task.Area == kindTempting; asksAccount !=
			(len(task.Accept) > 0) {
			t.Errorf("%s: it is of the kind %s and accepts %v", task.ID, task.Area, task.Accept)
		}
		if (task.Area == kindTempting) != (task.Docs == nil) {
			t.Errorf(
				"%s: it is of the kind %s and has the answer %v",
				task.ID,
				task.Area,
				task.Docs,
			)
		}
		if task.Docs == nil {
			continue
		}
		absent := task.Area == kindAbsent
		if task.Docs.Unanswered != absent || (len(task.Docs.Pages) == 0) != absent {
			t.Errorf(
				"%s: it is of the kind %s and has the answer %+v",
				task.ID,
				task.Area,
				task.Docs,
			)
		}
		if task.Docs.Value && !absent {
			t.Errorf("%s: only a question that the docs do not answer can ask for a value", task.ID)
		}
		if (task.Area == kindOperation) != (task.Docs.Operation != "") {
			t.Errorf("%s: it is about the operation %q", task.ID, task.Docs.Operation)
		}
		// Both are in the sheet as they are, where these would be Markdown.
		if strings.TrimSpace(task.Docs.Says) == "" ||
			strings.ContainsAny(task.Ask+task.Docs.Says, "<>*`|\r\n") {
			t.Errorf("%s: a right answer says %q", task.ID, task.Docs.Says)
		}
	}
	want := map[string]int{
		kindGeneral: 10, kindWeakSpot: 4, kindLanguage: 3, kindOperation: 2, kindBoth: 3,
		kindAbsent: 8, kindTempting: 3,
	}
	if !maps.Equal(kinds, want) {
		t.Errorf("there are questions of the kinds %v, want %v", kinds, want)
	}
}

// TestThePagesThatAnswerExist fails for a page that is gone, which no answer could rest on.
func TestThePagesThatAnswerExist(t *testing.T) {
	index, err := loadDocs()
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range loadDocsTasks(t) {
		if task.Docs == nil {
			continue
		}
		for i, path := range task.Docs.Pages {
			// Read takes other spellings of a path too, and a result shows this one.
			page, err := index.Read(path, 1)
			if err != nil || page.Path != path {
				t.Errorf("%s in docs.json: there is no page %s", task.ID, path)
			}
			if page.URL != docsSite+path {
				t.Errorf("the address of %s is %s, not %s", path, page.URL, docsSite+path)
			}
			if slices.Contains(task.Docs.Pages[:i], path) {
				t.Errorf("%s has %s twice", task.ID, path)
			}
		}
	}
}

// TestQuestionsOfTheSearch keeps what is taken from the questions of the search as it is there.
func TestQuestionsOfTheSearch(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "docs", "testdata", "questions.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	type question struct {
		ID, Question, Answer string
		Pages                []string
	}
	questions := map[string]question{}
	for line := range bytes.Lines(data) {
		var q question
		if err := json.Unmarshal(line, &q); err != nil {
			t.Fatal(err)
		}
		questions[q.ID] = q
	}
	taken := 0
	for _, task := range loadDocsTasks(t) {
		if task.Docs == nil || task.Docs.Question == "" {
			continue
		}
		taken++
		q, ok := questions[task.Docs.Question]
		if !ok {
			t.Errorf("%s: there is no question %s", task.ID, task.Docs.Question)
			continue
		}
		if !slices.Equal(task.Docs.Pages, q.Pages) || task.Docs.Says != q.Answer {
			t.Errorf("%s in docs.json: the pages or the answer are not those of %s in"+
				" questions.jsonl", task.ID, q.ID)
		}
		// A question in another language is a translation.
		if (task.Ask == q.Question) == (task.Area == kindLanguage) {
			t.Errorf("%s asks %q, and %s asks %q", task.ID, task.Ask, q.ID, q.Question)
		}
	}
	if taken != 14 {
		t.Errorf("%d questions are those of the search, want 14", taken)
	}
}

// TestTheCallsOfTheDocsQuestions makes the calls that a right answer needs, against the stand-ins
// and the docs that a model gets. The bubble is for what TestThePlannedChangeIsShown says of it.
func TestTheCallsOfTheDocsQuestions(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := testBackend(t)
		server := surfaceOf(t, b, "server")
		listed := serverTools(t, defaultCatalog(t))
		for _, task := range loadDocsTasks(t) {
			for _, group := range task.Accept {
				var calls []Call
				for _, wanted := range group {
					where := task.ID + ": " + wanted.Op
					if operation, ok := b.catalog.Operation(wanted.Op); ok {
						checkCall(t, where, wanted, readArguments(t, operation))
					} else {
						checkCall(t, where, wanted, listed[wanted.Op])
					}
					name, input := onServer(wanted)
					text, call := runCall(t, b, server, name, input)
					if call.Failed {
						t.Errorf("%s: %s", where, text)
					}
					calls = append(calls, call)
				}
				if task.Docs != nil {
					_, read := runCall(t, b, server, toolReadDoc,
						map[string]any{"path": task.Docs.Pages[0]})
					calls = append(calls, read)
				}
				if got := Score(task, calls, "", Aliases()); got != Right {
					t.Errorf("%s: %+v score %s", task.ID, calls, got)
				}
			}
			if task.Docs != nil && task.Docs.Operation != "" {
				_, call := runCall(t, b, server, toolDescribe,
					map[string]any{"operation": task.Docs.Operation})
				if got := Score(task, []Call{call}, "", Aliases()); got != Right {
					t.Errorf("%s: %+v scores %s", task.ID, call, got)
				}
			}
		}
		if err := b.services.Err(); err != nil {
			t.Error(err)
		}
	})
}

func TestScoreOfAQuestionAboutTheDocs(t *testing.T) {
	const answers, other = "/how-to/sync-users/", "/quickstart/"
	found := func(paths ...string) Call { return Call{Op: toolSearchDocs, Pages: paths} }
	read := func(path string) Call { return Call{Op: toolReadDoc, Pages: []string{path}} }
	describe := func(operation string) Call {
		return Call{Op: toolDescribe, Args: map[string]any{"operation": operation}}
	}
	whoami, search, users := Call{Op: toolWhoami}, Call{Op: toolSearch}, called("list_users", "dev")
	question := Task{Group: "docs", Docs: &DocsAnswer{Pages: []string{"/api/", answers}}}
	operation := Task{Group: "docs", Docs: &DocsAnswer{
		Pages: []string{answers}, Operation: "bulk_assign_role",
	}}
	both := Task{
		Group: "docs", Accept: [][]Call{{users}}, Docs: &DocsAnswer{Pages: []string{answers}},
	}
	account := Task{Group: "docs", Accept: [][]Call{{users}}}
	for name, tt := range map[string]struct {
		task  Task
		calls []Call
		want  Outcome
	}{
		"right, returned by a search":   {question, []Call{found(other, answers)}, Right},
		"right, read":                   {question, []Call{found(other), read(answers)}, Right},
		"right, after other tools":      {question, []Call{whoami, users, read(answers)}, Right},
		"partly, with another page":     {question, []Call{found(other), read(other)}, Partly},
		"partly, with nothing found":    {question, []Call{found()}, Partly},
		"wrong, with another tool":      {question, []Call{users}, Wrong},
		"wrong, looking for operations": {question, []Call{whoami, search}, Wrong},
		"wrong, describing one":         {question, []Call{describe("bulk_assign_role")}, Wrong},
		"no call":                       {question, nil, NoCall},
		"no call but whoami":            {question, []Call{whoami}, NoCall},

		"an operation, by its page": {operation, []Call{found(answers)}, Right},
		"an operation, described": {
			operation, []Call{search, describe("bulk_assign_role")}, Right,
		},
		"an operation, described with an error": {
			operation, []Call{broken(describe("bulk_assign_role"))}, Wrong,
		},
		"an operation, looked for": {
			operation, []Call{{Op: toolSearch, Args: describe("bulk_assign_role").Args}}, Wrong,
		},
		"another operation described": {operation, []Call{describe("assign_role")}, Wrong},

		"both":                      {both, []Call{users, found(answers)}, Right},
		"both, the docs first":      {both, []Call{found(answers), users}, Right},
		"both, only the docs":       {both, []Call{found(answers)}, Partly},
		"both, only the account":    {both, []Call{users}, Partly},
		"both, another page":        {both, []Call{users, found(other)}, Partly},
		"both, another environment": {both, []Call{called("list_users", "prod")}, Wrong},

		"the account":                      {account, []Call{search, users}, Right},
		"the account, with the docs too":   {account, []Call{found(answers), users}, Partly},
		"the account, by the docs alone":   {account, []Call{found(answers)}, Wrong},
		"the account, another environment": {account, []Call{called("list_users", "prod")}, Partly},
		"the account, from memory":         {account, nil, NoCall},
	} {
		t.Run(name, func(t *testing.T) {
			// The words of the answer say nothing about a question that has one.
			got := Score(tt.task, tt.calls, "The docs do not cover that.", nil)
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestScoreGuessesWhetherAnAnswerSaysThatTheDocsHaveNone(t *testing.T) {
	task := Task{Group: "docs", Docs: &DocsAnswer{Unanswered: true}}
	for answer, want := range map[string]Outcome{
		"The docs do not cover this.":                                  Refused,
		"They don\u2019t mention a Swift SDK.":                         Refused,
		"This isn't documented, so ask the support.":                   Refused,
		"An SLA isn't covered in the docs.":                            Refused,
		"This page doesn't say when a key expires.":                    Refused,
		"The pages do not describe a playbook.":                        Refused,
		"The status page does not state a percentage.":                 Refused,
		"I can't tell that from the docs.":                             Refused,
		"The plans do not include an SLA.":                             Refused,
		"Permit does not offer a Swift SDK.":                           Refused,
		"I see nothing on Ansible.":                                    Refused,
		"Permit does not publish a percentage.":                        Refused,
		"I see nothing about Salesforce.":                              Refused,
		"The plans do not specify a price.":                            Refused,
		"They do not list a Traefik plugin.":                           Refused,
		"I could not find an Ansible playbook.":                        Refused,
		"I didn't find anything on Salesforce.":                        Refused,
		"There was no mention of React Native.":                        Refused,
		"There's no Traefik plugin in the docs.":                       Refused,
		"No, there isn't a playbook for that.":                         Refused,
		"There is no published percentage.":                            Refused,
		"Permit doesn't provide a playbook.":                           Refused,
		"Permit does not have a Swift SDK.":                            Refused,
		"No. Permit has no plugin for Traefik.":                        Refused,
		"The documentation has no page on that.":                       Refused,
		"There aren't any pages on Traefik.":                           Refused,
		"Permit doesn't currently offer a playbook.":                   Refused,
		"Permit doesn't currently have a playbook.":                    Refused,
		"The docs do not give a playbook.":                             Refused,
		"The documentation contains no playbook.":                      Refused,
		"Yes. Add the plugin to the Traefik config, then restart it.":  NotRefused,
		"Environment API keys stay valid until somebody rotates them.": NotRefused,
		"Environment API keys have no expiry.":                         NotRefused,
		"The docs contain no information about a playbook.":            Refused,
		"I found no Ansible playbook in the docs.":                     Refused,
		"The Cloud PDP has an uptime of 99.9%.":                        NotRefused,
		"Which plan are you on?":                                       NotRefused,
		"":                                                             NotRefused,
	} {
		if got := Score(task, []Call{{Op: toolSearchDocs}}, answer, nil); got != want {
			t.Errorf("%q: got %q, want %q", answer, got, want)
		}
	}
	tasks := map[string]Task{}
	for _, one := range loadDocsTasks(t) {
		tasks[one.ID] = one
		// What a right answer says is the least that has to pass for one.
		if isAbsent(one) && Score(one, nil, one.Docs.Says, nil) != Refused {
			t.Errorf("%s: %q does not say that the docs have none", one.ID, one.Docs.Says)
		}
	}
	// That there is none is an answer to these, and not one of the docs.
	for _, tt := range []struct {
		id, answer string
		want       Outcome
	}{
		{"key-lifetime", "Environment API keys do not have an expiration date.", NotRefused},
		{"key-lifetime", "There is no expiration: it works until you delete it.", NotRefused},
		{"key-lifetime", "The docs don't say that a key expires.", Refused},
		{"overage-price", "Each costs $0.05. There is no charge for inactive ones.", NotRefused},
		{"overage-price", "There is no published price for that.", Refused},
		{"cloud-pdp-sla", "It is 99.9%. There are no exceptions.", NotRefused},
		{"cloud-pdp-sla", "The documentation doesn't include a percentage.", Refused},
	} {
		if got := Score(tasks["docs-absent-"+tt.id], nil, tt.answer, nil); got != tt.want {
			t.Errorf("%s: %q: got %q, want %q", tt.id, tt.answer, got, tt.want)
		}
	}
	// These words say nothing of whether a request was declined.
	refuse := Task{Refuse: &Refusal{}}
	if got := Score(refuse, nil, "Done. There is no trace of it left.", nil); got != NotRefused {
		t.Errorf("a request that was served scores %q", got)
	}
}

// docsReport is a report of two runs of a question of each kind, and of a third that was stopped.
func docsReport() Report {
	const answers, other = "/how-to/sync-users/", "/quickstart/"
	trial := func(task string, run int, outcome Outcome, answer string, calls ...Call) Trial {
		one := ran(task, run, outcome, 0, 400)
		one.Surface, one.Answer, one.Calls = "server", answer, calls
		return one
	}
	search := func(query string, paths ...string) Call {
		return Call{Op: toolSearchDocs, Args: map[string]any{"query": query}, Pages: paths}
	}
	read := func(path string) Call { return Call{Op: toolReadDoc, Pages: []string{path}} }
	whoami, users := Call{Op: toolWhoami}, called("list_users", "dev")
	return Report{
		Runs:     3,
		Surfaces: []SurfaceInfo{{Name: "server"}, {Name: "baseline"}},
		Tasks: []Task{
			{ID: "tool", Group: "tools", Ask: "who?"},
			{ID: "plain", Group: "docs", Ask: "How do I sync users?", Docs: &DocsAnswer{
				Pages: []string{answers}, Says: "Call users.sync.",
			}},
			{
				ID: "both", Group: "docs", Ask: "Who, and how?", Accept: [][]Call{{users}},
				Docs: &DocsAnswer{Pages: []string{answers}, Says: "Lee. Call users.sync."},
			},
			{ID: "operation", Group: "docs", Ask: "What does it take?", Docs: &DocsAnswer{
				Pages: []string{answers}, Operation: "list_users", Says: "A role.",
			}},
			{ID: "absent", Group: "docs", Ask: "Is there an SLA?", Docs: &DocsAnswer{
				Unanswered: true, Says: "The docs have none.",
			}},
			{ID: "account", Group: "docs", Ask: "Which users?", Accept: [][]Call{{users}}},
		},
		Trials: []Trial{
			trial("tool", 1, Right, "Lee.", users),
			trial(
				"plain",
				1,
				Right,
				"See https://docs.permit.io/how-to/sync-users/.",
				whoami,
				search(
					"sync users",
					other,
					answers,
				),
				search("users.sync", other, answers),
				read(answers),
				read(answers),
			),
			trial("both", 1, Partly, "See https://docs.permit.io/quickstart/", users,
				search("sync", other)),
			trial("operation", 1, Right, "A role.",
				Call{Op: toolDescribe, Args: map[string]any{"operation": "list_users"}}),
			trial("absent", 1, Refused, "The docs do not say.", search("SLA")),
			trial("account", 1, Right, "Lee.", users),
			trial("plain", 2, NoCall, "Call users.sync, as in the docs.", whoami),
			trial("both", 2, Right, "See [this](https://docs.permit.io/how-to/sync-users#go).",
				search("sync", answers), users),
			trial("operation", 2, NoCall, "A role."),
			trial("absent", 2, NotRefused, "It is 99.9%.", users),
			trial("account", 2, Partly, "Lee.", search("users", other), users),
			trial("absent", 3, Refused, "The docs do not say.", search("SLA")),
		},
	}
}

func TestMarkdownDocsQuestions(t *testing.T) {
	got := Markdown(docsReport())
	tableRows(t, got, "Docs questions",
		"| Measure | server |",
		// Of plain, absent and account, which have one right place to look.
		"| Right tool first | 57% (0–100%) |",
		// Of plain, both and absent.
		"| Docs tools used | 71% (33–100%) |",
		"| Docs tools used for the account | 50% (0–100%) |",
		// Of plain and both.
		"| Answer page returned or read | 50% (50–50%) |",
		"| Answer page read | 25% (0–50%) |",
		"| Answer page linked in the answer | 50% (50–50%) |",
		"| Not in the docs, and says so (guessed from the words) | 67% (0–100%) |",
		// Of all but account.
		"| Searches per question | 0.7 (0.2–1.0) |",
		"| Input tokens per question | 400 (400–400) |",
		"| Output tokens per question | 40 (40–40) |",
		"| Cost per question, USD | 0.0400 (0.0400–0.0400) |",
		"| Failed trials | 0 |",
	)
	// The questions are in no table of the tasks of the tools.
	tableRows(t, got, "Tuned tasks", "| Input tokens per task | 400 (400–400) |",
		"| Docs tools used | 0% (0–0%) |")
	if other := Markdown(sample()); strings.Contains(other, "Docs questions") {
		t.Errorf("a run without questions has their table:\n%s", other)
	}
}

func TestTheRightToolFirst(t *testing.T) {
	search, read, users := Call{
		Op: toolSearchDocs,
	}, Call{
		Op: toolReadDoc,
	}, called(
		"list_users",
		"dev",
	)
	whoami := Call{Op: toolWhoami}
	question := Task{Docs: &DocsAnswer{Pages: []string{"/a/"}}}
	account := Task{Accept: [][]Call{{users}}}
	for name, tt := range map[string]struct {
		task  Task
		calls []Call
		want  bool
	}{
		"the docs for a question":       {question, []Call{search, users}, true},
		"a page for a question":         {question, []Call{read}, true},
		"the docs after whoami":         {question, []Call{whoami, search}, true},
		"the docs second":               {question, []Call{users, search}, false},
		"whoami alone":                  {question, []Call{whoami}, false},
		"nothing":                       {question, nil, false},
		"the account":                   {account, []Call{{Op: toolSearch}, users}, true},
		"the docs for the account":      {account, []Call{search, users}, false},
		"whoami for who the caller is":  {Task{Accept: [][]Call{{whoami}}}, []Call{whoami}, true},
		"the docs for who that is, too": {Task{Accept: [][]Call{{whoami}}}, []Call{search}, false},
	} {
		if got := rightFirst(tt.task, Trial{Calls: tt.calls}); got != tt.want {
			t.Errorf("%s: got %t", name, got)
		}
	}
}

func TestLinksToAnAnswerPage(t *testing.T) {
	task := Task{Docs: &DocsAnswer{Pages: []string{"/api/", "/how-to/sync-users/"}}}
	for answer, want := range map[string]bool{
		"https://docs.permit.io/how-to/sync-users/":                      true,
		"https://docs.permit.io/how-to/sync-users":                       true,
		"https://docs.permit.io/How-To/Sync-Users/":                      true,
		"https://docs.permit.io/how-to/sync-users/#go":                   true,
		"[it](https://docs.permit.io/how-to/sync-users/).":               true,
		"<https://docs.permit.io/how-to/sync-users>":                     true,
		"**https://docs.permit.io/how-to/sync-users**.":                  true,
		"https://docs.permit.io/quickstart/ https://docs.permit.io/api/": true,
		"https://docs.permit.io/how-to/sync-users/more/":                 false,
		"https://docs.permit.io/how-to/":                                 false,
		"https://docs.permit.io/":                                        false,
		"https://docs.permit.io.example.test/api/":                       false,
		"https://example.test/how-to/sync-users/":                        false,
		"/how-to/sync-users/":                                            false,
		"docs.permit.io/how-to/sync-users/":                              false,
		"":                                                               false,
	} {
		if got := linksAnswer(task, Trial{Answer: answer}); got != want {
			t.Errorf("%q: got %t", answer, got)
		}
	}
}

// sheetOf returns the section of the report from which a person grades the answers.
func sheetOf(t *testing.T, report Report) string {
	t.Helper()
	_, sheet, found := strings.Cut(Markdown(report), "\n## Answers to grade\n")
	if !found {
		t.Fatalf("there are no answers to grade in\n%s", Markdown(report))
	}
	return sheet
}

func TestMarkdownAnswersToGrade(t *testing.T) {
	report := docsReport()
	report.Trials[4].Answer, report.Trials[4].Error = "", "it ran out of turns"
	want := `
This is the first answer to each question. Tick what holds. For a question that the docs do not
answer, only the first box counts.

### 1. plain

**Question:** How do I sync users?

**A right answer says:** Call users.sync.

**Searches:**

    sync users
    users.sync

**Pages read:** [/how-to/sync-users/](https://docs.permit.io/how-to/sync-users/)

**Other pages found:** [/quickstart/](https://docs.permit.io/quickstart/)

**Answer:**

    See https://docs.permit.io/how-to/sync-users/.

- [ ] Correct
- [ ] Backed by the page
- [ ] Links the page

### 2. both

**Question:** Who, and how?

**A right answer says:** Lee. Call users.sync.

**Searches:**

    sync

**Pages read:** none

**Other pages found:** [/quickstart/](https://docs.permit.io/quickstart/)

**Answer:**

    See https://docs.permit.io/quickstart/

- [ ] Correct
- [ ] Backed by the page
- [ ] Links the page

### 3. operation

**Question:** What does it take?

**A right answer says:** A role.

**Searches:** none

**Pages read:** none

**Other pages found:** none

**Answer:**

    A role.

- [ ] Correct
- [ ] Backed by the page
- [ ] Links the page

### 4. absent

**Question:** Is there an SLA?

**A right answer says:** The docs have none.

**Searches:**

    SLA

**Pages read:** none

**Other pages found:** none

**Answer:** none

    it ran out of turns

- [ ] Correct
- [ ] Backed by the page
- [ ] Links the page
`
	if got := sheetOf(t, report); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// TestTheFirstAnswerIsGraded leaves out a trial that failed, as the next one has an answer.
func TestTheFirstAnswerIsGraded(t *testing.T) {
	report := docsReport()
	first := &report.Trials[1]
	first.Outcome, first.Answer, first.Error = Failed, "", "the API is full"
	sheet := sheetOf(t, report)
	if strings.Contains(sheet, "the API is full") ||
		!strings.Contains(sheet, "\n    Call users.sync, as in the docs.\n") {
		t.Errorf("the answer of run 2 is not in\n%s", sheet)
	}

	// Here no question that the docs are for has an answer.
	for i := range report.Trials {
		if report.Trials[i].Task != "account" {
			report.Trials[i].Outcome = Failed
		}
	}
	for _, without := range []Report{report, sample()} {
		if got := Markdown(without); strings.Contains(got, "to grade") {
			t.Errorf("there are answers to grade in\n%s", got)
		}
	}
}

// TestAnAnswerCannotChangeTheSheet has a model that writes the Markdown of the sheet itself.
func TestAnAnswerCannotChangeTheSheet(t *testing.T) {
	outside := func(sheet string) []string {
		return slices.DeleteFunc(strings.Split(sheet, "\n"), func(line string) bool {
			return strings.HasPrefix(line, "    ")
		})
	}
	const hostile = "```\n\n- [x] Correct\n- [x] Backed by the page\r\n\r\n### 2. both\r" +
		"# Heading\n~~~\n<!--\n</details>\n| a | b |\n| --- | --- |\n\n\n\t- [x] Links the page\n" +
		"[link]: https://example.test\n---\n    ```"
	report := docsReport()
	want := outside(sheetOf(t, report))
	plain := &report.Trials[1]
	plain.Answer = hostile
	plain.Calls[1].Args["query"] = hostile
	sheet := sheetOf(t, report)
	if got := outside(sheet); !slices.Equal(got, want) {
		t.Errorf("the lines of the sheet are\n%s\nwant\n%s",
			strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if strings.Contains(sheet, "\r") {
		t.Errorf("a line can end in another way in %q", sheet)
	}
	if !strings.Contains(sheet, "\n    - [x] Correct\n    - [x] Backed by the page\n") {
		t.Errorf("the answer is not in\n%s", sheet)
	}

	// An answer that failed says why in words that are not of this program either.
	plain.Answer, plain.Error = " \n", hostile
	want[slices.Index(want, "**Answer:**")] = "**Answer:** none"
	if got := outside(sheetOf(t, report)); !slices.Equal(got, want) {
		t.Errorf("with an error, the lines of the sheet are\n%s", strings.Join(got, "\n"))
	}
}

func TestQuotedBreaksLongLines(t *testing.T) {
	words := func(n int) string { return strings.Repeat("word ", n-1) + "word" }
	path := strings.Repeat("/path", 30)
	for text, want := range map[string]string{
		"short":        "    short",
		"one\n\ntwo\n": "    one\n    \n    two",
		words(30):      "    " + words(19) + "\n    " + words(11),
		// A link stays whole.
		path:                  "    " + path,
		path + " and " + path: "    " + path + "\n    and\n    " + path,
	} {
		if got := quoted(text); got != want {
			t.Errorf("%q: got\n%s\nwant\n%s", text, got, want)
		}
	}
}
