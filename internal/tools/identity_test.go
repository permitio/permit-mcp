package tools_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/tools"
)

// allowedIdentityInputs lists, by tool, the inputs that may name a user because the user is the
// subject of a question and not who asks it. An input is written as its path in the input schema
// of the tool, such as /properties/checks/items/properties/user, and only that input is allowed.
var allowedIdentityInputs = map[string][]string{
	"check":      {"/properties/user"},
	"check_bulk": {"/properties/questions/items/properties/user"},
	"what_can":   {"/properties/user"},
}

// allowedOpenInputs lists, in the same way, the objects in the inputs that take names which their
// schema does not list. A name of an acting identity could pass there without being seen.
var allowedOpenInputs = map[string][]string{
	// What read and plan_change take depends on the operation. Before they do anything else, their
	// handlers check the arguments against the input schema of the operation, which allows no
	// other names.
	"read":        {"/properties/arguments"},
	"plan_change": {"/properties/arguments"},
	// The tools that apply a plan check them in the same way. They also have to be those that the
	// same caller planned with.
	"apply_data_change":   {"/properties/arguments"},
	"apply_policy_change": {"/properties/arguments"},
	"apply_delete":        {"/properties/arguments"},
	"apply_admin_change":  {"/properties/arguments"},
}

// TestNoToolTakesAUser checks every tool that Register registers: the acting user comes from how
// the server authenticated its caller, so no input may name one.
func TestNoToolTakesAUser(t *testing.T) {
	s := newServer()
	// With an API key every tool is listed, and with Changes also those that change something.
	tools.Register(s, tools.Deps{APIKey: true, Changes: &tools.Changes{}})
	listed := listTools(t, s)
	for _, problem := range inputProblems(listed, allowedIdentityInputs, allowedOpenInputs) {
		t.Error(problem)
	}
}

// inputProblems returns, in order, what is wrong with the inputs of the tools and with the entries
// of the two allow-lists.
func inputProblems(
	listed []*mcp.Tool,
	allowedIdentities, allowedOpen map[string][]string,
) []string {
	identities, open := map[string][]string{}, map[string][]string{}
	for _, tool := range listed {
		var found inputs
		found.look(tool.InputSchema, "")
		identities[tool.Name], open[tool.Name] = found.identities, found.open
	}
	problems := slices.Concat(
		notAllowed(identities, allowedIdentities, " names an acting identity"),
		notAllowed(open, allowedOpen, " must set additionalProperties to false"),
	)
	slices.Sort(problems)
	return problems
}

// notAllowed returns a problem for each path in found that is not in allowed, and for each entry of
// allowed that is not in found. Both have the paths by the name of their tool.
func notAllowed(found, allowed map[string][]string, problem string) []string {
	var problems []string
	for tool, paths := range found {
		for _, path := range paths {
			if !slices.Contains(allowed[tool], path) {
				problems = append(problems,
					tool+": "+cmp.Or(path, "the input object")+problem)
			}
		}
	}
	for tool, paths := range allowed {
		if len(paths) == 0 {
			problems = append(problems, tool+": the entry in the allow-list names no input")
		}
		for _, path := range paths {
			if !slices.Contains(found[tool], path) {
				problems = append(problems,
					tool+": the allowed input "+path+" does not exist or needs no entry")
			}
		}
	}
	return problems
}

// inputs are the paths of what is found in the input schema of a tool.
type inputs struct {
	// identities are the inputs whose names are for an acting identity.
	identities []string
	// open are the objects that take names which their schema does not list.
	open []string
}

// look adds what is in schema, at any depth. The path of schema itself is at.
func (found *inputs) look(schema any, at string) {
	switch schema := schema.(type) {
	case []any:
		for i, item := range schema {
			found.look(item, fmt.Sprintf("%s/%d", at, i))
		}
	case map[string]any:
		if isOpen(schema) {
			found.open = append(found.open, at)
		}
		for keyword, value := range schema {
			path := at + "/" + keyword
			switch keyword {
			case "const", "default", "enum", "examples":
				// These hold values, not schemas.
			case "properties", "patternProperties", "$defs", "definitions", "dependentSchemas":
				byName, ok := value.(map[string]any)
				if !ok {
					continue
				}
				isInput := keyword == "properties" || keyword == "patternProperties"
				for name, named := range byName {
					if isInput && namesIdentity(name) {
						found.identities = append(found.identities, path+"/"+name)
					}
					if takesAnything(named) {
						found.open = append(found.open, path+"/"+name)
					}
					found.look(named, path+"/"+name)
				}
			default:
				if keyword == "items" && takesAnything(value) {
					found.open = append(found.open, path)
				}
				found.look(value, path)
			}
		}
	}
}

// isOpen reports whether schema is that of an object which takes names that it does not list.
func isOpen(schema map[string]any) bool {
	types, _ := schema["type"].([]any)
	_, named := schema["properties"]
	isObject := named || schema["type"] == "object" || slices.Contains(types, any("object"))
	return isObject && schema["additionalProperties"] != false
}

// takesAnything reports whether schema says nothing about the type of a value, as that of a Go any
// does not. The value can be an object then, with any names.
func takesAnything(schema any) bool {
	keywords, ok := schema.(map[string]any)
	if !ok {
		return schema == true
	}
	for _, keyword := range []string{"type", "properties", "enum", "$ref"} {
		if _, says := keywords[keyword]; says {
			return false
		}
	}
	return true
}

var (
	camelCase = regexp.MustCompile(`([a-z0-9])([A-Z])`)
	separator = regexp.MustCompile(`[^a-z0-9]+`)
	// userSet is a user set, which is a group in a policy and not a user.
	userSet  = regexp.MustCompile(`user_?sets?(_|$)`)
	identity = regexp.MustCompile(`user|member|subject|principal|caller|impersonat|on_?behalf` +
		`|(request|perform)([eo]r|ed_?by)|(^|_)act(or|ing)|(^|_)(acts?|run)_?as(_|$)` +
		`|(^|_)e?mail|(^|_)(sub|identity)(_|$)`)
)

// namesIdentity reports whether the name of an input is one for an acting identity, in any case
// and with any separator. It reports every name that speaks of a user, except for a user set.
func namesIdentity(name string) bool {
	snake := strings.ToLower(camelCase.ReplaceAllString(name, "${1}_${2}"))
	snake = separator.ReplaceAllString(snake, "_")
	return identity.MatchString(userSet.ReplaceAllString(snake, "_"))
}

func newServer() *mcp.Server {
	return mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
}

// listTools returns the tools of s as a client that connects to it sees them.
func listTools(t *testing.T, s *mcp.Server) []*mcp.Tool {
	t.Helper()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := s.Connect(t.Context(), serverTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), clientTransport, nil)
	if err != nil {
		t.Fatal(err)
	}
	var listed []*mcp.Tool
	for tool, err := range session.Tools(t.Context(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		listed = append(listed, tool)
	}
	if err := session.Close(); err != nil {
		t.Error(err)
	}
	// The client can close before it has read the newline that ends the last answer.
	if err := serverSession.Wait(); err != nil && !errors.Is(err, io.ErrClosedPipe) {
		t.Error(err)
	}
	return listed
}

// addTool returns a function that adds a tool named planted. Its input schema is the one that
// mcp.AddTool infers from In, or schema when that is not empty.
func addTool[In any](schema string) func(*mcp.Server) {
	return func(s *mcp.Server) {
		tool := &mcp.Tool{Name: "planted"}
		if schema != "" {
			tool.InputSchema = json.RawMessage(schema)
		}
		mcp.AddTool(s, tool,
			func(context.Context, *mcp.CallToolRequest, In) (*mcp.CallToolResult, any, error) {
				return nil, nil, nil
			})
	}
}

type (
	goodInput struct {
		UserSet  string `json:"user_set"`
		Resource string `json:"resource"`
		Role     string `json:"role"`
		Tenant   string `json:"tenant"`
	}
	userInput struct {
		User     string `json:"user"`
		Resource string `json:"resource"`
	}
	nestedInput struct {
		Context struct {
			OnBehalfOf string `json:"onBehalfOf"`
		} `json:"context"`
	}
	itemInput struct {
		Checks []userInput `json:"checks"`
	}
	mapInput struct {
		Checks map[string]userInput `json:"checks"`
	}
	openInput struct {
		Operation string         `json:"operation"`
		Arguments map[string]any `json:"arguments"`
	}
	anyInput struct {
		Filter any   `json:"filter"`
		Told   any   `json:"told"   jsonschema:"what to look for"`
		List   []any `json:"list"`
	}
)

func TestInputProblems(t *testing.T) {
	const (
		open    = " must set additionalProperties to false"
		closed  = "planted: the input object" + open
		item    = "/properties/checks/items/properties/user"
		named   = " names an acting identity"
		badUser = "planted: /properties/user" + named
	)
	tests := []struct {
		name    string
		add     func(*mcp.Server)
		allowed map[string][]string
		// allowedOpen is the allow-list of the open objects.
		allowedOpen map[string][]string
		want        []string
	}{
		{name: "good", add: addTool[goodInput]("")},
		{name: "no input", add: addTool[struct{}]("")},
		{name: "top level", add: addTool[userInput](""), want: []string{badUser}},
		{
			name: "nested object",
			add:  addTool[nestedInput](""),
			want: []string{"planted: /properties/context/properties/onBehalfOf" + named},
		},
		{
			name: "array item",
			add:  addTool[itemInput](""),
			want: []string{"planted: " + item + named},
		},
		{
			name: "value of a map",
			add:  addTool[mapInput](""),
			want: []string{
				"planted: /properties/checks" + open,
				"planted: /properties/checks/additionalProperties/properties/user" + named,
			},
		},
		{
			name: "definitions, alternatives and patterns",
			add: addTool[map[string]any](`{
				"type": "object",
				"additionalProperties": false,
				"properties": {"check": {"$ref": "#/$defs/check"}},
				"patternProperties": {"^actor$": {"type": "string"}},
				"$defs": {"check": {"properties": {"subject": {"type": "string"}}}},
				"allOf": [{"anyOf": [{"oneOf": [
					{"properties": {"requester": {"type": "string"}}}
				]}]}]
			}`),
			want: []string{
				"planted: /$defs/check" + open,
				"planted: /$defs/check/properties/subject" + named,
				"planted: /allOf/0/anyOf/0/oneOf/0" + open,
				"planted: /allOf/0/anyOf/0/oneOf/0/properties/requester" + named,
				"planted: /patternProperties/^actor$" + named,
			},
		},
		{
			// A property may have the name of a keyword, and a definition is not an input.
			name: "names that are not inputs",
			add: addTool[map[string]any](`{
				"type": "object",
				"additionalProperties": false,
				"properties": {
					"default": {
						"type": "object", "additionalProperties": false,
						"properties": {"user": {"type": "string"}}
					},
					"query": {
						"enum": [{"properties": {"user": 1}}],
						"default": {"properties": {"user": 1}}
					}
				},
				"$defs": {"user": {"type": "string"}}
			}`),
			want: []string{"planted: /properties/default/properties/user" + named},
		},
		{name: "any input", add: addTool[any](""), want: []string{closed}},
		{name: "free-form input", add: addTool[map[string]any](""), want: []string{closed}},
		{
			name: "free-form object in the input",
			add:  addTool[openInput](""),
			want: []string{"planted: /properties/arguments" + open},
		},
		{
			name: "inputs of any type",
			add:  addTool[anyInput](""),
			want: []string{
				"planted: /properties/filter" + open, "planted: /properties/list/items" + open,
				"planted: /properties/told" + open,
			},
		},
		{
			name: "input that is defined elsewhere and of any type",
			add: addTool[map[string]any](`{
				"type": "object",
				"additionalProperties": false,
				"properties": {"filter": {"$ref": "#/$defs/filter"}},
				"$defs": {"filter": {"description": "what to look for"}}
			}`),
			want: []string{"planted: /$defs/filter" + open},
		},
		{
			name: "objects at any depth that take other names",
			add: addTool[map[string]any](`{
				"type": "object",
				"additionalProperties": false,
				"properties": {
					"one": {"type": ["null", "object"]},
					"many": {"type": "array", "items": {"type": "object",
						"additionalProperties": {"type": "string"}}},
					"closed": {"type": "object", "additionalProperties": false}
				}
			}`),
			want: []string{
				"planted: /properties/many/items" + open, "planted: /properties/one" + open,
			},
		},
		{
			name:        "allowed to be open",
			add:         addTool[openInput](""),
			allowedOpen: map[string][]string{"planted": {"/properties/arguments"}},
		},
		{
			name: "allowed to be open and closed",
			add:  addTool[goodInput](""),
			allowedOpen: map[string][]string{
				"planted": {"/properties/arguments"}, "other": {"/properties/arguments"},
			},
			want: []string{
				"other: the allowed input /properties/arguments does not exist or needs no entry",
				"planted: the allowed input /properties/arguments does not exist or needs no entry",
			},
		},
		{
			name:    "allowed",
			add:     addTool[itemInput](""),
			allowed: map[string][]string{"planted": {item}},
		},
		{
			name:    "allowed at another place",
			add:     addTool[itemInput](""),
			allowed: map[string][]string{"planted": {"/properties/user"}},
			want: []string{
				"planted: " + item + named,
				"planted: the allowed input /properties/user does not exist or needs no entry",
			},
		},
		{
			name:    "allowed for another tool",
			add:     addTool[userInput](""),
			allowed: map[string][]string{"other": {"/properties/user"}},
			want: []string{
				"other: the allowed input /properties/user does not exist or needs no entry",
				badUser,
			},
		},
		{
			name:    "allowed without inputs",
			add:     addTool[goodInput](""),
			allowed: map[string][]string{"planted": {}},
			want:    []string{"planted: the entry in the allow-list names no input"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newServer()
			tt.add(s)
			listed := listTools(t, s)
			if len(listed) != 1 {
				t.Fatalf("the client sees %d tools, want 1", len(listed))
			}
			got := inputProblems(listed, tt.allowed, tt.allowedOpen)
			if !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestNamesIdentity(t *testing.T) {
	for _, name := range []string{
		"user", "users", "User", "USER_ID", "userId", "userID", "userid", "user_key", "user-email",
		"username", "acting_user", "actingUser", "as_user", "asuser", "current_user",
		"user_settings", "user_set_user", "requester", "requestor", "requesterId", "subject",
		"subject_id", "actor", "actorId", "actors", "acting_as", "act_as", "run_as",
		"on_behalf_of", "onBehalfOf", "onbehalfof", "impersonate", "impersonated", "caller",
		"principal", "member", "members", "member_id", "memberId", "email", "e-mail", "eMail",
		"email_address", "contact_email", "sub", "sub_id", "jwt_sub", "requested_by",
		"requestedBy", "performed_by", "performer", "acts_as", "identity", "identity_id",
	} {
		if !namesIdentity(name) {
			t.Errorf("%s is not reported", name)
		}
	}
	for _, name := range []string{
		"user_set", "user_sets", "userSet", "userset", "user_set_key", "userSetId",
		"resource", "resource_set", "role", "tenant", "action", "transaction", "relation", "object",
		"attributes", "factor", "contact_address", "run_assertions", "subscription", "subtype",
		"request_body", "performance", "facts_as_of",
	} {
		if namesIdentity(name) {
			t.Errorf("%s is reported", name)
		}
	}
}

// allowedIdentityParameters lists the parameters of the Permit API that may name a user, because
// each is a filter or what the question is about, and never who asks.
var allowedIdentityParameters = []string{
	"actor_display_name", // Filters the history by who did something.
	"actor_id",           // Filters the history by the same, given by id.
	"actor_type",         // Filters the history by the same: a member, a user or an API key.
	"member_id",          // The member to get.
	"subject",            // Filters relationship tuples by the resource instance on their left.
	"subject_type",       // Filters relationship tuples by the type of that instance.
	"user",               // Filters role assignments by the users who have them.
	"user_id",            // The user to get, or the one whose access requests to get.
	"user_invite_id",     // The invitation to get.
	"users",              // Filters audit logs by the users whose access was checked.
}

// TestNoReadTakesWhoAsks checks what the tool read passes on: the parameters of every operation of
// the Permit API that it could run, exposed or not. None may name an acting identity or, but for
// org_id, which read fills in by itself, an organization.
func TestNoReadTakesWhoAsks(t *testing.T) {
	file, err := catalog.PermitAPI()
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	for _, operation := range file.Operations {
		if operation.Method != http.MethodGet {
			continue
		}
		for _, parameter := range operation.Parameters {
			name := parameter.Name
			if namesIdentity(name) {
				found = append(found, name)
				if !slices.Contains(allowedIdentityParameters, name) {
					t.Errorf("%s: %s names an acting identity", operation.ID, name)
				}
			}
			if name != "org_id" && strings.Contains(strings.ToLower(name), "org") {
				t.Errorf("%s: %s speaks of an organization", operation.ID, name)
			}
		}
	}
	for _, name := range allowedIdentityParameters {
		if !slices.Contains(found, name) {
			t.Errorf("the allowed parameter %s does not exist or needs no entry", name)
		}
	}
}
