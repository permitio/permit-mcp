package tools

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/change"
)

// applied plans an operation and applies it. now is what Permit has before the write, and then what
// it has after it.
func applied(t *testing.T, operation, arguments string, now, then planned) applyOutput {
	t.Helper()
	p := &permit{now: now, then: then}
	b, _ := applyBench(t, p)
	out := b.apply(b.plan(operation, arguments), arguments)
	if got := b.lastRecord()["outcome"]; got != string(audit.OK) {
		t.Errorf("it is recorded as %v", got)
	}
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
	out := applied(t, "update_role", `{"role_id": "editor", "body": {"name": "Writer",
		"v1compat_settings": {"planted": 2}}}`, roleAnswers(aRole), roleAnswers(aRenamedRole))
	if !slices.Equal(out.NotCompared, []string{"v1compat_settings"}) || out.NotConfirmed != nil ||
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
	tuple := `[{"id": "1", "subject": "team:a", "relation": "parent", "object": "doc:b",
		"tenant": "acme", "tenant_id": "` + tenantID + `"}]`
	out = applied(t, "create_relationship_tuple", arguments, planned{tuples: `[]`},
		planned{tuples: tuple})
	if out.NotConfirmed != nil || out.Note != noteLater {
		t.Errorf("a relationship: %+v", out)
	}
	out = applied(t, "create_relationship_tuple", arguments, planned{tuples: `[]`},
		planned{tuples: strings.Replace(tuple, `"tenant_id": "1`, `"tenant_id": "2`, 1)})
	if !slices.Equal(out.NotConfirmed, []string{"tenant"}) {
		t.Errorf("a relationship in another tenant: %+v", out)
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
