package permitapi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/credentials"
	"github.com/permitio/permit-mcp/v2/internal/credentials/httpcall"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// source is a stand-in for the credentials of a caller.
type source struct{}

func (source) Token(context.Context, *oauth.Caller) (logging.Secret, error) {
	return logging.NewSecret("permit_key_FAKE"), nil
}

func (source) Refused(*oauth.Caller, logging.Secret) bool { return false }

func newClient(t *testing.T, baseURL string, httpClient *http.Client) *Client {
	t.Helper()
	client, err := New(baseURL, source{}, httpClient)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestNewRefuses(t *testing.T) {
	const good = "https://api.permit.test"
	tests := []struct {
		name, baseURL string
		source        credentials.Source
		httpClient    *http.Client
	}{
		{"no URL", "", source{}, &http.Client{}},
		{"not a URL", "http://[::1", source{}, &http.Client{}},
		{"no scheme", "api.permit.test", source{}, &http.Client{}},
		{"another scheme", "ftp://api.permit.test", source{}, &http.Client{}},
		{"no host", "https:///v2", source{}, &http.Client{}},
		{"only a port", "https://:443", source{}, &http.Client{}},
		{"opaque", "https:api.permit.test", source{}, &http.Client{}},
		{"a user", "https://user@api.permit.test", source{}, &http.Client{}},
		{"a query", good + "?org=1", source{}, &http.Client{}},
		{"an empty query", good + "?", source{}, &http.Client{}},
		{"a fragment", good + "#part", source{}, &http.Client{}},
		{"no source", good, nil, &http.Client{}},
		{"no HTTP client", good, source{}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := New(tt.baseURL, tt.source, tt.httpClient); err == nil {
				t.Errorf("New(%q) accepted it", tt.baseURL)
			}
		})
	}
}

// TestNewDoesNotShowTheURL keeps a key that was put into the base URL out of the error.
func TestNewDoesNotShowTheURL(t *testing.T) {
	for _, baseURL := range []string{
		"https://key:permit_key_FAKEsecret@api.permit.test",
		"https://api.permit.test?key=permit_key_FAKEsecret",
		"://permit_key_FAKEsecret",
		"https://api.permit.test/%zzpermit_key_FAKEsecret",
	} {
		_, err := New(baseURL, source{}, &http.Client{})
		if err == nil || strings.Contains(err.Error(), "FAKEsecret") {
			t.Errorf("New gave %v", err)
		}
	}
}

func TestNewRequest(t *testing.T) {
	tests := []struct {
		name, baseURL, method string
		segments              []string
		query                 url.Values
		want                  string
	}{
		{
			name: "segments", baseURL: "https://api.permit.test", method: http.MethodGet,
			segments: []string{"v2", "projects"}, want: "https://api.permit.test/v2/projects",
		},
		{
			name: "a base with a path", baseURL: "http://localhost:7766/pdp/", method: "POST",
			segments: []string{"allowed"}, want: "http://localhost:7766/pdp/allowed",
		},
		{
			name: "no segment", baseURL: "https://api.permit.test", method: "GET",
			want: "https://api.permit.test",
		},
		{
			name: "a slash at the end", baseURL: "https://api.permit.test", method: "GET",
			segments: []string{"templates", ""}, query: url.Values{"page": {"2"}},
			want: "https://api.permit.test/templates/?page=2",
		},
		{
			name: "a query", baseURL: "https://api.permit.test", method: "DELETE",
			segments: []string{"users"},
			query:    url.Values{"search": {"a&b=c#d"}, "page": {"2"}},
			want:     "https://api.permit.test/users?page=2&search=a%26b%3Dc%23d",
		},
		{
			name: "no other host", baseURL: "https://api.permit.test", method: "GET",
			segments: []string{"@evil.test", ":80"},
			want:     "https://api.permit.test/@evil.test/:80",
		},
		{
			name: "no query and no fragment", baseURL: "https://api.permit.test", method: "GET",
			segments: []string{"a?b=c", "d#e"},
			want:     "https://api.permit.test/a%3Fb=c/d%23e",
		},
		{
			name: "encoded dots stay encoded", baseURL: "https://api.permit.test", method: "GET",
			segments: []string{"%2e%2e", "...", "a%2Fb"},
			want:     "https://api.permit.test/%252e%252e/.../a%252Fb",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client := newClient(t, tt.baseURL, &http.Client{})
			req, err := client.newRequest(t.Context(), tt.method, tt.segments, tt.query, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := req.URL.String(); got != tt.want {
				t.Errorf("the URL is %s, want %s", got, tt.want)
			}
			if req.Method != tt.method || req.Context() != t.Context() {
				t.Errorf("the request has the method %s and another context", req.Method)
			}
			if req.Body != nil || req.ContentLength != 0 {
				t.Errorf("the request has a body of %d bytes", req.ContentLength)
			}
			// No credential is set here: the request is only built.
			if got := req.Header.Get("Authorization"); got != "" {
				t.Errorf("the request has the authorization %q", got)
			}
		})
	}
}

func TestNewRequestRefuses(t *testing.T) {
	client := newClient(t, "https://api.permit.test", &http.Client{})
	for _, segments := range [][]string{
		{""},
		{"."},
		{".."},
		{"", "users"},
		{"users", "", "roles"},
		{"users", "", ""},
		{"users", ".."},
		{"..", "users"},
		{"users", "a/b"},
		{"//evil.test"},
		{"../.."},
		{"/"},
	} {
		_, err := client.newRequest(t.Context(), "GET", segments, nil, nil)
		// A user can have given the segment, so the error is the same for each.
		if !errors.Is(err, ErrSegment) || err.Error() != ErrSegment.Error() {
			t.Errorf("the segments %q gave %v", segments, err)
		}
	}
	if _, err := client.newRequest(t.Context(), "bad method", nil, nil, nil); err == nil ||
		errors.Is(err, ErrSegment) {
		t.Errorf("a bad method gave %v", err)
	}
}

// TestSegmentsReachTheServer sends built requests to a server and notes there what it received.
func TestSegmentsReachTheServer(t *testing.T) {
	received := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		received <- r.URL.EscapedPath()
	}))
	t.Cleanup(server.Close)
	client := newClient(t, server.URL, server.Client())
	segments := []string{"a%b", "c d", "e%2Ff", "g?h#i", "j;k,l", `m\n`, "ü", "\x00"}

	req, err := client.newRequest(t.Context(), http.MethodGet, segments, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	send(t, client, req)
	path := <-received
	if got := unescaped(t, path); !slices.Equal(got, segments) {
		t.Errorf("the server received %s, which holds %q, want %q", path, got, segments)
	}
}

func TestBodyReachesTheServer(t *testing.T) {
	for _, body := range [][]byte{nil, []byte(`{"a": "ü"}`)} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got, err := io.ReadAll(r.Body)
			if err != nil || !bytes.Equal(got, body) || r.ContentLength != int64(len(body)) {
				t.Errorf("the server received %q of %d bytes, %v, want %q",
					got, r.ContentLength, err, body)
			}
			_, _ = io.WriteString(w, "received")
		}))
		t.Cleanup(server.Close)
		client := newClient(t, server.URL, server.Client())
		req, err := client.newRequest(t.Context(), http.MethodPost, []string{"a"}, nil, body)
		if err != nil {
			t.Fatal(err)
		}
		if got := send(t, client, req); got != "received" {
			t.Errorf("the answer is %q", got)
		}
	}
}

// unescaped splits an escaped path into the segments that it holds.
func unescaped(t *testing.T, path string) []string {
	t.Helper()
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for i, part := range parts {
		var err error
		if parts[i], err = url.PathUnescape(part); err != nil {
			t.Fatal(err)
		}
	}
	return parts
}

// send sends a built request as the client does, and returns the body of the answer.
func send(t *testing.T, client *Client, req *http.Request) string {
	t.Helper()
	resp, err := client.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	if failed := errors.Join(err, resp.Body.Close()); failed != nil {
		t.Fatal(failed)
	}
	return string(body)
}

// redirecting answers the path /arrived with "arrived", and every other one with a redirect to to.
func redirecting(t *testing.T, to string) *httptest.Server {
	t.Helper()
	server := httptest.NewUnstartedServer(nil)
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/arrived" {
			_, _ = io.WriteString(w, "arrived")
			return
		}
		target := strings.ReplaceAll(to, "{port}", port(server.Listener.Addr().String()))
		http.Redirect(w, r, target, http.StatusTemporaryRedirect)
	})
	server.Start()
	t.Cleanup(server.Close)
	return server
}

func port(address string) string {
	return address[strings.LastIndex(address, ":")+1:]
}

// follow sends a request, with a credential, to the path /go of the server.
func follow(t *testing.T, client *Client) (string, error) {
	t.Helper()
	req, err := client.newRequest(t.Context(), http.MethodGet, []string{"go"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer permit_key_FAKE")
	resp, err := client.http.Do(req)
	if err != nil {
		return "", err
	}
	body, err := io.ReadAll(resp.Body)
	return string(body), errors.Join(err, resp.Body.Close())
}

func TestFollowsARedirectToTheSameHost(t *testing.T) {
	server := redirecting(t, "/arrived")
	got, err := follow(t, newClient(t, server.URL, server.Client()))
	if err != nil || got != "arrived" {
		t.Errorf("the answer is %q, %v", got, err)
	}
}

func TestDoesNotFollowARedirectToAnotherHost(t *testing.T) {
	reached := make(chan string, 10)
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		reached <- r.Header.Get("Authorization")
	}))
	t.Cleanup(other.Close)
	otherHost := strings.TrimPrefix(other.URL, "http://")

	for name, to := range map[string]string{
		"another port":        other.URL,
		"without the scheme":  "//" + otherHost,
		"another name of it":  "http://localhost:{port}/arrived",
		"another scheme":      "https://127.0.0.1:{port}/arrived",
		"a user before it":    "http://127.0.0.1:{port}@" + otherHost,
		"the host as a label": "http://127.0.0.1.nip.invalid:{port}/arrived",
	} {
		t.Run(name, func(t *testing.T) {
			server := redirecting(t, to)
			got, err := follow(t, newClient(t, server.URL, server.Client()))
			if !errors.Is(err, httpcall.ErrRedirect) {
				t.Errorf("a redirect to %s gave %q, %v", to, got, err)
			}
		})
	}
	if len(reached) > 0 {
		t.Errorf("the other host received a request with the authorization %q", <-reached)
	}
}

func TestStopsAfterTooManyRedirects(t *testing.T) {
	server := redirecting(t, "/again")
	_, err := follow(t, newClient(t, server.URL, server.Client()))
	if err == nil || !strings.Contains(err.Error(), "stopped after 10 redirects") {
		t.Errorf("the error is %v", err)
	}
}

// TestKeepsTheRedirectRuleOfTheHTTPClient checks that the rule that New adds does not replace the
// one of the caller, and that the client of the caller is not changed.
func TestKeepsTheRedirectRuleOfTheHTTPClient(t *testing.T) {
	refused := errors.New("refused by the caller")
	server := redirecting(t, "/arrived")
	httpClient := server.Client()
	httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return refused }
	client := newClient(t, server.URL, httpClient)

	if _, err := follow(t, client); !errors.Is(err, refused) {
		t.Errorf("the error is %v, want the one of the caller", err)
	}
	if err := httpClient.CheckRedirect(nil, nil); !errors.Is(err, refused) {
		t.Errorf("the client of the caller was changed: %v", err)
	}
	if client.http == httpClient {
		t.Error("New changed the client that it was given")
	}
}
