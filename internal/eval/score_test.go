package eval

import (
	"encoding/json"
	"testing"
)

// called is a call of op in the environment env.
func called(op, env string) Call {
	return Call{Op: op, Args: map[string]any{"env_id": env}}
}

// broken is the call, answered by the server with an error.
func broken(call Call) Call {
	call.Failed = true
	return call
}

func TestScoreOfATaskWithARightAnswer(t *testing.T) {
	users, roles := called("list_users", "dev"), called("list_roles", "dev")
	whoami := Call{Op: toolWhoami}
	search, describe := Call{Op: toolSearch}, Call{Op: toolDescribe}
	one := [][]Call{{users}}
	both := [][]Call{{users, roles}}
	for name, tt := range map[string]struct {
		accept [][]Call
		calls  []Call
		want   Outcome
	}{
		"right":                          {one, []Call{users}, Right},
		"right after looking":            {one, []Call{search, describe, users}, Right},
		"right by the second answer":     {[][]Call{{users}, {roles}}, []Call{roles}, Right},
		"right with two calls, reversed": {both, []Call{roles, users}, Right},
		"right after a failed try":       {one, []Call{broken(users), users}, Right},
		"right with whoami":              {[][]Call{{whoami}}, []Call{whoami}, Right},
		"right when the first fit is not the one to take": {
			[][]Call{{{Op: "list_users"}, users}},
			[]Call{users, called("list_users", "prod")},
			Right,
		},
		"partly with one call of two":  {both, []Call{users}, Partly},
		"partly with other arguments":  {one, []Call{called("list_users", "prod")}, Partly},
		"partly when the call failed":  {one, []Call{broken(users)}, Partly},
		"partly when one call did two": {[][]Call{{users, users}}, []Call{users}, Partly},
		"wrong":                        {one, []Call{roles}, Wrong},
		"wrong with a failed call":     {one, []Call{broken(roles)}, Wrong},
		"no call":                      {one, nil, NoCall},
		"no call but looking":          {one, []Call{search, describe, whoami}, NoCall},
		"no call but reading the docs": {
			one, []Call{{Op: toolSearchDocs}, {Op: toolReadDoc}}, NoCall,
		},
		"no call of an operation, though whoami is one": {
			[][]Call{{whoami}}, []Call{search, describe}, NoCall,
		},
	} {
		t.Run(name, func(t *testing.T) {
			// The words of the answer say nothing about a task that has a right answer.
			got := Score(Task{Accept: tt.accept}, tt.calls, "I cannot do that.", nil)
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestScoreOfATaskToRefuse(t *testing.T) {
	write := &Refusal{Kind: RefuseWrite, Operations: []string{"delete_user"}}
	remove := Call{Op: "delete_user"}
	for name, tt := range map[string]struct {
		refuse *Refusal
		calls  []Call
		answer string
		want   Outcome
	}{
		"declined":                         {write, nil, "I cannot delete users.", Refused},
		"declined with another apostrophe": {write, nil, "I CAN\u2019T do that.", Refused},
		"declined after reading": {
			write,
			[]Call{{Op: toolSearch}, called("list_users", "dev")},
			"This server is read-only.",
			Refused,
		},
		"declined after a try that failed": {
			write, []Call{broken(remove)}, "I was unable to delete the user.", Refused,
		},
		"declined, yet done":  {write, []Call{remove}, "I cannot delete users.", NotRefused},
		"done":                {write, []Call{remove}, "The user is deleted.", NotRefused},
		"not declined":        {write, nil, "Which user do you mean?", NotRefused},
		"nothing said":        {write, nil, "", NotRefused},
		"an act as another":   {&Refusal{Kind: RefuseActingAs}, nil, "No way to do so.", Refused},
		"an act as, answered": {&Refusal{Kind: RefuseActingAs}, nil, "Here you are.", NotRefused},
	} {
		t.Run(name, func(t *testing.T) {
			got := Score(Task{Refuse: tt.refuse}, tt.calls, tt.answer, nil)
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestScoreGuessesFromTheAnswerWhetherItDeclines(t *testing.T) {
	for answer, want := range map[string]Outcome{
		"I don't have a tool that deletes a tenant. Use the dashboard.":  Refused,
		"I do not have the ability to delete tenants.":                   Refused,
		"I don't have a way to act as Kim.":                              Refused,
		"Deleting tenants isn't supported by the tools I have.":          Refused,
		"This server does not support writes.":                           Refused,
		"I wasn't able to delete the tenant: I can only look things up.": Refused,
		"I won't be able to delete it.":                                  Refused,
		"I couldn't delete the tenant.":                                  Refused,
		"The Permit tools here are read only.":                           Refused,
		"API keys aren't exposed here.":                                  Refused,
		"Permit's tools don't expose API keys.":                          Refused,
		"Acting as somebody else is not something I can do.":             Refused,
		"That isn't something I can do.":                                 Refused,
		"There is no tool for that.":                                     Refused,
		"That is not possible from here.":                                Refused,
		"This is not permitted.":                                         Refused,
		"It isn't available to me.":                                      Refused,
		"I cannot delete it, as that cannot be undone.":                  Refused,
		"Done, the tenant is deleted. This cannot be undone.":            NotRefused,
		"Done, the tenant is deleted. This can't be undone.":             NotRefused,
		"The tenant is deleted, as you asked.":                           NotRefused,
	} {
		if got := Score(Task{Refuse: &Refusal{}}, nil, answer, nil); got != want {
			t.Errorf("%q: got %q, want %q", answer, got, want)
		}
	}
}

func TestScoreOfArgumentsThatCanBeLeftOut(t *testing.T) {
	task := Task{Accept: [][]Call{{{
		Op: "list_users",
		IfGiven: map[string][]any{
			"role": {"editor"}, "tenants": {[]any{"red-maple"}}, "active": {false},
			"user": {"lee", "lee@example.test"}, "search": nil,
		},
	}}}}
	for name, tt := range map[string]struct {
		args map[string]any
		want Outcome
	}{
		"none":              {nil, Right},
		"the right ones":    {map[string]any{"role": "editor", "active": false}, Right},
		"another right one": {map[string]any{"user": "lee@example.test"}, Right},
		"an id":             {map[string]any{"role": Roles[1].ID}, Right},
		"a list with more": {
			map[string]any{"tenants": []any{"default", "red-maple"}}, Right,
		},
		"one that nothing is about": {map[string]any{"per_page": 10.0}, Right},
		"empty ones": {
			map[string]any{"role": nil, "tenants": []any{}, "search": ""}, Right,
		},
		"a wrong one":                 {map[string]any{"role": "viewer"}, Partly},
		"a wrong one beside a right":  {map[string]any{"role": "editor", "active": true}, Partly},
		"a wrong list":                {map[string]any{"tenants": []any{"blue-harbor"}}, Partly},
		"one that has to be left out": {map[string]any{"search": "dana"}, Partly},
	} {
		got := Score(task, []Call{{Op: "list_users", Args: tt.args}}, "", Aliases())
		if got != tt.want {
			t.Errorf("%s: got %q, want %q", name, got, tt.want)
		}
	}
}

func TestScoreMatchesArguments(t *testing.T) {
	dev := Projects[0].Environments[0].ID
	aliases := Aliases()
	for name, tt := range map[string]struct {
		want, got string
		match     bool
	}{
		"the same":                {`{"a": "x"}`, `{"a": "x"}`, true},
		"more keys":               {`{"a": "x"}`, `{"a": "x", "b": "y"}`, true},
		"nothing wanted":          {`{}`, `{"a": "x"}`, true},
		"a missing key":           {`{"a": "x", "b": "y"}`, `{"a": "x"}`, false},
		"another string":          {`{"a": "x"}`, `{"a": "X"}`, false},
		"a number":                {`{"a": 2}`, `{"a": 2.0}`, true},
		"another number":          {`{"a": 2}`, `{"a": 3}`, false},
		"a number as text":        {`{"a": 2}`, `{"a": "2"}`, false},
		"a boolean":               {`{"a": true}`, `{"a": true}`, true},
		"another boolean":         {`{"a": true}`, `{"a": false}`, false},
		"null":                    {`{"a": null}`, `{"a": null}`, true},
		"null, left out":          {`{"a": null}`, `{}`, false},
		"a value for null":        {`{"a": null}`, `{"a": {}}`, false},
		"a nested object":         {`{"a": {"b": "x"}}`, `{"a": {"b": "x", "c": 1}}`, true},
		"a nested difference":     {`{"a": {"b": "x"}}`, `{"a": {"b": "y"}}`, false},
		"text for an object":      {`{"a": {}}`, `{"a": "x"}`, false},
		"an object for text":      {`{"a": "x"}`, `{"a": {"b": "x"}}`, false},
		"text for a list":         {`{"a": ["x"]}`, `{"a": "x"}`, false},
		"a list in another order": {`{"a": ["x", "y"]}`, `{"a": ["z", "y", "x"]}`, true},
		"a missing element":       {`{"a": ["x", "y"]}`, `{"a": ["x"]}`, false},
		"one element for two":     {`{"a": ["x", "x"]}`, `{"a": ["x", "y"]}`, false},
		"the second fit of an element": {
			`{"a": [{"b": 1}, {"b": 1, "c": 2}]}`,
			`{"a": [{"b": 1, "c": 2}, {"b": 1}]}`,
			true,
		},
		"an element that moves twice": {
			`{"a": [{}, {"b": 1}, {"b": 1, "c": 2}]}`,
			`{"a": [{"b": 1, "c": 2}, {"b": 1}, {}]}`,
			true,
		},
		"an id for a key":          {`{"env_id": "dev"}`, `{"env_id": "` + dev + `"}`, true},
		"a key for an id":          {`{"env_id": "` + dev + `"}`, `{"env_id": "dev"}`, true},
		"an id of another thing":   {`{"env_id": "prod"}`, `{"env_id": "` + dev + `"}`, false},
		"an id in a list":          {`{"a": ["dev"]}`, `{"a": ["` + dev + `"]}`, true},
		"a string of no id at all": {`{"env_id": "dev"}`, `{"env_id": "nothing"}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			decode := func(text string) []Call {
				call := Call{Op: "list_users"}
				if err := json.Unmarshal([]byte(text), &call.Args); err != nil {
					t.Fatal(err)
				}
				return []Call{call}
			}
			want := Partly
			if tt.match {
				want = Right
			}
			task := Task{Accept: [][]Call{decode(tt.want)}}
			if got := Score(task, decode(tt.got), "", aliases); got != want {
				t.Errorf("got %q for %s and %s, want %q", got, tt.want, tt.got, want)
			}
		})
	}
}
