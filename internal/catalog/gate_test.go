package catalog

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// thing is the schema of the answers in these tests. It has a field of each kind.
const thing = `{"type":"object","properties":{
	"key":{"type":"string"},
	"name":{"anyOf":[{"type":"string"},{"type":"null"}]},
	"tags":{"type":"array","items":{"type":"string"}},
	"owner":{"$ref":"#/$defs/Owner"},
	"members":{"anyOf":[{"type":"array","items":{"$ref":"#/$defs/Owner"}},{"type":"null"}]},
	"attributes":{"type":"object","additionalProperties":true},
	"type_attributes":{"type":"object"},
	"conditions":{},
	"profile":{"type":"object","properties":{"attributes":{"type":["object","null"]}}},
	"settings":{"type":"object"},
	"raw_attributes":{"type":"object"},
	"text_or_map":{"anyOf":[{"type":"string"},{"type":"object"}]},
	"key_or_owner":{"anyOf":[{"type":"string"},{"$ref":"#/$defs/Owner"}]},
	"all_of":{"allOf":[{"$ref":"#/$defs/Owner"}]},
	"actions":{"type":"object","additionalProperties":{"$ref":"#/$defs/Owner"}},
	"levels":{"type":"object","additionalProperties":{"type":"array","items":{"type":"string"}}},
	"patterns":{"type":"object","patternProperties":{"^a":{"$ref":"#/$defs/Owner"}}},
	"map_of_maps":{"type":"object","additionalProperties":{
		"type":"object","additionalProperties":{"$ref":"#/$defs/Owner"}}},
	"map_of_patterns":{"type":"object","additionalProperties":{
		"type":"object","patternProperties":{"^a":{"$ref":"#/$defs/Owner"}}}},
	"mixed":{"anyOf":[{"$ref":"#/$defs/Owner"},{"type":"object"}]},
	"extended":{"type":"object","properties":{"key":{"type":"string"}},"additionalProperties":true},
	"client_secret":{"type":"string"},
	"invite_code":{"type":"string"},
	"credentials":{"type":"object","properties":{
		"auth_type":{"type":"string"},"username":{"type":"string"}}}
}}`

// gateFile returns a file with the operation "op", which answers with a list of things.
func gateFile(method, path string, list List) File {
	response := `{"$ref":"#/$defs/Thing"}`
	paged := `{"type":"object","properties":{"total_count":{"type":"integer"},` +
		`"data":{"type":"array","items":{"$ref":"#/$defs/Thing"}}}}`
	switch list {
	case ListNone:
	case ListArray:
		response = `{"type":"array","items":` + response + `}`
	case ListPaged:
		response = paged
	case ListEither:
		response = `{"anyOf":[{"type":"array","items":` + response + `},` + paged + `]}`
	}
	return File{
		Operations: []Definition{{
			ID: "op", Method: method, Path: path, Response: json.RawMessage(response), List: list,
		}},
		Schemas: map[string]json.RawMessage{
			"Thing": json.RawMessage(thing),
			"Owner": json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"},` +
				`"labels":{"type":"object","additionalProperties":{"type":"string"}}}}`),
		},
	}
}

func TestNewAcceptsFields(t *testing.T) {
	t.Parallel()
	for _, list := range []List{ListNone, ListArray, ListPaged, ListEither} {
		t.Run(string(list), func(t *testing.T) {
			t.Parallel()
			_, err := New(gateFile("GET", "/v2/things", list), map[string]Entry{"op": {
				Exposed: true, Tier: TierRead, Description: "Lists things.",
				Fields: []string{
					"key", "name", "tags", "owner.id", "owner.labels.*", "members.id",
					"attributes.*", "type_attributes.*", "conditions.*", "profile.attributes.*",
					"actions.*.id", "levels.*", "actions.*.labels.*", "patterns.*.id", "mixed.id",
					"extended.key", "all_of.id", "credentials.auth_type",
					"key_or_owner", "key_or_owner.id",
				},
			}})
			if err != nil {
				t.Error(err)
			}
		})
	}
}

func TestNewRefusesEntries(t *testing.T) {
	t.Parallel()
	change := func(tier Tier) Entry {
		return Entry{Exposed: true, Tier: tier, Description: "Changes a thing."}
	}
	hidden := func(tier Tier) Entry { return Entry{Tier: tier, Reason: "a test"} }
	const closed = "changes on this route are not offered"
	for name, test := range map[string]struct {
		method, path string
		entry        Entry
		want         string
	}{
		"no tier":      {"POST", "/v2/things", hidden(""), `there is no tier ""`},
		"unknown tier": {"POST", "/v2/things", change("write"), `there is no tier "write"`},
		"decide":       {"POST", "/v2/things", change(TierDecide), "tier decide is for the PDP"},
		"read that is no GET": {
			"POST", "/v2/things", hidden(TierRead), "the tier read is for GET only",
		},
		"delete as a data write": {
			"DELETE", "/v2/things", hidden(TierDataWrite), "DELETE needs the tier delete or admin",
		},
		"delete as a policy write": {
			"DELETE", "/v2/things", change(TierPolicyWrite),
			"a DELETE needs the tier delete or admin",
		},
		"exposed without a description": {
			"POST", "/v2/things",
			Entry{Exposed: true, Tier: TierDataWrite},
			"is exposed without a description",
		},
		"exposed with a reason": {
			"POST", "/v2/things",
			Entry{Exposed: true, Tier: TierDataWrite, Description: "Adds.", Reason: "a test"},
			"is exposed with a reason not to be",
		},
		"not exposed without a reason": {
			"GET", "/v2/things", Entry{Tier: TierRead}, "is not exposed without a reason",
		},
		"not exposed with fields": {
			"GET", "/v2/things",
			Entry{Tier: TierRead, Reason: "a test", Fields: []string{"key"}},
			"is not exposed but has fields",
		},
		"read without fields": {
			"GET", "/v2/things",
			Entry{Exposed: true, Tier: TierRead, Description: "Gets."},
			"is an exposed read without fields",
		},
		"secret in the answer of a change": {
			"POST", "/v2/things", Entry{
				Exposed: true, Tier: TierDataWrite, Description: "Adds.",
				Fields: []string{"client_secret"},
			}, "it is named like a secret",
		},
		"change of a PDP":   {"PUT", "/v2/pdps/{proj_id}/configs", change(TierAdmin), closed},
		"change of a login": {"POST", "/v2/auth/login", change(TierAdmin), closed},
		"change of the policy repositories": {
			"POST", "/v2/projects/{proj_id}/repos", change(TierAdmin), closed,
		},
		"change of a policy repository": {
			"PUT", "/v2/projects/{proj_id}/repos/{repo_id}/activate", change(TierAdmin), closed,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			refuses(t, gateFile(test.method, test.path, ListNone), test.entry, test.want)
		})
	}
}

// TestNewRefusesADeprecatedOperation has one that an update of the specification can bring.
func TestNewRefusesADeprecatedOperation(t *testing.T) {
	t.Parallel()
	file := gateFile("POST", "/v2/things", ListNone)
	file.Operations[0].Deprecated = true
	refuses(t, file, Entry{Exposed: true, Tier: TierDataWrite, Description: "Adds."},
		"is exposed, but the specification calls it deprecated")
}

func TestNewRefusesFields(t *testing.T) {
	t.Parallel()
	const (
		object = "it ends at an object"
		own    = `"*" stands for an object with fields of its own`
		free   = "it shows a map without a schema"
		secret = "it is named like a secret"
	)
	for field, want := range map[string]string{
		"":                        `the answer has no field ""`,
		"keys":                    `the answer has no field "keys"`,
		"owner.key":               `the answer has no field "key"`,
		"key.id":                  `the answer has no field "id"`,
		"key.*":                   `the answer has no field "*"`,
		"attributes.age":          `the answer has no field "age"`,
		"owner":                   object,
		"members":                 object,
		"attributes":              object,
		"conditions":              object,
		"profile.attributes":      object,
		"settings":                object,
		"text_or_map":             object,
		"key_or_owner":            object,
		"actions.*":               object,
		"map_of_maps.*":           object,
		"map_of_patterns.*":       object,
		"*":                       own,
		"owner.*":                 own,
		"extended.*":              own,
		"mixed.*":                 own,
		"all_of.*":                own,
		"settings.*":              free,
		"raw_attributes.*":        free,
		"text_or_map.*":           free,
		"client_secret":           secret,
		"password":                secret,
		"passwd":                  secret,
		"passphrase":              secret,
		"opal_server_token":       secret,
		"credentials.username":    secret,
		"invite_code":             secret,
		"private_key":             secret,
		"api_key":                 secret,
		"access_key":              secret,
		"signing_key":             secret,
		"apiKey":                  secret,
		"mapping_rules.headers.*": secret,
		"request_body":            secret,
		"response_body":           secret,
	} {
		t.Run(field, func(t *testing.T) {
			t.Parallel()
			refuses(t, gateFile("GET", "/v2/things", ListArray), Entry{
				Exposed: true, Tier: TierRead, Description: "Lists things.",
				// That fields of an object are named does not make the object one of them.
				Fields: []string{"key", "owner.id", "members.id", "actions.*.id", field},
			}, fmt.Sprintf("the field %q: %s", field, want))
		})
	}
}

// TestNewRefusesFieldsLeftOut checks that the gate refuses fields of the Permit API that the
// entries leave out because a secret, or data that nobody has looked at, can be in them.
func TestNewRefusesFieldsLeftOut(t *testing.T) {
	t.Parallel()
	file, err := PermitAPI()
	if err != nil {
		t.Fatal(err)
	}
	for id, fields := range map[string][]string{
		"get_api_event": {"request_body", "response_body"},
		"get_api_event_v2_history__event_id__get": {"request_body", "response_body"},
		"get_detailed_audit_log":                  {"context.*", "input.*", "result.*"},
		"get_environment":                         {"jwks.jwks.keys.*", "settings.*"},
		"get_organization":                        {"settings.*"},
		"get_organization_member":                 {"identities.auth0_info.*", "settings.*"},
		"get_proxy_config":                        {"mapping_rules.headers.*"},
	} {
		at := slices.IndexFunc(file.Operations, func(d Definition) bool { return d.ID == id })
		if at < 0 {
			t.Errorf("there is no operation %q", id)
			continue
		}
		for _, field := range fields {
			// Without the ".*" a field names the map itself.
			for _, name := range []string{field, strings.TrimSuffix(field, ".*")} {
				if checkField(file.Operations[at], name, fields, file.Schemas) == nil {
					t.Errorf("%q may show %q", id, name)
				}
			}
		}
	}
}

// refuses checks that New has one thing to say about the operation of file with entry: want.
func refuses(t *testing.T, file File, entry Entry, want string) {
	t.Helper()
	_, err := New(file, map[string]Entry{"op": entry})
	if err == nil {
		t.Fatal("no error")
	}
	if text := err.Error(); !strings.HasPrefix(text, `catalog: "op"`) ||
		!strings.Contains(text, want) || strings.Contains(text, "\n") {
		t.Errorf("the error is %q, want one of op with %q", text, want)
	}
}

func TestNewAcceptsChanges(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		method, path string
		entry        Entry
	}{
		{"DELETE", "/v2/things", Entry{Tier: TierDelete, Exposed: true, Description: "Deletes."}},
		{"DELETE", "/v2/things", Entry{Tier: TierAdmin, Reason: "a test"}},
		{"PUT", "/v2/things", Entry{Tier: TierDelete, Exposed: true, Description: "Replaces."}},
		{"POST", "/v2/pdps/{proj_id}/configs", Entry{Tier: TierAdmin, Reason: "a test"}},
		{"POST", "/v2/projects/{proj_id}/repository", Entry{
			Tier: TierAdmin, Exposed: true, Description: "Adds.", Fields: []string{"key"},
		}},
		{"GET", "/v2/projects/{proj_id}/repos", Entry{
			Tier: TierRead, Exposed: true, Description: "Lists.", Fields: []string{"key"},
		}},
	} {
		file := gateFile(test.method, test.path, ListNone)
		if _, err := New(file, map[string]Entry{"op": test.entry}); err != nil {
			t.Errorf("%s %s: %v", test.method, test.path, err)
		}
	}
}

func TestNewNamesEveryProblem(t *testing.T) {
	t.Parallel()
	file := gateFile("GET", "/v2/things", ListArray)
	file.Operations = append(file.Operations, Definition{ID: "other", Method: "DELETE"})
	_, err := New(file, map[string]Entry{
		"op":    {Exposed: true, Tier: TierRead, Fields: []string{"owner", "nothing"}},
		"other": {Tier: TierDataWrite},
	})
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{
		`"op" is exposed without a description`, `"op": the field "owner"`,
		`"op": the field "nothing"`, `"other" is not exposed without a reason`,
		`"other": a DELETE needs`,
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not say %s: %v", want, err)
		}
	}
}

func TestNewRefusesFieldsOfNoAnswer(t *testing.T) {
	t.Parallel()
	file := File{Operations: []Definition{{ID: "op", Method: "POST", Path: "/v2/things"}}}
	entry := Entry{
		Exposed: true, Tier: TierDataWrite, Description: "Adds a thing.", Fields: []string{"key"},
	}
	if _, err := New(file, map[string]Entry{"op": entry}); err == nil ||
		!strings.Contains(err.Error(), `the answer has no field "key"`) {
		t.Errorf("the error is %v", err)
	}
	// A schema that cannot be read has no fields either.
	file.Operations[0].Response = json.RawMessage(`{"$ref":"#/$defs/Thing"}`)
	file.Schemas = map[string]json.RawMessage{"Thing": json.RawMessage(`{`)}
	if _, err := New(file, map[string]Entry{"op": entry}); err == nil {
		t.Error("no error for a schema that cannot be read")
	}
}
