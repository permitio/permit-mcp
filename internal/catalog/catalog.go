// Package catalog knows the operations of the Permit API. What each one takes and answers comes
// from the pinned specification. What this server does with it is an Entry, which a person writes.
package catalog

//go:generate go run ./gen

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// Tier says how much harm an operation or a tool can do. It goes by the effect, not by the HTTP
// method.
type Tier string

// The tiers.
const (
	// TierDecide is for the questions to the PDP, which change nothing.
	TierDecide      Tier = "decide"
	TierRead        Tier = "read"
	TierDataWrite   Tier = "data_write"
	TierPolicyWrite Tier = "policy_write"
	TierDelete      Tier = "delete"
	TierAdmin       Tier = "admin"
)

// Scope returns the scope that a caller must have granted for the tier. It is empty for a tier
// that does not exist, and no caller has granted that.
func (t Tier) Scope() string {
	switch t {
	case TierDecide, TierRead:
		return oauth.ScopeRead
	case TierDataWrite:
		return oauth.ScopeDataWrite
	case TierPolicyWrite:
		return oauth.ScopePolicyWrite
	case TierDelete:
		return oauth.ScopeDelete
	case TierAdmin:
		return oauth.ScopeAdmin
	}
	return ""
}

// List says in what shape an operation answers with a list.
type List string

// The shapes of a list.
const (
	// ListNone is an answer that is not a list.
	ListNone List = ""
	// ListArray is a JSON array.
	ListArray List = "array"
	// ListPaged is an object whose field data has the array.
	ListPaged List = "paged"
	// ListEither is one of the two, which the parameters of the request decide.
	ListEither List = "either"
)

// Definition is what the specification says of an operation. A schema in it is a JSON Schema whose
// references are "#/$defs/" and the name of a schema of the File.
type Definition struct {
	// ID is the operationId.
	ID     string `json:"id"`
	Method string `json:"method"`
	// Path is the template of the path, such as "/v2/projects/{proj_id}".
	Path       string      `json:"path"`
	Summary    string      `json:"summary,omitempty"`
	Deprecated bool        `json:"deprecated,omitempty"`
	Parameters []Parameter `json:"parameters,omitempty"`
	// Body is nil when the operation takes none.
	Body *Body `json:"body,omitempty"`
	// Response is the schema of a successful answer. It is empty when there is none.
	Response json.RawMessage `json:"response,omitempty"`
	List     List            `json:"list,omitempty"`
}

// Parameter is a parameter in the path or the query. The catalog leaves out those in headers and
// cookies, which no caller may set.
type Parameter struct {
	Name string `json:"name"`
	// In is "path" or "query".
	In          string          `json:"in"`
	Required    bool            `json:"required,omitempty"`
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"schema"`
}

// Body is the JSON body of a request.
type Body struct {
	Required bool            `json:"required,omitempty"`
	Schema   json.RawMessage `json:"schema"`
}

// File is a generated catalog.
type File struct {
	// SpecSHA256 is the checksum of the pinned specification that the file comes from.
	SpecSHA256 string       `json:"spec_sha256"`
	Operations []Definition `json:"operations"`
	// Schemas are the ones that the operations refer to, by name.
	Schemas map[string]json.RawMessage `json:"schemas"`
}

// Entry is what a person decided about an operation.
type Entry struct {
	// Exposed says that the tools may offer the operation. Reason says why not when it is false.
	Exposed bool
	Reason  string
	Tier    Tier
	// Description says in a sentence or two what the operation does, for the model that chooses it.
	Description string
	// Fields are the fields of the answer that a caller gets to see, and no others. Of the answer
	// to a write, the tools show only the task_id, and else what a read has afterwards. Each is a
	// path from the answer, or from one item of a list, with dots between the names, such as "key"
	// or "roles.key"; an array on the way stands for each of its items. A "*" stands for every key
	// of a map, as in "actions.*.name". A path ends at a value that is no object. One that ends in
	// ".*" takes everything below it, which is for data of the customer that has no schema.
	Fields []string
	// Refused are the arguments of the operation that this server never sends: the name of a
	// parameter, or the path of a field of the body, such as "body.settings.key", where an array on
	// the way stands for each of its items. An Operation does not have them, so that a call with
	// one is refused as if Permit did not know it.
	Refused []string
	// Whole says that the Permit API ignores page and per_page here, and always sends the whole
	// list. Should it begin to follow them, the server would take a page for the whole list, and no
	// test in this repository would notice. The end-to-end tests of PER-21789 would: they read each
	// of these lists from a real Permit in two pages, and look for every item in them.
	Whole bool
	// Effects says what else changes, such as what is deleted along with it. It is empty when
	// nothing does.
	Effects string
	// Change says how a write is planned. It is nil for a read, and can be for a write that is not
	// Exposed.
	Change *Change
}

// Operation is an operation with the decisions about it. Its Definition does not have the
// arguments that are Refused.
type Operation struct {
	Definition
	Entry
}

// Catalog has the operations of a File.
type Catalog struct {
	// operations are in the order of their ids.
	operations []Operation
	schemas    map[string]json.RawMessage
}

// New returns the operations of file with their entries. Each operation needs one, and each entry
// an operation. The error names all that are wrong, in themselves too.
func New(file File, entries map[string]Entry) (*Catalog, error) {
	c := &Catalog{schemas: file.Schemas}
	var problems []error
	left := maps.Clone(entries)
	for _, definition := range file.Operations {
		entry, ok := left[definition.ID]
		if !ok {
			problems = append(problems, fmt.Errorf("catalog: %q has no entry of its own",
				definition.ID))
			continue
		}
		delete(left, definition.ID)
		taken, refused := withoutRefused(definition, entry, file.Schemas)
		problems = append(problems, refused...)
		problems = append(problems, check(taken, entry, file.Schemas)...)
		c.operations = append(c.operations, Operation{Definition: taken, Entry: entry})
	}
	for _, id := range slices.Sorted(maps.Keys(left)) {
		problems = append(problems, fmt.Errorf("catalog: there is no operation %q", id))
	}
	slices.SortFunc(c.operations, compareID)
	for _, operation := range c.operations {
		if operation.Change != nil {
			problems = append(problems, c.checkChange(operation)...)
		}
	}
	if err := errors.Join(problems...); err != nil {
		return nil, err
	}
	return c, nil
}

// Operations returns every operation in the order of their ids, exposed or not.
func (c *Catalog) Operations() []Operation {
	return slices.Clone(c.operations)
}

// Operation returns the operation with that id, exposed or not.
func (c *Catalog) Operation(id string) (Operation, bool) {
	wanted := Operation{ID: id}
	i, ok := slices.BinarySearchFunc(c.operations, wanted, compareID)
	if !ok {
		return Operation{}, false
	}
	return c.operations[i], true
}

func compareID(a, b Operation) int {
	switch {
	case a.ID < b.ID:
		return -1
	case a.ID > b.ID:
		return 1
	}
	return 0
}
