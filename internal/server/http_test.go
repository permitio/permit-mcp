package server_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/limits"
	"github.com/permitio/permit-mcp/v2/internal/server"
	"github.com/permitio/permit-mcp/v2/internal/tools"
)

const (
	publicHost = "mcp.example"
	publicURL  = "http://" + publicHost + "/mcp"
	token      = "Bearer permit_key_FAKE" //nolint:gosec // G101: a fake key.
)

// protect stands in for the token verifier: it lets a request with the token through.
func protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// config fills what a test leaves empty.
func config(cfg server.HTTPConfig) server.HTTPConfig {
	if cfg.PublicURL == "" {
		cfg.PublicURL = publicURL
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	return cfg
}

func newHTTPServer(t *testing.T, s *server.Server, cfg server.HTTPConfig) *server.HTTPServer {
	t.Helper()
	h, err := server.NewHTTPServer(
		s,
		config(cfg),
		server.Auth{Protect: protect, Challenge: challenge},
	)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// listen serves s on a loopback address and returns the URL of that address.
func listen(t *testing.T, s *server.Server, cfg server.HTTPConfig) string {
	t.Helper()
	listening := httptest.NewServer(newHTTPServer(t, s, cfg).Handler())
	t.Cleanup(listening.Close)
	return listening.URL
}

// request is one HTTP request of a test. The zero request is a POST to the endpoint with the
// token, the public host and the headers that the transport needs.
type request struct {
	method string
	path   string
	host   string
	header http.Header // replaces the default of each header that it names; nil values remove
	body   string
}

type response struct {
	status int
	header http.Header
	body   string
}

// oneShot opens a connection for each request.
var oneShot = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}

func send(t *testing.T, base string, r request) response {
	t.Helper()
	res, err := do(t.Context(), oneShot, base, r)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// do sends a request with client.
func do(ctx context.Context, client *http.Client, base string, r request) (response, error) {
	if r.method == "" {
		r.method = http.MethodPost
	}
	if r.path == "" {
		r.path = "/mcp"
	}
	req, err := http.NewRequestWithContext(ctx, r.method, base+r.path, strings.NewReader(r.body))
	if err != nil {
		return response{}, err
	}
	req.Host = r.host
	if r.host == "" {
		req.Host = publicHost
	}
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", token)
	for name, values := range r.header {
		req.Header.Del(name)
		for _, value := range values {
			req.Header.Add(name, value)
		}
	}
	res, err := client.Do(req)
	if err != nil {
		return response{}, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	return response{status: res.StatusCode, header: res.Header, body: string(body)}, err
}

// call is the body of a call of the tool named planted, and versioned the header that names the
// version that the call is made with.
func call(version string) string {
	meta := ""
	if version == latest {
		meta = `,"_meta":{"io.modelcontextprotocol/protocolVersion":"` + latest + `",` +
			`"io.modelcontextprotocol/clientCapabilities":{}}`
	}
	return `{"jsonrpc":"2.0","id":1,"method":"tools/call",` +
		`"params":{"name":"planted","arguments":{}` + meta + `}}`
}

// tracked is a call of 2025-11-25 whose client asks to be told of the progress.
func tracked() string {
	return strings.Replace(call(legacy), `"arguments":{}`,
		`"arguments":{},"_meta":{"progressToken":"p"}`, 1)
}

func versioned(version string, more ...string) http.Header {
	header := http.Header{"Mcp-Protocol-Version": {version}}
	if version == latest {
		header.Set("Mcp-Method", "tools/call")
		header.Set("Mcp-Name", "planted")
	}
	for i := 0; i+1 < len(more); i += 2 {
		header.Add(more[i], more[i+1])
	}
	return header
}

// planted is a server with one tool, which counts its calls.
func planted() (*server.Server, *atomic.Int64) {
	s := newServer()
	ran := new(atomic.Int64)
	addTool(s, "planted", func() string {
		ran.Add(1)
		return "done"
	})
	return s, ran
}

// TestEndpoint checks who gets through to a tool.
func TestEndpoint(t *testing.T) {
	cfg := server.HTTPConfig{AllowedHosts: []string{"Internal.example:8080"}}
	origin := func(origin string) http.Header { return versioned(legacy, "Origin", origin) }
	tests := []struct {
		name    string
		request request
		status  int
		runs    int64
	}{
		{name: legacy, request: request{header: versioned(legacy)}, status: 200, runs: 1},
		{
			name:    latest,
			request: request{header: versioned(latest), body: call(latest)},
			status:  200, runs: 1,
		},
		{
			name:    "no token",
			request: request{header: versioned(legacy, "Authorization", "")},
			status:  401,
		},
		{
			name:    "another host",
			request: request{host: "evil.example", header: versioned(legacy)},
			status:  403,
		},
		{
			name:    "another host and no token",
			request: request{host: "evil.example", header: versioned(legacy, "Authorization", "")},
			status:  403,
		},
		{
			name:    "the host with a port that is not listed",
			request: request{host: publicHost + ":9", header: versioned(legacy)},
			status:  403,
		},
		{
			name:    "the host in another case",
			request: request{host: "MCP.Example", header: versioned(legacy)},
			status:  200, runs: 1,
		},
		{
			name:    "a further allowed host",
			request: request{host: "internal.example:8080", header: versioned(legacy)},
			status:  200, runs: 1,
		},
		{
			name:    "an origin",
			request: request{header: origin("https://app.example")},
			status:  403,
		},
		{
			name:    "the origin of the public URL",
			request: request{header: origin("http://" + publicHost)},
			status:  403,
		},
		{name: "an opaque origin", request: request{header: origin("null")}, status: 403},
		{name: "an empty origin", request: request{header: origin("")}, status: 403},
		{
			name:    "GET",
			request: request{method: http.MethodGet, header: versioned(legacy)},
			status:  405,
		},
		{
			name:    "another path",
			request: request{path: "/mcp/x", header: versioned(legacy)},
			status:  404,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, ran := planted()
			if tt.request.body == "" {
				tt.request.body = call(legacy)
			}
			res := send(t, listen(t, s, cfg), tt.request)
			if res.status != tt.status || ran.Load() != tt.runs {
				t.Errorf("status %d and %d runs, want %d and %d: %s",
					res.status, ran.Load(), tt.status, tt.runs, res.body)
			}
			if strings.Count(res.body, "\n") > 1 {
				t.Errorf("a request has more than one answer: %q", res.body)
			}
			if id := res.header.Get("Mcp-Session-Id"); id != "" {
				t.Errorf("the server is stateless, but it started the session %s", id)
			}
		})
	}
}

// TestProbes checks that a probe, which uses the address of the pod and has no token, learns the
// status and nothing else.
func TestProbes(t *testing.T) {
	s, _ := planted()
	base := listen(t, s, server.HTTPConfig{})
	for _, path := range []string{server.LivenessPath, server.ReadinessPath} {
		res := send(t, base, request{
			method: http.MethodGet, path: path, host: "10.0.0.1:8080",
			header: http.Header{"Authorization": nil, "Origin": {"https://evil.example"}},
		})
		if res.status != http.StatusOK || res.body != "" {
			t.Errorf("%s: status %d, body %q", path, res.status, res.body)
		}
	}
}

func TestMetadata(t *testing.T) {
	const path = "/.well-known/oauth-protected-resource/mcp"
	s, _ := planted()
	h, err := server.NewHTTPServer(s, config(server.HTTPConfig{}), server.Auth{
		Protect: protect, Challenge: challenge,
		Metadata: map[string]http.Handler{
			path: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, "metadata")
			}),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	listening := httptest.NewServer(h.Handler())
	t.Cleanup(listening.Close)
	res := send(t, listening.URL, request{
		method: http.MethodGet, path: path, header: http.Header{"Authorization": nil},
	})
	if res.status != http.StatusOK || res.body != "metadata" {
		t.Errorf("status %d, body %q", res.status, res.body)
	}
}

func TestNewHTTPServerRefuses(t *testing.T) {
	ok := http.NotFoundHandler()
	tests := []struct {
		name string
		cfg  server.HTTPConfig
		auth server.Auth
		want string
	}{
		{name: "no Protect", auth: server.Auth{Challenge: challenge}, want: "Protect"},
		{name: "no Challenge", auth: server.Auth{Protect: protect}, want: "Challenge"},
		{
			name: "a relative URL",
			cfg:  server.HTTPConfig{PublicURL: "/mcp"},
			want: "PERMIT_MCP_URL must be",
		},
		{
			name: "another scheme",
			cfg:  server.HTTPConfig{PublicURL: "ws://a/mcp"},
			want: "PERMIT_MCP_URL must be",
		},
		{
			name: "a URL with a password",
			//nolint:gosec // G101: a fake password, which the error must not say.
			cfg:  server.HTTPConfig{PublicURL: "https://u:permit_key_FAKE@a/mcp"},
			want: "PERMIT_MCP_URL must be",
		},
		{
			name: "a URL with a query",
			cfg:  server.HTTPConfig{PublicURL: "https://a/mcp?x=1"},
			want: "PERMIT_MCP_URL must be",
		},
		{
			name: "a URL with an empty query",
			cfg:  server.HTTPConfig{PublicURL: "https://a/mcp?"},
			want: "PERMIT_MCP_URL must be",
		},
		{
			name: "a URL with a fragment",
			cfg:  server.HTTPConfig{PublicURL: "https://a/mcp#x"},
			want: "PERMIT_MCP_URL must be",
		},
		{name: "no URL", cfg: server.HTTPConfig{PublicURL: "%"}, want: "PERMIT_MCP_URL must be"},
		{
			name: "a URL with an escaped character",
			cfg:  server.HTTPConfig{PublicURL: "https://a/m%20cp"},
			want: "PERMIT_MCP_URL must have a path",
		},
		{
			name: "the path of a probe",
			cfg:  server.HTTPConfig{PublicURL: "https://a/readyz"},
			want: "PERMIT_MCP_URL must not have the path of a probe",
		},
		{
			name: "the path of the other probe",
			cfg:  server.HTTPConfig{PublicURL: "https://a/livez"},
			want: "PERMIT_MCP_URL must not have the path of a probe",
		},
		{
			name: "a host with a path",
			cfg:  server.HTTPConfig{AllowedHosts: []string{"a/b"}},
			want: "PERMIT_MCP_ALLOWED_HOSTS: entry 1",
		},
		{
			name: "a host with a scheme",
			cfg:  server.HTTPConfig{AllowedHosts: []string{"http://a"}},
			want: "PERMIT_MCP_ALLOWED_HOSTS: entry 1",
		},
		{
			name: "an empty host",
			cfg:  server.HTTPConfig{AllowedHosts: []string{""}},
			want: "PERMIT_MCP_ALLOWED_HOSTS: entry 1",
		},
		{
			name: "a limit below zero",
			cfg:  server.HTTPConfig{MaxRequestBodyBytes: -1},
			want: "below zero",
		},
		{
			name: "a limit of requests below zero",
			cfg:  server.HTTPConfig{CallerRequests: limits.Limit{Burst: -1}},
			want: "below zero",
		},
		{
			name: "a timeout below zero",
			cfg:  server.HTTPConfig{WriteTimeout: -1},
			want: "below zero",
		},
		{
			name: "metadata at the endpoint",
			auth: server.Auth{Protect: protect, Metadata: map[string]http.Handler{"/mcp": ok}},
			want: "metadata",
		},
		{
			name: "metadata at a probe",
			auth: server.Auth{Protect: protect, Metadata: map[string]http.Handler{"/livez": ok}},
			want: "metadata",
		},
		{
			name: "metadata at the other probe",
			auth: server.Auth{Protect: protect, Metadata: map[string]http.Handler{"/readyz": ok}},
			want: "metadata",
		},
		{
			name: "metadata at a relative path",
			auth: server.Auth{Protect: protect, Metadata: map[string]http.Handler{"x": ok}},
			want: "metadata",
		},
		{
			name: "a URL with a port and no host",
			cfg:  server.HTTPConfig{PublicURL: "https://:8080/mcp"},
			want: "PERMIT_MCP_URL must be",
		},
		{
			name: "a URL with an empty port",
			cfg:  server.HTTPConfig{PublicURL: "https://a:/mcp"},
			want: "PERMIT_MCP_URL must be",
		},
		{
			name: "a URL with a port out of range",
			cfg:  server.HTTPConfig{PublicURL: "https://a:99999/mcp"},
			want: "PERMIT_MCP_URL must be",
		},
		{
			name: "a URL with a pattern for a host",
			cfg:  server.HTTPConfig{PublicURL: "https://*.example.com/mcp"},
			want: "PERMIT_MCP_URL must be",
		},
		{
			name: "any host",
			cfg:  server.HTTPConfig{AllowedHosts: []string{"*"}},
			want: "PERMIT_MCP_ALLOWED_HOSTS: entry 1",
		},
		{
			name: "hosts by a pattern",
			cfg:  server.HTTPConfig{AllowedHosts: []string{"*.example.com"}},
			want: "PERMIT_MCP_ALLOWED_HOSTS: entry 1",
		},
		{
			name: "a host with an empty port",
			cfg:  server.HTTPConfig{AllowedHosts: []string{"a:"}},
			want: "PERMIT_MCP_ALLOWED_HOSTS: entry 1",
		},
		{
			name: "a host with a port out of range",
			cfg:  server.HTTPConfig{AllowedHosts: []string{"a:99999"}},
			want: "PERMIT_MCP_ALLOWED_HOSTS: entry 1",
		},
		{
			name: "a host with the port zero",
			cfg:  server.HTTPConfig{AllowedHosts: []string{"a:0"}},
			want: "PERMIT_MCP_ALLOWED_HOSTS: entry 1",
		},
		{
			name: "two hosts in one",
			cfg:  server.HTTPConfig{AllowedHosts: []string{"a b"}},
			want: "PERMIT_MCP_ALLOWED_HOSTS: entry 1",
		},
		{
			name: "a Protect that returns no handler",
			auth: server.Auth{Protect: func(http.Handler) http.Handler { return nil }},
			want: "Protect",
		},
		{
			name: "metadata without a handler",
			auth: server.Auth{Protect: protect, Metadata: map[string]http.Handler{"/x": nil}},
			want: "metadata",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.auth.Protect == nil && tt.name != "no Protect" {
				tt.auth.Protect = protect
			}
			if tt.auth.Challenge == nil && tt.name != "no Challenge" {
				tt.auth.Challenge = challenge
			}
			_, err := server.NewHTTPServer(newServer(), config(tt.cfg), tt.auth)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("got %v, want an error about %s", err, tt.want)
			}
			if strings.Contains(err.Error(), "permit_key_FAKE") {
				t.Errorf("the error says a password: %v", err)
			}
		})
	}
	// The scopes of the tools are only known of a server that New made.
	for _, s := range []*server.Server{nil, {}, {Server: newServer().Server}} {
		if _, err := server.NewHTTPServer(s, config(server.HTTPConfig{}),
			server.Auth{Protect: protect, Challenge: challenge}); err == nil {
			t.Errorf("an HTTP server of %+v was built", s)
		}
	}
}

// bearer sends the token with every request of a client.
type bearer struct{}

func (bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(context.WithoutCancel(r.Context()))
	r.Header.Set("Authorization", token)
	return http.DefaultTransport.RoundTrip(r)
}

// TestReplicas puts two replicas behind a proxy that takes turns, so that the requests of one
// client reach both.
func TestReplicas(t *testing.T) {
	ofServer := len(tools.Register(
		mcp.NewServer(&mcp.Implementation{Name: "test"}, nil), writing))
	front := httptest.NewUnstartedServer(nil)
	public := "http://" + front.Listener.Addr().String() + "/mcp"
	var targets []*url.URL
	for _, name := range []string{"first", "second"} {
		s := newKeyServer()
		addTool(s, "replica", func() string { return name })
		target, err := url.Parse(listen(t, s, server.HTTPConfig{PublicURL: public}))
		if err != nil {
			t.Fatal(err)
		}
		targets = append(targets, target)
	}
	var requests atomic.Uint64
	front.Config.Handler = &httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(targets[requests.Add(1)%2])
		r.Out.Host = r.In.Host
	}}
	front.Start()
	t.Cleanup(front.Close)

	for _, version := range []string{latest, legacy} {
		t.Run(version, func(t *testing.T) {
			client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
			session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
				Endpoint: public, HTTPClient: &http.Client{Transport: bearer{}},
			}, &mcp.ClientSessionOptions{ProtocolVersion: version})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if closeErr := session.Close(); closeErr != nil {
					t.Error(closeErr)
				}
			})
			if got := session.InitializeResult().ProtocolVersion; got != version {
				t.Fatalf("the protocol version is %s, want %s", got, version)
			}
			tools, err := session.ListTools(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			// Those are the ones of the server and the one of this test.
			if len(tools.Tools) != ofServer+1 || tools.CacheScope != "private" {
				t.Errorf("%d tools with the cache scope %q", len(tools.Tools), tools.CacheScope)
			}
			answered := map[string]int{}
			for range 4 {
				result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "replica"})
				if err != nil {
					t.Fatal(err)
				}
				text, ok := result.Content[0].(*mcp.TextContent)
				if !ok {
					t.Fatalf("the content is %T", result.Content[0])
				}
				answered[text.Text]++
			}
			if answered["first"] == 0 || answered["second"] == 0 {
				t.Errorf("the calls were answered by %v", answered)
			}
		})
	}
}

// TestDefaultPorts checks that a client may send the default port of the scheme in Host or leave it
// out, and in any case. The settings refuse a URL that names it.
func TestDefaultPorts(t *testing.T) {
	s, _ := planted()
	base := listen(t, s, server.HTTPConfig{PublicURL: "https://MCP.example/mcp"})
	for host, status := range map[string]int{
		publicHost: 200, publicHost + ":443": 200, publicHost + ":80": 403,
	} {
		res := send(t, base, request{
			host: host, header: versioned(legacy), body: call(legacy),
		})
		if res.status != status {
			t.Errorf("Host %s: status %d, want %d", host, res.status, status)
		}
	}
}

// TestRefusedHostsAreLogged checks that the log says which settings to look at when the server
// refuses every request, as it does with a wrong URL. The probes do not show that.
func TestRefusedHostsAreLogged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := planted()
		logs := new(lockedBuffer)
		h := newHTTPServer(t, s, server.HTTPConfig{
			Logger: slog.New(slog.NewJSONHandler(logs, nil)),
		}).Handler()
		refuse := func(host string, header http.Header) {
			t.Helper()
			r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, publicURL, nil)
			r.Host, r.Header = host, header
			answer := httptest.NewRecorder()
			h.ServeHTTP(answer, r)
			if answer.Code != http.StatusForbidden {
				t.Errorf("status %d: %s", answer.Code, answer.Body)
			}
		}
		type line struct{ Level, Msg, Reason, Host string }
		wrongHost := line{
			"WARN", "refused a request", "the Host header is neither that of PERMIT_MCP_URL nor " +
				"one of PERMIT_MCP_ALLOWED_HOSTS", "wrong.example",
		}
		long := wrongHost
		long.Host = strings.Repeat("x", 100)
		webPage := line{
			"WARN", "refused a request", "it has an Origin header, so it comes from a web page", "",
		}

		for range 2 {
			refuse(wrongHost.Host, http.Header{})
			refuse("another.example", http.Header{})
			refuse(publicHost, http.Header{"Origin": {"https://planted.example"}})
		}
		time.Sleep(time.Minute)
		refuse(long.Host+"planted", http.Header{})

		var got []line
		for text := range strings.Lines(logs.String()) {
			var record line
			if err := json.Unmarshal([]byte(text), &record); err != nil {
				t.Fatal(err)
			}
			got = append(got, record)
		}
		if want := []line{wrongHost, webPage, long}; !slices.Equal(got, want) {
			t.Errorf("the log has %q, want %q", got, want)
		}
		if strings.Contains(logs.String(), "planted") {
			t.Errorf("the log has more of what the client sent: %s", logs)
		}
	})
}
