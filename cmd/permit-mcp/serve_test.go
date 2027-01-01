package main

import (
	"bufio"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log" //nolint:depguard // To check where it writes to.
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/golang-jwt/jwt/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/config"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/plan"
	"github.com/permitio/permit-mcp/v2/internal/standin"
	"github.com/permitio/permit-mcp/v2/internal/valkey"
)

const (
	testMCPURL   = "https://mcp.example.test/mcp"
	testAudience = "https://permit-api.example.test"
	testAPIKey   = "permit_key_FAKE" //nolint:gosec // a fake key
	// testEnvironmentKey is the key that the Permit API gives for an environment.
	testEnvironmentKey = "permit_key_FAKE_dev"

	orgA     = "aaaaaaaa-0000-4000-8000-00000000000a"
	orgB     = "bbbbbbbb-0000-4000-8000-00000000000b"
	projectA = "0000000a-0000-4000-8000-0000000000aa"
)

func getenv(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

// memoryNetwork returns a network inside this process. In a bubble of synctest, time passes only
// while everything on it waits, so an answer that comes late cannot use up a limit of the command.
func memoryNetwork() network {
	wires := new(standin.Network)
	return network{
		listen: wires.Listen,
		dial:   wires.Dial,
		valkey: func(url logging.Secret) (*valkey.Store, error) {
			return valkey.OpenOver(url,
				func(ctx context.Context, _ *net.Dialer, address string) (net.Conn, error) {
					return wires.Dial(ctx, "tcp", address)
				})
		},
	}
}

// serve runs a server on the network until t ends, and returns its URL.
func serve(t *testing.T, on network, handler http.Handler) string {
	t.Helper()
	listener, err := on.listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &httptest.Server{
		Listener: listener,
		Config:   &http.Server{Handler: handler, ReadHeaderTimeout: time.Minute},
	}
	server.Start()
	t.Cleanup(server.Close)
	return server.URL
}

// issuer is an identity provider that publishes one key.
type issuer struct {
	URL string
	key *rsa.PrivateKey
}

func newIssuer(t *testing.T, on network) *issuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	keys, err := json.Marshal(map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "1",
		"n": encode(key.N.Bytes()), "e": encode(big.NewInt(int64(key.E)).Bytes()),
	}}})
	if err != nil {
		t.Fatal(err)
	}
	provider := &issuer{key: key}
	provider.URL = serve(t, on, http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/token" {
				_, _ = w.Write(keys)
				return
			}
			if r.PostFormValue("client_secret") != testAPIKey ||
				r.PostFormValue("audience") != testAudience ||
				r.PostFormValue("subject_token") == "" {
				http.Error(w, "planted-answer", http.StatusBadRequest)
				return
			}
			//nolint:gosec // G101: the token is made here.
			_ = json.NewEncoder(w).Encode(map[string]string{
				"access_token": provider.token(t, testAudience, testMCPURL), "token_type": "Bearer",
				"issued_token_type": "urn:ietf:params:oauth:token-type:access_token",
			})
		}))
	return provider
}

// token returns an access token that a member got through client for audience.
func (i *issuer) token(t *testing.T, audience, client string) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": i.URL, "aud": audience, "sub": "member", "azp": client, "typ": "Bearer",
		"scope": "permit:read permit:data:write", "exp": time.Now().Add(5 * time.Minute).Unix(),
	})
	token.Header["kid"] = "1"
	signed, err := token.SignedString(i.key)
	if err != nil {
		t.Error(err)
	}
	return signed
}

// newPermitAPI returns a stand-in for the Permit API with two organizations, of which the first has
// MCP turned on. It serves a member who has a grant in both, by a token that is for the Permit API,
// and testAPIKey, which is for the first.
func newPermitAPI() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		credential := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		claims := jwt.MapClaims{}
		_, _, err := jwt.NewParser().ParseUnverified(credential, claims)
		signedIn := err == nil && claims["aud"] == testAudience
		if !signedIn && credential != testAPIKey {
			http.Error(w, "planted-answer", http.StatusUnauthorized)
			return
		}
		grant := `{"object_type": "org", "access_level": "admin", "organization_id": "` + orgA +
			`"}, {"object_type": "org", "access_level": "read", "organization_id": "` + orgB + `"}`
		answers := map[string]string{
			"/v2/orgs/active/org": fmt.Sprintf(`{"id": %q, "mcp_enabled": %t}`,
				r.Header.Get("X-Permit-Active-Org-Id"),
				r.Header.Get("X-Permit-Active-Org-Id") == orgA),
			"/v2/orgs": `[{"id": "` + orgA + `", "key": "a", "name": "First", "mcp_enabled": true},
				{"id": "` + orgB + `", "key": "b", "name": "Second"}]`,
			"/v2/projects": `[{"id": "` + projectA + `", "key": "shop", "name": "Shop"}]`,
			"/v2/projects/" + projectA + "/envs": `[{"id": "` + orgA + `", "key": "dev",
				"name": "Development", "jwks": "planted-answer"}]`,
			"/v2/api-key/shop/dev": fmt.Sprintf(`{"organization_id": %q, "secret": %q}`,
				r.Header.Get("X-Permit-Active-Org-Id"), testEnvironmentKey),
		}
		if signedIn {
			answers["/v2/members/me"] = `{"id": "` + projectA + `", "email": "dana@permit.test",
				"is_superuser": false, "grants": [` + grant + `]}`
		} else {
			answers["/v2/api-key/scope"] = `{"organization_id": "` + orgA + `"}`
		}
		answer, ok := answers[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusForbidden)
			answer = "planted-answer"
		}
		_, _ = io.WriteString(w, answer)
	})
}

// createsDana is the write that creates the user of newUserAPI, as planUser plans it.
const createsDana = `POST {"first_name":"Danielle","key":"dana"}`

// newUserAPI returns a stand-in like that of newPermitAPI, whose development environment has no
// user, and a function that returns the writes that it got. The first one creates the user dana.
func newUserAPI() (http.Handler, func() []string) {
	others := newPermitAPI()
	var mu sync.Mutex
	var writes []string
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/projects/shop/envs/dev":
			_, _ = fmt.Fprintf(w, `{"id": %q, "project_id": %q, "key": "dev"}`, orgA, projectA)
			return
		case "/v2/facts/shop/dev/users/dana",
			// An apply goes by the ids.
			"/v2/facts/" + projectA + "/" + orgA + "/users/dana",
			"/v2/facts/" + projectA + "/" + orgA + "/users":
		default:
			others.ServeHTTP(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		if r.Method != http.MethodGet {
			writes = append(writes, r.Method+" "+string(body))
		}
		if len(writes) == 0 {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprintf(w, `{"id": %q, "key": "dana", "first_name": "Danielle"}`, projectA)
	})
	return api, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(writes)
	}
}

// planUser plans to create the user of newUserAPI. It returns a function that applies the plan, and
// returns the answer and whether it is an error.
func planUser(t *testing.T, session *mcp.ClientSession) func() (string, bool) {
	t.Helper()
	input := map[string]any{
		"operation": "create_user", "organization_id": orgA,
		"arguments": map[string]any{
			"proj_id": "shop", "env_id": "dev",
			"body": map[string]any{"key": "dana", "first_name": "Danielle"},
		},
	}
	call := func(tool string) (*mcp.CallToolResult, string) {
		result, err := session.CallTool(t.Context(),
			&mcp.CallToolParams{Name: tool, Arguments: input})
		if err != nil {
			t.Fatal(err)
		}
		text, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		return result, string(text)
	}
	planned, text := call("plan_change")
	structured, _ := planned.StructuredContent.(map[string]any)
	if planned.IsError || structured["plan_id"] == nil {
		t.Fatalf("plan_change answers %s", text)
	}
	input["plan_id"] = structured["plan_id"]
	return func() (string, bool) {
		result, answer := call("apply_data_change")
		return answer, result.IsError
	}
}

// planRole plans a change of the policy, whose scope the tokens of the tests do not grant. The
// client is told which scopes to ask for, and where.
func planRole(t *testing.T, client *http.Client) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, testMCPURL,
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{`+
			`"name":"plan_change","arguments":{"operation":"create_role"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Mcp-Protocol-Version", "2025-11-25")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	if err = response.Body.Close(); err != nil {
		t.Error(err)
	}
	const want = `Bearer error="insufficient_scope", ` +
		`resource_metadata="https://mcp.example.test/.well-known/oauth-protected-resource/mcp", ` +
		`scope="permit:read permit:data:write permit:policy:write"`
	got := response.Header.Get("WWW-Authenticate")
	if response.StatusCode != http.StatusForbidden || got != want {
		t.Errorf("the plan of a role is answered with %s and %q", response.Status, got)
	}
}

// newPDP returns a stand-in for the PDP, which allows what is asked with the key of the
// environment.
func newPDP() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/allowed" ||
			r.Header.Get("Authorization") != "Bearer "+testEnvironmentKey {
			http.Error(w, "planted-answer", http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"allow": true, "debug": "planted-answer"}`)
	})
}

// callCheck asks one question in the first organization, which the PDP of newPDP allows.
func callCheck(t *testing.T, session *mcp.ClientSession) {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "check",
		Arguments: map[string]any{
			"organization_id": orgA, "project": "shop", "environment": "dev", "user": "asked-user",
			"action": "read", "resource_type": "document", "tenant": "default",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	text, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	structured, ok := result.StructuredContent.(map[string]any)
	if result.IsError || !ok || structured["allowed"] != true ||
		strings.Contains(string(text), "planted") || strings.Contains(string(text), testAPIKey) {
		t.Errorf("check answers %s", text)
	}
}

// toolNames returns the names of the tools that the server lists to session.
func toolNames(t *testing.T, session *mcp.ClientSession) []string {
	t.Helper()
	listed, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, len(listed.Tools))
	for i, tool := range listed.Tools {
		names[i] = tool.Name
	}
	return names
}

// whoami is what the tests read of the result of the tool.
type whoami struct {
	ActingAs       string `json:"acting_as"`
	Member         *struct{ Email string }
	OrganizationID string `json:"organization_id"`
	Organizations  []struct {
		ID, Name string
		Grants   []struct{ Level, Access string }
	}
	Projects []struct {
		Key          string
		Environments []struct{ Key string }
	}
	Note string
}

// callWhoami calls the tool, and checks that its result has no more than it should.
func callWhoami(t *testing.T, session *mcp.ClientSession, arguments map[string]any) whoami {
	t.Helper()
	result, err := session.CallTool(t.Context(),
		&mcp.CallToolParams{Name: "whoami", Arguments: arguments})
	if err != nil {
		t.Fatal(err)
	}
	text, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError || strings.Contains(string(text), "planted") {
		t.Fatalf("whoami answers %s", text)
	}
	structured, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var got whoami
	if err := json.Unmarshal(structured, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// callRead lists the projects of the first organization with the tool read, which has to know the
// operations of the Permit API for that.
func callRead(t *testing.T, session *mcp.ClientSession) {
	t.Helper()
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "read",
		Arguments: map[string]any{"operation": "list_projects", "organization_id": orgA},
	})
	if err != nil {
		t.Fatal(err)
	}
	text, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError || !strings.Contains(string(text), `"key":"shop"`) {
		t.Errorf("read answers %s", text)
	}
}

// settings are the variables of an HTTP server that accepts the tokens of the issuer.
func (i *issuer) settings() map[string]string {
	return map[string]string{
		config.MCPURL:       testMCPURL,
		config.Listen:       "127.0.0.1:0",
		config.Issuer:       i.URL,
		config.JWKSURL:      i.URL + "/keys",
		config.TokenURL:     i.URL + "/token",
		config.Algorithms:   "RS256",
		config.APIURL:       i.URL,
		config.PDPURL:       i.URL,
		config.APIAudience:  testAudience,
		config.ClientID:     testMCPURL,
		config.ClientSecret: testAPIKey,
	}
}

// newSwitches returns the path of a file of switches with this content.
func newSwitches(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "planted.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// commandLog is what a command writes to its log. The package log of the process writes to that of
// the command that started last, so a test outside of its bubble can get here too.
type commandLog struct {
	mu      sync.Mutex
	text    strings.Builder
	serving chan started // gets the line that says where the command serves
}

type started struct{ Address, URL string }

func (l *commandLog) Write(line []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var at started
	if json.Unmarshal(line, &at) == nil && at.Address != "" {
		l.serving <- at
	}
	return l.text.Write(line)
}

func (l *commandLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

// startHTTP serves as the http command does. It returns the address that is in the log, and a
// function that ends the server as a signal does and returns the log and the error.
func startHTTP(
	t *testing.T, on network, vars map[string]string,
) (address string, stop func() (string, error)) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	logs := &commandLog{serving: make(chan started, 1)}
	ended := make(chan error, 1)
	go func() { ended <- serveHTTP(ctx, getenv(vars), logging.NewOutput(logs), on) }()
	select {
	case at := <-logs.serving:
		if at.URL != testMCPURL {
			t.Fatalf("the server is at %q", at.URL)
		}
		return at.Address, func() (string, error) {
			cancel()
			err := <-ended
			return logs.String(), err
		}
	case err := <-ended:
		t.Fatalf("the command ended before it served: %v, with the log %s", err, logs)
		return "", nil
	}
}

// proxy returns a client that reaches address under every name, as clients reach the server
// through a proxy that ends TLS, and that sends token when there is one.
func proxy(on network, address, token string) *http.Client {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return on.dial(ctx, "tcp", address)
		},
	}
	return &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
		r = r.Clone(r.Context())
		r.URL.Scheme = "http"
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		return transport.RoundTrip(r)
	})}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// connect connects a client, and checks what the server says about itself.
func connect(t *testing.T, transport mcp.Transport) (*mcp.ClientSession, error) {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), transport, nil)
	if err != nil {
		return nil, err
	}
	if info := session.InitializeResult().ServerInfo; info.Name != "permit-mcp" ||
		info.Version != version(debug.ReadBuildInfo()) {
		t.Errorf("the server is %+v", info)
	}
	return session, nil
}

// TestHTTP runs whoami as a member, and has the spans sent to a collector when the server ends. The
// exporter of the spans opens its own connections, so the collector is on the network, and outside
// of the bubble, whose clock would stand still for it.
func TestHTTP(t *testing.T) {
	var spans strings.Builder // Only the handler uses it until the command has ended.
	collector := httptest.NewServer(http.HandlerFunc(
		func(_ http.ResponseWriter, r *http.Request) { _, _ = io.Copy(&spans, r.Body) }))
	defer collector.Close()
	synctest.Test(t, func(t *testing.T) { testHTTP(t, collector, &spans) })
}

func testHTTP(t *testing.T, collector *httptest.Server, spans *strings.Builder) {
	t.Helper()
	on := memoryNetwork()
	provider := newIssuer(t, on)
	settings := provider.settings()
	for name, value := range map[string]string{
		"OTEL_EXPORTER_OTLP_ENDPOINT": collector.URL,
		"OTEL_EXPORTER_OTLP_PROTOCOL": "http/json",
		"OTEL_BSP_SCHEDULE_DELAY":     "3600000", // Nothing is sent before the server ends.
	} {
		t.Setenv(name, value) // The exporter reads its variables itself.
		settings[name] = value
	}
	settings[config.APIURL] = serve(t, on, newPermitAPI())
	settings[config.PDPURL] = serve(t, on, newPDP())
	settings[config.SwitchesFile] = newSwitches(t, `{"changes": true, "organizations": ["*"]}`)
	address, stop := startHTTP(t, on, settings)

	ask := func(method, url, token, body string) int {
		t.Helper()
		request, err := http.NewRequestWithContext(t.Context(), method, url,
			strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		response, err := proxy(on, address, token).Do(request)
		if err != nil {
			t.Fatal(err)
		}
		if err := response.Body.Close(); err != nil {
			t.Error(err)
		}
		return response.StatusCode
	}
	for url, want := range map[string]int{
		testMCPURL:                        http.StatusUnauthorized,
		"https://mcp.example.test/readyz": http.StatusOK,
		"https://mcp.example.test/.well-known/oauth-protected-resource/mcp": http.StatusOK,
		"https://other.example.test/mcp":                                    http.StatusForbidden,
	} {
		if got := ask(http.MethodGet, url, "", ""); got != want {
			t.Errorf("%s answers %d, want %d", url, got, want)
		}
	}

	token := provider.token(t, testMCPURL, "a-client")
	session, err := connect(t, &mcp.StreamableClientTransport{
		Endpoint: testMCPURL, HTTPClient: proxy(on, address, token),
	})
	if err != nil {
		t.Fatalf("a member with a token for the server cannot connect: %v", err)
	}
	all := callWhoami(t, session, nil)
	if all.Member == nil || all.Member.Email != "dana@permit.test" || all.ActingAs != "member" ||
		len(all.Organizations) != 2 || all.Organizations[1].Name != "Second" ||
		all.Organizations[1].Grants[0].Access != "read" || all.Projects != nil || all.Note == "" {
		t.Errorf("without an organization whoami says %+v", all)
	}
	second := callWhoami(t, session, map[string]any{"organization_id": orgB})
	if second.OrganizationID != orgB || len(second.Organizations) != 2 ||
		len(second.Projects) != 1 || second.Projects[0].Environments[0].Key != "dev" {
		t.Errorf("in the second organization whoami says %+v", second)
	}
	callRead(t, session)
	callCheck(t, session)
	if names := toolNames(t, session); slices.Contains(names, "plan_change") {
		t.Errorf("without plan keys the server has the tools %q", names)
	}
	if err := session.Close(); err != nil {
		t.Error(err)
	}
	// This call names no version of the protocol, so it is refused before a tool is looked for.
	if got := ask(http.MethodPost, testMCPURL, token,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"whoami"}}`,
	); got != http.StatusBadRequest {
		t.Errorf("a call without a version is answered %d", got)
	}

	other := provider.token(t, testAudience, "a-client")
	if _, err := connect(t, &mcp.StreamableClientTransport{
		Endpoint: testMCPURL, HTTPClient: proxy(on, address, other), MaxRetries: -1,
	}); err == nil {
		t.Error("a token for another audience is accepted")
	}

	logs, failed := stop()
	collector.Close() // It waits for the handler.
	if !strings.Contains(spans.String(), "tools/call whoami") {
		t.Errorf("the server ended without sending the last spans: %q", spans.String())
	}
	if failed != nil {
		t.Errorf("after the signal the command ends with %v; the log is %s", failed, logs)
	}
	if strings.Count(logs, `"msg":"the switches are set","changes":true`) != 1 {
		t.Errorf("the log does not say once how the switches are set: %s", logs)
	}
	if !strings.Contains(logs, "the Host header is neither") {
		t.Errorf("the log does not say why a host was refused: %s", logs)
	}
	for _, secret := range []string{
		token, other, testAPIKey, "eyJ", "planted", "dana@", "asked-user",
	} {
		if strings.Contains(logs, secret) {
			t.Errorf("the log holds %q: %s", secret, logs)
		}
	}
	type outcome struct{ Tool, Outcome, Organization string }
	var calls []outcome
	for line := range strings.Lines(logs) {
		var record struct {
			outcome

			Msg, Member, Client string
			TraceID             string `json:"trace_id"`
		}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("%v: %s", err, line)
		}
		if record.Msg != "tool call" {
			continue
		}
		calls = append(calls, record.outcome)
		if record.Member != "member" || record.Client != "a-client" || len(record.TraceID) != 32 {
			t.Errorf("a record is %s", line)
		}
	}
	if !slices.Equal(calls, []outcome{
		{"whoami", "ok", ""},
		{"whoami", "ok", orgB},
		{"read", "ok", orgA},
		{"check", "ok", orgA},
		{"", "invalid_input", ""},
	}) {
		t.Errorf("the records are of %q: %s", calls, logs)
	}
}

// TestHTTPWithSwitches runs a server that could change something, with a file that turns that off
// and lists the first of two organizations. How the file is read again is tested where that is.
func TestHTTPWithSwitches(t *testing.T) { synctest.Test(t, testHTTPWithSwitches) }

func testHTTPWithSwitches(t *testing.T) {
	t.Helper()
	on := memoryNetwork()
	provider := newIssuer(t, on)
	settings := provider.settings()
	api, writes := newUserAPI()
	api, beforeAnswer := intercept(api)
	settings[config.APIURL] = serve(t, on, api)
	settings[config.ValkeyURL] = newValkey(t, on)
	settings[config.PlanKeys] = "planted-key-of-at-least-32-characters"
	settings[config.SwitchesFile] = newSwitches(t,
		`{"changes": false, "organizations": ["`+orgA+`"]}`)
	address, stop := startHTTP(t, on, settings)
	session, err := connect(t, &mcp.StreamableClientTransport{
		Endpoint:   testMCPURL,
		HTTPClient: proxy(on, address, provider.token(t, testMCPURL, "a-client")),
	})
	if err != nil {
		t.Fatal(err)
	}

	callRead(t, session)
	if names := toolNames(t, session); !slices.Contains(names, "plan_change") ||
		!slices.Contains(names, "apply_data_change") {
		t.Errorf("while changes are off the server has the tools %q", names)
	}
	for _, tt := range []struct {
		tool  string
		input map[string]any
		want  string
	}{
		{
			"plan_change", map[string]any{
				"operation": "update_user", "organization_id": orgA, "arguments": map[string]any{
					"proj_id": "shop", "env_id": "dev", "user_id": "dana",
					"body": map[string]any{"first_name": "Danielle"},
				},
			}, "has turned changes off",
		},
		{
			"read",
			map[string]any{"operation": "list_projects", "organization_id": orgB},
			"is not open to this organization",
		},
	} {
		result, err := session.CallTool(t.Context(),
			&mcp.CallToolParams{Name: tt.tool, Arguments: tt.input})
		if err != nil {
			t.Fatal(err)
		}
		text, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		if !result.IsError || !strings.Contains(string(text), tt.want) {
			t.Errorf("%s answers %s", tt.tool, text)
		}
	}
	if second := callWhoami(
		t,
		session,
		map[string]any{"organization_id": orgB},
	); second.Note == "" ||
		len(second.Organizations) != 2 || second.OrganizationID != "" ||
		second.Projects != nil {
		t.Errorf("in the organization that is not listed whoami says %+v", second)
	}

	// The switches count until the last call has ended: this one gets its answer from Permit when
	// the server is shutting down already.
	var logs string
	var failed error
	stopped := make(chan struct{})
	beforeAnswer(func() {
		go func() {
			defer close(stopped)
			logs, failed = stop()
		}()
		synctest.Wait() // Until the server waits for the load balancers to see that it ends.
		if ready(t, on, address) {
			t.Error("the server still wants requests while it shuts down")
		}
	})
	callRead(t, session)
	_ = session.Close() // The server can be gone.
	<-stopped
	if failed != nil || len(writes()) > 0 || strings.Contains(logs, "planted") ||
		strings.Contains(logs, "MCP turned on") ||
		strings.Count(logs, `"outcome":"refused"`) != 2 {
		t.Errorf("the command ends with %v, the writes %q, and the log is %s",
			failed, writes(), logs)
	}
}

// TestHTTPOnlyWhereMCPIsOn has a member of two organizations, of which the first has MCP turned on.
func TestHTTPOnlyWhereMCPIsOn(t *testing.T) { synctest.Test(t, testHTTPOnlyWhereMCPIsOn) }

func testHTTPOnlyWhereMCPIsOn(t *testing.T) {
	t.Helper()
	on := memoryNetwork()
	provider := newIssuer(t, on)
	settings := provider.settings()
	settings[config.APIURL] = serve(t, on, newPermitAPI())
	settings[config.RequireEnabled] = "true"
	address, stop := startHTTP(t, on, settings)
	session, err := connect(t, &mcp.StreamableClientTransport{
		Endpoint:   testMCPURL,
		HTTPClient: proxy(on, address, provider.token(t, testMCPURL, "a-client")),
	})
	if err != nil {
		t.Fatal(err)
	}
	callRead(t, session)
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "read",
		Arguments: map[string]any{"operation": "list_projects", "organization_id": orgB},
	})
	if err != nil {
		t.Fatal(err)
	}
	text, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError ||
		!strings.Contains(string(text), "MCP is turned off for this organization, and this call") {
		t.Errorf("where MCP is off read answers %s", text)
	}
	second := callWhoami(t, session, map[string]any{"organization_id": orgB})
	if !strings.HasPrefix(second.Note, "MCP is turned off for this organization.") ||
		len(second.Organizations) != 2 || second.Projects != nil {
		t.Errorf("where MCP is off whoami says %+v", second)
	}
	if err := session.Close(); err != nil {
		t.Error(err)
	}
	logs, failed := stop()
	const line = `"level":"INFO","msg":"only organizations with MCP turned on are served"`
	if failed != nil || strings.Count(logs, line) != 1 ||
		strings.Count(logs, `"outcome":"refused"`) != 1 {
		t.Errorf("the command ends with %v, and the log is %s", failed, logs)
	}
}

// TestHTTPWithABlockedMember blocks a member by each of the two ids that the record of a call has:
// the sub of their token, and their id at Permit. They can sign in and list the tools, and every
// call is refused.
func TestHTTPWithABlockedMember(t *testing.T) {
	for name, tt := range map[string]struct {
		entry    string
		ids      int // how many ids at Permit the entry is
		recorded string
	}{
		"member": {"member", 0, `"member":"member","member_id":""`},
		"member_id": {
			strings.ToUpper(projectA), 1, `"member":"member","member_id":"` + projectA + `"`,
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { blockedMember(t, tt.entry, tt.ids, tt.recorded) })
		})
	}
}

// blockedMember has a member who is blocked by entry call a tool, and looks for who they are in the
// record. ids is how many ids at Permit the entry is.
func blockedMember(t *testing.T, entry string, ids int, recorded string) {
	t.Helper()
	on := memoryNetwork()
	provider := newIssuer(t, on)
	settings := provider.settings()
	settings[config.APIURL] = serve(t, on, newPermitAPI())
	settings[config.SwitchesFile] = newSwitches(t,
		`{"changes": false, "organizations": ["*"], "blocked": {"members": ["`+entry+`"]}}`)
	address, stop := startHTTP(t, on, settings)
	session, err := connect(t, &mcp.StreamableClientTransport{
		Endpoint:   testMCPURL,
		HTTPClient: proxy(on, address, provider.token(t, testMCPURL, "a-client")),
	})
	if err != nil {
		t.Fatal(err)
	}
	if names := toolNames(t, session); !slices.Contains(names, "whoami") {
		t.Errorf("the server has the tools %q", names)
	}
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "whoami"})
	if err != nil {
		t.Fatal(err)
	}
	text, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError || !strings.Contains(string(text), "This server is not open to you") {
		t.Errorf("whoami answers %s", text)
	}
	if err = session.Close(); err != nil {
		t.Error(err)
	}
	logs, failed := stop()
	if failed != nil || !strings.Contains(logs, recorded) ||
		!strings.Contains(logs, `"outcome":"refused"`) ||
		!strings.Contains(logs, fmt.Sprintf(
			`"blocked_organizations":0,"blocked_members":1,"blocked_member_ids":%d}`, ids)) {
		t.Errorf("the command ends with %v, and the log is %s", failed, logs)
	}
}

// TestHTTPWithAllowedClients has a list of apps, and a member who comes through one that is on it
// and through one that is not. The requests are the same but for the app of the token. Whether a
// gateway sends its own token makes no difference.
func TestHTTPWithAllowedClients(t *testing.T) { synctest.Test(t, testHTTPWithAllowedClients) }

func testHTTPWithAllowedClients(t *testing.T) {
	t.Helper()
	const connectURL = "https://gateway.example.test/mcp/permit"
	on := memoryNetwork()
	provider := newIssuer(t, on)
	ofGateway, published := gatewayToken(t)
	settings := provider.settings()
	settings[config.APIURL] = serve(t, on, newPermitAPI())
	settings[config.GatewayJWKSURL] = serve(t, on, published)
	settings[config.AllowedClients] = "gateway-app, second-app"
	settings[config.ConnectURL] = connectURL
	address, stop := startHTTP(t, on, settings)
	listed := provider.token(t, testMCPURL, "gateway-app")
	other := provider.token(t, testMCPURL, "other-app")

	const initialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{` +
		`"protocolVersion":"2025-11-25","capabilities":{},` +
		`"clientInfo":{"name":"test","version":"1"}}}`
	const discover = `{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":{` +
		`"io.modelcontextprotocol/protocolVersion":"2026-07-28",` +
		`"io.modelcontextprotocol/clientCapabilities":{}}}}`
	call := func(version string) string {
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"whoami"`
		if version == "2026-07-28" {
			body += `,"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28",` +
				`"io.modelcontextprotocol/clientCapabilities":{}}`
		}
		return body + `}}`
	}
	refused := 0
	for _, tt := range []struct {
		method, version, mcpMethod, mcpName, body string
		listed                                    int
	}{
		{http.MethodPost, "2025-11-25", "", "", initialize, http.StatusOK},
		{http.MethodPost, "2025-11-25", "", "", call("2025-11-25"), http.StatusOK},
		{http.MethodPost, "2026-07-28", "server/discover", "", discover, http.StatusOK},
		{
			http.MethodPost, "2026-07-28", "tools/call", "whoami", call("2026-07-28"),
			http.StatusOK,
		},
		// With these a client opens a stream and ends a session, of which there are none.
		{http.MethodGet, "2025-11-25", "", "", "", http.StatusMethodNotAllowed},
		{http.MethodDelete, "2025-11-25", "", "", "", http.StatusMethodNotAllowed},
	} {
		for token, want := range map[string]int{listed: tt.listed, other: http.StatusForbidden} {
			for _, gateway := range []bool{false, true} {
				request, err := http.NewRequestWithContext(
					t.Context(), tt.method, testMCPURL, strings.NewReader(tt.body))
				if err != nil {
					t.Fatal(err)
				}
				request.Header.Set("Accept", "application/json, text/event-stream")
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("Mcp-Protocol-Version", tt.version)
				if tt.mcpMethod != "" {
					request.Header.Set("Mcp-Method", tt.mcpMethod)
				}
				if tt.mcpName != "" {
					request.Header.Set("Mcp-Name", tt.mcpName)
				}
				if gateway {
					request.Header.Set("X-Gateway-Auth", "Bearer "+ofGateway)
				}
				response, err := proxy(on, address, token).Do(request)
				if err != nil {
					t.Fatal(err)
				}
				answer, err := io.ReadAll(response.Body)
				if err = errors.Join(err, response.Body.Close()); err != nil {
					t.Fatal(err)
				}
				name := fmt.Sprintf("%s %s %q (%t)", tt.method, tt.version, tt.body, gateway)
				if response.StatusCode != want {
					t.Errorf("%s: %s, want %d: %s", name, response.Status, want, answer)
				}
				if want != http.StatusForbidden {
					continue
				}
				refused++
				if !strings.Contains(string(answer), "Connect your app to "+connectURL) ||
					response.Header.Get("WWW-Authenticate") != "" ||
					strings.Contains(string(answer), "eyJ") {
					t.Errorf("%s: %q with the header %v", name, answer, response.Header)
				}
			}
		}
	}

	logs, failed := stop()
	if failed != nil {
		t.Errorf("after the signal the command ends with %v; the log is %s", failed, logs)
	}
	for text, want := range map[string]int{
		`"msg":"only the apps on the list are accepted","issuer":"` + provider.URL +
			`","apps":2}`: 1,
		`"reason":"oauth: the app of the token is not on the list","client":"other-app"}`: refused,
		// The listed app called whoami with both versions, with and without the gateway.
		`"msg":"tool call"`:      4,
		`"client":"gateway-app"`: 4,
	} {
		if got := strings.Count(logs, text); got != want {
			t.Errorf("the log has %s %d times, want %d: %s", text, got, want, logs)
		}
	}
	for _, secret := range []string{listed, other, ofGateway, testAPIKey, "eyJ", "planted"} {
		if strings.Contains(logs, secret) {
			t.Errorf("the log holds %q: %s", secret, logs)
		}
	}
}

// intercept returns a server that answers as the given one, and a function that has it run do
// before the next answer.
func intercept(answers http.Handler) (intercepted http.Handler, next func(do func())) {
	var waits atomic.Pointer[func()]
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if do := waits.Swap(nil); do != nil {
			(*do)()
		}
		answers.ServeHTTP(w, r)
	}), func(do func()) { waits.Store(&do) }
}

// ready reports whether the server at address wants to get requests.
func ready(t *testing.T, on network, address string) bool {
	t.Helper()
	request, err := http.NewRequestWithContext(
		t.Context(), http.MethodGet, "http://"+address+"/readyz", http.NoBody)
	if err != nil {
		t.Error(err)
		return false
	}
	response, err := proxy(on, address, "").Do(request)
	if err != nil {
		t.Error(err)
		return false
	}
	_ = response.Body.Close()
	return response.StatusCode == http.StatusOK
}

// TestHTTPWhileValkeyIsDown has a Valkey that ends every connection. The server starts and reads
// all the same, and its log says why the limits are not shared. It has plan keys, so it can plan
// changes, but it makes none, as nobody can tell which plans were used.
func TestHTTPWhileValkeyIsDown(t *testing.T) { synctest.Test(t, testHTTPWhileValkeyIsDown) }

func testHTTPWhileValkeyIsDown(t *testing.T) {
	t.Helper()
	on := memoryNetwork()
	down, err := on.listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer down.Close()
	var connections atomic.Int64
	go func() {
		for {
			conn, ended := down.Accept()
			if ended != nil {
				return
			}
			connections.Add(1)
			_ = conn.Close()
		}
	}()
	provider := newIssuer(t, on)
	settings := provider.settings()
	api, writes := newUserAPI()
	settings[config.APIURL] = serve(t, on, api)
	settings[config.ValkeyURL] = "valkey://user:planted-password@" + down.Addr().String()
	settings[config.PlanKeys] = "planted-key-of-at-least-32-characters"
	address, stop := startHTTP(t, on, settings)
	if connections.Load() != 0 {
		t.Error("the server connects to Valkey before it has something to ask")
	}

	member := proxy(on, address, provider.token(t, testMCPURL, "a-client"))
	session, err := connect(t, &mcp.StreamableClientTransport{
		Endpoint: testMCPURL, HTTPClient: member,
	})
	if err != nil {
		t.Fatal(err)
	}
	callRead(t, session)
	apply := planUser(t, session)
	if text, failed := apply(); !failed || !strings.Contains(text, "This call changed nothing") ||
		len(writes()) > 0 {
		t.Errorf("the plan is applied: %s, with the writes %q", text, writes())
	}
	planRole(t, member)
	if err := session.Close(); err != nil {
		t.Error(err)
	}
	logs, failed := stop()
	if failed != nil || !strings.Contains(logs, "a shared limit cannot be counted") ||
		!strings.Contains(logs, "no answer from Valkey") || strings.Contains(logs, "planted") {
		t.Errorf("the command ends with %v, and the log is %s", failed, logs)
	}
}

// newValkey returns the URL of a stand-in for Valkey that says yes to every claim and counts
// nothing, which is all that a server needs to apply one plan.
func newValkey(t *testing.T, on network) string {
	t.Helper()
	listener, err := on.listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	replies := map[string]string{
		"HELLO": "%1\r\n+proto\r\n:3\r\n", "PING": "+PONG\r\n", "INCR": ":1\r\n",
	}
	serve := func(conn net.Conn) {
		defer conn.Close()
		lines := bufio.NewScanner(conn)
		// A command is *n and then n texts, each as $length and the text.
		for lines.Scan() {
			count, err := strconv.Atoi(strings.TrimPrefix(lines.Text(), "*"))
			if err != nil {
				return
			}
			var parts []string // a length and a text for each
			for range 2 * count {
				if !lines.Scan() {
					return
				}
				parts = append(parts, lines.Text())
			}
			if _, err := io.WriteString(conn, cmp.Or(replies[parts[1]], "+OK\r\n")); err != nil {
				return
			}
		}
	}
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serve(conn)
		}
	}()
	return "valkey://" + listener.Addr().String()
}

// gatewayToken returns a token like the one that the Permit MCP Gateway sends beside that of a
// person, and a server that publishes the key that signed it.
func gatewayToken(t *testing.T) (token string, published http.Handler) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := json.Marshal(map[string]any{"keys": []map[string]string{{
		"kty": "OKP", "crv": "Ed25519", "x": base64.RawURLEncoding.EncodeToString(public),
		"kid": "gateway-1", "alg": "EdDSA", "use": "sig",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	published = http.HandlerFunc(
		func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(keys) })
	now := time.Now()
	signing := jwt.NewWithClaims(jwt.SigningMethodEdDSA, jwt.MapClaims{
		"iss": "agent-security-gateway", "sub": "pat", "aud": testMCPURL,
		"tenant": "gateway.example.test", "jti": "gateway-token-1",
		"exp": now.Add(5 * time.Minute).Unix(),
		"iat": now.Add(-30 * time.Second).Unix(), "nbf": now.Add(-30 * time.Second).Unix(),
	})
	signing.Header["kid"] = "gateway-1"
	token, err = signing.SignedString(private)
	if err != nil {
		t.Fatal(err)
	}
	return token, published
}

// TestHTTPThroughAGateway has a client like the Permit MCP Gateway: of 2025-11-25, without any
// capabilities, and with the token of the gateway beside that of the person on every request.
func TestHTTPThroughAGateway(t *testing.T) { synctest.Test(t, testHTTPThroughAGateway) }

func testHTTPThroughAGateway(t *testing.T) {
	t.Helper()
	on := memoryNetwork()
	provider := newIssuer(t, on)
	ofGateway, published := gatewayToken(t)
	settings := provider.settings()
	api, writes := newUserAPI()
	settings[config.APIURL] = serve(t, on, api)
	settings[config.ValkeyURL] = newValkey(t, on)
	settings[config.PlanKeys] = "planted-key-of-at-least-32-characters"
	settings[config.GatewayJWKSURL] = serve(t, on, published)
	var replicas [2]string
	var stop [2]func() (string, error)
	for i := range replicas {
		replicas[i], stop[i] = startHTTP(t, on, settings)
	}

	// through returns a client that sends the token of the person, when there is one, and that of
	// the gateway when asked to. Its requests go to the replica with this number.
	var replica atomic.Int32
	through := func(person string, gateway bool) *http.Client {
		to := [2]*http.Client{proxy(on, replicas[0], person), proxy(on, replicas[1], person)}
		return &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
			r = r.Clone(r.Context())
			if gateway {
				r.Header.Set("X-Gateway-Auth", "Bearer "+ofGateway)
			}
			return to[replica.Load()].Transport.RoundTrip(r)
		})}
	}
	for name, gateway := range map[string]bool{"no token": false, "that of the gateway": true} {
		request, err := http.NewRequestWithContext(
			t.Context(), http.MethodPost, testMCPURL, strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		response, err := through("", gateway).Do(request)
		if err != nil {
			t.Fatal(err)
		}
		if err := response.Body.Close(); err != nil {
			t.Error(err)
		}
		challenge := response.Header.Get("WWW-Authenticate")
		if response.StatusCode != http.StatusUnauthorized ||
			!strings.Contains(challenge, "resource_metadata=") {
			t.Errorf("with %s: %s and the challenge %q", name, response.Status, challenge)
		}
	}

	person := provider.token(t, testMCPURL, "a-client")
	client := mcp.NewClient(&mcp.Implementation{Name: "gateway", Version: "1"},
		&mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{}})
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint: testMCPURL, HTTPClient: through(person, true),
	}, &mcp.ClientSessionOptions{ProtocolVersion: "2025-11-25"})
	if err != nil {
		t.Fatal(err)
	}
	if got := session.InitializeResult().ProtocolVersion; got != "2025-11-25" {
		t.Fatalf("the protocol version is %s", got)
	}
	if names := toolNames(t, session); !slices.Contains(names, "apply_data_change") {
		t.Errorf("the tools are %q", names)
	}
	callRead(t, session)
	apply := planUser(t, session)
	replica.Store(1) // Which did not make the plan.
	if text, failed := apply(); failed || !strings.Contains(text, `"after":"Danielle"`) {
		t.Errorf("the plan is not applied: %s", text)
	}
	if got := writes(); !slices.Equal(got, []string{createsDana}) {
		t.Errorf("the Permit API got the writes %q", got)
	}
	if err := session.Close(); err != nil {
		t.Error(err)
	}

	var records [2]int
	var ended sync.WaitGroup
	for i := range replicas {
		ended.Go(func() {
			logs, err := stop[i]()
			if err != nil {
				t.Errorf("after the signal the command ends with %v; the log is %s", err, logs)
			}
			for _, secret := range []string{
				person, ofGateway, testAPIKey, "eyJ", "planted", "dana@",
			} {
				if strings.Contains(logs, secret) {
					t.Errorf("the log holds %q: %s", secret, logs)
				}
			}
			records[i] = checkGatewayRecords(t, logs)
		})
	}
	ended.Wait()
	if want := [2]int{2, 1}; records != want {
		t.Errorf("the replicas have %d records, want %d", records, want)
	}
}

// checkGatewayRecords returns how many records of calls the log has. Each has to say what the keys
// and the token of gatewayToken make valid.
func checkGatewayRecords(t *testing.T, logs string) int {
	t.Helper()
	records := 0
	for line := range strings.Lines(logs) {
		record := map[string]any{}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Errorf("%v: %s", err, line)
		}
		if record["msg"] != "tool call" {
			continue
		}
		records++
		for name, want := range map[string]string{
			"gateway": "valid", "gateway_host": "gateway.example.test", "gateway_person": "pat",
			"gateway_token_id": "gateway-token-1", "member": "member", "outcome": "ok",
		} {
			if record[name] != want {
				t.Errorf("%s is %v, want %s: %s", name, record[name], want, line)
			}
		}
	}
	return records
}

// TestStdio runs the tools with an API key, and has the spans sent to a collector. The servers are
// on the network, so the clock of the bubble stands still, and the command never gives up on its
// log, as it does after a second.
func TestStdio(t *testing.T) { synctest.Test(t, testStdio) }

func testStdio(t *testing.T) {
	t.Helper()
	var spans strings.Builder // Only the handler uses it until the command has ended.
	collector := httptest.NewServer(http.HandlerFunc(
		func(_ http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Key") != "planted-key" {
				t.Errorf("the collector got the headers %v", r.Header)
			}
			_, _ = io.Copy(&spans, r.Body)
		}))
	defer collector.Close()
	api, writes := newUserAPI()
	vars := map[string]string{
		config.APIKey: testAPIKey, config.APIURL: serve(t, machineNetwork(), api),
		config.PDPURL:                 serve(t, machineNetwork(), newPDP()),
		"OTEL_EXPORTER_OTLP_ENDPOINT": collector.URL,
		"OTEL_EXPORTER_OTLP_PROTOCOL": "http/json",
		"OTEL_EXPORTER_OTLP_HEADERS":  "x-key=planted-key",
	}
	for name, value := range vars {
		t.Setenv(name, value) // The exporter reads its variables itself.
	}

	stdin, toServer := io.Pipe()
	fromServer, stdout := io.Pipe()
	var stderr strings.Builder
	code := make(chan int, 1)
	go func() {
		code <- run(t.Context(), []string{"stdio"}, getenv(vars), stdin, stdout, &stderr)
	}()
	session, err := connect(t, &mcp.IOTransport{Reader: fromServer, Writer: toServer})
	if err != nil {
		t.Fatal(err)
	}
	got := callWhoami(t, session, nil)
	if got.ActingAs != "api_key" || got.Member != nil || got.OrganizationID != orgA ||
		len(got.Organizations) != 1 || len(got.Projects) != 1 {
		t.Errorf("with an API key whoami says %+v", got)
	}
	callRead(t, session)
	callCheck(t, session)
	apply := planUser(t, session)
	if text, failed := apply(); failed || !strings.Contains(text, `"after":"Danielle"`) {
		t.Errorf("the plan is not applied: %s", text)
	}
	if text, failed := apply(); !failed {
		t.Errorf("the plan is applied twice: %s", text)
	}
	if got := writes(); !slices.Equal(got, []string{createsDana}) {
		t.Errorf("the Permit API got the writes %q", got)
	}
	// The client ends the server by closing its stdin.
	if err := session.Close(); err != nil {
		t.Error(err)
	}
	if got := <-code; got != exitOK {
		t.Errorf("exit code %d, stderr %q", got, stderr.String())
	}
	collector.Close() // It waits for the handler.

	_, trace, _ := strings.Cut(stderr.String(), "trace_id=")
	trace, _, _ = strings.Cut(trace, "\n")
	if strings.Count(stderr.String(), "tool call") != 6 || len(trace) != 32 {
		t.Errorf("stderr does not have one audit record for each call: %q", stderr.String())
	}
	// JSON has the ids in upper case.
	for _, want := range []string{
		strings.ToUpper(trace), "tools/call whoami", "Permit API GET", "PDP POST",
		`"` + version(debug.ReadBuildInfo()) + `"`,
	} {
		if !strings.Contains(spans.String(), want) {
			t.Errorf("the spans have no %q: %s", want, spans.String())
		}
	}
	for _, secret := range []string{
		testAPIKey, "planted", "First", "/projects", "asked-user", "Danielle",
	} {
		if strings.Contains(stderr.String()+spans.String(), secret) {
			t.Errorf("stderr or a span holds %q: %s\n%s", secret, stderr.String(), spans.String())
		}
	}
}

// TestLocalChanges checks that a server that runs alone takes no plan of another process. Its
// claims are in its memory, so another one could apply the same plan again.
func TestLocalChanges(t *testing.T) {
	one, err := localChanges()
	if err != nil {
		t.Fatal(err)
	}
	other, err := localChanges()
	if err != nil {
		t.Fatal(err)
	}
	ticket := plan.Ticket{ID: uuid.New(), Expires: time.Now().Add(plan.Lifetime)}
	token := one.Plans.Sign(plan.PurposePlan, plan.Binding{}, ticket)
	if _, err = one.Plans.Verify(plan.PurposePlan, plan.Binding{}, token, time.Now()); err != nil {
		t.Errorf("a process does not take its own plan: %v", err)
	}
	_, err = other.Plans.Verify(plan.PurposePlan, plan.Binding{}, token, time.Now())
	if !errors.Is(err, plan.ErrInvalid) {
		t.Errorf("another process answers %v", err)
	}
	if claimed, failed := one.Claims.Claim(t.Context(), ticket.ID, ticket.Expires); !claimed {
		t.Errorf("a plan cannot be claimed: %v", failed)
	}
}

// TestStdioHidesItsKey has a key without the shape of one. It is the address of a Permit API that
// cannot be reached, so that the log of a failed call would have it.
func TestStdioHidesItsKey(t *testing.T) {
	gone := httptest.NewServer(nil)
	address := strings.TrimPrefix(gone.URL, "http://")
	gone.Close()
	call := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":` +
		`"2025-11-25","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"whoami"}}` + "\n"
	synctest.Test(t, func(t *testing.T) {
		// net/http logs what a server sends unasked with the package log, and that can be the key.
		unasked := readerFunc(func([]byte) (int, error) {
			log.Printf("unasked: %s", address)
			return 0, io.EOF
		})
		var stdout, stderr strings.Builder
		code := run(t.Context(), []string{"stdio"},
			getenv(map[string]string{
				config.APIKey: address, config.APIURL: gone.URL, config.PDPURL: gone.URL,
			}),
			io.MultiReader(strings.NewReader(call), unasked), &stdout, &stderr)
		if code != exitOK || !strings.Contains(stderr.String(), "dial tcp [redacted]") ||
			!strings.Contains(stderr.String(), "unasked: [redacted]") ||
			strings.Contains(stderr.String()+stdout.String(), address) {
			t.Errorf("exit code %d, stdout %s, stderr %s", code, stdout.String(), stderr.String())
		}
	})
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

// TestStdioNeedsNoReaderOfItsLog has a client that does not read stderr, which is a pipe to it.
func TestStdioNeedsNoReaderOfItsLog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := serve(t, machineNetwork(), newPermitAPI())
		vars := map[string]string{
			config.APIKey: testAPIKey, config.APIURL: api, config.PDPURL: api,
		}
		stdin, toServer := io.Pipe()
		fromServer, stdout := io.Pipe()
		unread, stderr := io.Pipe()
		code := make(chan int, 1)
		go func() {
			code <- run(t.Context(), []string{"stdio"}, getenv(vars), stdin, stdout, stderr)
		}()
		session, err := connect(t, &mcp.IOTransport{Reader: fromServer, Writer: toServer})
		if err != nil {
			t.Fatal(err)
		}
		for range 3 {
			callWhoami(t, session, nil)
		}
		if err := unread.Close(); err != nil {
			t.Error(err)
		}
		if err := session.Close(); err != nil {
			t.Error(err)
		}
		if got := <-code; got != exitOK {
			t.Errorf("exit code %d", got)
		}
	})
}

// TestStdioEndsWhenNobodyReadsItsLog has a command that fails, and that nobody hears.
func TestStdioEndsWhenNobodyReadsItsLog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		unread, stderr := io.Pipe()
		defer unread.Close()
		begun := time.Now()
		code := run(t.Context(), []string{"stdio"}, getenv(nil), nil, nil, stderr)
		if took := time.Since(begun); code != exitFailed || took != time.Second {
			t.Errorf("exit code %d after %s", code, took)
		}
	})
}

// TestHTTPWaitsForTheReaderOfItsLog: the log of http holds the audit records, so none is dropped.
func TestHTTPWaitsForTheReaderOfItsLog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reader, stderr := io.Pipe()
		code := make(chan int, 1)
		go func() {
			code <- run(t.Context(), []string{"http"}, getenv(nil), nil, nil, stderr)
			_ = stderr.Close()
		}()
		time.Sleep(time.Minute)
		if len(code) != 0 {
			t.Error("the command went on before its log was read")
		}
		written, err := io.ReadAll(reader)
		if err != nil {
			t.Error(err)
		}
		if got := <-code; got != exitFailed || !strings.Contains(string(written), config.MCPURL) {
			t.Errorf("exit code %d with the log %q", got, written)
		}
	})
}

// firstWrite is a text that calls a function before anything is written to it.
type firstWrite struct {
	strings.Builder
	then func()
}

func (w *firstWrite) Write(p []byte) (int, error) {
	w.then()
	return w.Builder.Write(p)
}

func TestServeRefusesItsSettings(t *testing.T) {
	provider := newIssuer(t, machineNetwork())
	taken, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	with := func(pairs ...string) map[string]string {
		vars := provider.settings()
		for i := 0; i+1 < len(pairs); i += 2 {
			vars[pairs[i]] = pairs[i+1]
		}
		return vars
	}
	tests := []struct {
		name, command string
		vars          map[string]string
		want          string
	}{
		{"nothing set for http", "http", nil, config.Issuer + " is not set"},
		{"nothing set for stdio", "stdio", nil, config.APIKey + " is not set"},
		{"an API key for http", "http", with(config.APIKey, testAPIKey), config.APIKey},
		{"two API keys", "stdio", with(config.APIKey, testAPIKey+" "+testAPIKey), config.APIKey},
		{"a shared secret", "http", with(config.Algorithms, "HS256"), config.Algorithms},
		{"no host", "http", with(config.AllowedHosts, "https://x.test"), config.AllowedHosts},
		{
			"a PDP without a scheme", "http", with(config.PDPURL, "permit_key_FAKE.test"),
			config.PDPURL + " must",
		},
		{
			"a PDP that is no web server", "stdio",
			with(config.APIKey, testAPIKey, config.PDPURL, "ftp://pdp.example.test"),
			config.PDPURL + " must",
		},
		{"a probe", "http", with(config.MCPURL, "http://localhost/livez"), config.MCPURL},
		{"a port in use", "http", with(config.Listen, taken.Addr().String()), config.Listen},
		{"a port without a colon", "http", with(config.Listen, "8080"), config.Listen},
		{"one audience for both", "http", with(config.APIAudience, testMCPURL), config.APIAudience},
		{
			"a collector without a scheme", "http",
			with("OTEL_EXPORTER_OTLP_ENDPOINT", "permit_key_FAKE.test"),
			"OTEL_EXPORTER_OTLP_ENDPOINT must be",
		},
		{
			"a collector without a scheme for stdio", "stdio",
			with(config.APIKey, testAPIKey, "OTEL_EXPORTER_OTLP_ENDPOINT", "permit_key_FAKE.test"),
			"OTEL_EXPORTER_OTLP_ENDPOINT must be",
		},
		{"a key as the address", "http", with(config.Listen, testAPIKey), "[redacted]"},
		{
			"the client secret as the address", "http",
			with(config.Listen, "planted-secret", config.ClientSecret, "planted-secret"),
			"[redacted]",
		},
		{
			"the password of Valkey as the address", "http",
			with(config.Listen, "planted/password",
				config.ValkeyURL, "valkeys://:planted%2Fpassword@valkey.example.test"),
			"[redacted]",
		},
		{
			"a plan key as the address", "http",
			with(config.Listen, strings.Repeat("planted-", 4),
				config.PlanKeys, strings.Repeat("planted-", 4),
				config.ValkeyURL, "valkeys://valkey.example.test"),
			"[redacted]",
		},
		{
			"a database that no Valkey has", "http",
			with(config.ValkeyURL, "valkeys://valkey.example.test/99999999999999999999"),
			config.ValkeyURL + ": the URL of Valkey must",
		},
		{
			"a file of switches that is missing", "http",
			with(config.SwitchesFile, filepath.Join(t.TempDir(), "planted.json")),
			config.SwitchesFile + ": no such file or directory\n",
		},
		{
			"a file of switches that is wrong", "http",
			with(config.SwitchesFile, newSwitches(t, `{"changes": "planted"}`)),
			config.SwitchesFile + ": it is not a JSON object",
		},
		{
			"the key of the collector as the address", "http",
			with(config.Listen, "planted-key", "OTEL_EXPORTER_OTLP_HEADERS", "x-key=planted-key",
				"OTEL_EXPORTER_OTLP_ENDPOINT", provider.URL), "[redacted]",
		},
	}
	for _, tt := range tests {
		refuses := func(t *testing.T) {
			// A server that accepts the settings logs that it serves, and does until ctx ends.
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var stdout strings.Builder
			stderr := firstWrite{then: cancel}
			code := run(ctx, []string{tt.command}, getenv(tt.vars),
				strings.NewReader(""), &stdout, &stderr)
			if code != exitFailed || !strings.Contains(stderr.String(), tt.want) {
				t.Errorf("exit code %d with stderr %q, want %d and %q",
					code, stderr.String(), exitFailed, tt.want)
			}
			if stdout.Len() > 0 || strings.Contains(stderr.String(), testAPIKey) ||
				strings.Contains(stderr.String(), "planted") {
				t.Errorf("stdout %q, stderr %q", stdout.String(), stderr.String())
			}
		}
		t.Run(tt.name, func(t *testing.T) {
			if tt.command == "http" {
				// The clock of a bubble would stand still for a server that accepts the settings,
				// as it listens on the network, and its shutdown would never end.
				refuses(t)
				return
			}
			synctest.Test(t, refuses) // The end of stdio waits a second at most for its log.
		})
	}
}

// lossy is a connection that can lose, without an error, all that is written to it. It then acts as
// one that a load balancer has forgotten.
type lossy struct {
	net.Conn
	lost atomic.Bool
}

func (c *lossy) Write(p []byte) (int, error) {
	if c.lost.Load() {
		return len(p), nil
	}
	return c.Conn.Write(p)
}

// as returns v as a T, which the test knows it to be.
func as[T any](t *testing.T, v any) T {
	t.Helper()
	typed, ok := v.(T)
	if !ok {
		t.Fatalf("got a %T", v)
	}
	return typed
}

// get sends a request with client, and returns the version of HTTP that its answer came with.
func get(t *testing.T, client *http.Client, url string) (int, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	return resp.ProtoMajor, resp.Body.Close()
}

// TestHTTPClientLeavesALostConnection: HTTP/2 sends every request over one connection, so when that
// one is lost, all of them fail until the client gives it up.
func TestHTTPClientLeavesALostConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		upstream := httptest.NewTestServer(t, http.HandlerFunc(
			func(http.ResponseWriter, *http.Request) {}))
		upstream.EnableHTTP2 = true
		network := as[*http.Transport](t, upstream.Client().Transport)

		var last *lossy
		client := newHTTPClient(func(ctx context.Context, kind, address string) (net.Conn, error) {
			conn, err := network.DialTLSContext(ctx, kind, address)
			if err != nil {
				return nil, err
			}
			last = &lossy{Conn: as[*tls.Conn](t, conn).NetConn()}
			return last, nil
		})
		transport := as[*http.Transport](t, client.Transport)
		defer transport.CloseIdleConnections()
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // a test
		url := strings.Replace(upstream.URL, "http:", "https:", 1)

		if version, err := get(t, client, url); err != nil || version != 2 {
			t.Fatalf("the first request used HTTP/%d (%v)", version, err)
		}
		last.lost.Store(true)
		lost := time.Now()
		for time.Since(lost) < time.Minute {
			if _, err := get(t, client, url); err == nil {
				break
			}
		}
		// The client asks after 5 seconds without an answer, and waits 5 for a reply.
		if waited := time.Since(lost); waited != 10*time.Second {
			t.Errorf("requests fail for %s after the connection was lost", waited)
		}
	})
}

// TestHTTPClientGivesUpOnAnAddress: Go does not end an attempt to connect with the request that it
// is for. Without a limit, the second address of a host is tried only once the operating system has
// given up on the first, and every request fails until then.
func TestHTTPClientGivesUpOnAnAddress(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var limit time.Duration
		client := newHTTPClient(func(ctx context.Context, _, _ string) (net.Conn, error) {
			if deadline, ok := ctx.Deadline(); ok {
				limit = time.Until(deadline)
			}
			return nil, errors.New("no address answers")
		})
		if _, err := get(t, client, "https://api.example.test"); err == nil {
			t.Fatal("a request without a connection got an answer")
		}
		if limit != 5*time.Second {
			t.Errorf("connecting may take %s, want 5s; 0s is no limit", limit)
		}
	})
}

// TestHTTPClientGivesUpOnAHandshake: this goes on without the request that it is for, too.
func TestHTTPClientGivesUpOnAHandshake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		closed := make(chan struct{})
		client := newHTTPClient(func(context.Context, string, string) (net.Conn, error) {
			conn, host := net.Pipe()
			go func() {
				defer close(closed)
				_, _ = io.Copy(io.Discard, host) // The host reads and does not answer.
			}()
			return conn, nil
		})
		begun := time.Now()
		if _, err := get(t, client, "https://api.example.test"); err == nil {
			t.Fatal("a request without a handshake got an answer")
		}
		<-closed
		if waited := time.Since(begun); waited != 10*time.Second {
			t.Errorf("the connection was closed after %s", waited)
		}
	})
}

// TestHTTPClientKeepsConnections checks that requests use the connections of earlier ones, as many
// as that were, and that a connection that is not used is closed.
func TestHTTPClientKeepsConnections(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const atOnce = 32
		upstream := httptest.NewTestServer(t, http.HandlerFunc(
			func(http.ResponseWriter, *http.Request) { time.Sleep(time.Second) }))
		var reached [http.StateClosed + 1]atomic.Int64 // how many connections were in a state
		upstream.Config.ConnState = func(_ net.Conn, state http.ConnState) { reached[state].Add(1) }
		client := newHTTPClient(as[*http.Transport](t, upstream.Client().Transport).DialContext)
		for range 2 {
			var requests sync.WaitGroup
			for range atOnce {
				requests.Go(func() {
					if _, err := get(t, client, upstream.URL); err != nil {
						t.Error(err)
					}
				})
			}
			requests.Wait()
		}
		if opened := reached[http.StateNew].Load(); opened != atOnce {
			t.Errorf("twice %d requests took %d connections", atOnce, opened)
		}
		for wait, want := range []int64{0, atOnce} {
			time.Sleep([]time.Duration{90*time.Second - 1, 1}[wait])
			synctest.Wait()
			if closed := reached[http.StateClosed].Load(); closed != want {
				t.Errorf("%d connections are closed, want %d", closed, want)
			}
		}
	})
}

// TestHTTPClientUsesTheProxyOfTheEnvironment compares the functions, because Go reads the variables
// only once in a process.
func TestHTTPClientUsesTheProxyOfTheEnvironment(t *testing.T) {
	transport := as[*http.Transport](t, newHTTPClient(new(net.Dialer).DialContext).Transport)
	got, want := reflect.ValueOf(transport.Proxy), reflect.ValueOf(http.ProxyFromEnvironment)
	if got.Pointer() != want.Pointer() {
		t.Error("the client does not take its proxy from the environment")
	}
}
