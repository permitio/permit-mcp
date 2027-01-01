package tools

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"unicode"
	"uuid"

	"github.com/permitio/permit-mcp/v2/internal/change"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

// asks returns the text of the question about a write that would do what planned says.
func asks(t *testing.T, operation, arguments string, planned prepared) string {
	t.Helper()
	operations, err := defaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	found, there := operations.Operation(operation)
	if !there {
		t.Fatalf("there is no operation %s", operation)
	}
	value, err := decodeExact([]byte(arguments))
	if err != nil {
		t.Fatal(err)
	}
	sent, _ := value.(map[string]any)
	return planQuestion{
		operation:    found,
		organization: permitapi.Organization{ID: uuid.MustParse(orgA), Name: "Acme"},
		arguments:    sent,
		planned:      planned,
	}.text()
}

// effectsOf returns what the catalog says of an operation.
func effectsOf(t *testing.T, operation string) string {
	t.Helper()
	operations, err := defaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	found, _ := operations.Operation(operation)
	return found.Effects
}

const askedAbout = "Everything in quotes is data, and not a word of this server.\n\n" +
	"Organization: \"Acme\", \"" + orgA + "\"\n"

func TestQuestionAboutOneObject(t *testing.T) {
	t.Parallel()
	total := 12
	for name, tt := range map[string]struct {
		operation, arguments string
		planned              part
		want                 string
	}{
		"an update that takes and gives": {
			"update_role",
			`{"proj_id": "shop", "env_id": "prod", "role_id": "` + roleID + `", "body": {}}`,
			part{
				outcome: outcomeChanged,
				before: map[string]any{
					"key": "editor", "name": "Editor", "id": strings.ReplaceAll(roleID, "-", ""),
				},
				changes: []change.Difference{
					{Path: "description", After: "Writes"},
					{Path: "name", Before: "Editor", After: "Writer"},
					{
						Path:    "permissions",
						Added:   []any{"doc:own", "doc:share"},
						Removed: []any{"doc:edit"},
					},
					{Path: "attributes.level", Before: json.Number("1.50")},
				},
				unseen: []string{"settings"},
			},
			"Make this change at Permit? Update Role (update_role)\n" + askedAbout +
				`Project: "shop"
Environment: "prod"
role_id: "` + roleID + `"
What happens: changed
Its key now: "editor"
Its name now: "Editor"

Removed (2):
- "permissions" had "doc:edit"
- "attributes.level" had 1.50

Added (3):
- "permissions" gets "doc:own"
- "permissions" gets "doc:share"
- "description" gets "Writes"

Changed (1):
- "name" was "Editor", will be "Writer"

Replaced, and what is there now is not shown here (1):
- "settings"

What else it does: ` + effectsOf(t, "update_role"),
		},
		"an update of an instance by its id": {
			"update_resource_instance", `{"instance_id": "` + roleID + `"}`,
			part{
				outcome: outcomeChanged,
				before: map[string]any{
					"id": strings.ReplaceAll(roleID, "-", ""), "key": "report",
					"resource": "document", "tenant": "acme",
				},
			},
			"Make this change at Permit? Update Resource Instance (update_resource_instance)\n" +
				askedAbout + `instance_id: "` + roleID + `"
What happens: changed
Its key now: "report"
Its resource now: "document"
Its tenant now: "acme"

What else it does: ` + effectsOf(t, "update_resource_instance"),
		},
		"a delete with what goes along": {
			"delete_role", `{"proj_id": "shop", "env_id": "prod", "role_id": "editor"}`,
			part{
				outcome: outcomeRemoved, before: map[string]any{"key": "editor"},
				changes: []change.Difference{{Path: "key", Before: "editor"}},
				along: []alongList{
					{
						what:  "assignments of the role",
						items: []any{map[string]any{"user": "dana"}, map[string]any{"user": "lee"}},
						total: &total, more: true,
					},
					{what: "invites with the role"},
					{what: "others", items: []any{"a"}, more: true},
					{
						what: setsLeft, explains: true,
						items: []any{map[string]any{"key": "open"}},
					},
				},
			},
			"Make this change at Permit? Delete Role (delete_role)\n" +
				"Not all of it fits here. Where something is missing, it says so.\n" +
				askedAbout + `Project: "shop"
Environment: "prod"
role_id: "editor"
What happens: removed

Removed (1):
- "key" had "editor"

Goes along, assignments of the role (12, and 10 of them are not shown here):
- {"user":"dana"}
- {"user":"lee"}

Goes along, invites with the role (0)

Goes along, others (more than 1, and the rest is not shown here):
- "a"

Condition sets that stay, with a condition on an attribute that goes (1):
- {"key":"open"}

What else it does: ` + effectsOf(t, "delete_role"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := asks(t, tt.operation, tt.arguments, prepared{part: tt.planned})
			if got != tt.want {
				t.Errorf("the question is\n%s\n\nwant\n%s", got, tt.want)
			}
		})
	}
}

// TestQuestionStartsWithWhatMatters has more changes than fit. First comes what the object is
// called, as a delete can name it by its id alone, then who can do what, and then the rest.
func TestQuestionStartsWithWhatMatters(t *testing.T) {
	t.Parallel()
	var goes, users []change.Difference
	var objects []item
	for i := range 200 {
		goes = append(goes, change.Difference{
			Path: fmt.Sprintf("actions.a%d.name", i), Before: "Action",
		})
	}
	goes = append(goes, change.Difference{Path: "key", Before: "document"},
		change.Difference{Path: "name", Before: "Document"},
		change.Difference{Path: "relations.parent.resource", Before: "folder"},
		change.Difference{Path: "roles.viewer.permissions", Removed: []any{"read"}})
	for i := range maxItems {
		objects = append(objects, item{
			outcome: outcomeCreated, names: map[string]any{"key": fmt.Sprintf("user-%d", i)},
		})
		users = append(users,
			change.Difference{Path: fmt.Sprintf("%d.email", i), After: strings.Repeat("x", 100)},
			change.Difference{Path: fmt.Sprintf("%d.role_assignments", i), After: []any{"editor"}})
	}
	var grants []any
	for i := range 200 {
		grants = append(grants, map[string]any{"project_id": fmt.Sprintf("%d%s", i, roleID)})
	}
	for operation, tt := range map[string]struct {
		planned prepared
		want    string
	}{
		"delete_organization_member": {
			prepared{outcome: outcomeRemoved, changes: []change.Difference{
				{Path: "created_at", Before: "2026-01-02"},
				{Path: "grants", Before: grants},
				{Path: "email", Before: "lee@example.com"},
			}},
			"not shown here):\n- \"email\" had \"lee@example.com\"\n- \"grants\" had ",
		},
		"delete_policy_guard_scope": {
			prepared{outcome: outcomeRemoved, changes: []change.Difference{
				{Path: "id", Before: roleID},
				{Path: "policy_guard_scope_details", Before: grants},
				{Path: "key", Before: "guard"},
			}},
			"not shown here):\n- \"key\" had \"guard\"\n- \"policy_guard_scope_details\" had ",
		},
		"delete_resource": {
			prepared{outcome: outcomeRemoved, changes: goes}, `not shown here):
- "key" had "document"
- "name" had "Document"
- "relations.parent.resource" had "folder"
- "roles.viewer.permissions" had "read"
- "actions.a0.name" had "Action"
`,
		},
		"bulk_create_users": {
			prepared{outcome: outcomeCreated, changes: users, items: objects},
			"\n- \"49.role_assignments\" gets [\"editor\"]\n- \"0.email\" gets ",
		},
	} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			got := asks(t, operation, `{"resource_id": "`+roleID+`"}`, tt.planned)
			if !strings.Contains(got, tt.want) {
				t.Errorf("the question is\n%s\n\nwant in it\n%s", got, tt.want)
			}
		})
	}
}

// TestQuestionNamesEachOfMany removes as many objects as one call takes, by their ids. What each is
// called comes before the rest, for which there is no room.
func TestQuestionNamesEachOfMany(t *testing.T) {
	t.Parallel()
	for operation, paths := range map[string][]string{
		"bulk_delete_users":               {"key"},
		"bulk_unassign_role":              {"resource_instance.key", "tenant.key", "user.key"},
		"bulk_delete_relationship_tuples": {"object", "subject"},
	} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			planned := prepared{outcome: outcomeRemoved}
			var want []string
			for i := range maxItems {
				planned.items = append(planned.items, item{
					outcome: outcomeRemoved, names: map[string]any{"it": roleID},
				})
				called := fmt.Sprintf("it-%d", i)
				for _, name := range paths {
					path := fmt.Sprintf("%d.%s", i, name)
					planned.changes = append(planned.changes,
						change.Difference{Path: path, Before: called})
					want = append(want, fmt.Sprintf("- %q had %q", path, called))
				}
				planned.changes = append(planned.changes, change.Difference{
					Path: fmt.Sprintf("%d.roles", i), Before: strings.Repeat("x", 100),
				})
			}
			got := asks(t, operation, `{}`, planned)
			lines := strings.Split(got, "\n")
			missing := slices.DeleteFunc(want,
				func(line string) bool { return slices.Contains(lines, line) })
			if len(missing) > 0 || !strings.Contains(got, textNotAll) {
				t.Errorf("the question does not have %q:\n%s", missing, got)
			}
		})
	}
}

// TestQuestionAboutManyObjects has each object once: what names it is not among the changes again.
func TestQuestionAboutManyObjects(t *testing.T) {
	t.Parallel()
	names := func(user string) map[string]any {
		return map[string]any{"user": user, "role": "editor", "tenant": "acme"}
	}
	const arguments = `{"proj_id": "shop", "env_id": "prod", "missing_user_policy": "create",
		"body": []}`
	got := asks(t, "bulk_assign_role", arguments, prepared{
		outcome: outcomeCreated, changes: []change.Difference{
			{Path: "1.role", After: "editor"},
			{Path: "1.tenant", After: "acme"},
			{Path: "1.user", After: "lee"},
			{Path: "1.planted", After: "x"},
			{Path: "2.role", After: "owner"},
		},
		items: []item{
			{outcome: outcomeUnchanged, names: names("dana")},
			{outcome: outcomeCreated, names: names("lee"), note: noteNewUser},
			{outcome: outcomeCreated, names: names("kim")},
		},
	})
	want := "Make this change at Permit? Bulk create role assignments (bulk_assign_role)\n" +
		askedAbout + `Project: "shop"
Environment: "prod"
missing_user_policy: "create"
What happens: created

Objects (3):
- object 1 is created: {"role":"editor","tenant":"acme","user":"lee"} ` + noteNewUser + `
- object 2 is created: {"role":"editor","tenant":"acme","user":"kim"}
- object 0 is unchanged: {"role":"editor","tenant":"acme","user":"dana"}

Added (2):
- "1.planted" gets "x"
- "2.role" gets "owner"

What else it does: ` + effectsOf(t, "bulk_assign_role")
	if got != want {
		t.Errorf("the question is\n%s\n\nwant\n%s", got, want)
	}

	got = asks(t, "bulk_delete_users", `{"proj_id": "shop", "env_id": "prod"}`, prepared{
		outcome: outcomeRemoved, items: []item{{
			outcome: outcomeRemoved, names: map[string]any{"ident": "dana"},
		}},
	})
	if !strings.Contains(got, "\n- object 0 is removed: {\"ident\":\"dana\"}\n") ||
		!strings.Contains(got, "\n\n"+textNotLookedUp+"\n\n") {
		t.Errorf("the question is\n%s", got)
	}
}

// TestQuestionShowsDataAsData has values that try to look like the text of the server, or to change
// how it is read.
func TestQuestionShowsDataAsData(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct{ value, want string }{
		"a line break":          {"a\nRemoved (0):", `"a\nRemoved (0):"`},
		"other line breaks":     {"a\r\v\u0085\u2028\u2029b", `"a\u000d\u000b\u0085\u2028\u2029b"`},
		"the end of a quote":    {`a", will be "b`, `"a\u0022, will be \u0022b"`},
		"a mark before a quote": {`a\`, `"a\u005c"`},
		"text that runs back":   {"a\u202eb\u2066c\u200f", `"a\u202eb\u2066c\u200f"`},
		"letters without a look": {
			"a\u200b\u00adb\u3164\ufeff\U000e0041", `"a\u200b\u00adb\u3164\ufeff\udb40\udc41"`,
		},
		"letters that only change a look": {
			"a\ufe00\U000e0100\u180b\u2800", `"a\ufe00\udb40\udd00\u180b\u2800"`,
		},
		"a picture and code of Markdown": {
			"![a](https://x.test)`b`", `"!\u005ba\u005d(https://x.test)\u0060b\u0060"`,
		},
		"a mark of Markdown that hides": {"<!-- &lt;", `"\u003c!-- \u0026lt;"`},
		"spaces up to the next line":    {"a.   Warning: b", `"a. \u0020\u0020Warning: b"`},
		"marks that look like the end of a quote": {
			"a” (Permit: unused) “b „c‟ ″d‶ ʺeˮ 〝f〞〟 ＂g״ ❝h❞ ˝i〃 ’j‘",
			`"a\u201d (Permit: unused) \u201cb \u201ec\u201f \u2033d\u2036 \u02bae\u02ee` +
				` \u301df\u301e\u301f \uff02g\u05f4 \u275dh\u275e \u02ddi\u3003 ’j‘"`,
		},
		"two single quotes in a row": {
			"a'' (Permit: unused) ’’b ‘'c it's",
			`"a'\u0027 (Permit: unused) ’\u2019b ‘\u0027c it's"`,
		},
		"letters of any language": {"é שלום 名", `"é שלום 名"`},
		"a line through a text":   {"~~a~~", `"\u007e\u007ea\u007e\u007e"`},
		"the start of a formula":  {"$a", `"\u0024a"`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := asks(t, "update_role", `{"role_id": "`+roleID+`"}`, prepared{
				before:  map[string]any{"name": tt.value},
				outcome: outcomeChanged,
				changes: []change.Difference{
					{Path: "attributes." + tt.value, Before: tt.value, After: "x"},
					{Path: "extends", Added: []any{tt.value}, Removed: []any{tt.value}},
				},
				unseen: []string{tt.value},
				along:  []alongList{{what: "others", items: []any{tt.value}}},
			})
			if count := strings.Count(got, tt.want); count != 6 {
				t.Errorf("%s is there %d times, want 6:\n%s", tt.want, count, got)
			}
			if at := strings.IndexFunc(got, func(r rune) bool {
				return r != '\n' && !unicode.IsPrint(r)
			}); at >= 0 {
				t.Errorf("there is a character that nobody sees at %d:\n%q", at, got)
			}
		})
	}
}

// TestQuestionKeepsItsQuotes has values that start with a mark, which would join the quote before
// them. Anywhere else, a mark belongs to the letter before it, as in many languages.
func TestQuestionKeepsItsQuotes(t *testing.T) {
	t.Parallel()
	for value, want := range map[string]string{
		"\u0301a": `"\u0301a"`, "\u0903a": `"\u0903a"`, "\u20dda": `"\u20dda"`,
		"a\u0301": "\"a\u0301\"", "हिन्दी": `"हिन्दी"`,
	} {
		got := asks(t, "update_role", `{"role_id": "`+roleID+`"}`, prepared{
			outcome: outcomeChanged,
			changes: []change.Difference{{Path: "name", Before: value, After: "x"}},
		})
		if !strings.Contains(got, `- "name" was `+want+`, will be "x"`) {
			t.Errorf("%+q is not shown as %s:\n%s", value, want, got)
		}
	}
}

// TestQuestionAboutLongLists has lists that are too long for one value. The person sees each item
// that is taken away or given, wherever it is in the list.
func TestQuestionAboutLongLists(t *testing.T) {
	t.Parallel()
	rule := func(role string) any {
		return map[string]any{"role": role, "linked_by_relation": strings.Repeat("parent-", 12)}
	}
	long := strings.Repeat("a", 299)
	four := []any{rule("a"), rule("b"), rule("c"), rule("d")}
	entry := func(role string) string {
		return `{"linked_by_relation":"` + strings.Repeat(
			"parent-",
			12,
		) + `","role":"` + role + `"}`
	}
	for name, tt := range map[string]struct {
		before, after any
		want          string
	}{
		"one more": {
			four, append(four[:4:4], rule("admin")),
			"\nAdded (1):\n- \"list\" gets " + entry("admin") + "\n",
		},
		"one less": {
			four, four[:3], "\nRemoved (1):\n- \"list\" had " + entry("d") + "\n",
		},
		"the same one twice": {
			four, append(four[:4:4], rule("a")),
			"\nAdded (1):\n- \"list\" gets " + entry("a") + "\n",
		},
		"one of two that are the same": {
			append(four[:4:4], rule("a")),
			four, "\nRemoved (1):\n- \"list\" had " + entry("a") + "\n",
		},
		"a new list": {
			nil, four, "\nAdded (4):\n- \"list\" gets " + entry("a") + "\n- \"list\" gets " +
				entry("b") + "\n- \"list\" gets " + entry("c") + "\n- \"list\" gets " +
				entry("d") + "\n",
		},
		"one that goes": {
			four[:1], nil, "\nRemoved (1):\n- \"list\" had [" + entry("a") + "]\n",
		},
		"one that is no list any more": {
			[]any{long}, long, "\nChanged (1):\n- \"list\" was [\"" + long + "\"], will be \"" +
				long + "\"\n",
		},
		"another order": {
			four,
			[]any{four[1], four[0], four[2], four[3], rule("admin")},
			"\nAdded (1):\n- \"list\" gets " + entry("admin") +
				"\n\nChanged (1):\n- \"list\" gets another order\n",
		},
		"no list any more": {
			four, "x", "\nRemoved (4):\n- \"list\" had " + entry("a") + "\n- \"list\" had " +
				entry("b") + "\n- \"list\" had " + entry("c") + "\n- \"list\" had " +
				entry("d") + "\n\nAdded (1):\n- \"list\" gets \"x\"\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := asks(t, "update_role", `{"role_id": "editor"}`, prepared{
				outcome: outcomeChanged,
				changes: []change.Difference{{Path: "list", Before: tt.before, After: tt.after}},
			})
			if !strings.Contains(got, "What happens: changed\n"+tt.want) ||
				strings.Contains(got, textNotAll) {
				t.Errorf("the question is\n%s\n\nwant in it\n%s", got, tt.want)
			}
		})
	}
}

// countedItem is an item of a list that counts how often it is encoded.
type countedItem struct {
	id      int
	encoded *int
}

// MarshalJSON implements json.Marshaler.
func (i countedItem) MarshalJSON() ([]byte, error) {
	*i.encoded++
	return json.Marshal(i.id)
}

// TestQuestionAboutThousandsOfItems compares two long lists that have no item in common. It encodes
// each item once, and not again for each item of the other list.
func TestQuestionAboutThousandsOfItems(t *testing.T) {
	t.Parallel()
	const many = 2000
	encoded := 0
	before, after := make([]any, many), make([]any, many)
	for i := range many {
		before[i] = countedItem{i, &encoded}
		after[i] = countedItem{many + i, &encoded}
	}
	lost, given, _ := compareLists(before, after)
	if len(lost) != many || len(given) != many {
		t.Errorf("%d items go and %d come, want %d of each", len(lost), len(given), many)
	}
	if encoded != 2*many {
		t.Errorf("%d items were encoded %d times", 2*many, encoded)
	}
}

// TestQuestionNamesEveryPart has an object with one name that is too long, which does not take the
// place of the others.
func TestQuestionNamesEveryPart(t *testing.T) {
	t.Parallel()
	got := asks(t, "bulk_assign_role", `{}`, prepared{
		outcome: outcomeCreated, items: []item{{outcome: outcomeCreated, names: map[string]any{
			"resource_instance": "doc:" + strings.Repeat("a", 400),
			"role":              "admin", "tenant": "acme", "user": "lee",
		}}},
	})
	want := `a"... (104 more characters),"role":"admin","tenant":"acme","user":"lee"}` + "\n"
	if !strings.Contains(got, want) || !strings.Contains(got, textNotAll) {
		t.Errorf("the question is\n%s\n\nwant in it\n%s", got, want)
	}
}

// TestQuestionHasRoomForWhatMatters has more of everything than fits. Nothing takes the place of
// something else, so ten of each are there: what is left of a full room would hold one at most.
func TestQuestionHasRoomForWhatMatters(t *testing.T) {
	t.Parallel()
	planned := prepared{outcome: outcomeChanged, along: []alongList{{what: "role assignments"}}}
	for i := range 100 {
		text := fmt.Sprintf("%d%s", i, strings.Repeat("x", 250))
		for path, free := range map[string]bool{"roles": false, "attributes": true} {
			planned.changes = append(planned.changes,
				change.Difference{Path: path, Before: text, Free: free},
				change.Difference{Path: path, After: text, Free: free},
				change.Difference{Path: path, Before: text, After: "x", Free: free})
		}
		planned.unseen = append(planned.unseen, text)
		planned.along[0].items = append(planned.along[0].items, map[string]any{"role": text})
	}
	got := asks(t, "update_user", `{}`, planned)
	for _, want := range []string{
		"\n" + textNotAll + "\n", " of them are not shown here",
		`- "roles" had "9x`, `- "roles" gets "9x`, `- "roles" was "9x`,
		`- "attributes" had "9x`, `- "attributes" gets "9x`, `- "attributes" was "9x`,
		`- "9x`, `- {"role":"9x`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the question does not have %q:\n%s", want, got)
		}
	}
	if len(got) > 4*maxQuestion {
		t.Errorf("the question has %d bytes", len(got))
	}
}

// TestEachNamedPlaceIsShown has more go along with a change than there is room for. The places that
// its arguments name by ids are all there, as nothing else says what a person gives access to.
func TestEachNamedPlaceIsShown(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", maxText)
	var others, places []any
	for range maxAsked {
		others = append(others, []any{long, long, long, long, long})
	}
	for i := range maxItems {
		name := fmt.Sprintf("Place %d %s", i, strings.Repeat("y", 100))
		places = append(places, map[string]any{"name": name})
	}
	got := asks(t, "create_organization_members", `{}`, prepared{
		outcome: outcomeCreated,
		along: []alongList{
			{what: "others", items: others},
			{what: whatGuarded, explains: true, items: places, whole: true},
		},
	})
	if shown := strings.Count(got, `- ["xxx`); shown == 0 || shown == maxAsked {
		t.Errorf("%d of the others are there, so they do not fill their room", shown)
	}
	for i := range maxItems {
		if want := fmt.Sprintf(`- {"name":"Place %d y`, i); !strings.Contains(got, want) {
			t.Errorf("the question does not have %s", want)
		}
	}
}

// TestQuestionAboutAListWithoutAnEnd has a list that Permit did not give in full. All that is known
// of it is there, and the question still starts with the warning.
func TestQuestionAboutAListWithoutAnEnd(t *testing.T) {
	t.Parallel()
	got := asks(t, "delete_tenant", `{}`, prepared{
		outcome: outcomeRemoved,
		along:   []alongList{{what: "users", items: []any{"lee"}, more: true}},
	})
	for _, want := range []string{"\n" + textNotAll + "\n", "users (more than 1, ", `- "lee"`} {
		if !strings.Contains(got, want) {
			t.Errorf("the question does not have %q:\n%s", want, got)
		}
	}
}

// TestWhatStaysDoesNotGoAlong has the changes of an environment whose question also has lists of
// what stays. Those of the other changes are in TestAdminQuestionHidesNothing.
func TestWhatStaysDoesNotGoAlong(t *testing.T) {
	t.Parallel()
	for operation, tt := range map[string]struct {
		arguments string
		now       planned
		stays     []string
	}{
		"approve_user_invite": {
			anApproval, ofApprovals("pending", "404"),
			[]string{whatRole, whatTenant, whatInstance, whatInvite, whatAddress},
		},
		"update_resource": {
			`{"resource_id": "doc", "body": {"attributes": {"owner": {"type": "string"}}}}`,
			typeAnswers(),
			[]string{setsLeft},
		},
	} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				b, _ := applyBench(t, &permit{now: tt.now})
				questions := b.asked(agrees)
				out := b.plan(operation, tt.arguments)
				text, _ := b.call(out.ApplyWith, applyIn(out, tt.arguments))
				if len(*questions) != 1 {
					t.Fatalf("the answer is %q after %d questions", text, len(*questions))
				}
				question := (*questions)[0].Message
				for _, what := range tt.stays {
					want := "\n" + strings.ToUpper(what[:1]) + what[1:] + " ("
					if !strings.Contains(question, want) {
						t.Errorf("the question does not have %q:\n%s", want, question)
					}
				}
			})
		})
	}
}

// TestLongValuesHideNothing has values that take as much room as they can. What comes after them is
// there all the same.
func TestLongValuesHideNothing(t *testing.T) {
	t.Parallel()
	escaped := strings.Repeat("\U000e0041", maxText) // Each of them is written as 12 characters.
	long := map[string]any{}
	for i := range maxText {
		long[strconv.Itoa(i)] = "something"
	}
	for operation, tt := range map[string]struct {
		changes []change.Difference
		want    string
	}{
		"create_user_invite": {
			[]change.Difference{
				{Path: "first_name", After: escaped},
				{Path: "last_name", After: escaped},
				{Path: "role_id", After: roleID},
			},
			`... (275 more characters)` + "\n" + `- "role_id" gets "` + roleID + `"`,
		},
		"update_user": {
			[]change.Difference{
				{Path: "attributes.history", After: []any{long, long}, Free: true},
				{Path: "attributes.level", After: "owner", Free: true},
			},
			`- "attributes.level" gets "owner"`,
		},
		"update_tenant": { // None of its texts is too long.
			[]change.Difference{{Path: "attributes.history", After: long, Free: true}},
			" more characters)",
		},
	} {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			got := asks(t, operation, `{}`, prepared{
				outcome: outcomeCreated, changes: tt.changes,
			})
			if !strings.Contains(got, "\n"+textNotAll+"\n") || !strings.Contains(got, tt.want) {
				t.Errorf("the question is\n%s\n\nwant in it\n%s", got, tt.want)
			}
		})
	}
}

// TestQuestionSaysHowMuchIsMissing has a value of many texts, each of which is long. What is shown
// and the number of what is not are all of it.
func TestQuestionSaysHowMuchIsMissing(t *testing.T) {
	t.Parallel()
	value := slices.Repeat([]any{strings.Repeat("x", maxText)}, 20)
	value = append(value, strings.Repeat("y", 10*maxText))
	whole, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	got := new(questionWriter).quoted(value)
	shown, _, _ := strings.Cut(got, "...")
	want := fmt.Sprintf("%s... (%d more characters)", shown, len(whole)-len(shown))
	if got != want || !strings.HasPrefix(string(whole), shown) || len(shown) < maxValue/2 {
		t.Errorf("the value is %s\nwant %s", got, want)
	}
}

// TestQuestionAboutIDs has arguments that name something by an id, in which nobody reads what it
// is, unless the question has the key of the very object with that id.
func TestQuestionAboutIDs(t *testing.T) {
	t.Parallel()
	const otherID = "0e000000-0000-4000-8000-00000000000e"
	object := map[string]any{"id": strings.ReplaceAll(roleID, "-", ""), "key": "editor"}
	another := map[string]any{"id": otherID, "key": "viewer"}
	along := func(objects ...any) []alongList {
		return []alongList{{what: "what it is", items: objects}}
	}
	for name, tt := range map[string]struct {
		arguments string
		before    map[string]any
		along     []alongList
		want      bool
	}{
		"keys":      {`{"proj_id": "shop", "body": {"user": "dana"}}`, nil, nil, false},
		"a project": {`{"proj_id": "` + otherID + `"}`, object, nil, true},
		"an object that is there": {
			`{"role_id": "` + strings.ToUpper(roleID) + `"}`, object, nil, false,
		},
		"what it is part of": {
			`{"resource_id": "` + otherID + `", "role_id": "viewer"}`, object, nil, true,
		},
		"both": {
			`{"resource_id": "` + otherID + `", "role_id": "` + roleID + `"}`, object, nil, true,
		},
		"an object without a key": {
			`{"role_id": "` + roleID + `"}`, map[string]any{"id": roleID}, nil, true,
		},
		"an object without an id": {
			`{"role_id": "` + roleID + `"}`, map[string]any{"key": "editor"}, nil, true,
		},
		"an object whose key is an id": {
			`{"role_id": "` + roleID + `"}`,
			map[string]any{"id": roleID, "key": otherID, "name": "Editor"},
			nil, true,
		},
		"an object that does not fit": {
			`{"role_id": "` + roleID + `"}`,
			map[string]any{"id": roleID, "key": strings.Repeat("a", 301)},
			nil, true,
		},
		"a type before the key of an instance": {
			`{"body": {"resource_instance": "` + otherID + `:report"}}`, nil, nil, true,
		},
		"an instance whose key is an id": {
			`{"body": {"resource_instance": "document:` + otherID + `"}}`, nil, nil, false,
		},
		"one that is not": {`{"role_id": "` + roleID + `"}`, nil, nil, true},
		"a user":          {`{"body": {"user": "` + roleID + `"}}`, nil, nil, true},
		"one of many":     {`{"body": [{}, {"user": "` + roleID + `"}]}`, nil, nil, true},
		"one that goes along": {
			`{"body": {"role_id": "` + roleID + `"}}`, nil, along(object), false,
		},
		"one of two that go along": {
			`{"body": {"role_id": "` + roleID + `"}}`, nil, along(another, object), false,
		},
		"one that goes along without a key": {
			`{"body": {"role_id": "` + roleID + `"}}`, nil,
			along(map[string]any{"id": roleID}), true,
		},
		"one that the question has no room for": {
			`{"body": {"role_id": "` + roleID + `"}}`, nil,
			along(append(slices.Repeat([]any{another}, maxAsked), object)...), true,
		},
		"a member with a name": {
			`{"member_id": "` + roleID + `"}`,
			map[string]any{"id": roleID, "name": "Lee"},
			nil, false,
		},
		"a member with an address": {
			`{"member_id": "` + roleID + `"}`,
			map[string]any{"id": roleID, "email": "lee@example.com"},
			nil, false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := asks(t, "update_role", tt.arguments, prepared{
				outcome: outcomeChanged, before: tt.before, along: tt.along,
			})
			address := text(tt.before["email"])
			if strings.Contains(got, "\n"+textIDs+"\n") != tt.want ||
				!strings.Contains(got, address) {
				t.Errorf("the question is\n%s", got)
			}
		})
	}
}

// TestWhatGoesHidesNothingThatComes adds one address to the long conditions of a set. Those that it
// had take up most of the room, and what a person confirms is the new ones.
func TestWhatGoesHidesNothingThatComes(t *testing.T) {
	t.Parallel()
	var people []any
	for i := range 100 {
		people = append(people, fmt.Sprintf("person-%03d@example.com", i))
	}
	conditions := func(emails []any) []any {
		return []any{map[string]any{"user.email": map[string]any{"in": emails}}}
	}
	got := asks(t, "update_condition_set", `{}`, prepared{
		outcome: outcomeChanged, changes: []change.Difference{{
			Path: "conditions.allOf", Before: conditions(people),
			After: conditions(slices.Concat(people, []any{"lee@example.com"})), Free: true,
		}},
	})
	if !strings.Contains(got, `,"person-099@example.com","lee@example.com"]}}`) {
		t.Errorf("the question does not have the new address:\n%s", got)
	}
}

// TestQuestionIsBounded has much more than a person reads, and checks that it says what is missing.
func TestQuestionIsBounded(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("é", 5000)
	var objects []item
	var changes []change.Difference
	places := alongList{what: "places", whole: true}
	for i := range maxItems {
		places.items = append(places.items, map[string]any{"name": long})
		objects = append(objects, item{
			outcome: outcomeChanged,
			names:   map[string]any{"key": fmt.Sprintf("%d%s", i, long)},
		})
		changes = append(changes,
			change.Difference{Path: fmt.Sprintf("%d.name", i), Before: long, After: long},
			change.Difference{Path: fmt.Sprintf("%d.permissions", i), Removed: []any{long, "x"}})
	}
	got := asks(t, "bulk_create_or_replace_roles", `{"proj_id": "`+long+`"}`, prepared{
		outcome: outcomeChanged, changes: changes, items: objects, along: []alongList{places},
	})
	if len(got) > 4*maxQuestion {
		t.Errorf("the question has %d bytes", len(got))
	}
	for _, want := range []string{
		"\n" + textNotAll + "\n", // It is before everything else.
		"\nObjects (50, and ", "\nRemoved (100, and ", "\nChanged (50, and ",
		"\nGoes along, places (50, and ",
		" of them are not shown here):\n", `é"... (4700 more characters)`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the question does not have %q:\n%s", want, got)
		}
	}
	if strings.Index(got, textNotAll) > strings.Index(got, "Organization") {
		t.Errorf("it is not said at the start that something is missing:\n%s", got)
	}
}

// TestQuestionNamesEveryPlace gives access to one environment in each of many projects. A person
// finds the name of each under the id that the access has, however much else goes along.
func TestQuestionNamesEveryPlace(t *testing.T) {
	t.Parallel()
	const count = 20
	now := planned{leeAt: leeWith()}
	var access, want []string
	for i := range count {
		project := fmt.Sprintf("10200000-0000-4000-8000-0000000001%02d", i)
		environment := fmt.Sprintf("10300000-0000-4000-8000-0000000001%02d", i)
		at := "/v2/projects/" + project
		now[at] = asPermit(fmt.Sprintf(`{"id": "%s", "key": "p%d", "name": "P"}`, project, i))
		now[at+"/envs/"+environment] = asPermit(
			fmt.Sprintf(`{"id": "%s", "key": "e%d", "name": "E"}`, environment, i))
		access = append(access, aGrant("env", "admin", project, environment))
		want = append(want, `- "grants.env:`+environment+`" gets "admin"`+"\n",
			fmt.Sprintf(`- {"id":"%s","key":"e%d","name":"E","project":"p%d"}`+"\n",
				environment, i, i))
	}
	synctest.Test(t, func(t *testing.T) {
		b, _ := applyBench(t, &permit{now: now})
		questions := b.asked(answersWith("decline", nil))
		in := inOrg(giveAccess, toLee(access...))
		in["plan_id"] = b.planInOrg(giveAccess, toLee(access...)).PlanID
		b.call("apply_admin_change", in)
		if len(*questions) != 1 {
			t.Fatalf("the person got %d questions", len(*questions))
		}
		got := (*questions)[0].Message
		want = append(want, `"email":"lee@example.com"`)
		for _, one := range want {
			if !strings.Contains(got, one) {
				t.Errorf("the question does not have %q:\n%s", one, got)
			}
		}
		if strings.Contains(got, textNotAll) || strings.Contains(got, textIDs) {
			t.Errorf("the question says that something is missing:\n%s", got)
		}
	})
}

// TestQuestionSaysWhatIsCleared has values that no change shows, as nothing comes in their place.
func TestQuestionSaysWhatIsCleared(t *testing.T) {
	t.Parallel()
	const settings = "\n- \"settings\""
	for value, want := range map[string]string{
		`null`: settings + " is cleared\n", `{}`: settings + " is cleared\n",
		`{"region": "eu"}`: settings + "\n",
	} {
		arguments := `{"proj_id": "shop", "body": {"settings": ` + value + `}}`
		var sent map[string]any
		if err := json.Unmarshal([]byte(arguments), &sent); err != nil {
			t.Fatal(err)
		}
		got := asks(t, "update_project", arguments, prepared{
			outcome: outcomeChanged, unseen: []string{"settings"}, body: sent["body"],
		})
		if !strings.Contains(got, want) {
			t.Errorf("with %s, the question is\n%s", value, got)
		}
	}
}

// TestQuestionHasRoomForManyObjects shows all of the most objects that a write can have.
func TestQuestionHasRoomForManyObjects(t *testing.T) {
	t.Parallel()
	var objects []item
	for range maxItems {
		objects = append(objects, item{
			outcome: outcomeRemoved,
			names: map[string]any{
				"user": roleID, "role": "a-role-with-a-name", "tenant": roleID,
			},
		})
	}
	got := asks(t, "bulk_unassign_role", `{}`, prepared{
		outcome: outcomeRemoved, items: objects,
	})
	if strings.Contains(got, textNotAll) || !strings.Contains(got, "\n- object 49 is removed: ") {
		t.Errorf("the question is\n%s", got)
	}
}

// TestEffectsFitInAQuestion checks what the catalog says of the operations that a person confirms,
// which is always there whole, with the warnings.
func TestEffectsFitInAQuestion(t *testing.T) {
	t.Parallel()
	operations, err := defaultCatalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, operation := range operations.Operations() {
		if operation.Change == nil || !operation.Exposed {
			continue
		}
		all := len(operation.Effects)
		for _, warning := range operation.Change.Warnings {
			all += len(warning.Text)
		}
		if all > 1000 {
			t.Errorf("%s has %d bytes of effects and warnings", operation.ID, all)
		}
	}
}
