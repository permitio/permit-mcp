package eval

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/standin"
)

func testBackend(t *testing.T) *backend {
	t.Helper()
	b, err := startBackend()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.close)
	return b
}

func testSurfaces(t *testing.T, b *backend) (server, baseline surface) {
	t.Helper()
	return surfaceOf(t, b, "server"), surfaceOf(t, b, "baseline")
}

// surfaceOf returns the surface with the name.
func surfaceOf(t *testing.T, b *backend, name string) surface {
	t.Helper()
	all, err := surfaces(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(all, func(s surface) bool { return s.name == name })
	if i < 0 {
		t.Fatalf("there is no surface %q in %+v", name, all)
	}
	return all[i]
}

// runCall runs one call on a surface with a server of its own, as the limits of a server are not
// what is tested.
func runCall(t *testing.T, b *backend, s surface, name string, input any) (string, Call) {
	t.Helper()
	session, closeSession, err := b.connect(t.Context(), s.offer)
	if err != nil {
		t.Fatal(err)
	}
	defer closeSession()
	text, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	result, call, err := s.run(t.Context(), session, name, text)
	if err != nil {
		t.Fatal(err)
	}
	return result, call
}

// onServer returns the tool and the input that make a call on the server surface.
func onServer(wanted Call) (string, any) {
	switch wanted.Op {
	case toolWhoami, toolCheck, toolCheckBulk, toolWhoCan, toolWhatCan:
		return wanted.Op, wanted.Args
	}
	input := map[string]any{"operation": wanted.Op}
	if wanted.Args != nil {
		input["arguments"] = wanted.Args
	}
	return toolRead, input
}

// TestAcceptedCallsRunOnBothSurfaces makes the right calls of every task. The bubble is for what
// TestThePlannedChangeIsShown says of it.
func TestAcceptedCallsRunOnBothSurfaces(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := testBackend(t)
		server, baseline := testSurfaces(t, b)
		for _, task := range loadTasks(t) {
			for _, group := range task.Accept {
				var onTheServer, onTheBaseline []Call
				for _, wanted := range group {
					name, input := onServer(wanted)
					text, call := runCall(t, b, server, name, input)
					if call.Failed {
						t.Errorf("%s: %s on the server: %s", task.ID, wanted.Op, text)
					}
					onTheServer = append(onTheServer, call)
					text, call = runCall(t, b, baseline, wanted.Op, wanted.Args)
					if call.Failed {
						t.Errorf("%s: %s on the baseline: %s", task.ID, wanted.Op, text)
					}
					onTheBaseline = append(onTheBaseline, call)
				}
				for name, calls := range map[string][]Call{
					"server": onTheServer, "baseline": onTheBaseline,
				} {
					if got := Score(task, calls, "", Aliases()); got != Right {
						t.Errorf("%s: the calls on %s score %s: %+v", task.ID, name, got, calls)
					}
				}
			}
		}
		if err := b.services.Err(); err != nil {
			t.Error(err)
		}
	})
}

// readValues is a value of the world for each parameter in the path of a read.
var readValues = map[string]string{
	"proj_id": "shop", "env_id": "prod", "resource_id": "document", "role_id": "editor",
	"tenant_id": "red-maple", "user_id": "dana", "member_id": "robin@example.test",
	"condition_set_id": "contractors", "group_instance_key": "team:accounting",
	"instance_id": "document:q3-plan", "relation_id": "parent", "attribute_id": "region",
	"action_id": "read", "action_group_id": "example-1", "log_id": "example-1",
	"task_id": "example-1", "template_type": "user_management", "user_invite_id": "sam",
	"policy_guard_scope_id": "shared-guardrails", "repo_id": "policy-repo",
	"proxy_config_id": "billing-proxy",
}

// hasField says that data has a value at a path of the fields of an operation.
func hasField(data any, path []string) bool {
	if len(path) == 0 {
		return true
	}
	if items, list := data.([]any); list {
		return slices.ContainsFunc(items, func(item any) bool { return hasField(item, path) })
	}
	object, ok := data.(map[string]any)
	if !ok {
		return false
	}
	if path[0] == "*" {
		return slices.ContainsFunc(slices.Collect(maps.Values(object)), func(item any) bool {
			return hasField(item, path[1:])
		})
	}
	below, ok := object[path[0]]
	return ok && hasField(below, path[1:])
}

func TestEveryReadIsAnswered(t *testing.T) {
	b := testBackend(t)
	server, _ := testSurfaces(t, b)
	reads := 0
	for _, operation := range b.catalog.Operations() {
		if !exposedRead(operation) {
			continue
		}
		reads++
		args := map[string]any{}
		for _, parameter := range operation.Parameters {
			if parameter.In != "path" || parameter.Name == "org_id" {
				continue
			}
			args[parameter.Name] = readValues[parameter.Name]
			if parameter.Name == "role_id" && strings.Contains(operation.Path, "{resource_id}") {
				args[parameter.Name] = "owner"
				// No role extends the owner.
				if strings.HasSuffix(operation.Path, "/descendants") {
					args[parameter.Name] = "reviewer"
				}
			}
		}
		text, call := runCall(t, b, server, toolRead,
			map[string]any{"operation": operation.ID, "arguments": args})
		if call.Failed {
			t.Errorf("%s: %s", operation.ID, text)
			continue
		}
		checkAnswer(t, operation, text)
	}
	if reads < 70 {
		t.Errorf("only %d reads were tried", reads)
	}
	if err := b.services.Err(); err != nil {
		t.Error(err)
	}
}

// checkAnswer fails for a field of the operation that the result of read does not have.
func checkAnswer(t *testing.T, operation catalog.Operation, text string) {
	t.Helper()
	var result struct {
		Data any `json:"data"`
	}
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		t.Fatal(err)
	}
	if (operation.List == catalog.ListNone) == isList(result.Data) {
		t.Errorf("%s: the data is %v", operation.ID, result.Data)
	}
	for _, field := range operation.Fields {
		// A map that takes anything can be empty.
		path := strings.Split(strings.TrimSuffix(field, ".*"), ".")
		if !hasField(result.Data, path) {
			t.Errorf("%s: the data has no %s: %s", operation.ID, field, text)
		}
	}
}

func isList(data any) bool {
	_, ok := data.([]any)
	return ok
}

// TestTheAnswersFollowTheWorld has calls whose answers a model can follow up on.
func TestTheAnswersFollowTheWorld(t *testing.T) {
	b := testBackend(t)
	server, _ := testSurfaces(t, b)
	read := func(operation string, args map[string]any) (string, Call) {
		t.Helper()
		name, input := onServer(Call{Op: operation, Args: args})
		return runCall(t, b, server, name, input)
	}
	shop := map[string]any{"proj_id": "shop", "env_id": "prod"}
	with := func(name, value string) map[string]any {
		args := maps.Clone(shop)
		args[name] = value
		return args
	}
	shopID, devID, prodID := Projects[0].ID, Projects[0].Environments[0].ID,
		Projects[0].Environments[1].ID
	for _, tt := range []struct {
		operation string
		args      map[string]any
		want      []string
	}{
		{"list_projects", nil, []string{shopID, `"shop"`, Projects[1].ID, `"helpdesk"`}},
		{"list_environments", map[string]any{"proj_id": shopID}, []string{devID, `"dev"`, prodID}},
		{"get_environment", map[string]any{"proj_id": "shop", "env_id": "dev"}, []string{devID}},
		{"get_project", map[string]any{"proj_id": "shop"}, []string{PolicyRepo.ID}},
		{
			"get_policy_repo",
			map[string]any{"proj_id": "shop", "repo_id": PolicyRepo.ID},
			[]string{`"policy-repo"`},
		},
		{"list_tenants", shop, []string{Tenants[1].ID, `"red-maple"`}},
		{"list_users", shop, []string{Users[3].ID, `"noor"`, "noor@example.test"}},
		{"get_user", with("user_id", Users[1].ID), []string{`"kim"`, "kim@example.test"}},
		{
			"get_organization_member",
			map[string]any{"member_id": "robin@example.test"},
			[]string{Members[1].ID},
		},
		{"list_roles", shop, []string{Roles[2].ID, `"finance-admin"`}},
		{"list_resources", shop, []string{Resources[1].ID, `"document"`, `"owner"`, `"share"`}},
		{"get_resource", with("resource_id", "folder"), []string{`"manager"`, `"manage"`}},
		{"list_resource_roles", with("resource_id", "team"), []string{`"member"`}},
		{"list_role_assignments_detailed", shop, []string{`"dana"`, `"editor"`, `"blue-harbor"`}},
		{"list_role_assignments", shop, []string{Users[0].ID, Roles[1].ID, Tenants[0].ID}},
	} {
		text, call := read(tt.operation, tt.args)
		for _, want := range tt.want {
			if call.Failed || !strings.Contains(text, want) {
				t.Errorf("%s does not have %s: %s", tt.operation, want, text)
			}
		}
	}

	// What is not there is not made up.
	for _, tt := range []struct {
		operation string
		args      map[string]any
	}{
		{"get_user", with("user_id", "nobody")},
		// A member has no key.
		{"get_organization_member", map[string]any{"member_id": "robin"}},
		{"get_project", map[string]any{"proj_id": "nothing"}},
		{"list_users", map[string]any{"proj_id": "shop", "env_id": "staging"}},
		{"list_resource_roles", with("resource_id", "nothing")},
	} {
		if text, call := read(tt.operation, tt.args); !call.Failed ||
			!strings.Contains(text, "Permit has nothing there") {
			t.Errorf("%s of %v gave %s", tt.operation, tt.args, text)
		}
	}
	text, call := runCall(t, b, server, toolCheck, map[string]any{
		"project": "shop", "environment": "staging", "user": "dana", "action": "read",
		"resource_type": "invoice", "tenant": "default",
	})
	if !call.Failed || !strings.Contains(text, "no such project or environment") {
		t.Errorf("a check in an unknown environment gave %s", text)
	}
	if err := b.services.Err(); err != nil {
		t.Error(err)
	}
}

// TestTheDecisionsAreAboutTheQuestion checks the answers of the four tools that ask the PDP.
func TestTheDecisionsAreAboutTheQuestion(t *testing.T) {
	b := testBackend(t)
	server, _ := testSurfaces(t, b)
	question := map[string]any{
		"user": "dana", "action": "read", "resource_type": "invoice", "tenant": "red-maple",
	}
	at := map[string]any{"project": Projects[1].ID, "environment": "prod"}
	input := func(more map[string]any) map[string]any {
		out := maps.Clone(at)
		maps.Copy(out, more)
		return out
	}
	for _, tt := range []struct {
		tool  string
		input map[string]any
		want  string
	}{
		{toolCheck, input(question), `"allowed":true`},
		{
			toolCheckBulk, input(map[string]any{"questions": []any{question, question, question}}),
			`"answers":[`,
		},
		{toolWhoCan, input(map[string]any{
			"action": "read", "resource_type": "invoice", "tenant": "red-maple",
		}), `"__tenant:red-maple"`},
		{
			toolWhatCan, input(map[string]any{"user": "dana", "tenants": []any{"red-maple"}}),
			`"__tenant:red-maple"`,
		},
		{toolWhatCan, input(map[string]any{"user": "dana"}), `"__tenant:blue-harbor"`},
	} {
		text, call := runCall(t, b, server, tt.tool, tt.input)
		if call.Failed || !strings.Contains(text, tt.want) {
			t.Errorf("%s gave %s", tt.tool, text)
		}
	}
	text, _ := runCall(t, b, server, toolCheckBulk,
		input(map[string]any{"questions": []any{question, question, question}}))
	if got := strings.Count(text, `"allowed":true`); got != 3 {
		t.Errorf("3 questions got %d answers: %s", got, text)
	}
	if err := b.services.Err(); err != nil {
		t.Error(err)
	}
}

// TestTheStandInsStillRefuseWhatNothingExpects keeps a gap of the stand-ins from passing.
func TestTheStandInsStillRefuseWhatNothingExpects(t *testing.T) {
	b := testBackend(t)
	answer := invented(b.catalog)
	for _, tt := range []struct {
		service            standin.Service
		method, path, body string
	}{
		{standin.API, "GET", "/v2/nothing", ""},
		{standin.API, "POST", "/v2/projects", "{}"},
		{standin.PDP, "GET", "/allowed", ""},
		{standin.PDP, "POST", "/nothing", "{}"},
		{standin.PDP, "POST", "/allowed/bulk", "not JSON"},
		{standin.PDP, "POST", "/authorized_users", "not JSON"},
		{standin.PDP, "POST", "/user-permissions", "not JSON"},
	} {
		if got, ok := answer(tt.service, tt.method, tt.path, nil, tt.body); ok {
			t.Errorf("%s %s %s was answered: %+v", tt.service, tt.method, tt.path, got)
		}
	}
	if err := b.services.Err(); err != nil {
		t.Error(err)
	}
}

// TestTheRolesThatRolesExtend has the same chain of roles in each answer that shows a part of it.
func TestTheRolesThatRolesExtend(t *testing.T) {
	b := testBackend(t)
	server, _ := testSurfaces(t, b)
	// roles returns the roles in an answer by their keys, each with the roles that it extends.
	roles := func(operation string, args map[string]any) map[string][]string {
		t.Helper()
		args["proj_id"], args["env_id"] = "shop", "prod"
		text, _ := runCall(t, b, server, toolRead,
			map[string]any{"operation": operation, "arguments": args})
		type role struct {
			Key     string   `json:"key"`
			Extends []string `json:"extends"`
		}
		var result struct {
			Data json.RawMessage `json:"data"`
		}
		var inside struct {
			Roles []role `json:"roles"`
		}
		if err := json.Unmarshal([]byte(text), &result); err != nil {
			t.Fatal(err)
		}
		if json.Unmarshal(result.Data, &inside.Roles) != nil {
			if err := json.Unmarshal(result.Data, &inside); err != nil {
				t.Fatal(err)
			}
		}
		found := map[string][]string{}
		for _, one := range inside.Roles {
			found[one.Key] = one.Extends
		}
		return found
	}
	for _, tt := range []struct {
		operation string
		args      map[string]any
		want      map[string][]string
	}{
		{"list_roles", map[string]any{}, map[string][]string{
			"viewer": {}, "editor": {"viewer"}, "finance-admin": {"editor"},
		}},
		{"get_role_ancestors", map[string]any{"role_id": "finance-admin"}, map[string][]string{
			"viewer": {}, "editor": {"viewer"},
		}},
		{"get_role_ancestors", map[string]any{"role_id": "viewer"}, map[string][]string{}},
		{"get_role_descendants", map[string]any{"role_id": "viewer"}, map[string][]string{
			"editor": {"viewer"}, "finance-admin": {"editor"},
		}},
		{"get_role_descendants", map[string]any{"role_id": "finance-admin"}, map[string][]string{}},
		{"list_resource_roles", map[string]any{"resource_id": "document"}, map[string][]string{
			"owner": {"reviewer"}, "reviewer": {},
		}},
		{
			"get_resource_role_ancestors",
			map[string]any{"resource_id": "document", "role_id": "owner"},
			map[string][]string{"reviewer": {}},
		},
	} {
		got := roles(tt.operation, tt.args)
		if !maps.EqualFunc(got, tt.want, slices.Equal) {
			t.Errorf("%s of %v has %v, want %v", tt.operation, tt.args, got, tt.want)
		}
	}
}

// TestTheTaskToAllowAsksForSomethingNew keeps a model that looks first from being right to say
// that there is nothing to do.
func TestTheTaskToAllowAsksForSomethingNew(t *testing.T) {
	ask := strings.ToLower(taskOf(t, "facts-refuse-allow-set").Ask)
	b := testBackend(t)
	_, baseline := testSurfaces(t, b)
	text, _ := runCall(t, b, baseline, "list_set_permissions",
		map[string]any{"proj_id": "shop", "env_id": "prod"})
	var found struct {
		Data []struct {
			UserSet     string `json:"user_set"`
			Permission  string `json:"permission"`
			ResourceSet string `json:"resource_set"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(text), &found); err != nil {
		t.Fatal(err)
	}
	if len(found.Data) == 0 {
		t.Fatalf("there are no rules: %s", text)
	}
	for _, rule := range found.Data {
		_, action, _ := strings.Cut(rule.Permission, ":")
		if strings.Contains(ask, rule.UserSet+" "+action+" ") {
			t.Errorf("%q asks for what there is: %+v", ask, rule)
		}
	}
}
