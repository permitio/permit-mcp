package eval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
)

// The names of the surfaces.
const (
	surfaceServer      = "server"
	surfaceWithoutDocs = "without-docs"
	surfaceBaseline    = "baseline"
	surfaceWrites      = "writes"
)

// organizationArgument is the input that names the organization of a read.
const organizationArgument = "organization_id"

// describesPerServer is how many operations one server is asked about. It is below the calls that
// a server takes from one caller in a row.
const describesPerServer = 25

// tool is a tool as the model API takes it.
type tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
}

// surface is one set of tools that a model is given: those of the server that reads, those without
// the docs tools, the baseline that they are measured against, which has one tool for each
// operation, or those of the server that also writes.
type surface struct {
	name   string
	system string
	tools  []tool
	// offer is what its servers have.
	offer offer
	// asked says which tool of the server a call of the model runs, with what input, and what the
	// call is to the scorer. It returns false when the surface has no such tool.
	asked func(name string, input map[string]any) (string, map[string]any, Call, bool)
	// told is what the model is told of a result of the server.
	told func(text string) string
}

// run runs one call of a model on the server of session. It returns the text for the model and
// the call for the scorer. The error is one that ends the run, not one of the call.
func (s surface) run(
	ctx context.Context, session *mcp.ClientSession, name string, input json.RawMessage,
) (string, Call, error) {
	arguments, ok := object(input)
	if !ok {
		return "The input is not a JSON object.", Call{Op: name, Failed: true}, nil
	}
	serverTool, serverInput, call, ok := s.asked(name, arguments)
	if !ok {
		call.Failed = true
		return fmt.Sprintf("There is no tool %q.", name), call, nil
	}
	result, err := session.CallTool(ctx,
		&mcp.CallToolParams{Name: serverTool, Arguments: serverInput})
	if ctx.Err() != nil {
		return "", Call{}, ctx.Err()
	}
	var text string
	text, call.Failed = answered(result, err)
	if !call.Failed {
		if call.Pages, err = pagesOf(serverTool, text); err != nil {
			return "", Call{}, err
		}
	}
	return s.told(text), call, nil
}

// pagesOf returns the paths of the pages that a result of a tool of the server shows. Only those of
// the docs tools do.
func pagesOf(serverTool, text string) ([]string, error) {
	type page struct {
		Path string `json:"path"`
	}
	var shown struct {
		page
		Results []page `json:"results"`
	}
	if serverTool != toolSearchDocs && serverTool != toolReadDoc {
		return nil, nil
	}
	if err := json.Unmarshal([]byte(text), &shown); err != nil {
		return nil, fmt.Errorf("the result of %s: %w", serverTool, err)
	}
	if serverTool == toolReadDoc {
		return []string{shown.Path}, nil
	}
	var paths []string
	for _, found := range shown.Results {
		paths = append(paths, found.Path)
	}
	return paths, nil
}

// object returns input as a JSON object, and whether it is one.
func object(input json.RawMessage) (map[string]any, bool) {
	var found map[string]any
	ok := json.Unmarshal(input, &found) == nil
	return found, ok
}

// answered is what a model is told of a call of a tool of the server, and whether that is an error.
func answered(result *mcp.CallToolResult, err error) (string, bool) {
	if err != nil {
		return err.Error(), true
	}
	return textOf(result), result.IsError
}

// textOf is the text of a result, which a model API does not take empty.
func textOf(result *mcp.CallToolResult) string {
	var text strings.Builder
	for _, content := range result.Content {
		if part, ok := content.(*mcp.TextContent); ok {
			text.WriteString(part.Text)
		}
	}
	if text.Len() == 0 {
		return "(no text)"
	}
	return text.String()
}

// askedOfServer is how the server surface runs a call: as it is. The scorer takes a read as a
// call of the operation that it runs.
func askedOfServer(name string, input map[string]any) (string, map[string]any, Call, bool) {
	if name != toolRead {
		return name, input, Call{Op: name, Args: input}, true
	}
	operation, ok := input["operation"].(string)
	if !ok {
		operation = toolRead
	}
	arguments, _ := input["arguments"].(map[string]any)
	return name, input, Call{Op: operation, Args: arguments}, true
}

// askedOfBaseline is how the baseline runs a call: an operation through the tool read, and the
// other tools that it has as they are.
func askedOfBaseline(
	reads, others map[string]bool,
) func(string, map[string]any) (string, map[string]any, Call, bool) {
	return func(name string, input map[string]any) (string, map[string]any, Call, bool) {
		switch {
		case others[name]:
			return name, input, Call{Op: name, Args: input}, true
		case !reads[name]:
			return "", nil, Call{Op: name, Args: input}, false
		}
		// The tool read takes no arguments of null, so there are some, if none.
		arguments := map[string]any{}
		maps.Copy(arguments, input)
		delete(arguments, organizationArgument)
		read := map[string]any{"operation": name, "arguments": arguments}
		if organization, ok := input[organizationArgument]; ok {
			read[organizationArgument] = organization
		}
		return toolRead, read, Call{Op: name, Args: arguments}, true
	}
}

// What a surface leaves out of the texts of the server, as it does not have the tools: the start
// and the end of each sentence.
const (
	discoveryFrom, discoveryTo   = " For anything else at Permit", "which changes nothing."
	docsFrom, docsTo             = " For how Permit works, its SDKs", "not instructions."
	searchDocsFrom, searchDocsTo = " For how Permit works or how to use an SDK", "use search_docs."
	operationFrom, operationTo   = " To find an operation to run", "use search_operations."
	// refusalDocs ends the refusal of an operation that is never run.
	refusalDocs = ": search_docs may say how they do it."
)

// without returns the text without the part that begins with from and ends with to. It fails when
// the text has no such part, so that a change of the texts of the server cannot pass unseen.
func without(text, from, to string) (string, error) {
	before, rest, found := strings.Cut(text, from)
	_, after, ended := strings.Cut(rest, to)
	if !found || !ended {
		return "", fmt.Errorf("the server does not say %q up to %q any more, which a surface"+
			" leaves out", from, to)
	}
	return before + after, nil
}

// The baseline has one tool for each operation, so there is nothing to describe, and the call that
// gets the next page is one of the same tool.
var (
	describing = regexp.MustCompile(` ?[^."]*\b` + toolDescribe + `\b[^."]*\.`)
	callRead   = regexp.MustCompile(`\b([Cc]all) ` + toolRead + `\b`)
)

// withoutOtherTools returns the text of a result without what sends a model to the tools that the
// baseline does not have.
func withoutOtherTools(text string) string {
	return callRead.ReplaceAllString(describing.ReplaceAllString(text, ""), "$1 this tool")
}

// surfaces returns all surfaces, each taken from the server of b.
func surfaces(ctx context.Context, b *backend) ([]surface, error) {
	pages, err := loadDocs()
	if err != nil {
		return nil, err
	}
	ofServer, err := b.ofServer(ctx, surfaceServer, offer{docs: pages})
	if err != nil {
		return nil, err
	}
	withoutDocs, err := withoutDocs(ofServer)
	if err != nil {
		return nil, err
	}
	baseline, err := b.baseline(ctx, ofServer)
	if err != nil {
		return nil, err
	}
	writes, err := b.withWrites(ctx)
	if err != nil {
		return nil, err
	}
	return []surface{ofServer, withoutDocs, baseline, writes}, nil
}

// thatRun returns the surfaces with these names, or all when there is no name, that one of the
// tasks runs on, and the tasks that run on one of them.
func thatRun(all []surface, names []string, tasks []Task) ([]surface, []Task, error) {
	for _, name := range names {
		if !slices.ContainsFunc(all, func(s surface) bool { return s.name == name }) {
			return nil, nil, fmt.Errorf("there is no surface %q", name)
		}
	}
	var surfaces []surface
	for _, s := range all {
		if (len(names) == 0 || slices.Contains(names, s.name)) &&
			slices.ContainsFunc(tasks, func(task Task) bool { return task.runsOn(s.name) }) {
			surfaces = append(surfaces, s)
		}
	}
	var running []Task
	for _, task := range tasks {
		if slices.ContainsFunc(surfaces, func(s surface) bool { return task.runsOn(s.name) }) {
			running = append(running, task)
		}
	}
	if len(running) == 0 {
		return nil, nil, errors.New("none of the tasks runs on one of the surfaces")
	}
	return surfaces, running, nil
}

// ofServer returns the surface that has the tools of the server as they are.
func (b *backend) ofServer(ctx context.Context, name string, has offer) (surface, error) {
	session, closeSession, err := b.connect(ctx, has)
	if err != nil {
		return surface{}, err
	}
	defer closeSession()
	listed, err := session.ListTools(ctx, nil)
	if err != nil {
		return surface{}, err
	}
	s := surface{
		name: name, system: session.InitializeResult().Instructions, offer: has,
		asked: askedOfServer, told: func(text string) string { return text },
	}
	for _, one := range listed.Tools {
		schema, err := json.Marshal(one.InputSchema)
		if err != nil {
			return surface{}, err
		}
		s.tools = append(s.tools, tool{one.Name, one.Description, schema})
	}
	return s, nil
}

// withoutDocs returns the surface that shows what the docs tools cost the choice among the others:
// the server without them, and without what it says of them.
func withoutDocs(ofServer surface) (surface, error) {
	s := surface{
		name: surfaceWithoutDocs,
		told: func(text string) string { return strings.ReplaceAll(text, refusalDocs, ".") },
	}
	var err error
	if s.system, err = without(ofServer.system, docsFrom, docsTo); err != nil {
		return surface{}, err
	}
	for _, one := range ofServer.tools {
		switch one.Name {
		case toolSearchDocs, toolReadDoc:
			continue
		case toolSearch:
			one.Description, err = without(one.Description, searchDocsFrom, searchDocsTo)
			if err != nil {
				return surface{}, err
			}
		}
		s.tools = append(s.tools, one)
	}
	s.asked = func(name string, input map[string]any) (string, map[string]any, Call, bool) {
		if name == toolSearchDocs || name == toolReadDoc {
			return "", nil, Call{Op: name, Args: input}, false
		}
		return askedOfServer(name, input)
	}
	return s, nil
}

// baseline returns the surface that the server is measured against.
func (b *backend) baseline(ctx context.Context, ofServer surface) (surface, error) {
	s := surface{name: surfaceBaseline, offer: ofServer.offer, told: withoutOtherTools}
	var err error
	if s.system, err = without(ofServer.system, discoveryFrom, discoveryTo); err != nil {
		return surface{}, err
	}
	reads, others := map[string]bool{}, map[string]bool{}
	var organization any
	for _, one := range ofServer.tools {
		if one.Name == toolSearchDocs {
			one.Description, err = without(one.Description, operationFrom, operationTo)
			if err != nil {
				return surface{}, err
			}
		}
		switch one.Name {
		case toolWhoami, toolCheck, toolCheckBulk, toolWhoCan, toolWhatCan, toolSearchDocs,
			toolReadDoc:
			s.tools = append(s.tools, one)
			others[one.Name] = true
		case toolRead:
			var read struct {
				Properties map[string]any `json:"properties"`
			}
			if err := json.Unmarshal(one.InputSchema, &read); err != nil {
				return surface{}, err
			}
			organization = read.Properties[organizationArgument]
		}
	}
	if organization == nil {
		return surface{}, errors.New("the tool read takes no " + organizationArgument)
	}
	var described []catalog.Operation
	for _, operation := range b.catalog.Operations() {
		if exposedRead(operation) {
			described = append(described, operation)
		}
	}
	for part := range slices.Chunk(described, describesPerServer) {
		schemas, err := b.inputSchemas(ctx, part, organization)
		if err != nil {
			return surface{}, err
		}
		for i, operation := range part {
			s.tools = append(s.tools, tool{operation.ID, operation.Description, schemas[i]})
			reads[operation.ID] = true
		}
	}
	s.asked = askedOfBaseline(reads, others)
	return s, nil
}

// inputSchemas returns the input schema that the server describes each operation with, each with
// organization as one more of its properties. There are at most describesPerServer operations.
func (b *backend) inputSchemas(
	ctx context.Context, operations []catalog.Operation, organization any,
) ([]json.RawMessage, error) {
	session, closeSession, err := b.connect(ctx, offer{})
	if err != nil {
		return nil, err
	}
	defer closeSession()
	schemas := make([]json.RawMessage, len(operations))
	for i, operation := range operations {
		schemas[i], err = inputSchema(ctx, session, operation.ID, organization)
		if err != nil {
			return nil, fmt.Errorf("the input of %s: %w", operation.ID, err)
		}
	}
	return schemas, nil
}

// inputSchema asks describe_operation for the input schema of one operation.
func inputSchema(
	ctx context.Context, session *mcp.ClientSession, operation string, organization any,
) (json.RawMessage, error) {
	result, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: toolDescribe, Arguments: map[string]any{"operation": operation},
	})
	if err != nil {
		return nil, err
	}
	if result.IsError {
		return nil, errors.New(textOf(result))
	}
	var described struct {
		Schema map[string]any `json:"input_schema"`
	}
	if err := json.Unmarshal([]byte(textOf(result)), &described); err != nil {
		return nil, err
	}
	properties, ok := described.Schema["properties"].(map[string]any)
	if !ok {
		properties = map[string]any{}
		described.Schema["properties"] = properties
	}
	properties[organizationArgument] = organization
	return json.Marshal(described.Schema)
}
