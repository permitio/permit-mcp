package tools

// The wire cases pin, for operations of the Permit API and of the PDP, the requests that the
// server sends and the result that the tool returns. testdata/wire holds them. Their requests come
// from the pinned specifications of internal/catalog/spec, and their results from what a person
// decided to show of each answer, never from what the server did.

import (
	"bytes"
	"cmp"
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
	"testing/synctest"
	"time"
	"uuid"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/plan"
	"github.com/permitio/permit-mcp/v2/internal/standin"
	"github.com/permitio/permit-mcp/v2/internal/valkey"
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
	// Answer is the answer to the last of them. In a case of a plan each has its own.
	Requests []wireRequest   `json:"requests"`
	Answer   json.RawMessage `json:"answer,omitempty"`
	// Result is what the tool returns, without the operation and organization_id that read,
	// plan_change and the tools that apply a plan add. That of a plan is also without what
	// checkPlan checks, and that of an apply without its note when it is noteLater alone.
	Result json.RawMessage `json:"result"`
	// planned are the requests of the plan that a case applies, and nil in any other case.
	planned []wireRequest
	// refusal is the text of a call that has to be refused without a request.
	refusal string
	// atOnce says that the plan reads many objects at once, or what goes along with many parts of
	// one, so that its requests come in any order.
	atOnce bool
	// asks says that the server asks a person before it applies the plan.
	asks bool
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
	// Status and Answer are what a request of a plan or of its apply gets. The status is 200 when
	// nothing is said.
	Status int             `json:"status,omitempty"`
	Answer json.RawMessage `json:"answer,omitempty"`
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

// refusedOperations are the operations of the Permit API that no tool offers.
type refusedOperations struct {
	NotExposed []string `json:"not_exposed"`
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
func loadReadCases() ([]wireCase, error) { return loadCases("reads_*.json") }

// loadPlanCases returns the cases of the operations that plan_change plans.
func loadPlanCases() ([]wireCase, error) {
	cases, err := loadCases("plans_*.json")
	for i := range cases {
		cases[i].Tool = toolPlan
	}
	return cases, err
}

// loadApplyCases returns the cases of the tools that apply a plan. Their files have the write, what
// is read after it and the result. The rest is in the case of the plan with the same title.
func loadApplyCases() ([]wireCase, error) {
	plans, err := loadPlanCases()
	if err != nil {
		return nil, err
	}
	cases, err := loadCases("applies_*.json")
	if err != nil {
		return nil, err
	}
	for i := range cases {
		one := &cases[i]
		at := slices.IndexFunc(plans, func(p wireCase) bool { return p.title() == one.title() })
		if at < 0 || one.Tool != "" || one.Arguments != nil {
			return nil, fmt.Errorf("%s: a case of an apply needs a plan with the same title, and"+
				" takes the tool and the arguments from it", one.title())
		}
		var result struct {
			ApplyWith string `json:"apply_with"`
		}
		if err = json.Unmarshal(plans[at].Result, &result); err != nil {
			return nil, err
		}
		one.Tool, one.Arguments = result.ApplyWith, plans[at].Arguments
		one.planned = plans[at].Requests
	}
	return cases, nil
}

// loadCases returns the cases in the files of testdata/wire whose names match pattern.
func loadCases(pattern string) ([]wireCase, error) {
	names, err := filepath.Glob(filepath.Join("testdata", "wire", pattern))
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
	for _, id := range refused.NotExposed {
		cases = append(cases, wireCase{
			Operation: id, Arguments: json.RawMessage(`{}`),
			refusal: "There is no operation with this id. Call search_operations to find one.",
		})
	}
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
	operation, _ := c.Operation(w.Operation)
	if operation.Change != nil {
		w.atOnce = operation.Change.Items != "" || operation.Change.Objects != nil ||
			len(operation.Change.Along) > 0
		w.asks = approvalOf(operation, true) == approvalAsked
	}
	services := standin.Start()
	defer services.Close()
	caller := services.SignIn(orgA, w.scopes()...)
	api, pdp, err := services.ExchangeClients()
	if err != nil {
		return err
	}
	if err = w.serve(services); err != nil {
		return err
	}
	logs := new(lockedBuffer)
	server := mcp.NewServer(&mcp.Implementation{Name: "wire"}, nil)
	deps := Deps{
		API: api, PDP: pdp, Catalog: c, Logger: slog.New(slog.NewJSONHandler(logs, nil)),
	}
	tool, input := cmp.Or(w.Tool, toolRead), any(w.Arguments)
	sent := map[string]any{"operation": w.Operation, "arguments": w.Arguments}
	if w.Tool == "" || w.changes() {
		input = sent
	}
	if w.changes() {
		deps.Changes = &Changes{
			Plans: planSigner(), Claims: valkey.NewMemory(),
		}
	}
	Register(server, deps)
	if w.planned != nil {
		text, _, planErr := callAs(ctx, server, caller, toolPlan, input)
		if planErr != nil {
			return planErr
		}
		var planned planOutput
		if err = json.Unmarshal([]byte(text), &planned); err != nil {
			return fmt.Errorf("the plan %q: %w", text, err)
		}
		sent["plan_id"] = planned.PlanID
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
	if w.Tool == toolPlan && !failed {
		if text, err = w.checkPlan(c, caller, text); err != nil {
			return errors.Join(err, services.Err(), w.checkRequests(services.Requests()))
		}
	}
	return errors.Join(services.Err(), leaked,
		w.checkRequests(services.Requests()), w.checkResult(text, failed))
}

// changes reports whether the case is one of a plan or of its apply.
func (w wireCase) changes() bool { return w.Tool == toolPlan || w.planned != nil }

// scopes returns what the caller of the case has granted. A plan needs the scope of its operation,
// as its apply does.
func (w wireCase) scopes() []string {
	if w.changes() {
		return []string{
			oauth.ScopeRead, oauth.ScopeDataWrite, oauth.ScopePolicyWrite, oauth.ScopeDelete,
			oauth.ScopeAdmin,
		}
	}
	return []string{oauth.ScopeRead}
}

// checkPlan checks what no case can say of the result of a plan: the plan id is for this caller
// and call, and expires when the result says so, the effects are those of the operation, it says
// whether a person is asked, and about has what the path names. It returns the result without them.
func (w wireCase) checkPlan(
	c *catalog.Catalog, caller *oauth.Caller, text string,
) (string, error) {
	value, err := decodeExact([]byte(text))
	if err != nil {
		return "", err
	}
	result, _ := value.(map[string]any)
	operation, _ := c.Operation(w.Operation)
	id, planned := result["plan_id"].(string)
	if planned {
		var ticket plan.Ticket
		ticket, err = ticketOf(id, w.Arguments, plan.Binding{
			Caller: caller.Key(), Organization: uuid.MustParse(orgA), Operation: w.Operation,
			Scope: operation.Tier.Scope(),
		})
		if err != nil {
			return "", err
		}
		if expires := ticket.Expires.UTC().Format(time.RFC3339); result["expires_at"] != expires {
			return "", fmt.Errorf("expires_at is %v, and the plan has %s",
				result["expires_at"], expires)
		}
		if effects, _ := result["effects"].(string); effects != operation.Effects {
			return "", fmt.Errorf("the effects are %q", effects)
		}
	}
	if note, _ := result["confirmation"].(string); planned &&
		note != approvalOf(operation, true).note() {
		return "", fmt.Errorf("the confirmation is %q", note)
	}
	var arguments map[string]any
	if err = json.Unmarshal(w.Arguments, &arguments); err != nil {
		return "", err
	}
	named, _ := result["about"].(map[string]any)
	for _, parameter := range operation.Parameters {
		if sent := arguments[parameter.Name]; planned && parameter.In == "path" &&
			named[parameter.Name] != sent {
			return "", fmt.Errorf("it is about %v, and the arguments have %v", named, sent)
		}
	}
	delete(result, "about")
	for _, name := range []string{"plan_id", "expires_at", "effects", "confirmation"} {
		if _, given := result[name]; given && !planned {
			return "", fmt.Errorf("there is no plan, but the result has %s", name)
		}
		delete(result, name)
	}
	rest, err := json.Marshal(result)
	return string(rest), err
}

// serve sets what the stand-ins answer to the requests of the case.
func (w wireCase) serve(services *standin.Services) error {
	if len(w.Requests) == 0 {
		return nil
	}
	if w.changes() {
		// Each request gets one answer. checkRequests sees when they come in another order.
		left := slices.Clone(w.Requests)
		if w.planned != nil {
			left = slices.Concat(w.planned, slices.Concat(w.again()...), pinned(w.Requests))
		}
		services.Otherwise(func(
			_ standin.Service, method, path string, query url.Values, _ string,
		) (standin.Answer, bool) {
			i := slices.IndexFunc(left,
				func(r wireRequest) bool { return r.asks(method, path, query) })
			if i < 0 {
				return standin.Answer{}, false
			}
			next := left[i]
			left = slices.Delete(left, i, i+1)
			return standin.Answer{Status: next.Status, Body: string(next.Answer)}, true
		})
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

// again returns what an apply reads before it writes, step by step: what has the ids for its path,
// and what its plan read. It does that once more after the answer of a person.
func (w wireCase) again() [][]wireRequest {
	steps := [][]wireRequest{w.pin(), pinned(w.planned)}
	if w.asks {
		steps = slices.Repeat(steps, 2)
	}
	return steps
}

// pin returns the request for what the path of the write begins with, which can have a key. There
// is none for a write that is about a member or the whole organization.
func (w wireCase) pin() []wireRequest {
	var at, answer string
	switch write := w.Requests[0].Path; {
	case strings.Contains(write, "/shop/prod/"), strings.HasPrefix(write, environmentAt):
		at, answer = environmentAt, anEnvironment
	case strings.HasPrefix(write, projectAt):
		at, answer = projectAt, `{"id": "`+shopID+`"}`
	case strings.HasPrefix(write, guardAt):
		at, answer = guardAt, `{"id": "`+guardID+`"}`
	default:
		return nil
	}
	return []wireRequest{{Method: http.MethodGet, Path: at, Answer: json.RawMessage(answer)}}
}

// pinned returns the requests as an apply sends them: with the ids of the project, the environment
// and the scope of a policy guard, which the cases name by their keys.
func pinned(requests []wireRequest) []wireRequest {
	requests = slices.Clone(requests)
	for i := range requests {
		requests[i].Path = byIDs.Replace(requests[i].Path)
	}
	return requests
}

// callAs connects a client to server, in this process, calls a tool as caller, and returns the
// text of its result and whether that is the text of an error. A person at the client confirms
// every change. A result that holds anything else than that text, and the same as structured
// content, is an error.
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
	client, err := mcp.NewClient(&mcp.Implementation{Name: "wire"}, &mcp.ClientOptions{
		ElicitationHandler: func(
			_ context.Context, req *mcp.ElicitRequest,
		) (*mcp.ElicitResult, error) {
			return agrees(req.Params)
		},
	}).Connect(ctx, forClient, nil)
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
// in their order. Of a write on many, the reads of a step can come in any order.
func (w wireCase) checkRequests(got []standin.Request) error {
	session := slices.Clone(sessionRequests)
	if w.refusal == "" {
		// An organization that the caller names is in each request to the Permit API.
		var named struct {
			OrganizationID string `json:"organization_id"`
		}
		if err := json.Unmarshal(w.Arguments, &named); err != nil {
			return err
		}
		session[1].noOrganization = named.OrganizationID == ""
	}
	var steps [][]wireRequest
	switch {
	case w.planned != nil:
		// The apply uses the token that its plan got by the exchange. The answer of a person comes
		// with a call of its own.
		steps = [][]wireRequest{session, w.planned}
		for read := range slices.Chunk(w.again(), 2) {
			steps = append(append(steps, session[1:]), read...)
		}
		// It asks once more for the organization before it writes.
		made := pinned(w.Requests)
		steps = append(steps, session[2:], made[:1], made[1:])
	case w.refusal == "":
		steps = [][]wireRequest{session, w.Requests}
	}
	want := slices.Concat(steps...)
	if w.atOnce && len(got) == len(want) {
		// Those of one step in the same order on both sides, whatever that is.
		got = slices.Clone(got)
		end := 0
		for _, step := range steps {
			start := end
			end += len(step)
			slices.SortStableFunc(got[start:end], func(a, b standin.Request) int {
				return cmp.Or(cmp.Compare(a.Path, b.Path),
					cmp.Compare(a.Query.Encode(), b.Query.Encode()))
			})
			slices.SortStableFunc(want[start:end], func(a, b wireRequest) int {
				return cmp.Or(cmp.Compare(a.Path, b.Path),
					cmp.Compare(a.Query.Encode(), b.Query.Encode()))
			})
		}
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

// asks reports whether the request is one with the method for the path and the query.
func (r wireRequest) asks(method, path string, query url.Values) bool {
	return r.Method == method && r.Path == path && maps.EqualFunc(r.Query, query, slices.Equal)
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
		if r.Method != http.MethodGet {
			// A write has a connection of its own, so that nothing sends it again.
			header.Set("Connection", "close")
		}
		if r.Body != nil {
			header.Set("Content-Type", "application/json")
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
	if w.Tool == "" || w.changes() {
		for key, value := range map[string]string{
			"operation": w.Operation, "organization_id": orgA,
		} {
			if _, given := want[key]; given {
				return fmt.Errorf("the result of the case has %s, which the tool adds", key)
			}
			want[key] = value
		}
	}
	if w.planned != nil {
		want["note"] = cmp.Or(want["note"], any(noteLater))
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

// TestWireCases runs every case, with a fake clock, so that none runs out of time however slow the
// machine is.
func TestWireCases(t *testing.T) {
	t.Parallel()
	operations, err := catalog.Default()
	if err != nil {
		t.Fatal(err)
	}
	for kind, load := range map[string]func() ([]wireCase, error){
		"reads": loadReadCases, "plans": loadPlanCases, "applies": loadApplyCases,
		"decisions": loadDecisionCases, "refused": loadRefusedCases,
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
				synctest.Test(t, func(t *testing.T) {
					if err := runCase(t.Context(), operations, one); err != nil {
						t.Error(err)
					}
				})
			})
		}
	}
}
