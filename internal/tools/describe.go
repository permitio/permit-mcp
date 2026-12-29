package tools

import (
	"context"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// noteCannotRun is for an operation that no tool of this server runs. On one where changes are on
// there is none, as each write that is exposed has a plan.
const noteCannotRun = "This server only reads, so no tool runs this operation. Whoever runs the" +
	" server can turn changes on."

type describeInput struct {
	Operation string `json:"operation" jsonschema:"The id of the operation, from search_operations"`
}

type describeOutput struct {
	ID           string   `json:"id"`
	Description  string   `json:"description"`
	Tier         string   `json:"tier"               jsonschema:"How much harm the operation can do"`
	Scope        string   `json:"scope"              jsonschema:"What the sign-in must allow"`
	RunWith      string   `json:"run_with,omitempty" jsonschema:"The tool to call for it. It is missing when this server cannot run it"`
	InputSchema  any      `json:"input_schema"       jsonschema:"The JSON Schema of the arguments"`
	OutputFields []string `json:"output_fields"      jsonschema:"The fields that an answer keeps: each is a path from the answer, or from one item of a list, with dots between the names, where an array on the way stands for each of its items, a * for each key of a map, and .* at the end for everything below"`
	Effects      string   `json:"effects,omitempty"  jsonschema:"What else changes"`
	Note         string   `json:"note,omitempty"     jsonschema:"What else to know, such as why it cannot run"`
}

// describeOperation returns the tool that says what an operation takes and answers.
func describeOperation() definition[describeInput, describeOutput] {
	return definition[describeInput, describeOutput]{
		name:  "describe_operation",
		title: "Describe a Permit API operation",
		description: "Shows the input schema and the output fields of one operation of the" +
			" Permit.io API. Use it with an id from search_operations. Then call the tool that" +
			" run_with names, with the id and such arguments.",
		scope: oauth.ScopeRead, operation: "catalog.describe", tier: catalog.TierRead,
		idempotent: true,
		targets:    func(describeInput) []string { return nil },
		run:        runDescribeOperation,
	}
}

func runDescribeOperation(
	_ context.Context, c *call, in describeInput,
) (describeOutput, error) {
	operation, err := c.registry.operation(in.Operation)
	if err != nil {
		return describeOutput{}, err
	}
	// The record names the operation now that it is known to be one of the catalog.
	c.record.Operation = operation.ID
	schema, err := inputSchema(c.registry.deps.Catalog, operation)
	if err != nil {
		return describeOutput{}, err
	}
	out := describeOutput{
		ID: operation.ID, Description: operation.Description,
		Tier: string(operation.Tier), Scope: operation.Tier.Scope(),
		RunWith: c.registry.toolFor(operation), InputSchema: schema,
		// An empty list rather than null when there are none.
		OutputFields: []string{},
		Effects:      operation.Effects,
	}
	// The tool that applies a plan says what changed, and shows no answer.
	if readable(operation) {
		out.OutputFields = append(out.OutputFields, operation.Fields...)
	}
	switch {
	case out.RunWith == "":
		out.Note = noteCannotRun
	case operation.Change != nil && operation.Change.Items != "":
		out.Note = noteManyItems
	}
	return out, nil
}
