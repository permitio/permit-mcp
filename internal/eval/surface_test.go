package eval

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func toolNames(s surface) []string {
	names := make([]string, len(s.tools))
	for i, tool := range s.tools {
		names[i] = tool.Name
	}
	return names
}

// schemaOf returns the input schema of a tool of the surface.
func schemaOf(t *testing.T, s surface, name string) map[string]any {
	t.Helper()
	for _, tool := range s.tools {
		if tool.Name != name {
			continue
		}
		if tool.Description == "" {
			t.Errorf("%s of the %s surface has no description", name, s.name)
		}
		var schema map[string]any
		if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
			t.Fatal(err)
		}
		if schema["type"] != "object" {
			t.Errorf("%s of the %s surface takes %v", name, s.name, schema["type"])
		}
		return schema
	}
	t.Fatalf("the %s surface has no %s", s.name, name)
	return nil
}

func TestTheToolsOfTheSurfaces(t *testing.T) {
	b := testBackend(t)
	server, baseline := testSurfaces(t, b)

	got := toolNames(server)
	slices.Sort(got)
	want := []string{
		toolCheck, toolCheckBulk, toolDescribe, toolRead, toolSearch, toolWhatCan, toolWhoCan,
		toolWhoami,
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("the server surface has %v, want %v", got, want)
	}
	if !strings.Contains(server.system, "with search_operations") {
		t.Errorf("the server surface says %q", server.system)
	}
	for _, name := range got {
		schemaOf(t, server, name)
	}

	want = []string{toolCheck, toolCheckBulk, toolWhatCan, toolWhoCan, toolWhoami}
	for _, operation := range b.catalog.Operations() {
		if exposedRead(operation) {
			want = append(want, operation.ID)
		}
	}
	got = toolNames(baseline)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("the baseline surface has %v, want %v", got, want)
	}
	// What the model API takes: these names, and no choice of schemas at the top.
	valid := regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	for _, name := range got {
		schema := schemaOf(t, baseline, name)
		for _, keyword := range []string{"anyOf", "oneOf", "allOf"} {
			if _, ok := schema[keyword]; ok || !valid.MatchString(name) {
				t.Errorf("the model API does not take %s: %v", name, schema)
			}
		}
	}
	for _, name := range []string{"search_operations", "describe_operation", " read,"} {
		if strings.Contains(baseline.system, name) {
			t.Errorf("the baseline surface names %s: %q", name, baseline.system)
		}
	}
	sentence := " For anything else at Permit, find an operation with search_operations, get its" +
		" input with describe_operation, and run it with read, which changes nothing."
	if baseline.system != strings.Replace(server.system, sentence, "", 1) {
		t.Errorf("the baseline surface says %q", baseline.system)
	}

	schema := schemaOf(t, baseline, "get_user")
	properties, _ := schema["properties"].(map[string]any)
	for _, name := range []string{"proj_id", "env_id", "user_id", "organization_id"} {
		if _, ok := properties[name]; !ok {
			t.Errorf("get_user takes no %s: %v", name, schema)
		}
	}
	required, _ := schema["required"].([]any)
	if len(required) != 3 || slices.Contains(required, any("organization_id")) {
		t.Errorf("get_user needs %v", required)
	}
}

func TestTheNormalizedCalls(t *testing.T) {
	b := testBackend(t)
	server, baseline := testSurfaces(t, b)
	args := map[string]any{"proj_id": "shop"}
	for name, tt := range map[string]struct {
		surface surface
		tool    string
		input   any
		op      string
		args    map[string]any
		failed  bool
	}{
		"a read": {
			server, toolRead,
			map[string]any{"operation": "get_project", "arguments": args},
			"get_project", args, false,
		},
		"a read of no operation": {server, toolRead, map[string]any{}, toolRead, nil, true},
		"another tool of the server": {
			server, toolSearch,
			map[string]any{"query": "users"},
			toolSearch,
			map[string]any{"query": "users"},
			false,
		},
		"a tool that there is not":   {server, "get_project", args, "get_project", args, true},
		"an input that is no object": {server, toolWhoami, []any{1}, toolWhoami, nil, true},
		"an operation of the baseline, in an organization": {
			baseline, "get_project",
			map[string]any{"proj_id": "shop", "organization_id": Organization.ID},
			"get_project", args, false,
		},
		"a tool of the server that the baseline has not": {
			baseline, toolSearch,
			map[string]any{"query": "users"},
			toolSearch,
			map[string]any{"query": "users"},
			true,
		},
		"an operation with a wrong argument": {
			baseline, "get_project",
			map[string]any{"nothing": "x"},
			"get_project",
			map[string]any{"nothing": "x"},
			true,
		},
		"an operation of the baseline without an input": {
			baseline, "list_projects", nil, "list_projects", map[string]any{}, false,
		},
		"a decision tool of the baseline": {
			baseline, toolWhoami, map[string]any{}, toolWhoami, map[string]any{}, false,
		},
	} {
		text, call := runCall(t, b, tt.surface, tt.tool, tt.input)
		got, err := json.Marshal(call)
		if err != nil {
			t.Fatal(err)
		}
		want, err := json.Marshal(Call{Op: tt.op, Args: tt.args, Failed: tt.failed})
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(want) || text == "" {
			t.Errorf("%s is %s, want %s, and told %q", name, got, want, text)
		}
	}
}

// TestACallThatEndsWithTheRun is not the failure of the model.
func TestACallThatEndsWithTheRun(t *testing.T) {
	b := testBackend(t)
	server, _ := testSurfaces(t, b)
	session, closeSession, err := b.connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer closeSession()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, _, err = server.run(ctx, session, toolWhoami, json.RawMessage(`{}`))
	if !errors.Is(err, context.Canceled) {
		t.Errorf("run of a canceled context gave %v", err)
	}
}

func TestBaselineInstructions(t *testing.T) {
	got, err := withoutDiscovery("A. For anything else at Permit, do it, which changes nothing. B.")
	if err != nil || got != "A. B." {
		t.Errorf("got %q, %v", got, err)
	}
	for _, text := range []string{
		"A. B.", "A. For anything else at Permit, do it. B.",
		"which changes nothing. For anything else at Permit",
	} {
		if got, err := withoutDiscovery(text); err == nil {
			t.Errorf("%q gave %q", text, got)
		}
	}
}

// TestTheStandInsGetNoWrite keeps the surfaces to what reads and decides.
func TestTheStandInsGetNoWrite(t *testing.T) {
	b := testBackend(t)
	_, baseline := testSurfaces(t, b)
	runCall(t, b, baseline, "list_projects", map[string]any{})
	for _, request := range b.services.Requests() {
		if request.Service == "api" && request.Method != http.MethodGet {
			t.Errorf("the Permit API got %s %s", request.Method, request.Path)
		}
	}
}
