package tools

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/change"
)

// applied plans an operation and applies it. now is what Permit has before the write, and then what
// it has after it. The clock is a fake one, so neither runs out of time on a slow machine.
func applied(t *testing.T, operation, arguments string, now, then planned) (out applyOutput) {
	t.Helper()
	p := &permit{now: now, then: then}
	b, _ := applyBench(t, p)
	synctest.Test(t, func(t *testing.T) {
		b.t = t
		b.through(subjects{}, inProcess{p})
		out = b.apply(b.plan(operation, arguments), arguments)
		if got := b.lastRecord()["outcome"]; got != string(audit.OK) {
			t.Errorf("it is recorded as %v", got)
		}
	})
	if _, written := p.sent(); len(written) != 1 {
		t.Errorf("it wrote %q", written)
	}
	if out.Operation != operation || out.OrganizationID != orgA || out.Changes == nil {
		t.Errorf("the result is %+v", out)
	}
	return out
}

// with returns an object, as JSON, with other values for some of its fields.
func with(t *testing.T, object string, fields map[string]string) string {
	t.Helper()
	var value map[string]json.RawMessage
	if err := json.Unmarshal([]byte(object), &value); err != nil {
		t.Fatal(err)
	}
	for name, field := range fields {
		value[name] = json.RawMessage(field)
	}
	text, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// paths returns the paths of changes.
func paths(changes []change.Difference) []string {
	found := []string{}
	for _, difference := range changes {
		found = append(found, difference.Path)
	}
	return found
}

// TestApplyConfirms has updates that Permit makes as they were planned. It shows some of what was
// sent in another form, which must not look like something else.
func TestApplyConfirms(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		// before and then are fields of the role before the write and after it, and body is the
		// write.
		before, then map[string]string
		body         string
		changes      []string
	}{
		"a text": {
			nil, map[string]string{"name": `"Writer"`}, `{"name": "Writer"}`, []string{"name"},
		},
		"a null that clears": {
			map[string]string{"description": `"Writes"`},
			map[string]string{"description": `null`},
			`{"description": null}`,
			[]string{"description"},
		},
		"a null that keeps": {
			nil,
			map[string]string{"name": `"Writer"`},
			`{"name": "Writer", "permissions": null, "extends": null}`,
			[]string{"name"},
		},
		"lists of texts in another order": {
			nil,
			map[string]string{
				"permissions": `["doc:share", "doc:edit", "doc:own"]`, "extends": `[]`,
			},
			`{"permissions": ["doc:own", "doc:share", "doc:edit", "doc:own"], "extends": []}`,
			[]string{"extends", "permissions"},
		},
		"a setting that is left out, which is then false": {
			map[string]string{"granted_to": `{"when": {"no_direct_roles_on_object": true}}`},
			map[string]string{"granted_to": `{"when": {"no_direct_roles_on_object": false}}`},
			`{"granted_to": {"when": {}}}`,
			[]string{"granted_to.when.no_direct_roles_on_object"},
		},
		"an object that is merged, with a list in another order and what Permit adds": {
			map[string]string{"granted_to": `{"when": {"no_direct_roles_on_object": true},
				"users_with_role": []}`},
			map[string]string{"granted_to": `{"when": {"no_direct_roles_on_object": true},
				"users_with_role": [
					{"role": "b", "on_resource": "doc", "linked_by_relation": "parent",
						"when": {"no_direct_roles_on_object": false}},
					{"role": "a", "on_resource": "doc", "linked_by_relation": "parent",
						"when": {"no_direct_roles_on_object": false}}]}`},
			`{"granted_to": {"users_with_role": [
				{"role": "a", "on_resource": "doc", "linked_by_relation": "parent"},
				{"role": "b", "on_resource": "doc", "linked_by_relation": "parent"}]}}`,
			[]string{"granted_to.users_with_role"},
		},
		"data": {
			map[string]string{"attributes": `{"gone": 1, "of": "text", "stays": 1}`},
			map[string]string{"attributes": `{"stays": 1, "none": null, "of": {"a": [1, 2]},
				"list": [{"a": 1}, "b"], "a.b": {"\"c\"": 0.1},
				"` + "`d`e" + `": 1.5E1, "empty": {},
				"big": 9007199254740993}`},
			`{"attributes": {"stays": 1, "none": null, "of": {"a": [1, 2]},
				"list": [{"a": 1}, "b"], "a.b": {"\"c\"": 0.10},
				"` + "`d`e" + `": 15.0, "empty": {},
				"big": 9007199254740993}}`,
			[]string{
				"attributes.`d`e", `attributes."a.b"."\"c\""`, "attributes.big", "attributes.empty",
				"attributes.gone", "attributes.list", "attributes.none", "attributes.of",
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			before := with(t, aRole, tt.before)
			out := applied(t, "update_role", `{"role_id": "editor", "body": `+tt.body+`}`,
				roleAnswers(before), roleAnswers(with(t, before, tt.then)))
			if out.NotConfirmed != nil || out.NotCompared != nil || out.Note != noteLater {
				t.Errorf("the result is %+v", out)
			}
			if got := paths(out.Changes); !slices.Equal(got, tt.changes) {
				t.Errorf("the changes are at %q, want %q", got, tt.changes)
			}
		})
	}
}

// TestApplyShowsWhatChanged has the values of a change as Permit has them now.
func TestApplyShowsWhatChanged(t *testing.T) {
	t.Parallel()
	out := applied(t, "update_role", `{"role_id": "editor", "body": {"name": "Writer",
		"permissions": ["doc:read", "doc:share"], "attributes": {"level": 9007199254740995}}}`,
		roleAnswers(aRole), roleAnswers(with(t, aRole, map[string]string{
			"name": `"Writer"`, "permissions": `["doc:read", "doc:share"]`,
			"attributes": `{"level": 9007199254740995}`,
		})))
	want := []change.Difference{
		{
			Path: "attributes.level", Before: json.Number("9007199254740993"),
			After: json.Number("9007199254740995"),
		},
		{Path: "name", Before: "Editor", After: "Writer"},
		{Path: "permissions", Added: []any{"doc:share"}, Removed: []any{"doc:edit"}},
	}
	if !reflect.DeepEqual(out.Changes, want) {
		t.Errorf("the changes are %+v, want %+v", out.Changes, want)
	}
}

// TestApplyDoesNotConfirm has Permit show something else after the write than what was planned.
// The write was made, so that is no error.
func TestApplyDoesNotConfirm(t *testing.T) {
	t.Parallel()
	const (
		add    = `{"role_id": "editor", "body": {"permissions": ["doc:share", "doc:own"]}}`
		create = `{"body": {"key": "auditor", "name": "Auditor", "permissions": ["doc:read"]}}`
		remove = `{"role_id": "editor"}`
		level  = `{"role_id": "editor", "body": {"name": "Writer",
			"attributes": {"level": 9007199254740992}}}`
		order = `{"role_id": "editor", "body": {"attributes": {"list": [1, 2]}}}`
	)
	gone := planned{schemaAt + "/roles/editor": "404", schemaAt + "/roles/auditor": "404"}
	auditor := `{"id": "` + roleID + `", "key": "auditor", "name": "Other", "permissions": []}`
	for name, tt := range map[string]struct {
		operation, arguments string
		then                 planned
		changes, missing     []string
	}{
		"nothing changed": {
			"update_role", rename, roleAnswers(aRole), []string{}, []string{"name"},
		},
		"somebody changed it again": {
			"update_role", rename,
			roleAnswers(with(t, aRole, map[string]string{"name": `"Other"`})),
			[]string{},
			[]string{"name"},
		},
		"somebody deleted it after an update": {
			"update_role", rename, gone, []string{}, []string{"name"},
		},
		"somebody deleted it after an update that only takes away": {
			"remove_permissions_from_role",
			`{"role_id": "editor", "body": {"permissions": ["doc:read"]}}`,
			gone,
			[]string{},
			[]string{"permissions"},
		},
		"one of two, by a number that a float cannot tell": {
			"update_role", level, roleAnswers(aRenamedRole),
			[]string{"name"},
			[]string{"attributes.level"},
		},
		"data in another order": {
			"update_role", order,
			roleAnswers(with(t, aRole, map[string]string{"attributes": `{"list": [2, 1]}`})),
			[]string{"attributes.level"},
			[]string{"attributes.list"},
		},
		"only a part of a list is there": {
			"assign_permissions_to_role", add, roleAnswers(with(t, aRole, map[string]string{
				"permissions": `["doc:read", "doc:edit", "doc:own"]`,
			})), []string{}, []string{"permissions"},
		},
		"a part of a list is still there": {
			"remove_permissions_from_role",
			`{"role_id": "editor", "body": {"permissions": ["doc:read"]}}`,
			roleAnswers(aRole),
			[]string{},
			[]string{"permissions"},
		},
		"somebody deleted it after a create": {
			"create_role", create, gone, []string{}, []string{"key", "name", "permissions"},
		},
		"somebody changed it after a create": {
			"create_role", create,
			planned{schemaAt + "/roles/auditor": auditor},
			[]string{"id", "key"},
			[]string{"name", "permissions"},
		},
		"it is still there after a delete": {
			"delete_role", remove, roleAnswers(aRole),
			[]string{},
			[]string{"attributes.level", "extends", "id", "key", "name", "permissions"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out := applied(t, tt.operation, tt.arguments, roleAnswers(aRole), tt.then)
			if got := paths(out.Changes); !slices.Equal(got, tt.changes) {
				t.Errorf("the changes are at %q, want %q", got, tt.changes)
			}
			if !slices.Equal(out.NotConfirmed, tt.missing) || out.NotCompared != nil ||
				out.Note != noteLater+" "+noteNotConfirmed {
				t.Errorf("the result is %+v, want %q not confirmed", out, tt.missing)
			}
		})
	}
}

// TestApplyTellsDataFromSettings has an attribute that should be gone and is false. Only a setting
// of Permit is false when it is left out.
func TestApplyTellsDataFromSettings(t *testing.T) {
	t.Parallel()
	flag := func(value string) planned {
		return roleAnswers(
			with(t, aRole, map[string]string{"attributes": `{"flag": ` + value + `}`}),
		)
	}
	out := applied(t, "update_role", `{"role_id": "editor", "body": {"attributes": {}}}`,
		flag("true"), flag("false"))
	if !slices.Equal(out.NotConfirmed, []string{"attributes.flag"}) {
		t.Errorf("the result is %+v", out)
	}
}

// TestApplyThatCannotBeReadBack has reads that fail after the write, which is still a success.
func TestApplyThatCannotBeReadBack(t *testing.T) {
	t.Parallel()
	for name, answer := range map[string]string{
		"no access": "403", "an answer that is no role": `["planted"]`, "no JSON": "planted",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			out := applied(t, "update_role", rename, roleAnswers(aRole), roleAnswers(answer))
			if len(out.Changes) > 0 || out.NotConfirmed != nil || out.NotCompared != nil ||
				out.Note != noteLater+" "+noteNotReadBack {
				t.Errorf("the result is %+v", out)
			}
		})
	}
}

// TestApplyReadsBackWhatCannotBeSent has a number that no float64 holds, which somebody else set.
// The SDK refuses it, and the call would fail although Permit made the change.
func TestApplyReadsBackWhatCannotBeSent(t *testing.T) {
	t.Parallel()
	out := applied(t, "create_user", `{"body": {"key": "lee", "attributes": {"level": 1}}}`,
		planned{}, planned{factsAt + "/users/lee": `{"id": "1", "key": "lee",
			"attributes": {"level": 1, "other": 1` + strings.Repeat("0", 400) + `}}`})
	if len(out.Changes) > 0 || out.Note != noteLater+" "+noteNotReadBack {
		t.Errorf("the result is %+v", out)
	}
}

// TestApplySaysWhatNobodyCanSee has fields that Permit takes and that no read shows.
func TestApplySaysWhatNobodyCanSee(t *testing.T) {
	t.Parallel()
	renamed := typeAnswers()
	renamed[typeAt] = strings.Replace(aType, "Document", "Paper", 1)
	out := applied(t, "update_resource", `{"resource_id": "doc", "body": {"name": "Paper",
		"actions": {"read": {"attributes": {"planted": 2}}, "print": {}}}}`, typeAnswers(), renamed)
	if !slices.Equal(out.NotCompared, []string{"actions.read.attributes"}) ||
		out.NotConfirmed != nil ||
		!slices.Equal(paths(out.Changes), []string{"name"}) ||
		out.Note != noteLater+" "+noteNotCompared {
		t.Errorf("an update: %+v", out)
	}
	user := factsAt + "/users/dana"
	out = applied(t, "create_user", `{"body": {"key": "dana", "role_assignments": [
		{"role": "editor", "tenant": "acme"}]}}`, planned{}, planned{user: `{"key": "dana"}`})
	if !slices.Equal(out.NotCompared, []string{"role_assignments"}) || out.NotConfirmed != nil ||
		!slices.Equal(paths(out.Changes), []string{"key"}) ||
		out.Note != noteLater+" "+noteNotCompared {
		t.Errorf("a create: %+v", out)
	}
}

// TestApplyFindsByAnotherName has Permit show another name of the same thing than the one that the
// write has, which is what it found the object by.
func TestApplyFindsByAnotherName(t *testing.T) {
	t.Parallel()
	const tenantID = "10700000-0000-4000-8000-000000000001"
	list := factsAt + "/role_assignments/detailed"
	out := applied(t, "assign_role", `{"body": {"user": "10a00000-0000-4000-8000-000000000001",
		"role": "editor", "tenant": "`+tenantID+`"}}`, planned{list: noItems},
		planned{list: `{"data": [{"id": "1", "user": {"key": "dana"}, "role": {"key": "editor"},
			"tenant": {"key": "acme"}, "resource_instance": null}], "total_count": 1}`})
	if out.NotConfirmed != nil || out.Note != noteLater ||
		!slices.Equal(paths(out.Changes), []string{"id", "role.key", "tenant.key", "user.key"}) {
		t.Errorf("a role assignment: %+v", out)
	}
	tuples := factsAt + "/relationship_tuples"
	arguments := `{"body": {"subject": "team:a", "relation": "parent", "object": "doc:b",
		"tenant": "` + tenantID + `"}}`
	shown := strings.ReplaceAll(tenantID, "-", "") // Permit shows every id like this.
	tuple := `[{"id": "1", "subject": "team:a", "relation": "parent", "object": "doc:b",
		"tenant": "acme", "tenant_id": "` + shown + `"}]`
	for _, tenant := range []string{tenantID, shown, "acme"} {
		out = applied(t, "create_relationship_tuple",
			strings.Replace(arguments, tenantID, tenant, 1), planned{tuples: `[]`},
			planned{tuples: tuple})
		if out.NotConfirmed != nil || out.Note != noteLater {
			t.Errorf("a relationship in the tenant %s: %+v", tenant, out)
		}
	}
	out = applied(t, "create_relationship_tuple", arguments, planned{tuples: `[]`},
		planned{tuples: strings.Replace(tuple, `"tenant_id": "1`, `"tenant_id": "2`, 1)})
	if !slices.Equal(out.NotConfirmed, []string{"tenant"}) {
		t.Errorf("a relationship in another tenant: %+v", out)
	}
}

// TestApplyOfAnAddress sends an address to every write of a user that takes one. Permit stores its
// domain in small letters. That is the change that was planned, and the same address again is none.
func TestApplyOfAnAddress(t *testing.T) {
	t.Parallel()
	const (
		at   = factsAt + "/users/lee"
		sent = `{"key": "lee", "email": "Lee@Example.COM"}`
		many = `{"body": {"operations": [` + sent + `]}}`
	)
	after := planned{at: `{"id": "1", "key": "lee", "email": "Lee@example.com"}`}
	for operation, arguments := range map[string]string{
		"create_user":        `{"body": ` + sent + `}`,
		"replace_user":       `{"user_id": "lee", "body": ` + sent + `}`,
		"update_user":        `{"user_id": "lee", "body": {"email": "Lee@Example.COM"}}`,
		"bulk_create_users":  many,
		"bulk_replace_users": many,
	} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			creates := strings.Contains(operation, "create")
			before := planned{at: `{"id": "1", "key": "lee", "email": "x@example.com"}`}
			if creates {
				before = nil
			}
			got := applied(t, operation, arguments, before, after)
			if got.NotConfirmed != nil || got.ItemsNotConfirmed != nil {
				t.Errorf("the result is %+v", got)
			}
			if creates {
				return
			}
			b, _ := planBench(t, false, after)
			if again := b.plan(operation, arguments); again.Outcome != outcomeUnchanged {
				t.Errorf("the same address again is %+v", again)
			}
		})
	}
}

// TestApplyKeepsItsResultShort deletes a role whose values are too long to show them all.
func TestApplyKeepsItsResultShort(t *testing.T) {
	t.Parallel()
	attributes := map[string]string{}
	for _, name := range numbered("a", 10) {
		attributes[name] = strings.Repeat("x", maxDataBytes/5)
	}
	text, err := json.Marshal(attributes)
	if err != nil {
		t.Fatal(err)
	}
	role := with(t, aRole, map[string]string{"attributes": string(text)})
	then := maps.Clone(roleAnswers("404"))
	out := applied(t, "delete_role", `{"role_id": "editor"}`, roleAnswers(role), then)
	encoded, err := json.Marshal(out)
	if err != nil || len(encoded) > maxDataBytes+1000 || !strings.Contains(out.Note, "too long") {
		t.Errorf("the result has %d bytes and the note %q", len(encoded), out.Note)
	}
	out = applied(t, "delete_role", `{"role_id": "editor"}`, roleAnswers(role), roleAnswers(role))
	if len(out.NotConfirmed) != 15 || len(out.Changes) > 0 {
		t.Errorf("not confirmed are %q", out.NotConfirmed)
	}
}

// TestApplyReadsBackItems has writes on many objects. The result says of each item what Permit
// shows after the write, and names those that are not as planned.
func TestApplyReadsBackItems(t *testing.T) {
	t.Parallel()
	const (
		dana, lee, kim = usersAt + "dana", usersAt + "lee", usersAt + "kim"
		create         = `{"operations": [{"key": "dana"}, {"key": "lee", "email": "l@example.com"},
			{"key": "kim", "role_assignments": [{"role": "editor", "tenant": "acme"}]}]}`
		remove = `{"idents": ["dana", "nobody", "lee"]}`
		assign = `[{"user": "dana", "role": "editor", "tenant": "acme"},
			{"user": "dana", "role": "viewer", "tenant": "acme"}]`
		viewer = assignedAt + "?per_page=100&role=viewer&tenant=acme&user=dana"
	)
	made := planned{
		dana: `{"id": "1", "key": "dana"}`, kim: `{"id": "3", "key": "kim"}`,
		lee: `{"id": "2", "key": "lee", "email": "l@example.com"}`,
	}
	without := func(answers planned, path, answer string) planned {
		answers = maps.Clone(answers)
		answers[path] = answer
		return answers
	}
	const (
		first = `{"index": 0, "item": {"key": "dana"}, "outcome": "created", "changes": [
			{"path": "id", "after": "1"}, {"path": "key", "after": "dana"}]}`
		second = `{"index": 1, "item": {"key": "lee"}, "outcome": "created", "changes": [
			{"path": "email", "after": "l@example.com"}, {"path": "id", "after": "2"},
			{"path": "key", "after": "lee"}]}`
		third = `{"index": 2, "item": {"key": "kim"}, "outcome": "created", "changes": [
			{"path": "id", "after": "3"}, {"path": "key", "after": "kim"}],
			"not_compared": ["role_assignments"]}`
		nobody = `{"index": 1, "item": {"ident": "nobody"}, "outcome": "not_there", "changes": []}`
	)
	for name, tt := range map[string]struct {
		operation, body string
		now, then       planned
		items           string
		notConfirmed    []int
		notes           []string
		// reads is how many come after the write.
		reads int
	}{
		"all as planned": {
			"bulk_create_users", create,
			planned{},
			made,
			`[` + first + `,` + second + `,` + third + `]`, nil,
			[]string{noteNotCompared},
			3,
		},
		"one has another value and one is not there": {
			"bulk_create_users", create,
			planned{},
			planned{dana: made[dana], lee: `{"id": "2", "key": "lee", "email": "x@example.com"}`},
			`[` + first + `, {"index": 1, "item": {"key": "lee"}, "outcome": "created",
				"changes": [{"path": "id", "after": "2"}, {"path": "key", "after": "lee"}],
				"not_confirmed": ["email"]}, {"index": 2, "item": {"key": "kim"},
				"outcome": "created", "changes": [], "not_compared": ["role_assignments"],
				"not_confirmed": ["key"]}]`,
			[]int{1, 2},
			[]string{noteItemsNotConfirmed, noteNotCompared},
			3,
		},
		"one cannot be read": {
			"bulk_create_users", create,
			planned{},
			without(made, lee, "403"),
			`[` + first + `, {"index": 1, "item": {"key": "lee"}, "outcome": "created",
				"changes": [], "note": "` + noteItemNotRead + `"},` + third + `]`,
			[]int{1},
			[]string{noteItemsNotConfirmed, noteNotCompared},
			3,
		},
		"one is still there and one never was": {
			"bulk_delete_users", remove,
			planned{dana: made[dana], lee: `{"key": "lee"}`},
			planned{lee: `{"key": "lee"}`},
			`[{"index": 0, "item": {"ident": "dana"}, "outcome": "removed", "changes": [
				{"path": "id", "before": "1"}, {"path": "key", "before": "dana"}]}, ` + nobody + `,
				{"index": 2, "item": {"ident": "lee"}, "outcome": "removed", "changes": [],
					"not_confirmed": ["key"]}]`,
			[]int{2},
			[]string{noteItemsNotConfirmed},
			2,
		},
		"what was there before is not read again": {
			"bulk_assign_role", assign,
			planned{editorOfDana: one("1"), assignedAt: noItems, dana: aUser},
			planned{viewer: `{"data": [{"id": "7", "user": {"key": "dana"},
				"role": {"key": "viewer"}, "tenant": {"key": "acme"}}], "total_count": 1}`},
			`[{"index": 0, "item": {"user": "dana", "role": "editor", "tenant": "acme"},
				"outcome": "unchanged", "changes": []},
				{"index": 1, "item": {"user": "dana", "role": "viewer", "tenant": "acme"},
				"outcome": "created", "changes": [{"path": "id", "after": "7"},
					{"path": "role.key", "after": "viewer"},
					{"path": "tenant.key", "after": "acme"},
					{"path": "user.key", "after": "dana"}]}]`,
			nil, nil, 1,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &permit{now: tt.now, then: tt.then}
			b, _ := applyBench(t, p)
			arguments := `{"body": ` + tt.body + `}`
			plan := b.plan(tt.operation, arguments)
			before, _ := p.sent()
			out := b.apply(plan, arguments)
			sameJSON(t, encoded(t, out.Items), tt.items)
			if !slices.Equal(out.ItemsNotConfirmed, tt.notConfirmed) || out.NotConfirmed != nil ||
				out.NotCompared != nil || len(out.Changes) > 0 {
				t.Errorf("the result is %+v, want the items %v not confirmed", out,
					tt.notConfirmed)
			}
			if want := strings.Join(slices.Insert(tt.notes, 0, noteLater), " "); out.Note != want {
				t.Errorf("the note is %q, want %q", out.Note, want)
			}
			// It reads the environment and what the plan did before it asks a person and again
			// after their answer, and then what the write changed.
			after, written := p.sent()
			if len(after) != 2*(1+len(before))+tt.reads || len(written) != 1 {
				t.Errorf("the plan read %q, the apply %q, and it wrote %q", before, after, written)
			}
		})
	}
}

// TestApplyKeepsManyItemsShort has items whose values are too long to show them all. Those that are
// not as planned are named also when there is no room for them.
func TestApplyKeepsManyItemsShort(t *testing.T) {
	t.Parallel()
	now, idents := planned{}, []string{}
	for i := range 10 {
		name := "u" + strconv.Itoa(i)
		now[usersAt+name] = `{"key": "` + name + `", "first_name": "` +
			strings.Repeat("x", maxDataBytes/5) + `"}`
		idents = append(idents, `"`+name+`"`)
	}
	then := maps.Clone(now)
	maps.DeleteFunc(then, func(path, _ string) bool { return path != usersAt+"u9" })
	out := applied(t, "bulk_delete_users",
		`{"body": {"idents": [`+strings.Join(idents, ",")+`]}}`, now, then)
	encoded, err := json.Marshal(out)
	if err != nil || len(encoded) > maxDataBytes+1000 || len(out.Items) != 10 ||
		!strings.Contains(out.Note, "too long") {
		t.Errorf("the result has %d bytes, %d items and the note %q", len(encoded),
			len(out.Items), out.Note)
	}
	if !slices.Equal(out.ItemsNotConfirmed, []int{9}) ||
		!slices.Equal(out.Items[9].NotConfirmed, []string{"first_name", "key"}) {
		t.Errorf("not confirmed are %v, and the last item is %+v", out.ItemsNotConfirmed,
			out.Items[9])
	}
}

// TestApplyShowsFirstWhatIsNotAsPlanned has a new user with more attributes than there is room for.
func TestApplyShowsFirstWhatIsNotAsPlanned(t *testing.T) {
	t.Parallel()
	attributes := make([]string, 5000)
	for i := range attributes {
		attributes[i] = fmt.Sprintf(`"a%d": %d`, i, i)
	}
	lee := planned{usersAt + "lee": `{"key": "lee", "email": "other@example.com",
		"attributes": {` + strings.Join(attributes, ",") + `}}`}
	const user = `{"key": "lee", "email": "lee@example.com"}`
	one := applied(t, "create_user", `{"body": `+user+`}`, nil, lee)
	many := applied(t, "bulk_create_users", `{"body": {"operations": [`+user+`]}}`, nil, lee)
	for _, got := range [][]string{one.NotConfirmed, many.Items[0].NotConfirmed} {
		if !slices.Equal(got, []string{"email"}) {
			t.Errorf("not confirmed are %q", got)
		}
	}
	if !strings.Contains(one.Note, "not shown") || !strings.Contains(many.Note, "not shown") {
		t.Errorf("the notes are %q and %q", one.Note, many.Note)
	}
}

// TestApplyOfAsManyItemsAsFit deletes as many relationships as one call takes, while Permit is
// slow. Each is found by the ids of its instances alone, which are four reads: the most that an
// item needs. The write takes nearly all the time that one request has.
func TestApplyOfAsManyItemsAsFit(t *testing.T) {
	t.Parallel()
	const slowWrite, slowRead = 9900 * time.Millisecond, 350 * time.Millisecond
	idents := make([]string, maxItems)
	for i := range idents {
		idents[i] = fmt.Sprintf(
			`{"subject": "folder:a", "relation": "parent", "object": "document:d%d"}`, i)
	}
	arguments := `{"body": {"idents": [` + strings.Join(idents, ",") + `]}}`
	for name, tt := range map[string]struct {
		// after is how long a read takes that comes after the write.
		after time.Duration
		// all says that the time is enough to read each item back.
		all bool
	}{
		"slow":                   {slowRead, true},
		"slower once it is made": {3 * slowRead, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := &permit{}
			b, _ := applyBench(t, p)
			synctest.Test(t, func(t *testing.T) {
				b.t = t
				var wrote atomic.Bool
				b.through(subjects{}, hooked{inProcess{p}, func(r *http.Request) *http.Response {
					takes, path := slowRead, byKeys.Replace(r.URL.Path)
					switch {
					case r.Method != http.MethodGet:
						takes = slowWrite
					case !strings.HasPrefix(path, factsAt):
						return nil
					case wrote.Load():
						takes = tt.after
					}
					select {
					case <-time.After(takes):
					case <-r.Context().Done():
						return nil
					}
					if r.Method != http.MethodGet {
						wrote.Store(true)
						return nil
					}
					key, one := strings.CutPrefix(path, factsAt+"/resource_instances/")
					if one {
						return answered(http.StatusOK, "", `{"id": "id of `+key+`"}`)
					}
					object, byID := strings.CutPrefix(r.URL.Query().Get("object"), "id of ")
					if !byID || wrote.Load() {
						return answered(http.StatusOK, "", `[]`)
					}
					return answered(http.StatusOK, "", `[{"id": "`+object+`"}]`)
				}})
				planned := b.plan("bulk_delete_relationship_tuples", arguments)
				out := b.apply(planned, arguments)
				if len(out.Items) != maxItems || (len(out.ItemsNotConfirmed) == 0) != tt.all {
					t.Fatalf("%d items are shown, %v are not confirmed, and the note is %q",
						len(out.Items), out.ItemsNotConfirmed, out.Note)
				}
				for i, one := range out.Items {
					if unread := slices.Contains(out.ItemsNotConfirmed, i); unread !=
						(one.Note == noteItemNotRead) || unread == (len(one.Changes) > 0) {
						t.Errorf("item %d is %+v", i, one)
					}
				}
			})
		})
	}
}
