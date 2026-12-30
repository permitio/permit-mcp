package tools

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

// recorder answers in memory what opens a session, and keeps every other request.
type recorder struct{ sent []*http.Request }

func (r *recorder) RoundTrip(req *http.Request) (*http.Response, error) {
	answer := httptest.NewRecorder()
	if req.URL.Path == "/v2/api-key/scope" {
		api(answer, req)
	} else {
		r.sent = append(r.sent, req)
		// A success, because after a failure the read waits and tries again.
		_, _ = io.WriteString(answer, `{}`)
	}
	return answer.Result(), nil
}

// fuzzCatalog returns operations with the same arguments. One path ends in a parameter, where an
// empty value would look like the slash that the other path ends in.
func fuzzCatalog(f *testing.F) (*catalog.Catalog, []catalog.Operation) {
	f.Helper()
	text := json.RawMessage(`{"type": "string"}`)
	parameters := []catalog.Parameter{{Name: "q", In: "query", Schema: text}}
	for _, name := range []string{"org_id", "thing_id", "of_id"} {
		parameters = append(parameters,
			catalog.Parameter{Name: name, In: "path", Required: true, Schema: text})
	}
	var file catalog.File
	entries := map[string]catalog.Entry{}
	for id, path := range map[string]string{
		"get_thing":  "/v2/{org_id}/things/{thing_id}/of/{of_id}",
		"list_parts": "/v2/{org_id}/things/{thing_id}/of/{of_id}/parts/",
	} {
		file.Operations = append(file.Operations, catalog.Definition{
			ID: id, Method: "GET", Path: path, Parameters: parameters,
			Response: json.RawMessage(`{"properties": {"id": {"type": "string"}}}`),
		})
		entries[id] = catalog.Entry{
			Exposed: true, Tier: catalog.TierRead, Description: "Reads.", Fields: []string{"id"},
		}
	}
	c, err := catalog.New(file, entries)
	if err != nil {
		f.Fatal(err)
	}
	return c, c.Operations()
}

// FuzzRequest runs what the tool read does with any arguments that a model can write. A request
// that is sent has to stay the operation, in the organization of the session. Arguments that are
// refused send none.
func FuzzRequest(f *testing.F) {
	for _, value := range []string{
		"plain", "..", ".", "", "a/b", "%2e%2e", "%2F", "?x=1", "#part", "//evil.test",
		"@evil.test", "{org_id}", `\..\`, "\x00\r\n", "ü",
	} {
		f.Add(`{}`, value, "o", "q")
		f.Add(`{}`, "t", value, value)
	}
	for _, seed := range []string{
		`{"thing_id": "t", "of_id": "o", "org_id": "` + orgB + `"}`,
		`{"thing_id": "t", "of_id": "o", "other": "x"}`,
		`{"thing_id": 1, "of_id": "o"}`,
		`{"thing_id": "t", "of_id": null}`,
		`{"thing_id": "t", "of_id": {"a": "b"}, "q": ["x"]}`,
	} {
		f.Add(seed, "t", "o", "q")
	}
	c, operations := fuzzCatalog(f)
	transport := new(recorder)
	client, err := permitapi.New("https://api.permit.test", subjects{},
		&http.Client{Transport: transport})
	if err != nil {
		f.Fatal(err)
	}
	session, err := client.Open(f.Context(), nil, "")
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, text, thing, of, q string) {
		// The first map has any names and types. The second one is often a request that is sent.
		var written map[string]any
		if json.Unmarshal([]byte(text), &written) != nil {
			written = nil
		}
		formed := map[string]any{"thing_id": thing, "of_id": of, "q": q}
		for _, arguments := range []map[string]any{written, formed} {
			for _, operation := range operations {
				transport.sent = nil
				err := readRequest(t, c, session, operation, arguments)
				switch {
				case err != nil && len(transport.sent) > 0:
					t.Errorf("%q was refused with %v after a request", arguments, err)
				case err == nil && len(transport.sent) != 1:
					t.Errorf("%q sent %d requests", arguments, len(transport.sent))
				case err == nil:
					checkSent(t, operation, arguments, transport.sent[0])
				}
			}
		}
	})
}

// readRequest does what runRead does with the arguments, and returns the error that refuses them.
// Any other error fails the test.
func readRequest(
	t *testing.T,
	c *catalog.Catalog,
	session *permitapi.Session,
	operation catalog.Operation,
	arguments map[string]any,
) error {
	t.Helper()
	if err := checkArguments(c, operation, arguments); err != nil {
		if _, ok := errors.AsType[inputError](err); !ok {
			t.Fatalf("checking %q: %v", arguments, err)
		}
		return err
	}
	segments, query, err := request(operation, arguments, session.Organization().ID.String())
	if err == nil {
		var answer json.RawMessage
		err = session.Read(t.Context(), &answer, query, segments...)
	}
	if err != nil && !errors.Is(err, permitapi.ErrSegment) {
		t.Fatalf("reading with %q: %v", arguments, err)
	}
	return err
}

// checkSent checks the request that was sent for the operation with the arguments.
func checkSent(
	t *testing.T,
	operation catalog.Operation,
	arguments map[string]any,
	req *http.Request,
) {
	t.Helper()
	if req.Method != http.MethodGet || req.URL.Scheme != "https" ||
		req.URL.Host != "api.permit.test" || req.Host != "api.permit.test" ||
		req.URL.User != nil || req.URL.Opaque != "" || req.URL.Fragment != "" {
		t.Errorf("%q sent %s %s", arguments, req.Method, req.URL)
	}
	if got := req.Header.Get("X-Permit-Active-Org-Id"); got != orgA {
		t.Errorf("%q was sent in the organization %q", arguments, got)
	}
	want := strings.Split(operation.Path, "/")
	got := strings.Split(req.URL.EscapedPath(), "/")
	if len(got) != len(want) {
		t.Fatalf("%q sent the path %s", arguments, req.URL.EscapedPath())
	}
	for i, level := range want {
		switch name, isParameter := strings.CutPrefix(level, "{"); {
		case level == "{org_id}":
			level = orgASent
		case isParameter:
			value, err := url.PathUnescape(got[i])
			// An empty value or a dot would ask for another thing than the one that was named.
			if err != nil || value != arguments[strings.TrimSuffix(name, "}")] ||
				value == "" || value == "." || value == ".." {
				t.Errorf("%q sent the path %s", arguments, req.URL.EscapedPath())
			}
			continue
		}
		if got[i] != level {
			t.Errorf("%q sent the path %s", arguments, req.URL.EscapedPath())
		}
	}
	query := url.Values{}
	if q, given := arguments["q"].(string); given {
		query.Set("q", q)
	}
	if got, err := url.ParseQuery(req.URL.RawQuery); err != nil || !reflect.DeepEqual(got, query) {
		t.Errorf("%q sent the query %s", arguments, req.URL.RawQuery)
	}
}
