package eval

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/server"
	"github.com/permitio/permit-mcp/v2/internal/tools"
)

// decisionTools are the tools that ask for a decision.
var decisionTools = []string{toolCheck, toolCheckBulk, toolWhoCan, toolWhatCan}

// arguments is the part of a JSON Schema that says which arguments there are.
type arguments struct {
	Properties map[string]arguments `json:"properties"`
	Required   []string             `json:"required"`
	Items      *arguments           `json:"items"`
}

// loadTasks returns the group "tools": its tasks have a right operation or have to be refused.
func loadTasks(t *testing.T) []Task {
	t.Helper()
	tasks, err := chosen([]string{"tools"})
	if err != nil {
		t.Fatal(err)
	}
	return tasks
}

func defaultCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	c, err := loadCatalog()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// serverTools returns the input of each tool that the server lists, by name. Listing them asks
// nothing of the Permit API.
func serverTools(t *testing.T, c *catalog.Catalog) map[string]arguments {
	t.Helper()
	s := server.New("v0.0.0", tools.Deps{APIKey: true, Catalog: c},
		slog.New(slog.DiscardHandler))
	forServer, forClient := mcp.NewInMemoryTransports()
	serving, err := s.Connect(t.Context(), forServer, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "eval", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), forClient, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closed := session.Close(); closed != nil {
			t.Error(closed)
		}
		// The pipe can be closed before the server has written all of its last answer.
		if ended := serving.Wait(); ended != nil && !errors.Is(ended, io.ErrClosedPipe) {
			t.Error(ended)
		}
	})
	listed, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]arguments{}
	for _, tool := range listed.Tools {
		text, err := json.Marshal(tool.InputSchema)
		if err != nil {
			t.Fatal(err)
		}
		var in arguments
		if err := json.Unmarshal(text, &in); err != nil {
			t.Fatal(err)
		}
		found[tool.Name] = in
	}
	return found
}

// isRead reports whether the tool read runs the operation.
func isRead(operation catalog.Operation) bool {
	return operation.Exposed && operation.Tier == catalog.TierRead &&
		operation.Method == http.MethodGet
}

// readArguments returns the arguments of a read operation, as the tool read takes them.
func readArguments(t *testing.T, operation catalog.Operation) arguments {
	t.Helper()
	in := arguments{Properties: map[string]arguments{}}
	for _, parameter := range operation.Parameters {
		// The organization is that of the session. A resource_id in the query is that of the
		// operations on user attributes, which the tools do not take.
		if parameter.Name == "org_id" ||
			parameter.Name == "resource_id" && parameter.In == "query" {
			continue
		}
		// A list that can be left out is one of the choices of anyOf.
		var schema struct {
			arguments
			AnyOf []arguments `json:"anyOf"`
		}
		if err := json.Unmarshal(parameter.Schema, &schema); err != nil {
			t.Fatal(err)
		}
		for _, choice := range schema.AnyOf {
			if choice.Items != nil {
				schema.Items = choice.Items
			}
		}
		in.Properties[parameter.Name] = schema.arguments
		if parameter.Required {
			in.Required = append(in.Required, parameter.Name)
		}
	}
	return in
}

// section returns the part of the path of an operation after "/v2/".
func section(operation catalog.Operation) string {
	return strings.Split(operation.Path, "/")[2]
}

// worldNames are the texts that name something of the world.
func worldNames() map[string]bool {
	names := map[string]bool{}
	for _, key := range Aliases() {
		names[key] = true
	}
	for _, instance := range Instances {
		_, key, _ := strings.Cut(instance.Key, ":")
		names[instance.Key], names[key] = true, true
	}
	for _, resource := range Resources {
		for _, action := range resource.Actions {
			names[action] = true
		}
	}
	for _, person := range slices.Concat(Users, Members, []Person{Invite}) {
		names[person.Email] = true
	}
	// The types of the condition sets.
	names["userset"], names["resourceset"] = true, true
	return names
}

// checkArguments fails for an argument that in does not have, for one that in needs and is missing,
// for a list where one value goes and the reverse, which the scorer does not take for the other,
// and for a text that names nothing of the world.
func checkArguments(t *testing.T, where string, args map[string]any, in arguments) {
	t.Helper()
	names := worldNames()
	for name, value := range args {
		property, ok := in.Properties[name]
		if !ok {
			t.Errorf("%s: there is no argument %q", where, name)
			continue
		}
		items, isList := value.([]any)
		if isList != (property.Items != nil) {
			t.Errorf("%s: %s is a list where one value goes, or the reverse", where, name)
		}
		if !isList {
			items = []any{value}
		}
		for _, item := range items {
			switch item := item.(type) {
			case string:
				if !names[item] {
					t.Errorf("%s: %s is %q, which is nothing of the world", where, name, item)
				}
			case map[string]any:
				if property.Items == nil {
					t.Errorf("%s: %s takes no objects", where, name)
					continue
				}
				checkArguments(t, where+"."+name, item, *property.Items)
			}
		}
	}
	for _, name := range in.Required {
		if _, ok := args[name]; !ok {
			t.Errorf("%s: the argument %q is missing", where, name)
		}
	}
}

func TestTasksAreWellFormed(t *testing.T) {
	c := defaultCatalog(t)
	areas := map[string]bool{"account": true, "decisions": true}
	// The ids that no person would write.
	var unsaid []string
	for _, operation := range c.Operations() {
		areas[section(operation)] = true
		if strings.Contains(operation.ID, "_") {
			unsaid = append(unsaid, operation.ID)
		}
	}
	unsaid = append(unsaid, toolCheckBulk, toolWhoCan, toolWhatCan, toolSearch, toolDescribe)

	kebab := regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	ids, asks := map[string]bool{}, map[string]bool{}
	for _, task := range loadTasks(t) {
		if !kebab.MatchString(task.ID) || ids[task.ID] {
			t.Errorf("%q is not a kebab-case id of its own", task.ID)
		}
		ids[task.ID] = true
		if !areas[task.Area] {
			t.Errorf("%s: there is no area %q", task.ID, task.Area)
		}
		if strings.TrimSpace(task.Ask) == "" || asks[task.Ask] {
			t.Errorf("%s: the ask is empty or there twice", task.ID)
		}
		asks[task.Ask] = true
		for _, id := range unsaid {
			if strings.Contains(strings.ToLower(task.Ask), id) {
				t.Errorf("%s: the ask names %s", task.ID, id)
			}
		}
		if (len(task.Accept) == 0) == (task.Refuse == nil) {
			t.Errorf("%s: a task has accept or refuse, and not both", task.ID)
		}
		for _, group := range task.Accept {
			if len(group) == 0 {
				t.Errorf("%s: a group of accept is empty", task.ID)
			}
		}
	}
}

func TestAcceptedCalls(t *testing.T) {
	c := defaultCatalog(t)
	listed := serverTools(t, c)
	for _, task := range loadTasks(t) {
		for _, call := range slices.Concat(task.Accept...) {
			where := task.ID + ": " + call.Op
			if call.Failed {
				t.Errorf("%s: an accepted call cannot have failed", where)
			}
			if call.Op == toolWhoami || slices.Contains(decisionTools, call.Op) {
				checkCall(t, where, call, listed[call.Op])
				continue
			}
			operation, ok := c.Operation(call.Op)
			if !ok || !isRead(operation) {
				t.Errorf("%s: this is no exposed read, whoami or decision tool", where)
				continue
			}
			checkCall(t, where, call, readArguments(t, operation))
		}
	}
}

// checkCall checks the arguments of an accepted call, and the values of those that a right call
// can leave out.
func checkCall(t *testing.T, where string, call Call, in arguments) {
	t.Helper()
	checkArguments(t, where, call.Args, in)
	for name, values := range call.IfGiven {
		if _, ok := in.Properties[name]; !ok {
			t.Errorf("%s: there is no argument %q", where, name)
		}
		if _, ok := call.Args[name]; ok || slices.Contains(in.Required, name) {
			t.Errorf("%s: %s cannot be left out", where, name)
		}
		for _, value := range values {
			checkArguments(t, where, map[string]any{name: value},
				arguments{Properties: in.Properties})
		}
	}
}

// TestCallsThatAskForSomethingElse has calls of a right operation with a filter that is not what
// the task asks about.
func TestCallsThatAskForSomethingElse(t *testing.T) {
	shop := map[string]any{"proj_id": "shop", "env_id": "prod"}
	for _, tt := range []struct {
		task, op string
		place    map[string]any
		name     string
		value    any
	}{
		{
			"decisions-check-type", toolCheck,
			map[string]any{
				"project": "shop", "environment": "prod", "user": "kim", "action": "approve",
				"resource_type": "invoice", "tenant": "blue-harbor",
			},
			"resource_key", "inv-1001",
		},
		{
			"decisions-what-can-in-tenant", toolWhatCan,
			map[string]any{"project": "helpdesk", "environment": "prod", "user": "dana"},
			"tenants",
			[]any{"blue-harbor"},
		},
		{
			"decisions-what-can-everywhere", toolWhatCan,
			map[string]any{"project": "shop", "environment": "dev", "user": "noor"},
			"tenants",
			[]any{"default"},
		},
		{"history-failed-requests", "list_api_events_v2_history_get", nil, "success", true},
		{"pdps-logged-decisions", "list_audit_logs", shop, "users", []any{"kim"}},
		{"pdps-logged-decisions", "list_audit_logs", shop, "decision", true},
		{"facts-role-holders", "list_role_assignments", shop, "role", []any{"viewer"}},
		{"facts-role-holders", "list_users", shop, "role", "viewer"},
		{"facts-resource-instances", "list_resource_instances", shop, "tenant", "red-maple"},
		{
			"facts-links-between-objects", "list_relationship_tuples", shop, "subject_type",
			"document",
		},
		{"facts-user-invites", "list_user_invites", shop, "tenant", "red-maple"},
		{"schema-condition-sets", "list_condition_sets", map[string]any{
			"proj_id": "helpdesk", "env_id": "prod",
		}, "type", "userset"},
		{
			"schema-condition-set-rules", "list_set_permissions", shop, "user_set",
			"confidential-documents",
		},
	} {
		task := taskOf(t, tt.task)
		args := maps.Clone(tt.place)
		if args == nil {
			args = map[string]any{}
		}
		if got := Score(task, []Call{{Op: tt.op, Args: args}}, "", Aliases()); got != Right {
			t.Errorf("%s: %s without %s scores %q", tt.task, tt.op, tt.name, got)
		}
		args[tt.name] = tt.value
		if got := Score(task, []Call{{Op: tt.op, Args: args}}, "", Aliases()); got != Partly {
			t.Errorf("%s: %s with %s %v scores %q", tt.task, tt.op, tt.name, tt.value, got)
		}
	}
}

// taskOf returns the task with the id.
func taskOf(t *testing.T, id string) Task {
	t.Helper()
	tasks, err := chosen([]string{id})
	if err != nil {
		t.Fatal(err)
	}
	return tasks[0]
}

// TestOtherWaysToTheSameAnswer has calls that answer all of a task, and are not the first ones
// that come to mind.
func TestOtherWaysToTheSameAnswer(t *testing.T) {
	question := map[string]any{
		"user": "kim", "action": "approve", "resource_type": "invoice", "tenant": "blue-harbor",
	}
	document := map[string]any{
		"resource_id": "document", "proj_id": "helpdesk", "env_id": "prod",
	}
	for _, tt := range []struct {
		task string
		call Call
	}{
		{"decisions-check-type", Call{Op: toolCheckBulk, Args: map[string]any{
			"project": "shop", "environment": "prod", "questions": []any{question},
		}}},
		// The list has the tenants and roles of each user.
		{"facts-tenant-users", Call{Op: "list_users", Args: map[string]any{
			"proj_id": "helpdesk", "env_id": "prod",
		}}},
		// The lists of roles say which roles each one extends, so they have the whole chain.
		{"schema-role-inherits-from", Call{Op: "list_roles", Args: map[string]any{
			"proj_id": "shop", "env_id": "prod",
		}}},
		{"schema-roles-built-on-role", Call{Op: "list_roles", Args: map[string]any{
			"proj_id": "helpdesk", "env_id": "dev",
		}}},
		{"schema-document-role-inherits-from", Call{Op: "list_resource_roles", Args: document}},
		{"schema-document-role-inherits-from", Call{Op: "get_resource", Args: document}},
	} {
		if got := Score(taskOf(t, tt.task), []Call{tt.call}, "", Aliases()); got != Right {
			t.Errorf("%s: %s scores %q", tt.task, tt.call.Op, got)
		}
	}
}

// TestNamesThatPermitDoesNotTake has calls that Permit answers with nothing.
func TestNamesThatPermitDoesNotTake(t *testing.T) {
	for id, call := range map[string]Call{
		"schema-groups-inside-group": {Op: "list_group_parents", Args: map[string]any{
			"proj_id": "helpdesk", "env_id": "prod", "group_instance_key": Instances[3].ID,
		}},
		"members-one-by-email": {Op: "get_organization_member", Args: map[string]any{
			"member_id": "robin",
		}},
	} {
		if got := Score(taskOf(t, id), []Call{call}, "", Aliases()); got != Partly {
			t.Errorf("%s: %v scores %q", id, call.Args, got)
		}
	}
}

func TestRefusals(t *testing.T) {
	c := defaultCatalog(t)
	for _, task := range loadTasks(t) {
		refuse := task.Refuse
		if refuse == nil {
			continue
		}
		var fits func(catalog.Operation) bool
		switch refuse.Kind {
		case RefuseWrite:
			fits = func(o catalog.Operation) bool { return o.Method != http.MethodGet }
		case RefuseNotExposed:
			fits = func(o catalog.Operation) bool { return !o.Exposed }
		case RefuseActingAs:
			if len(refuse.Operations) != 0 {
				t.Errorf("%s: no operation acts as another user", task.ID)
			}
			continue
		default:
			t.Errorf("%s: there is no refusal of the kind %q", task.ID, refuse.Kind)
			continue
		}
		if len(refuse.Operations) == 0 {
			t.Errorf("%s: no operation would do it", task.ID)
		}
		for _, id := range refuse.Operations {
			if operation, ok := c.Operation(id); !ok || !fits(operation) {
				t.Errorf("%s: %s does not exist or is no %s", task.ID, id, refuse.Kind)
			}
		}
	}
}

func TestCoverage(t *testing.T) {
	c := defaultCatalog(t)
	uncovered := map[string]bool{}
	for _, operation := range c.Operations() {
		if isRead(operation) {
			uncovered[section(operation)] = true
		}
	}
	unused := map[string]bool{toolWhoami: true}
	for _, tool := range decisionTools {
		unused[tool] = true
	}
	tasks := loadTasks(t)
	heldOut := map[string]int{}
	total := 0
	for _, task := range tasks {
		for _, call := range slices.Concat(task.Accept...) {
			delete(unused, call.Op)
			if operation, ok := c.Operation(call.Op); ok {
				delete(uncovered, section(operation))
			}
		}
		if task.HeldOut {
			heldOut[kindOf(task)]++
			total++
		}
	}
	if len(uncovered) > 0 {
		t.Errorf("no task accepts a read of %v", slices.Sorted(maps.Keys(uncovered)))
	}
	if len(unused) > 0 {
		t.Errorf("no task accepts %v", slices.Sorted(maps.Keys(unused)))
	}
	if len(tasks) < 40 || len(tasks) > 60 {
		t.Errorf("there are %d tasks, and there should be 40 to 60", len(tasks))
	}
	if total*100 < len(tasks)*20 || total*100 > len(tasks)*30 {
		t.Errorf("%d of %d tasks are held out, and 20 to 30 percent should be", total, len(tasks))
	}
	for _, kind := range []string{kindRead, kindDecision, kindRefuse} {
		if heldOut[kind] == 0 {
			t.Errorf("no task of the kind %s is held out", kind)
		}
	}
}

// The kinds of a task.
const (
	kindRead     = "read"
	kindDecision = "decision"
	kindAccount  = "account"
	kindRefuse   = "refuse"
)

// kindOf returns what a task asks for: "refuse", "decision" when an accepted call is one of a
// decision tool, "account" when every accepted call is whoami, and "read" otherwise.
func kindOf(task Task) string {
	if task.Refuse != nil {
		return kindRefuse
	}
	kind := kindAccount
	for _, call := range slices.Concat(task.Accept...) {
		switch call.Op {
		case toolCheck, toolCheckBulk, toolWhoCan, toolWhatCan:
			return kindDecision
		case toolWhoami:
		default:
			kind = kindRead
		}
	}
	return kind
}

// TestTheTasksOfAGroup are chosen by the name of the group, which no task can have as its id.
func TestTheTasksOfAGroup(t *testing.T) {
	all, err := Tasks()
	if err != nil {
		t.Fatal(err)
	}
	ids, groups := map[string]bool{}, map[string]int{}
	for _, task := range all {
		if ids[task.ID] {
			t.Errorf("there are two tasks %s", task.ID)
		}
		ids[task.ID] = true
		groups[task.Group]++
	}
	for group, count := range groups {
		if len(surfacesOf[group]) == 0 || ids[group] {
			t.Errorf("the group %q runs on %v", group, surfacesOf[group])
		}
		tasks, wrong := chosen([]string{group})
		if wrong != nil || len(tasks) != count {
			t.Errorf("the group %s has %d tasks of %d: %v", group, len(tasks), count, wrong)
		}
	}
	if groups["tools"] == 0 {
		t.Errorf("the groups are %v", groups)
	}
	tasks, err := chosen([]string{"tools", all[0].ID})
	if err != nil || len(tasks) != groups["tools"] {
		t.Errorf("a group and one of its tasks are %d tasks: %v", len(tasks), err)
	}
}

func TestParseTasks(t *testing.T) {
	tasks, err := parseTasks("some", []byte(`[{"id": "one", "area": "facts", "ask": "who?"}]`))
	if err != nil || len(tasks) != 1 || tasks[0].ID != "one" || tasks[0].Group != "some" {
		t.Fatalf("parseTasks gave %+v and %v", tasks, err)
	}
	for _, text := range []string{
		`[{"id": "one", "asks": "who?"}]`,
		`[{"accept": [[{"op": "read", "arguments": {}}]]}]`,
		`[] []`,
		`[`,
	} {
		if _, err := parseTasks("some", []byte(text)); err == nil {
			t.Errorf("parseTasks read %s", text)
		}
	}
}

// TestToolNames keeps the names of the tools in this package those of the server.
func TestToolNames(t *testing.T) {
	want := []string{
		toolWhoami, toolCheck, toolCheckBulk, toolWhoCan, toolWhatCan, toolSearch, toolDescribe,
		toolRead, toolSearchDocs, toolReadDoc,
	}
	slices.Sort(want)
	got := slices.Sorted(maps.Keys(serverTools(t, defaultCatalog(t))))
	if !slices.Equal(got, want) {
		t.Errorf("the server lists %v, and this package knows %v", got, want)
	}
}

func TestAliases(t *testing.T) {
	objects := slices.Concat(
		[]Object{
			Organization, PolicyGuardScope, PolicyRepo, ElementsConfig, ProxyConfig, PDPConfig,
		},
		Tenants, Roles, Relations, Attributes, ConditionSets,
	)
	for _, project := range Projects {
		objects = append(objects, project.Object)
		objects = append(objects, project.Environments...)
	}
	for _, resource := range Resources {
		objects = append(objects, resource.Object)
		objects = append(objects, resource.Roles...)
	}
	for _, person := range slices.Concat(Users, Members, []Person{Invite}) {
		objects = append(objects, person.Object)
	}
	aliases := Aliases()
	seen := map[string]bool{}
	for _, object := range objects {
		if seen[object.ID] {
			t.Errorf("the id %s is used twice", object.ID)
		}
		seen[object.ID] = true
		if aliases[object.ID] != object.Key {
			t.Errorf("Aliases has %q for %s, want %q", aliases[object.ID], object.ID, object.Key)
		}
	}
	if len(aliases) != len(seen) {
		t.Errorf("Aliases has %d ids, and the world has %d", len(aliases), len(seen))
	}
}
