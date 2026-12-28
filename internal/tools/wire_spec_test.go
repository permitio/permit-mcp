package tools

// The wire cases are only worth something when they say what the specifications say, so they are
// checked here against the pinned files themselves, and not against the catalog made from them.

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/standin"
)

// specification is a pinned specification, as far as the wire cases need it.
type specification struct {
	endpoints map[string]endpoint
	// schemas are those that the others refer to by name.
	schemas map[string]any
}

// endpoint is one operation of a specification.
type endpoint struct {
	method, path string
	Parameters   []struct {
		Name   string         `json:"name"`
		In     string         `json:"in"`
		Schema map[string]any `json:"schema"`
	} `json:"parameters"`
	RequestBody specificationBody            `json:"requestBody"`
	Responses   map[string]specificationBody `json:"responses"`
	OperationID string                       `json:"operationId"`
}

type specificationBody struct {
	Content map[string]struct {
		Schema map[string]any `json:"schema"`
	} `json:"content"`
}

func (b specificationBody) schema() map[string]any {
	return b.Content["application/json"].Schema
}

func loadSpecification(t *testing.T, name string) specification {
	t.Helper()
	text, err := os.ReadFile(filepath.Join("..", "catalog", "spec", filepath.Base(name)))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Paths      map[string]map[string]endpoint `json:"paths"`
		Components struct {
			Schemas map[string]any `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(text, &file); err != nil {
		t.Fatal(err)
	}
	spec := specification{endpoints: map[string]endpoint{}, schemas: file.Components.Schemas}
	for path, methods := range file.Paths {
		for method, one := range methods {
			one.method, one.path = strings.ToUpper(method), path
			spec.endpoints[one.OperationID] = one
		}
	}
	return spec
}

// reachable adds to found the schemas that value refers to, directly or through others.
func (s specification) reachable(value any, found map[string]any) {
	switch value := value.(type) {
	case map[string]any:
		if ref, ok := value["$ref"].(string); ok {
			name := strings.TrimPrefix(ref, "#/components/schemas/")
			if _, done := found[name]; !done {
				found[name] = s.schemas[name]
				s.reachable(s.schemas[name], found)
			}
		}
		for _, item := range value {
			s.reachable(item, found)
		}
	case []any:
		for _, item := range value {
			s.reachable(item, found)
		}
	}
}

// fits returns why the JSON text does not fit schema, which is one of this specification. Keys
// with the name "planted" are left out first: cases plant them where a schema has no property of
// its own for what must not come out.
func (s specification) fits(schema map[string]any, text []byte) error {
	if schema == nil {
		return errors.New("the specification has no schema for it")
	}
	root, found := maps.Clone(schema), map[string]any{}
	s.reachable(schema, found)
	root["$defs"] = found
	source, err := json.Marshal(root)
	if err != nil {
		return err
	}
	source = bytes.ReplaceAll(source,
		[]byte(`"#/components/schemas/`), []byte(`"#/$defs/`))
	var parsed jsonschema.Schema
	if err = json.Unmarshal(source, &parsed); err != nil {
		return err
	}
	resolved, err := parsed.Resolve(nil)
	if err != nil {
		return err
	}
	var value any
	if err := json.Unmarshal(text, &value); err != nil {
		return err
	}
	return resolved.Validate(unplanted(value))
}

// unplanted returns value without its keys with the name "planted".
func unplanted(value any) any {
	switch value := value.(type) {
	case map[string]any:
		kept := map[string]any{}
		for key, item := range value {
			if key != "planted" {
				kept[key] = unplanted(item)
			}
		}
		return kept
	case []any:
		kept := make([]any, len(value))
		for i, item := range value {
			kept[i] = unplanted(item)
		}
		return kept
	}
	return value
}

// absent returns the paths of the properties that schema has and none of values does. The items of
// an array stand for each other, and so do the values of a map. A branch of a schema that no value
// has is absent as a whole, such as the pages of a list that only came as an array.
func (s specification) absent(
	schema map[string]any, values []any, at string, inside map[string]bool,
) []string {
	var flat []any
	for _, value := range values {
		if items, ok := value.([]any); ok {
			flat = append(flat, items...)
		} else {
			flat = append(flat, value)
		}
	}
	if ref, ok := schema["$ref"].(string); ok {
		name := strings.TrimPrefix(ref, "#/components/schemas/")
		// A schema that is inside itself has been seen to.
		if inside[name] {
			return nil
		}
		inside[name] = true
		defer delete(inside, name)
		named, _ := s.schemas[name].(map[string]any)
		return s.absent(named, flat, at, inside)
	}
	var found []string
	visit := func(value any, values []any, at string) {
		below, _ := value.(map[string]any)
		found = append(found, s.absent(below, values, at, inside)...)
	}
	for _, union := range []string{"allOf", "anyOf", "oneOf"} {
		branches, _ := schema[union].([]any)
		for _, branch := range branches {
			visit(branch, flat, at)
		}
	}
	if items, ok := schema["items"]; ok {
		visit(items, flat, at)
	}
	properties, _ := schema["properties"].(map[string]any)
	for name, property := range properties {
		var below []any
		for _, value := range flat {
			object, _ := value.(map[string]any)
			if item, ok := object[name]; ok {
				below = append(below, item)
			}
		}
		path := strings.TrimPrefix(at+"."+name, ".")
		if below == nil {
			found = append(found, path)
			continue
		}
		visit(property, below, path)
	}
	patterns, _ := schema["patternProperties"].(map[string]any)
	for _, rest := range append(
		slices.Collect(maps.Values(patterns)), schema["additionalProperties"]) {
		if _, ok := rest.(map[string]any); !ok {
			continue
		}
		var below []any
		for _, value := range flat {
			object, _ := value.(map[string]any)
			below = slices.AppendSeq(below, maps.Values(object))
		}
		visit(rest, below, at+".*")
	}
	return found
}

// checkAnswered returns an error unless every property that the endpoint can answer with is in an
// answer of one of its cases, so that each has been shown or hidden.
func (s specification) checkAnswered(e endpoint, cases []wireCase) error {
	var answers []any
	for _, one := range cases {
		var answer any
		if err := json.Unmarshal(one.Answer, &answer); err != nil {
			return err
		}
		answers = append(answers, answer)
	}
	absent := s.absent(e.Responses["200"].schema(), answers, "", map[string]bool{})
	if len(absent) > 0 {
		slices.Sort(absent)
		return fmt.Errorf("no answer has %q", slices.Compact(absent))
	}
	return nil
}

// offered reports whether a caller can give a parameter of the endpoint. The organization is that
// of the session, a user attribute is one of the users' resource, which the caller cannot name, and
// no request waits.
func (e endpoint) offered(name, in string) bool {
	userAttribute := strings.Contains(e.path, "/users/attributes")
	return name != "org_id" && name != "wait" &&
		(!userAttribute || name != "resource_id" || in != "query")
}

// fill returns the path of the endpoint with each parameter of values in its place.
func (e endpoint) fill(values map[string]string) string {
	path := e.path
	for name, value := range values {
		path = strings.ReplaceAll(path, "{"+name+"}", url.PathEscape(value))
	}
	return path
}

// written returns how the value of an argument is written in a path or a query.
func written(value any) []string {
	list, ok := value.([]any)
	if !ok {
		return []string{fmt.Sprint(value)}
	}
	var texts []string
	for _, item := range list {
		texts = append(texts, fmt.Sprint(item))
	}
	return texts
}

// checkRead returns how a case of read differs from what the specification says of its operation,
// and adds to passed the parameters that the case gives.
func (s specification) checkRead(one wireCase, passed map[string]bool) error {
	e, ok := s.endpoints[one.Operation]
	if !ok {
		return errors.New("the specification has no such operation")
	}
	decoded, err := decodeExact(one.Arguments)
	if err != nil {
		return err
	}
	arguments, ok := decoded.(map[string]any)
	if !ok {
		return errors.New("the arguments are no object")
	}
	var problems []error
	path, query := map[string]string{"org_id": orgASent}, url.Values{}
	// Each argument has a value of its own, so that one in the place of another is seen.
	used, known := map[string]string{}, map[string]bool{}
	for _, parameter := range e.Parameters {
		name := parameter.Name
		if parameter.In == "query" && name == "per_page" {
			query.Set(name, "30")
		}
		value, given := arguments[name]
		if !given || !e.offered(name, parameter.In) {
			continue
		}
		known[name], passed[name] = true, true
		// With its default a server that leaves the argument out would pass.
		if fallback, ok := parameter.Schema["default"]; ok &&
			fmt.Sprint(fallback) == fmt.Sprint(value) {
			problems = append(problems, fmt.Errorf("%s has its default value %v", name, value))
		}
		// A boolean has only one value that is not its default.
		_, boolean := value.(bool)
		texts := written(value)
		for _, text := range texts {
			if other, taken := used[text]; taken && !boolean {
				problems = append(problems,
					fmt.Errorf("%s and %s have the value %s", other, name, text))
			}
			used[text] = name
		}
		raw, err := json.Marshal(value)
		if err != nil {
			return err
		}
		if err := s.fits(parameter.Schema, raw); err != nil {
			problems = append(problems, fmt.Errorf("argument %s: %w", name, err))
		}
		switch parameter.In {
		case "path":
			path[name] = strings.Join(texts, ",")
		case "query":
			query[name] = texts
		}
	}
	for name := range arguments {
		if !known[name] {
			problems = append(problems, fmt.Errorf("%s is no parameter that a caller gives", name))
		}
	}
	want := wireRequest{Method: e.method, Path: e.fill(path), Query: query}
	problems = append(problems, checkOwnRequests(one, want),
		s.fits(e.Responses["200"].schema(), one.Answer))
	return errors.Join(problems...)
}

// checkOwnRequests returns an error unless the requests of the case go where want do.
func checkOwnRequests(one wireCase, want ...wireRequest) error {
	same := slices.EqualFunc(one.Requests, want, func(a, b wireRequest) bool {
		return a.service() == b.service() && a.Method == b.Method && a.Path == b.Path &&
			maps.EqualFunc(a.Query, b.Query, slices.Equal)
	})
	if !same {
		return fmt.Errorf("the requests are %v, want %v", one.Requests, want)
	}
	return nil
}

// checkDecision returns how a case of a decision differs from what the specifications say: the
// server asks the Permit API for the key of the environment, and then the PDP its question.
func checkDecision(api, pdp specification, one wireCase) error {
	e, ok := pdp.endpoints[one.Operation]
	if !ok {
		return errors.New("the specification has no such operation")
	}
	var at struct {
		Project     string `json:"project"`
		Environment string `json:"environment"`
	}
	if err := json.Unmarshal(one.Arguments, &at); err != nil {
		return err
	}
	key := api.endpoints["get_environment_api_key"]
	err := checkOwnRequests(one,
		wireRequest{
			Method: key.method,
			Path:   key.fill(map[string]string{"proj_id": at.Project, "env_id": at.Environment}),
		},
		wireRequest{To: standin.PDP, Method: e.method, Path: e.path},
	)
	if err != nil {
		return err
	}
	return errors.Join(
		pdp.fits(e.RequestBody.schema(), one.Requests[1].Body),
		pdp.fits(e.Responses["200"].schema(), one.Answer))
}

// checkPlanted returns an error unless the answer holds something that must not come out, and the
// result does not.
func checkPlanted(one wireCase) error {
	if !bytes.Contains(one.Answer, []byte("planted")) {
		return errors.New("the answer holds nothing that must not come out")
	}
	if bytes.Contains(one.Result, []byte("planted")) {
		return errors.New("the result holds what must not come out")
	}
	return nil
}

func TestWireCasesOfReadsFitTheSpecification(t *testing.T) {
	t.Parallel()
	api := loadSpecification(t, "permit-api.json")
	cases, err := loadReadCases()
	if err != nil {
		t.Fatal(err)
	}
	byOperation := map[string][]wireCase{}
	for _, one := range cases {
		byOperation[one.Operation] = append(byOperation[one.Operation], one)
	}
	for operation, cases := range byOperation {
		t.Run(operation, func(t *testing.T) {
			t.Parallel()
			passed, titles := map[string]bool{}, map[string]bool{}
			for _, one := range cases {
				if titles[one.title()] {
					t.Errorf("two cases are %s", one.title())
				}
				titles[one.title()] = true
				err := errors.Join(api.checkRead(one, passed), checkPlanted(one))
				if err != nil {
					t.Errorf("%s: %v", one.title(), err)
				}
			}
			// Together the cases of an operation give every parameter that a caller can.
			e := api.endpoints[operation]
			for _, parameter := range e.Parameters {
				if e.offered(parameter.Name, parameter.In) && !passed[parameter.Name] {
					t.Errorf("no case gives the parameter %s", parameter.Name)
				}
			}
			if e.method != http.MethodGet {
				t.Errorf("the method is %s", e.method)
			}
			if err := api.checkAnswered(e, cases); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestWireCasesOfDecisionsFitTheSpecification(t *testing.T) {
	t.Parallel()
	api, pdp := loadSpecification(t, "permit-api.json"), loadSpecification(t, "pdp.json")
	cases, err := loadDecisionCases()
	if err != nil {
		t.Fatal(err)
	}
	for _, one := range cases {
		t.Run(one.title(), func(t *testing.T) {
			t.Parallel()
			err := errors.Join(checkDecision(api, pdp, one), checkPlanted(one),
				pdp.checkAnswered(pdp.endpoints[one.Operation], []wireCase{one}))
			if err != nil {
				t.Error(err)
			}
		})
	}
}

// checkPlanRequests returns an error unless the requests of a plan are all reads of the
// specification, and their answers fit it. A plan that sends a write has a case that does not pass.
func (s specification) checkPlanRequests(one wireCase) error {
	var problems []error
	for _, request := range one.Requests {
		path := strings.Split(request.Path, "/")
		var found *endpoint
		for _, e := range s.endpoints {
			fits := func(segment, value string) bool {
				return segment == value || strings.HasPrefix(segment, "{") && value != ""
			}
			if e.method == http.MethodGet && request.Method == http.MethodGet &&
				slices.EqualFunc(strings.Split(e.path, "/"), path, fits) &&
				// A path with fewer parameters is the one that Permit takes.
				(found == nil || strings.Count(e.path, "{") < strings.Count(found.path, "{")) {
				found = &e
			}
		}
		switch {
		case found == nil:
			problems = append(problems, fmt.Errorf("%s is no read", request))
		case cmp.Or(request.Status, http.StatusOK) == http.StatusOK:
			if err := s.fits(found.Responses["200"].schema(), request.Answer); err != nil {
				problems = append(problems, fmt.Errorf("the answer to %s: %w", request, err))
			}
		}
	}
	return errors.Join(problems...)
}

func TestWireCasesOfPlansFitTheSpecification(t *testing.T) {
	t.Parallel()
	api := loadSpecification(t, "permit-api.json")
	cases, err := loadPlanCases()
	if err != nil {
		t.Fatal(err)
	}
	for _, one := range cases {
		t.Run(one.title(), func(t *testing.T) {
			t.Parallel()
			body := struct {
				Body json.RawMessage `json:"body"`
			}{}
			if err := json.Unmarshal(one.Arguments, &body); err != nil {
				t.Fatal(err)
			}
			e := api.endpoints[one.Operation]
			if schema := e.RequestBody.schema(); schema != nil {
				if err := api.fits(schema, body.Body); err != nil {
					t.Errorf("the body: %v", err)
				}
			}
			if err := api.checkPlanRequests(one); err != nil {
				t.Error(err)
			}
			if bytes.Contains(one.Result, []byte("planted")) {
				t.Error("the result holds what must not come out")
			}
		})
	}
}

// TestWireCasesOfAppliesFitTheSpecification checks the write, its answer and what is read after it.
func TestWireCasesOfAppliesFitTheSpecification(t *testing.T) {
	t.Parallel()
	api := loadSpecification(t, "permit-api.json")
	cases, err := loadApplyCases()
	if err != nil {
		t.Fatal(err)
	}
	for _, one := range cases {
		t.Run(one.title(), func(t *testing.T) {
			t.Parallel()
			if err := api.checkApply(one); err != nil {
				t.Error(err)
			}
			if bytes.Contains(one.Result, []byte("planted")) {
				t.Error("the result holds what must not come out")
			}
		})
	}
}

// checkApply returns how the requests of an apply differ from what the specification says: first
// the operation itself with the arguments of the plan, and then only reads.
func (s specification) checkApply(one wireCase) error {
	e := s.endpoints[one.Operation]
	decoded, err := decodeExact(one.Arguments)
	if err != nil {
		return err
	}
	arguments, _ := decoded.(map[string]any)
	path, query := map[string]string{}, url.Values{}
	for _, parameter := range e.Parameters {
		text, given := arguments[parameter.Name].(string)
		switch {
		case !given:
		case parameter.In == "path":
			path[parameter.Name] = text
		case parameter.In == "query":
			query.Set(parameter.Name, text)
		}
	}
	if len(one.Requests) < 2 {
		return errors.New("an apply has to write and to read back")
	}
	write := one.Requests[0]
	problems := []error{checkOwnRequests(wireCase{Requests: one.Requests[:1]},
		wireRequest{Method: e.method, Path: e.fill(path), Query: query})}
	body, err := json.Marshal(arguments[bodyInput])
	if err != nil {
		return err
	}
	if write.Body == nil {
		write.Body = json.RawMessage("null")
	}
	problems = append(problems, write.checkBody(string(body)))
	status := cmp.Or(write.Status, http.StatusOK)
	answer, listed := e.Responses[strconv.Itoa(status)]
	switch {
	case !listed || status > 299:
		problems = append(problems, fmt.Errorf("the write has the status %d", status))
	case write.Answer != nil || answer.schema() != nil:
		problems = append(problems, s.fits(answer.schema(), write.Answer))
	}
	return errors.Join(append(problems,
		s.checkPlanRequests(wireCase{Requests: one.Requests[1:]}))...)
}

// TestWireCasesOfDecisionsGiveEveryArgument looks at the arguments of the tools. It does not look
// inside them, such as at the fields of a question.
func TestWireCasesOfDecisionsGiveEveryArgument(t *testing.T) {
	t.Parallel()
	cases, err := loadDecisionCases()
	if err != nil {
		t.Fatal(err)
	}
	given := map[string]map[string]any{}
	for _, one := range cases {
		arguments := given[one.Tool]
		// This adds to the arguments of the other cases of the tool.
		if err = json.Unmarshal(one.Arguments, &arguments); err != nil {
			t.Fatal(err)
		}
		given[one.Tool] = arguments
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "test"}, nil)
	Register(server, Deps{APIKey: true})
	listed, err := (&bench{t: t, server: server}).session().ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range listed.Tools {
		arguments, ok := given[tool.Name]
		if !ok {
			continue
		}
		delete(given, tool.Name)
		schema, _ := tool.InputSchema.(map[string]any)
		properties, ok := schema["properties"].(map[string]any)
		if !ok {
			t.Fatalf("%s has no arguments", tool.Name)
		}
		for name := range properties {
			if _, ok := arguments[name]; !ok {
				t.Errorf("no case of %s gives %s", tool.Name, name)
			}
		}
	}
	for name := range given {
		t.Errorf("there are cases of %s, which is not listed", name)
	}
}

// TestANewPropertyIsInNoAnswer adds a property to two schemas below the answer of get_resource:
// the actions have any key, and the roles those that fit a pattern.
func TestANewPropertyIsInNoAnswer(t *testing.T) {
	t.Parallel()
	cases, err := loadReadCases()
	if err != nil {
		t.Fatal(err)
	}
	cases = slices.DeleteFunc(cases, func(one wireCase) bool {
		return one.Operation != "get_resource"
	})
	api := loadSpecification(t, "permit-api.json")
	for _, name := range []string{"ActionBlockRead", "ResourceRoleRead"} {
		schema, _ := api.schemas[name].(map[string]any)
		properties, _ := schema["properties"].(map[string]any)
		properties["new"] = map[string]any{"type": "string"}
	}
	err = api.checkAnswered(api.endpoints["get_resource"], cases)
	const want = `no answer has ["actions.*.new" "roles.*.new"]`
	if err == nil || err.Error() != want {
		t.Errorf("got %v, want %s", err, want)
	}
}

// TestStandInAnswersFitTheSpecification has the answers that the stand-ins make up themselves.
func TestStandInAnswersFitTheSpecification(t *testing.T) {
	t.Parallel()
	services := standin.Start()
	defer services.Close()
	services.SignIn(orgA, oauth.ScopeRead)
	services.GiveEnvironmentKey(orgA, "shop", "prod")
	client, _, err := services.APIKeyClients(services.GiveServerKey(orgA, "", ""))
	if err != nil {
		t.Fatal(err)
	}
	session, err := client.Open(t.Context(), nil, "")
	if err != nil {
		t.Fatal(err)
	}
	api := loadSpecification(t, "permit-api.json")
	for operation, path := range map[string][]string{
		"get_authenticated_member": {"v2", "members", "me"},
		"get_active_organization":  {"v2", "orgs", "active", "org"},
		"get_environment_api_key":  {"v2", "api-key", "shop", "prod"},
		"get_api_key_scope":        {"v2", "api-key", "scope"},
	} {
		var answer json.RawMessage
		if err := session.Get(t.Context(), &answer, nil, path...); err != nil {
			t.Fatal(err)
		}
		if err := api.fits(api.endpoints[operation].Responses["200"].schema(), answer); err != nil {
			t.Errorf("%s: %v", operation, err)
		}
	}
}

func TestWireFilesAreAllRead(t *testing.T) {
	t.Parallel()
	files, err := os.ReadDir(filepath.Join("testdata", "wire"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		reads, _ := filepath.Match("reads_*.json", file.Name())
		plans, _ := filepath.Match("plans_*.json", file.Name())
		applies, _ := filepath.Match("applies_*.json", file.Name())
		if !reads && !plans && !applies &&
			file.Name() != "decisions.json" && file.Name() != "refused.json" {
			t.Errorf("nothing reads testdata/wire/%s", file.Name())
		}
	}
}

func TestWireRefusalsNameOperationsOfTheSpecification(t *testing.T) {
	t.Parallel()
	api := loadSpecification(t, "permit-api.json")
	var refused refusedOperations
	if err := loadWireFile("refused.json", &refused); err != nil {
		t.Fatal(err)
	}
	for _, list := range [][]string{refused.NotExposed, refused.CannotRun} {
		if !slices.IsSorted(list) {
			t.Error("a list of refused.json is not sorted")
		}
	}
	all := slices.Sorted(slices.Values(slices.Concat(refused.NotExposed, refused.CannotRun)))
	if len(slices.Compact(slices.Clone(all))) != len(all) {
		t.Error("refused.json names an operation twice")
	}
	for _, operation := range all {
		if _, ok := api.endpoints[operation]; !ok {
			t.Errorf("the specification has no operation %s", operation)
		}
	}
}
