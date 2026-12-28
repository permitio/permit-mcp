package tools

// The wire cases pin, for operations of the Permit API and of the PDP, the requests that the
// server sends and the result that the tool returns. testdata/wire holds them. Their requests come
// from the pinned specifications of internal/catalog/spec, and their results from what a person
// decided to show of each answer, never from what the server did.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/standin"
)

// wireCase is one call of a tool and what has to come of it.
type wireCase struct {
	// Operation is the id of the operation in its specification.
	Operation string `json:"operation"`
	// Name tells apart the cases of one operation.
	Name string `json:"name,omitempty"`
	// Tool is the tool of a decision, and Arguments are its input. A case of an operation of the
	// Permit API has no tool: read runs it, and Arguments are those of the operation.
	Tool      string          `json:"tool,omitempty"`
	Arguments json.RawMessage `json:"arguments"`
	// Requests are those of the call itself, which come after those that open the session.
	// Answer is the answer to the last of them.
	Requests []wireRequest   `json:"requests"`
	Answer   json.RawMessage `json:"answer"`
	// Result is what the tool returns, without the operation and organization_id that read adds.
	Result json.RawMessage `json:"result"`
	// refusal is the text of a call that has to be refused without a request.
	refusal string
}

// wireRequest is a request that a service has to get.
type wireRequest struct {
	// To is the service, which is the Permit API when nothing is said.
	To     standin.Service `json:"to,omitempty"`
	Method string          `json:"method"`
	// Path is escaped, as it is sent.
	Path  string          `json:"path"`
	Query url.Values      `json:"query,omitempty"`
	Body  json.RawMessage `json:"body,omitempty"`
	// noOrganization says that the request names no organization to act in.
	noOrganization bool
}

// sessionRequests are those that each call of a signed-in member sends before its own: the
// exchange of their token, and the two questions that open their session.
var sessionRequests = []wireRequest{
	{To: standin.IDP, Method: http.MethodPost, Path: "/token"},
	// The server asks who the member is before it takes an organization for theirs, unless the
	// caller names one.
	{Method: http.MethodGet, Path: "/v2/members/me", noOrganization: true},
	{Method: http.MethodGet, Path: "/v2/orgs/active/org"},
}

// exchangeForm is the body of the exchange.
var exchangeForm = url.Values{
	"grant_type":           {"urn:ietf:params:oauth:grant-type:token-exchange"},
	"client_id":            {"permit-mcp"},
	"client_secret":        {string(standin.ClientSecret)},
	"subject_token":        {string(standin.SignInToken)},
	"subject_token_type":   {"urn:ietf:params:oauth:token-type:access_token"},
	"requested_token_type": {"urn:ietf:params:oauth:token-type:access_token"},
	"audience":             {"permit-api"},
}

// refusedOperations are the operations of the Permit API that read refuses, by why it does.
type refusedOperations struct {
	NotExposed []string `json:"not_exposed"`
	CannotRun  []string `json:"cannot_run"`
}

// loadWireFile reads a file of testdata/wire into what into points to.
func loadWireFile(name string, into any) error {
	text, err := os.ReadFile(filepath.Join("testdata", "wire", filepath.Base(name)))
	if err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	// What comes after the value would be left out without a word.
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%s: there is more than one value", name)
	}
	return nil
}

// loadReadCases returns the cases of the operations that read runs.
func loadReadCases() ([]wireCase, error) {
	names, err := filepath.Glob(filepath.Join("testdata", "wire", "reads_*.json"))
	if err != nil {
		return nil, err
	}
	var cases []wireCase
	for _, name := range names {
		var section []wireCase
		if err := loadWireFile(name, &section); err != nil {
			return nil, err
		}
		cases = append(cases, section...)
	}
	return cases, nil
}

// loadDecisionCases returns the cases of the operations of the PDP.
func loadDecisionCases() ([]wireCase, error) {
	var cases []wireCase
	err := loadWireFile("decisions.json", &cases)
	return cases, err
}

// loadRefusedCases returns a case for each operation that read refuses.
func loadRefusedCases() ([]wireCase, error) {
	var refused refusedOperations
	if err := loadWireFile("refused.json", &refused); err != nil {
		return nil, err
	}
	var cases []wireCase
	refuse := func(ids []string, refusal string) {
		for _, id := range ids {
			cases = append(cases, wireCase{
				Operation: id, Arguments: json.RawMessage(`{}`), refusal: refusal,
			})
		}
	}
	refuse(refused.NotExposed,
		"There is no operation with this id. Call search_operations to find one.")
	refuse(refused.CannotRun, "This server cannot run this operation yet.")
	return cases, nil
}

// title is what tests call the case.
func (w wireCase) title() string {
	if w.Name == "" {
		return w.Operation
	}
	return w.Operation + "/" + w.Name
}

// runCase calls the tool of a case on a server of its own, which has the operations of c and whose
// services are stand-ins, and returns what is not as the case says.
func runCase(ctx context.Context, c *catalog.Catalog, w wireCase) error {
	services := standin.Start()
	defer services.Close()
	caller := services.SignIn(orgA, oauth.ScopeRead)
	api, pdp, err := services.ExchangeClients()
	if err != nil {
		return err
	}
	if err = w.serve(services); err != nil {
		return err
	}
	logs := new(lockedBuffer)
	server := mcp.NewServer(&mcp.Implementation{Name: "wire"}, nil)
	Register(server, Deps{
		API: api, PDP: pdp, Catalog: c, Logger: slog.New(slog.NewJSONHandler(logs, nil)),
	})
	tool, input := w.Tool, any(w.Arguments)
	if tool == "" {
		tool, input = "read", map[string]any{"operation": w.Operation, "arguments": w.Arguments}
	}
	text, failed, err := callAs(ctx, server, caller, tool, input)
	if err != nil {
		return err
	}
	var leaked error
	if kinds := services.Leaked(text + logs.String()); kinds != nil {
		leaked = fmt.Errorf("the result or the log holds: %q", kinds)
	}
	if strings.Contains(logs.String(), "planted") {
		leaked = errors.Join(leaked, fmt.Errorf("the log holds the answer: %s", logs))
	}
	return errors.Join(services.Err(), leaked,
		w.checkRequests(services.Requests()), w.checkResult(text, failed))
}

// serve sets what the stand-ins answer to the requests of the case.
func (w wireCase) serve(services *standin.Services) error {
	if len(w.Requests) == 0 {
		return nil
	}
	last := w.Requests[len(w.Requests)-1]
	// The PDP takes the key of the environment, which the server asks the Permit API for.
	if last.service() == standin.PDP {
		var at struct {
			Project     string `json:"project"`
			Environment string `json:"environment"`
		}
		if err := json.Unmarshal(w.Arguments, &at); err != nil {
			return err
		}
		services.GiveEnvironmentKey(orgA, at.Project, at.Environment)
	}
	services.Answer(last.service(), last.Method, last.Path,
		standin.Answer{Body: string(w.Answer)})
	return nil
}

// callAs connects a client to server, in this process, calls a tool as caller, and returns the
// text of its result and whether that is the text of an error. A result that holds anything else
// than that text, and the same as structured content, is an error.
func callAs(
	ctx context.Context, server *mcp.Server, caller *oauth.Caller, tool string, input any,
) (string, bool, error) {
	// Added after Register, so that it runs before the middleware of the tools. It passes the
	// caller along as oauth.Protect does.
	server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if call, ok := req.(*mcp.CallToolRequest); ok {
				call.Extra = &mcp.RequestExtra{TokenInfo: &auth.TokenInfo{
					Extra: map[string]any{"permit.caller": caller},
				}}
			}
			return next(ctx, method, req)
		}
	})
	forServer, forClient := mcp.NewInMemoryTransports()
	served, err := server.Connect(ctx, forServer, nil)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = served.Close() }()
	client, err := mcp.NewClient(&mcp.Implementation{Name: "wire"}, nil).
		Connect(ctx, forClient, nil)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = client.Close() }()
	result, err := client.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: input})
	if err != nil {
		return "", false, err
	}
	text, err := onlyText(result)
	return text, result.IsError, err
}

// onlyText returns the text of a result that has no place where something else could come out.
func onlyText(result *mcp.CallToolResult) (string, error) {
	// The SDK says in _meta which server answered, and nothing else may be there.
	meta := maps.Clone(result.Meta)
	delete(meta, "io.modelcontextprotocol/serverInfo")
	if len(result.Content) != 1 || len(meta) > 0 {
		return "", fmt.Errorf("the result has %d contents and the _meta %v",
			len(result.Content), result.Meta)
	}
	part, ok := result.Content[0].(*mcp.TextContent)
	if !ok || part.Meta != nil || part.Annotations != nil {
		return "", fmt.Errorf("the content is not text alone: %#v", result.Content[0])
	}
	// The structured content of a result is what its text says, and an error has none.
	want := []byte("null")
	if !result.IsError {
		want = []byte(part.Text)
	}
	structured, err := json.Marshal(result.StructuredContent)
	if err != nil {
		return "", err
	}
	// The client has read the numbers as other types than json reads them as.
	var got, wanted any
	if err := errors.Join(
		json.Unmarshal(structured, &got), json.Unmarshal(want, &wanted)); err != nil {
		return "", fmt.Errorf("the text %q: %w", part.Text, err)
	}
	if !reflect.DeepEqual(got, wanted) {
		return "", fmt.Errorf("the structured content is %s, the text %s", structured, part.Text)
	}
	return part.Text, nil
}

// checkRequests returns how got differs from the requests that the call has to send, all of them
// in their order.
func (w wireCase) checkRequests(got []standin.Request) error {
	var want []wireRequest
	if w.refusal == "" {
		want = slices.Concat(sessionRequests, w.Requests)
		// An organization that the caller names is in each request to the Permit API.
		var named struct {
			OrganizationID string `json:"organization_id"`
		}
		if err := json.Unmarshal(w.Arguments, &named); err != nil {
			return err
		}
		want[1].noOrganization = named.OrganizationID == ""
	}
	var problems []error
	for i := range max(len(want), len(got)) {
		switch {
		case i >= len(got):
			problems = append(problems, fmt.Errorf("request %d was not sent: %s", i+1, want[i]))
		case i >= len(want):
			problems = append(problems, fmt.Errorf("request %d was not expected: %s %s %s",
				i+1, got[i].Service, got[i].Method, got[i].Path))
		default:
			if err := want[i].check(got[i]); err != nil {
				problems = append(problems, fmt.Errorf("request %d: %w", i+1, err))
			}
		}
	}
	return errors.Join(problems...)
}

// String implements fmt.Stringer, for what tests say of a request.
func (r wireRequest) String() string {
	return fmt.Sprintf("%s %s %s %q", r.service(), r.Method, r.Path, r.Query)
}

func (r wireRequest) service() standin.Service {
	if r.To == "" {
		return standin.API
	}
	return r.To
}

// header returns the headers that the request has, which depend on its service.
func (r wireRequest) header() http.Header {
	header := http.Header{}
	switch r.service() {
	case standin.IDP:
		header.Set("Accept", "application/json")
		header.Set("Content-Type", "application/x-www-form-urlencoded")
	case standin.PDP:
		header.Set("Authorization", "Bearer "+string(standin.EnvironmentKey))
		header.Set("Content-Type", "application/json")
	case standin.API:
		header.Set("Accept", "application/json")
		header.Set("Authorization", "Bearer "+string(standin.ExchangedToken))
		if !r.noOrganization {
			header.Set("X-Permit-Active-Org-Id", orgA)
		}
	}
	return header
}

// check returns how got differs from the request.
func (r wireRequest) check(got standin.Request) error {
	if got.Service != r.service() || got.Method != r.Method || got.Path != r.Path {
		return fmt.Errorf("sent %s %s %s, want %s %s %s",
			got.Service, got.Method, got.Path, r.service(), r.Method, r.Path)
	}
	var problems []error
	if !maps.EqualFunc(got.Query, r.Query, slices.Equal) {
		problems = append(problems, fmt.Errorf("query %q, want %q", got.Query, r.Query))
	}
	if want := r.header(); !maps.EqualFunc(got.Header, want, slices.Equal) {
		problems = append(problems, fmt.Errorf("headers %q, want %q", got.Header, want))
	}
	return errors.Join(append(problems, r.checkBody(got.Body))...)
}

// checkBody returns how body differs from that of the request.
func (r wireRequest) checkBody(body string) error {
	switch {
	case r.service() == standin.IDP:
		form, err := url.ParseQuery(body)
		if err != nil || !maps.EqualFunc(form, exchangeForm, slices.Equal) {
			return fmt.Errorf("body %q, want the form %q", body, exchangeForm)
		}
	case r.Body == nil:
		if body != "" {
			return fmt.Errorf("body %q, want none", body)
		}
	default:
		got, err := decodeExact([]byte(body))
		if err != nil {
			return fmt.Errorf("body %q: %w", body, err)
		}
		want, err := decodeExact(r.Body)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(got, want) {
			return fmt.Errorf("body %s, want %s", body, r.Body)
		}
	}
	return nil
}

// decodeExact reads one JSON value, and keeps each number as it is written.
func decodeExact(text []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(text))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("there is more than one value")
	}
	return value, nil
}

// checkResult returns how what the tool returned differs from the case.
func (w wireCase) checkResult(text string, failed bool) error {
	if w.refusal != "" {
		if !failed || text != w.refusal {
			return fmt.Errorf("returned %q (an error: %t), want the refusal %q",
				text, failed, w.refusal)
		}
		return nil
	}
	if failed {
		return fmt.Errorf("the tool failed: %s", text)
	}
	got, err := decodeExact([]byte(text))
	if err != nil {
		return fmt.Errorf("result %q: %w", text, err)
	}
	value, err := decodeExact(w.Result)
	if err != nil {
		return err
	}
	want, ok := value.(map[string]any)
	if !ok {
		return errors.New("the result of the case is no object")
	}
	if w.Tool == "" {
		for key, value := range map[string]string{
			"operation": w.Operation, "organization_id": orgA,
		} {
			if _, given := want[key]; given {
				return fmt.Errorf("the result of the case has %s, which read adds", key)
			}
			want[key] = value
		}
	}
	if !reflect.DeepEqual(got, any(want)) {
		wanted, err := json.Marshal(want)
		return errors.Join(fmt.Errorf("result %s, want %s", text, wanted), err)
	}
	return nil
}

// TestAWireResultLeavesOutWhatReadAdds has cases that say it themselves, and wrong.
func TestAWireResultLeavesOutWhatReadAdds(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"operation", "organization_id"} {
		one := wireCase{Operation: "get_thing", Result: json.RawMessage(`{"` + key + `":"other"}`)}
		text := `{"operation":"get_thing","organization_id":"` + orgA + `"}`
		if err := one.checkResult(text, false); err == nil {
			t.Errorf("a result with %s passes", key)
		}
	}
}

// TestWireCases runs every case.
func TestWireCases(t *testing.T) {
	t.Parallel()
	operations, err := catalog.Default()
	if err != nil {
		t.Fatal(err)
	}
	for kind, load := range map[string]func() ([]wireCase, error){
		"reads": loadReadCases, "decisions": loadDecisionCases, "refused": loadRefusedCases,
	} {
		cases, err := load()
		if err != nil {
			t.Fatal(err)
		}
		if len(cases) == 0 {
			t.Fatalf("there are no cases of %s", kind)
		}
		for _, one := range cases {
			t.Run(kind+"/"+one.title(), func(t *testing.T) {
				t.Parallel()
				if err := runCase(t.Context(), operations, one); err != nil {
					t.Error(err)
				}
			})
		}
	}
}
