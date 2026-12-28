package tools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

const (
	// pageParameter and pageSizeParameter say which part of a list to get. An operation with pages
	// has both.
	pageParameter     = "page"
	pageSizeParameter = "per_page"
	// defaultPageSize is how many items a page has unless the caller gives another number.
	defaultPageSize = 30
)

// exactArguments are arguments whose numbers stay as they are written, as json.Number. A float64
// has no room for every integer that a customer can have.
type exactArguments map[string]any

// UnmarshalJSON implements json.Unmarshaler.
func (a *exactArguments) UnmarshalJSON(text []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.UseNumber()
	return decoder.Decode((*map[string]any)(a))
}

const errNumber = inputError("A number in the arguments is too large.")

// checkArguments returns an inputError that says what is wrong when the arguments do not fit the
// input schema of the operation. It names parameters of the catalog and nothing that the client
// sent, neither a value nor a name, as that can be text of a customer.
func checkArguments(
	c *catalog.Catalog, operation catalog.Operation, arguments map[string]any,
) error {
	arguments, err := withFloats(arguments)
	if err != nil {
		return err
	}
	text, err := inputSchema(c, operation)
	if err != nil {
		return err
	}
	var schema jsonschema.Schema
	if err = json.Unmarshal(text, &schema); err != nil {
		return fmt.Errorf("the input schema of %s: %w", operation.ID, err)
	}
	whole, err := schema.Resolve(nil)
	if err != nil {
		return fmt.Errorf("the input schema of %s: %w", operation.ID, err)
	}
	if whole.Validate(arguments) == nil {
		return checkItems(operation, arguments)
	}
	// The error of the validator quotes the value. So what is wrong is found by checking each
	// argument alone, for which none may be required.
	required := schema.Required
	schema.Required = nil
	single, err := schema.Resolve(nil)
	if err != nil {
		return fmt.Errorf("the input schema of %s: %w", operation.ID, err)
	}
	var missing, wrong []string
	names, known := slices.Sorted(maps.Keys(schema.Properties)), 0
	for _, name := range names {
		value, given := arguments[name]
		switch {
		case given:
			known++
			if single.Validate(map[string]any{name: value}) != nil {
				wrong = append(wrong, name)
			}
		case slices.Contains(required, name):
			missing = append(missing, name)
		}
	}
	return argumentsError(names, missing, wrong, len(arguments) > known)
}

// withFloats returns the arguments with float64 for each number, since the validator takes a
// json.Number for a text.
func withFloats(arguments map[string]any) (map[string]any, error) {
	text, err := json.Marshal(arguments)
	if err != nil {
		return nil, fmt.Errorf("the arguments: %w", err)
	}
	var plain map[string]any
	if json.Unmarshal(text, &plain) != nil {
		return nil, errNumber
	}
	return plain, nil
}

// argumentsError returns the inputError for arguments of which some are missing or wrong, or have a
// name that is not one of names.
func argumentsError(names, missing, wrong []string, unknown bool) inputError {
	var text strings.Builder
	text.WriteString("The arguments do not fit the operation.")
	if len(missing) > 0 {
		text.WriteString(" Missing: " + strings.Join(missing, ", ") + ".")
	}
	if len(wrong) > 0 {
		text.WriteString(" The value does not fit: " + strings.Join(wrong, ", ") + ".")
	}
	if unknown {
		text.WriteString(" There is a name that the operation does not take. It takes")
		if len(names) == 0 {
			text.WriteString(" none.")
		} else {
			text.WriteString(": " + strings.Join(names, ", ") + ".")
		}
	}
	text.WriteString(" Call describe_operation to see its input schema.")
	return inputError(text.String())
}

// pathTexts returns the texts among the arguments that go into the path, which say what the call is
// about.
func pathTexts(operation catalog.Operation, arguments map[string]any) []string {
	var found []string
	for _, parameter := range operation.Parameters {
		if text, ok := arguments[parameter.Name].(string); ok && parameter.In == "path" {
			found = append(found, text)
		}
	}
	return found
}

// request returns the segments of the path and the query of the request that runs an operation in
// the organization with that id. A value in the path is one segment, whatever is in it: permitapi
// escapes it, and refuses what cannot be one. Only an empty one is refused here, because permitapi
// takes an empty segment at the end for the slash that a path can end in. The arguments have passed
// checkArguments, so any other error is a failure of this server.
func request(
	operation catalog.Operation, arguments map[string]any, organization string,
) (segments []string, query url.Values, err error) {
	inPath := map[string]string{}
	query = url.Values{}
	for _, parameter := range operation.Parameters {
		value := arguments[parameter.Name]
		switch {
		case parameter.Name == organizationParameter:
			// With hyphens in it, Permit refuses the statistics of the organization (PER-22859).
			value = strings.ReplaceAll(organization, "-", "")
		case parameter.Name == pageSizeParameter && value == nil:
			value = float64(defaultPageSize)
		}
		texts, err := texts(value)
		switch {
		case err != nil:
			return nil, nil, fmt.Errorf("%s of %s: %w", parameter.Name, operation.ID, err)
		case parameter.In == "path" && len(texts) == 1:
			inPath[parameter.Name] = texts[0]
		case parameter.In == "query" && len(texts) > 0:
			query[parameter.Name] = texts
		}
	}
	for segment := range strings.SplitSeq(strings.TrimPrefix(operation.Path, "/"), "/") {
		if name, isParameter := strings.CutPrefix(segment, "{"); isParameter {
			value, given := inPath[strings.TrimSuffix(name, "}")]
			if !given {
				return nil, nil, fmt.Errorf("the path of %s has no single value for %s",
					operation.ID, segment)
			}
			if value == "" {
				return nil, nil, permitapi.ErrSegment
			}
			segment = value
		}
		segments = append(segments, segment)
	}
	return segments, query, nil
}

// texts returns the texts that stand for the value of an argument in a request: one for each item
// of an array, and none for null.
func texts(value any) ([]string, error) {
	items, isArray := value.([]any)
	if !isArray {
		items = []any{value}
	}
	var found []string
	for _, item := range items {
		switch item := item.(type) {
		case nil:
		case string:
			found = append(found, item)
		case bool:
			found = append(found, strconv.FormatBool(item))
		case float64:
			// Without an exponent, which Permit does not take in an integer.
			found = append(found, strconv.FormatFloat(item, 'f', -1, 64))
		case json.Number:
			found = append(found, item.String())
		default:
			return nil, fmt.Errorf("a %T cannot be part of a request", item)
		}
	}
	return found, nil
}
