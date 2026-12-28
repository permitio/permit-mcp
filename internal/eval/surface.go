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
	surfaceServer   = "server"
	surfaceBaseline = "baseline"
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

// surface is one set of tools that a model is given: those of the server, or the baseline that
// they are measured against, which has one tool for each operation.
type surface struct {
	name   string
	system string
	tools  []tool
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
	return s.told(text), call, nil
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

// withoutDiscovery returns the instructions of the server without the sentence that says how to
// find operations, which the baseline has no tools for. It fails when the sentence is not there,
// so that a change of the instructions cannot pass unseen.
func withoutDiscovery(instructions string) (string, error) {
	const from, to = " For anything else at Permit", "which changes nothing."
	before, rest, found := strings.Cut(instructions, from)
	_, after, ended := strings.Cut(rest, to)
	if !found || !ended {
		return "", errors.New("the instructions of the server do not have the sentence that" +
			" tells how to find operations, which the baseline leaves out")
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

// surfaces returns the two surfaces, both taken from the server of b.
func surfaces(ctx context.Context, b *backend) ([]surface, error) {
	session, closeSession, err := b.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer closeSession()
	listed, err := session.ListTools(ctx, nil)
	if err != nil {
		return nil, err
	}
	ofServer := surface{
		name: surfaceServer, system: session.InitializeResult().Instructions,
		asked: askedOfServer, told: func(text string) string { return text },
	}
	baseline := surface{name: surfaceBaseline, told: withoutOtherTools}
	if baseline.system, err = withoutDiscovery(ofServer.system); err != nil {
		return nil, err
	}
	reads, others := map[string]bool{}, map[string]bool{}
	var organization any
	for _, listedTool := range listed.Tools {
		schema, err := json.Marshal(listedTool.InputSchema)
		if err != nil {
			return nil, err
		}
		one := tool{listedTool.Name, listedTool.Description, schema}
		ofServer.tools = append(ofServer.tools, one)
		switch one.Name {
		case toolWhoami, toolCheck, toolCheckBulk, toolWhoCan, toolWhatCan:
			baseline.tools = append(baseline.tools, one)
			others[one.Name] = true
		case toolRead:
			var read struct {
				Properties map[string]any `json:"properties"`
			}
			if err := json.Unmarshal(schema, &read); err != nil {
				return nil, err
			}
			organization = read.Properties[organizationArgument]
		}
	}
	if organization == nil {
		return nil, errors.New("the tool read takes no " + organizationArgument)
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
			return nil, err
		}
		for i, operation := range part {
			baseline.tools = append(baseline.tools,
				tool{operation.ID, operation.Description, schemas[i]})
			reads[operation.ID] = true
		}
	}
	baseline.asked = askedOfBaseline(reads, others)
	return []surface{ofServer, baseline}, nil
}

// inputSchemas returns the input schema that the server describes each operation with, each with
// organization as one more of its properties. There are at most describesPerServer operations.
func (b *backend) inputSchemas(
	ctx context.Context, operations []catalog.Operation, organization any,
) ([]json.RawMessage, error) {
	session, closeSession, err := b.connect(ctx)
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
