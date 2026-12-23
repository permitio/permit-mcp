package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/config"
)

const (
	testMCPURL   = "https://mcp.example.test/mcp"
	testAudience = "https://permit-api.example.test"
	testAPIKey   = "permit_key_FAKE" //nolint:gosec // a fake key
)

func getenv(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

// issuer is an identity provider that publishes one key.
type issuer struct {
	*httptest.Server
	key *rsa.PrivateKey
}

func newIssuer(t *testing.T) *issuer {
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
	provider := httptest.NewServer(http.HandlerFunc(
		func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(keys) }))
	t.Cleanup(provider.Close)
	return &issuer{Server: provider, key: key}
}

// token returns an access token of a member for audience.
func (i *issuer) token(t *testing.T, audience string) string {
	t.Helper()
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
		"iss": i.URL, "aud": audience, "sub": "member", "azp": "client", "typ": "Bearer",
		"scope": "permit:read", "exp": time.Now().Add(5 * time.Minute).Unix(),
	})
	token.Header["kid"] = "1"
	signed, err := token.SignedString(i.key)
	if err != nil {
		t.Fatal(err)
	}
	return signed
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
		config.APIAudience:  testAudience,
		config.ClientID:     testMCPURL,
		config.ClientSecret: testAPIKey,
	}
}

// startHTTP runs the http command. It returns the address that the command logs, and a function
// that ends it as a signal does and returns its exit code and the rest of its log.
func startHTTP(t *testing.T, vars map[string]string) (string, func() (int, string)) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	logs, stderr := io.Pipe()
	code := make(chan int, 1)
	go func() {
		code <- run(ctx, []string{"http"}, getenv(vars), strings.NewReader(""), io.Discard, stderr)
		_ = stderr.Close() // It never fails.
	}()
	lines := bufio.NewReader(logs)
	first, err := lines.ReadString('\n')
	if err != nil {
		t.Fatalf("the command ended before it served: %v", err)
	}
	var started struct{ Address, URL string }
	if err := json.Unmarshal([]byte(first), &started); err != nil || started.URL != testMCPURL {
		t.Fatalf("the first line of the log is %q (%v)", first, err)
	}
	rest := make(chan string, 1)
	go func() {
		text, _ := io.ReadAll(lines)
		rest <- string(text)
	}()
	return started.Address, func() (int, string) {
		cancel()
		return <-code, <-rest
	}
}

// proxy returns a client that reaches address under every name, as clients reach the server
// through a proxy that ends TLS, and that sends token when there is one.
func proxy(address, token string) *http.Client {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return new(net.Dialer).DialContext(ctx, "tcp", address)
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

func connect(t *testing.T, transport mcp.Transport) (*mcp.ClientSession, error) {
	t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	return client.Connect(t.Context(), transport, nil)
}

func TestHTTP(t *testing.T) {
	t.Parallel() // It waits for the server to shut down in order, which takes 5s.
	provider := newIssuer(t)
	address, stop := startHTTP(t, provider.settings())

	for path, want := range map[string]int{
		"/readyz": http.StatusOK,
		"/mcp":    http.StatusUnauthorized,
		"/.well-known/oauth-protected-resource/mcp": http.StatusOK,
	} {
		request, err := http.NewRequestWithContext(
			t.Context(), http.MethodGet, "https://mcp.example.test"+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := proxy(address, "").Do(request)
		if err != nil {
			t.Fatal(err)
		}
		if err := response.Body.Close(); err != nil {
			t.Error(err)
		}
		if response.StatusCode != want {
			t.Errorf("%s answers %s, want %d", path, response.Status, want)
		}
	}

	session, err := connect(t, &mcp.StreamableClientTransport{
		Endpoint: testMCPURL, HTTPClient: proxy(address, provider.token(t, testMCPURL)),
	})
	if err != nil {
		t.Fatalf("a member with a token for the server cannot connect: %v", err)
	}
	if name := session.InitializeResult().ServerInfo.Name; name != "permit-mcp" {
		t.Errorf("the server is %q", name)
	}
	if err := session.Close(); err != nil {
		t.Error(err)
	}

	other := provider.token(t, testAudience)
	if _, err := connect(t, &mcp.StreamableClientTransport{
		Endpoint: testMCPURL, HTTPClient: proxy(address, other), MaxRetries: -1,
	}); err == nil {
		t.Error("a token for another audience is accepted")
	}

	code, logs := stop()
	if code != exitOK {
		t.Errorf("exit code %d after the signal, want %d; the log is %s", code, exitOK, logs)
	}
	if strings.Contains(logs, other) || strings.Contains(logs, testAPIKey) {
		t.Errorf("the log holds a credential: %s", logs)
	}
}

func TestStdio(t *testing.T) {
	stdin, toServer := io.Pipe()
	fromServer, stdout := io.Pipe()
	var stderr strings.Builder
	code := make(chan int, 1)
	go func() {
		code <- run(t.Context(), []string{"stdio"},
			getenv(map[string]string{config.APIKey: testAPIKey}), stdin, stdout, &stderr)
	}()
	session, err := connect(t, &mcp.IOTransport{Reader: fromServer, Writer: toServer})
	if err != nil {
		t.Fatal(err)
	}
	if name := session.InitializeResult().ServerInfo.Name; name != "permit-mcp" {
		t.Errorf("the server is %q", name)
	}
	// The client ends the server by closing its stdin.
	if err := session.Close(); err != nil {
		t.Error(err)
	}
	if got := <-code; got != exitOK || strings.Contains(stderr.String(), testAPIKey) {
		t.Errorf("exit code %d, stderr %q", got, stderr.String())
	}
}

func TestServeRefusesItsSettings(t *testing.T) {
	provider := newIssuer(t)
	taken, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	with := func(name, value string) map[string]string {
		vars := provider.settings()
		vars[name] = value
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
		{"a shared secret", "http", with(config.Algorithms, "HS256"), "Algorithms"},
		{"no host", "http", with(config.AllowedHosts, "https://x.test"), "AllowedHosts[0]"},
		{"a port in use", "http", with(config.Listen, taken.Addr().String()), "listening"},
		{"one audience for both", "http", with(config.APIAudience, testMCPURL), "udience"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr strings.Builder
			code := run(t.Context(), []string{tt.command}, getenv(tt.vars),
				strings.NewReader(""), &stdout, &stderr)
			if code != exitFailed || !strings.Contains(stderr.String(), tt.want) {
				t.Errorf("exit code %d with stderr %q, want %d and %q",
					code, stderr.String(), exitFailed, tt.want)
			}
			if stdout.Len() > 0 || strings.Contains(stderr.String(), testAPIKey) {
				t.Errorf("stdout %q, stderr %q", stdout.String(), stderr.String())
			}
		})
	}
}
