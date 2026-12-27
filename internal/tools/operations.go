package tools

import (
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
)

const (
	// organizationParameter is the parameter that names an organization. It is no input: it is
	// always the organization of the session.
	organizationParameter = "org_id"
	// bodyInput is what the input of an operation calls the body of its request.
	bodyInput = "body"
	// waitParameter is how many seconds Permit waits for a task to end before it answers.
	waitParameter = "wait"
)

// waitSchema takes the place of the schema of waitParameter, which allows a minute. A request of
// this server has 10 seconds, and one that breaks off says nothing of how the task ended.
const waitSchema = `{"type":"number","minimum":0,"maximum":5,"default":0,"description":"How many` +
	` seconds to wait for the task to end before the answer. Without it there is no wait."}`

// operation returns the operation with that id. One that is not exposed is answered like one that
// does not exist.
func (r *registry) operation(id string) (catalog.Operation, error) {
	found, ok := r.deps.Catalog.Operation(id)
	if !ok || !found.Exposed {
		return catalog.Operation{}, inputError("There is no operation with this id. Call" +
			" search_operations to find one.")
	}
	return found, nil
}

// The tools that operations run with. A plan has to be applied by one more tool, which it names.
const (
	toolRead = "read"
	toolPlan = "plan_change"
)

// ForOperation returns the tool to call for an exposed operation, and for a write the tool that
// applies its plan. changes says that the server can change something. Both are empty when no tool
// runs the operation.
func ForOperation(operation catalog.Operation, changes bool) (run, apply string) {
	switch {
	case readable(operation):
		return toolRead, ""
	case operation.Change != nil && changes:
		return toolPlan, applyTool(operation.Tier)
	}
	return "", ""
}

// toolFor returns the tool to call for an operation, or "" when this server has none.
func (r *registry) toolFor(operation catalog.Operation) string {
	run, _ := ForOperation(operation, r.deps.Changes != nil)
	return run
}

// runsWith returns nil when tool is the one to call for the operation, and otherwise an inputError
// that says which one is.
func (r *registry) runsWith(operation catalog.Operation, tool string) error {
	switch r.toolFor(operation) {
	case tool:
		return nil
	case toolRead:
		return inputError("This operation only reads. Call the tool read for it.")
	case toolPlan:
		return inputError("This operation changes something. Call the tool plan_change for it.")
	}
	return inputError(noteCannotRun)
}

// readable reports whether the tool read may run the operation.
func readable(operation catalog.Operation) bool {
	return operation.Tier == catalog.TierRead && operation.Method == http.MethodGet
}

// isInput reports whether a caller may give the parameter. Only the operations on the attributes of
// users have a resource_id in the query. With any other value than its default they would work on
// the attributes of that resource instead, for which there are operations of their own.
func isInput(parameter catalog.Parameter) bool {
	return parameter.Name != organizationParameter &&
		(parameter.Name != "resource_id" || parameter.In != "query")
}

// inputSchema returns the JSON Schema of the arguments of an operation, which allows no others.
func inputSchema(c *catalog.Catalog, operation catalog.Operation) (json.RawMessage, error) {
	input := struct {
		Type                 string                     `json:"type"`
		Properties           map[string]json.RawMessage `json:"properties"`
		Required             []string                   `json:"required,omitempty"`
		AdditionalProperties bool                       `json:"additionalProperties"`
	}{Type: "object", Properties: map[string]json.RawMessage{}}
	add := func(name string, schema json.RawMessage, required bool) {
		input.Properties[name] = schema
		if required {
			input.Required = append(input.Required, name)
		}
	}
	for _, parameter := range operation.Parameters {
		if parameter.Name == waitParameter && parameter.In == "query" {
			parameter.Schema = json.RawMessage(waitSchema)
		}
		if isInput(parameter) {
			add(parameter.Name, parameter.Schema, parameter.Required)
		}
	}
	if operation.Body != nil {
		add(bodyInput, operation.Body.Schema, operation.Body.Required)
	}
	schema, err := json.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("the input of %s: %w", operation.ID, err)
	}
	return c.Bundle(schema)
}
