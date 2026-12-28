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
)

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

// readable reports whether the tool read may run the operation.
func readable(operation catalog.Operation) bool {
	return operation.Tier == catalog.TierRead && operation.Method == http.MethodGet
}

// isInput reports whether a caller may give the parameter. Only the operations on the attributes of
// users have a resource_id in the query. With any other value than its default they would work on
// the attributes of that resource instead, for which there are operations of their own. A wait lets
// the Permit API answer up to a minute later, and a request does not last that long. Without it the
// answer comes at once.
func isInput(parameter catalog.Parameter) bool {
	switch parameter.Name {
	case organizationParameter:
		return false
	case "resource_id", "wait":
		return parameter.In != "query"
	}
	return true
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
