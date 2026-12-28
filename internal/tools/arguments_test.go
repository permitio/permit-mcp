package tools

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

// permitCatalog returns a catalog of the real operations, none of which is exposed.
func permitCatalog(t *testing.T) *catalog.Catalog {
	t.Helper()
	file, err := catalog.PermitAPI()
	if err != nil {
		t.Fatal(err)
	}
	tiers := map[string]catalog.Tier{
		http.MethodGet: catalog.TierRead, http.MethodDelete: catalog.TierDelete,
	}
	entries := map[string]catalog.Entry{}
	for _, operation := range file.Operations {
		entries[operation.ID] = catalog.Entry{
			Tier: tiers[operation.Method], Reason: "It is not decided here.",
		}
		if entries[operation.ID].Tier == "" {
			entries[operation.ID] = catalog.Entry{
				Tier: catalog.TierDataWrite, Reason: "It is not decided here.",
			}
		}
	}
	c, err := catalog.New(file, entries)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCheckArguments(t *testing.T) {
	c, err := catalog.New(catalog.File{Schemas: map[string]json.RawMessage{
		"Kind": json.RawMessage(`{"type": "string", "enum": ["big", "small"]}`),
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	parameter := func(name, in, schema string) catalog.Parameter {
		return catalog.Parameter{
			Name: name, In: in, Required: in == "path", Schema: json.RawMessage(schema),
		}
	}
	operation := catalog.Operation{ID: "list", Parameters: []catalog.Parameter{
		parameter("org_id", "path", `{"type": "string"}`),
		parameter("env_id", "path", `{"type": "string"}`),
		parameter("proj_id", "path", `{"type": "string"}`),
		parameter("kind", "query", `{"$ref": "#/$defs/Kind"}`),
		parameter("keys", "query", `{"anyOf": [
			{"type": "array", "items": {"type": "string"}, "maxItems": 2}, {"type": "null"}]}`),
		parameter("per_page", "query", `{"type": "integer", "minimum": 1, "maximum": 100}`),
	}}
	const (
		wrong = "The arguments do not fit the operation."
		other = " There is a name that the operation does not take."
		takes = other + " It takes: env_id, keys, kind, per_page, proj_id."
		hint  = " Call describe_operation to see its input schema."
	)
	for name, tt := range map[string]struct {
		arguments, want string
	}{
		"all right": {`{"env_id": "e", "proj_id": "p", "kind": "big", "keys": ["a", "b"],
			"per_page": 100}`, ""},
		"null where it may be": {`{"env_id": "e", "proj_id": "p", "keys": null}`, ""},
		"nothing":              {`null`, wrong + " Missing: env_id, proj_id." + hint},
		"one is missing":       {`{"env_id": "e"}`, wrong + " Missing: proj_id." + hint},
		"of another type": {
			`{"env_id": 5, "proj_id": "p"}`, wrong + " The value does not fit: env_id." + hint,
		},
		"null where it may not be": {
			`{"env_id": null, "proj_id": "p"}`, wrong + " The value does not fit: env_id." + hint,
		},
		"not of the choices": {
			`{"env_id": "e", "proj_id": "p", "kind": "planted"}`,
			wrong + " The value does not fit: kind." + hint,
		},
		"over the maximum": {
			`{"env_id": "e", "proj_id": "p", "per_page": 101}`,
			wrong + " The value does not fit: per_page." + hint,
		},
		"too many": {
			`{"env_id": "e", "proj_id": "p", "keys": ["planted", "b", "c"]}`,
			wrong + " The value does not fit: keys." + hint,
		},
		"an unknown name": {
			`{"env_id": "e", "proj_id": "p", "planted": "planted"}`, wrong + takes + hint,
		},
		"the organization": {
			`{"env_id": "e", "proj_id": "p", "org_id": "planted"}`, wrong + takes + hint,
		},
		"everything at once": {
			`{"env_id": ["planted"], "per_page": "planted", "planted": {}}`,
			wrong + " Missing: proj_id. The value does not fit: env_id, per_page." + takes + hint,
		},
	} {
		t.Run(name, func(t *testing.T) {
			// A read has the numbers as floats, and a plan as they are written.
			var arguments map[string]any
			var exact exactArguments
			if json.Unmarshal([]byte(tt.arguments), &arguments) != nil ||
				json.Unmarshal([]byte(tt.arguments), &exact) != nil {
				t.Fatalf("%s is no JSON", tt.arguments)
			}
			for _, given := range []map[string]any{arguments, exact} {
				got := checkArguments(c, operation, given)
				invalid, _ := errors.AsType[inputError](got)
				if (got == nil) != (tt.want == "") || string(invalid) != tt.want {
					t.Errorf("%v: got %v\nwant %s", given, got, tt.want)
				}
			}
		})
	}
	err = checkArguments(c, operation, map[string]any{"per_page": json.Number("1e999")})
	if !errors.Is(err, errNumber) {
		t.Errorf("got %v for a number that is too large", err)
	}
	err = checkArguments(c, catalog.Operation{ID: "get"}, map[string]any{"planted": 1.0})
	if want := wrong + other + " It takes none." + hint; err == nil || err.Error() != want {
		t.Errorf("got %v\nwant %s", err, want)
	}
}

// TestPathTexts checks that only the path says what a call is about: a filter does not.
func TestPathTexts(t *testing.T) {
	got := pathTexts(catalog.Operation{Parameters: []catalog.Parameter{
		{Name: "env_id", In: "path"}, {Name: "of", In: "query"}, {Name: "number", In: "path"},
	}}, map[string]any{"env_id": "e", "of": "o", "number": 1.0})
	if want := []string{"e"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRequest(t *testing.T) {
	operation := catalog.Operation{
		ID: "list", Path: "/v2/{org_id}/{env_id}/things/",
		Parameters: []catalog.Parameter{
			{Name: "org_id", In: "path"},
			{Name: "env_id", In: "path"},
			{Name: "of", In: "query"},
			{Name: "per_page", In: "query"},
		},
	}
	big := "1000000000000000000000"
	for name, tt := range map[string]struct {
		arguments string
		segments  []string
		query     url.Values
	}{
		"nothing but the path": {
			`{"env_id": "e"}`,
			[]string{"v2", orgASent, "e", "things", ""},
			url.Values{"per_page": {"30"}},
		},
		"text that means something in a URL": {
			`{"env_id": "../%2e?a=b", "of": "a&b=c"}`,
			[]string{"v2", orgASent, "../%2e?a=b", "things", ""},
			url.Values{"of": {"a&b=c"}, "per_page": {"30"}},
		},
		"the name of another parameter": {
			`{"env_id": "{org_id}"}`,
			[]string{"v2", orgASent, "{org_id}", "things", ""},
			url.Values{"per_page": {"30"}},
		},
		"an organization of the client": {
			`{"env_id": "e", "org_id": "` + orgB + `"}`,
			[]string{"v2", orgASent, "e", "things", ""},
			url.Values{"per_page": {"30"}},
		},
		"numbers": {
			`{"env_id": 1e21, "of": [12345678901234568, 0.0000001, 2.50, -3, 1e21], "per_page": 7}`,
			[]string{"v2", orgASent, big, "things", ""},
			url.Values{
				"of":       {"12345678901234568", "0.0000001", "2.5", "-3", big},
				"per_page": {"7"},
			},
		},
		"booleans and null": {
			`{"env_id": true, "of": [true, null, false]}`,
			[]string{"v2", orgASent, "true", "things", ""},
			url.Values{"of": {"true", "false"}, "per_page": {"30"}},
		},
		"a parameter of null": {
			`{"env_id": "e", "of": null, "per_page": null}`,
			[]string{"v2", orgASent, "e", "things", ""},
			url.Values{"per_page": {"30"}},
		},
		"no path argument": {`{}`, nil, nil},
		"an object":        {`{"env_id": "e", "of": {"planted": 1}}`, nil, nil},
		"nested arrays":    {`{"env_id": "e", "of": [["planted"]]}`, nil, nil},
		"several segments": {`{"env_id": ["e", "f"]}`, nil, nil},
	} {
		t.Run(name, func(t *testing.T) {
			var arguments map[string]any
			if err := json.Unmarshal([]byte(tt.arguments), &arguments); err != nil {
				t.Fatal(err)
			}
			segments, query, err := request(operation, arguments, orgA)
			if tt.segments == nil {
				if _, invalid := errors.AsType[inputError](err); err == nil || invalid {
					t.Errorf("got %q, %v and the error %v", segments, query, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(segments, tt.segments) || !reflect.DeepEqual(query, tt.query) {
				t.Errorf("got %q and %v, want %q and %v", segments, query, tt.segments, tt.query)
			}
		})
	}
}

// TestRequestRefusesAnEmptyPathArgument has it at the end of the path, where the client takes an
// empty segment for the slash of a template: that would ask for the list and not for one thing.
func TestRequestRefusesAnEmptyPathArgument(t *testing.T) {
	_, _, err := request(catalog.Operation{
		Path:       "/v2/things/{thing_id}",
		Parameters: []catalog.Parameter{{Name: "thing_id", In: "path"}},
	}, map[string]any{"thing_id": ""}, orgA)
	if !errors.Is(err, permitapi.ErrSegment) {
		t.Errorf("got %v", err)
	}
}

// TestRequestGivesTheOrganizationInTheQueryToo has an operation that no specification has yet.
func TestRequestGivesTheOrganizationInTheQueryToo(t *testing.T) {
	_, query, err := request(catalog.Operation{
		Path: "/v2/things", Parameters: []catalog.Parameter{{Name: "org_id", In: "query"}},
	}, map[string]any{"org_id": orgB}, orgA)
	if err != nil || !reflect.DeepEqual(query, url.Values{"org_id": {orgASent}}) {
		t.Errorf("got %v, %v", query, err)
	}
}

// TestEveryReadCanBeRequested checks what read relies on, for every operation of the Permit API
// that it could run: the validator takes the input schema, the path has a parameter for each of
// its names, and the size of a page has a limit.
func TestEveryReadCanBeRequested(t *testing.T) {
	c := permitCatalog(t)
	var large []string
	for _, operation := range c.Operations() {
		if !readable(operation) {
			continue
		}
		arguments := map[string]any{"planted": true}
		err := checkArguments(c, operation, arguments)
		if _, ok := errors.AsType[inputError](err); !ok {
			t.Errorf("%s: checking its arguments gives %v", operation.ID, err)
		}
		hasPage, hasSize := false, false
		for _, parameter := range operation.Parameters {
			switch {
			case parameter.In == "path":
				arguments[parameter.Name] = "a value"
			case parameter.Name == pageParameter:
				hasPage = true
			case parameter.Name == pageSizeParameter:
				hasSize = true
				var schema struct{ Default, Maximum int }
				if json.Unmarshal(parameter.Schema, &schema) != nil || schema.Maximum == 0 {
					t.Errorf("%s: per_page has no maximum", operation.ID)
				}
				if schema.Default != defaultPageSize {
					t.Errorf("%s: per_page is %d by default", operation.ID, schema.Default)
				}
				if schema.Maximum > maxPageSize {
					large = append(large, operation.ID)
				}
			}
		}
		if isList := operation.List != catalog.ListNone; hasPage != hasSize || isList && !hasSize {
			t.Errorf("%s: page is %v and per_page %v", operation.ID, hasPage, hasSize)
		}
		segments, _, err := request(operation, arguments, orgA)
		want := strings.ReplaceAll(operation.Path, "{org_id}", orgASent)
		want = regexp.MustCompile(`{\w+}`).ReplaceAllString(want, "a value")
		if got := "/" + strings.Join(segments, "/"); err != nil || got != want {
			t.Errorf("%s: %s gives %s, %v", operation.ID, operation.Path, got, err)
		}
	}
	want := []string{"list_role_assignments", "list_role_assignments_detailed"}
	if !slices.Equal(large, want) {
		t.Errorf("more than %d on a page: %v, want %v", maxPageSize, large, want)
	}
}
