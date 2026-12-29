package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/tools"
)

// allowedIdentityInputs lists, by tool, the inputs that may name a user because the user is the
// subject of a question and not who asks it. An input is written as its path in the input schema
// of the tool, such as /properties/checks/items/properties/user, and only that input is allowed.
var allowedIdentityInputs = map[string][]string{}

// TestNoToolTakesAUser checks every tool that Register registers: the acting user comes from how
// the server authenticated its caller, so no input may name one.
func TestNoToolTakesAUser(t *testing.T) {
	s := newServer()
	tools.Register(s, tools.Deps{})
	for _, problem := range inputProblems(listTools(t, s), allowedIdentityInputs) {
		t.Error(problem)
	}
}

// inputProblems returns, in order, what is wrong with the inputs of the tools and with the entries
// of allowed.
func inputProblems(listed []*mcp.Tool, allowed map[string][]string) []string {
	var problems []string
	found := map[string][]string{}
	for _, tool := range listed {
		schema, ok := tool.InputSchema.(map[string]any)
		if !ok || schema["additionalProperties"] != false {
			problems = append(problems,
				tool.Name+": the input object must set additionalProperties to false")
		}
		found[tool.Name] = identityInputs(schema, "")
		for _, path := range found[tool.Name] {
			if !slices.Contains(allowed[tool.Name], path) {
				problems = append(problems, tool.Name+": "+path+" names an acting identity")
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
	slices.Sort(problems)
	return problems
}

// identityInputs returns the paths of the inputs in schema, at any depth, whose names are for an
// acting identity. The path of schema itself is at.
func identityInputs(schema any, at string) []string {
	var found []string
	switch schema := schema.(type) {
	case []any:
		for i, item := range schema {
			found = append(found, identityInputs(item, fmt.Sprintf("%s/%d", at, i))...)
		}
	case map[string]any:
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
						found = append(found, path+"/"+name)
					}
					found = append(found, identityInputs(named, path+"/"+name)...)
				}
			default:
				found = append(found, identityInputs(value, path)...)
			}
		}
	}
	return found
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
)

func TestInputProblems(t *testing.T) {
	const (
		closed  = "planted: the input object must set additionalProperties to false"
		item    = "/properties/checks/items/properties/user"
		named   = " names an acting identity"
		badUser = "planted: /properties/user" + named
	)
	tests := []struct {
		name    string
		add     func(*mcp.Server)
		allowed map[string][]string
		want    []string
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
				"allOf": [{"anyOf": [{"oneOf": [{"properties": {"requester": {}}}]}]}]
			}`),
			want: []string{
				"planted: /$defs/check/properties/subject" + named,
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
					"default": {"type": "object", "properties": {"user": {"type": "string"}}},
					"query": {"type": "object", "default": {"properties": {"user": 1}}}
				},
				"$defs": {"user": {"type": "string"}}
			}`),
			want: []string{"planted: /properties/default/properties/user" + named},
		},
		{name: "any input", add: addTool[any](""), want: []string{closed}},
		{name: "free-form input", add: addTool[map[string]any](""), want: []string{closed}},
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
			if got := inputProblems(listed, tt.allowed); !slices.Equal(got, tt.want) {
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
