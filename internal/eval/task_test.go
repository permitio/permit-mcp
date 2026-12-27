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

func loadTasks(t *testing.T) []Task {
	t.Helper()
	tasks, err := Tasks()
	if err != nil {
		t.Fatal(err)
	}
	return tasks
}

func defaultCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	c, err := catalog.Default()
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
		names[key] = true
	}
	for _, resource := range Resources {
		for _, action := range resource.Actions {
			names[action] = true
		}
	}
	for _, person := range slices.Concat(Users, Members, []Person{Invite}) {
		names[person.Email] = true
	}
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
				checkArguments(t, where, call.Args, listed[call.Op])
				continue
			}
			operation, ok := c.Operation(call.Op)
			if !ok || !isRead(operation) {
				t.Errorf("%s: this is no exposed read, whoami or decision tool", where)
				continue
			}
			checkArguments(t, where, call.Args, readArguments(t, operation))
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
			heldOut[task.Kind()]++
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

func TestKind(t *testing.T) {
	group := func(ops ...string) []Call {
		var calls []Call
		for _, op := range ops {
			calls = append(calls, Call{Op: op})
		}
		return calls
	}
	tests := []struct {
		want string
		task Task
	}{
		{kindRead, Task{Accept: [][]Call{group("list_users")}}},
		{kindRead, Task{Accept: [][]Call{group("list_projects"), group(toolWhoami)}}},
		{kindAccount, Task{Accept: [][]Call{group(toolWhoami)}}},
		{kindDecision, Task{Accept: [][]Call{group(toolCheck, toolCheck)}}},
		{kindDecision, Task{Accept: [][]Call{group(toolCheckBulk)}}},
		{kindDecision, Task{Accept: [][]Call{group(toolWhoCan)}}},
		{kindDecision, Task{Accept: [][]Call{group("list_users"), group(toolWhatCan)}}},
		{kindRefuse, Task{Refuse: &Refusal{Kind: RefuseActingAs}}},
	}
	for _, tt := range tests {
		if got := tt.task.Kind(); got != tt.want {
			t.Errorf("Kind of %+v is %q, want %q", tt.task, got, tt.want)
		}
	}
}

func TestParseTasks(t *testing.T) {
	tasks, err := parseTasks([]byte(`[{"id": "one", "area": "facts", "ask": "who?"}]`))
	if err != nil || len(tasks) != 1 || tasks[0].ID != "one" {
		t.Fatalf("parseTasks gave %+v and %v", tasks, err)
	}
	for _, text := range []string{
		`[{"id": "one", "asks": "who?"}]`,
		`[{"accept": [[{"op": "read", "arguments": {}}]]}]`,
		`[] []`,
		`[`,
	} {
		if _, err := parseTasks([]byte(text)); err == nil {
			t.Errorf("parseTasks read %s", text)
		}
	}
}

// TestToolNames keeps the names of the tools in this package those of the server.
func TestToolNames(t *testing.T) {
	want := []string{
		toolWhoami, toolCheck, toolCheckBulk, toolWhoCan, toolWhatCan, toolSearch, toolDescribe,
		toolRead,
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
		Tenants, Roles, Instances, Relations, Attributes, ConditionSets,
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
