package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/server"
	"github.com/permitio/permit-mcp/v2/internal/tools"
)

// surfaceFile holds what clients see of the server. CI compares it with the one of the base branch
// and says which changes are breaking.
const surfaceFile = "testdata/surface.json"

var update = flag.Bool("update", false, "write the snapshot of what clients see")

// surface is what a client sees of the server: the instructions, and each tool as tools/list sends
// it, with the scope that a call of it needs.
type surface struct {
	Instructions string                    `json:"instructions"`
	Tools        map[string]map[string]any `json:"tools"`
}

// scopesOfTools is the scope that a call of each tool needs.
func scopesOfTools() map[string]string {
	s := mcp.NewServer(&mcp.Implementation{Name: "scopes", Version: "1"}, nil)
	scopes := map[string]string{}
	for _, info := range tools.Register(s, noDeps) {
		scopes[info.Name] = info.Scope
	}
	return scopes
}

// toolsSeen is what session is sent by tools/list, by the name of the tool.
func toolsSeen(t *testing.T, session *mcp.ClientSession) map[string]map[string]any {
	t.Helper()
	listed, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if listed.NextCursor != "" {
		t.Fatal("tools/list has a second page, which the snapshot would not hold")
	}
	scopes := scopesOfTools()
	seen := map[string]map[string]any{}
	for _, tool := range listed.Tools {
		sent, err := json.Marshal(tool)
		if err != nil {
			t.Fatal(err)
		}
		fields := map[string]any{}
		decoder := json.NewDecoder(bytes.NewReader(sent))
		decoder.UseNumber()
		if err := decoder.Decode(&fields); err != nil {
			t.Fatal(err)
		}
		scope, ok := scopes[tool.Name]
		if !ok {
			t.Fatalf("the tool %s is listed, but Register does not say which scope it needs",
				tool.Name)
		}
		delete(fields, "name")
		fields["scope"] = scope
		seen[tool.Name] = fields
	}
	if len(seen) != len(scopes) {
		t.Fatalf("%d tools are listed and %d are registered", len(seen), len(scopes))
	}
	return seen
}

// encode writes s so that it can be read in a diff. The keys of an object are sorted.
func encode(t *testing.T, s surface) []byte {
	t.Helper()
	out := new(bytes.Buffer)
	encoder := json.NewEncoder(out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(s); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// firstDifference says where got and want part.
func firstDifference(got, want []byte) string {
	g, w := strings.Split(string(got), "\n"), strings.Split(string(want), "\n")
	for i := range min(len(g), len(w)) {
		if g[i] != w[i] {
			return "line " + strconv.Itoa(i+1) + ": the server says " + strings.TrimSpace(g[i]) +
				", the file says " + strings.TrimSpace(w[i])
		}
	}
	return "the server says " + strconv.Itoa(len(g)) + " lines, the file has " +
		strconv.Itoa(len(w))
}

// TestSurfaceSnapshot checks that the committed snapshot is what a client sees now.
func TestSurfaceSnapshot(t *testing.T) {
	session := connect(t, newServer(), "")
	got := encode(t, surface{
		Instructions: session.InitializeResult().Instructions,
		Tools:        toolsSeen(t, session),
	})
	if *update {
		if err := os.MkdirAll(filepath.Dir(surfaceFile), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(surfaceFile, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(surfaceFile)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s is out of date (%s).\nUpdate it, check the change in the diff and commit it:"+
			"\n\n\tgo test ./internal/server -run '^TestSurfaceSnapshot$' -update\n",
			surfaceFile, firstDifference(got, want))
	}
}

// signInWithScopes is Protect for tokens of the form scopes-N, where the bits of N say which of
// scopes the token grants. Each token is a member of its own.
func signInWithScopes(scopes []string) func(http.Handler) http.Handler {
	verify := func(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		mask, err := strconv.Atoi(strings.TrimPrefix(token, "scopes-"))
		if err != nil {
			return nil, auth.ErrInvalidToken
		}
		var granted []string
		for i, scope := range scopes {
			if mask&(1<<i) != 0 {
				granted = append(granted, scope)
			}
		}
		return &auth.TokenInfo{
			Scopes:     granted,
			Expiration: time.Now().Add(time.Hour),
			Extra: map[string]any{"permit.caller": &oauth.Caller{
				Issuer: "https://issuer.test", Subject: token, Scopes: granted,
			}},
		}, nil
	}
	return auth.RequireBearerToken(verify, nil)
}

// signedIn sends the public host of the tests and a token with every request of a client.
type signedIn string

func (token signedIn) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(context.WithoutCancel(r.Context()))
	r.Host = publicHost
	r.Header.Set("Authorization", "Bearer "+string(token))
	return http.DefaultTransport.RoundTrip(r)
}

// TestToolsListIsTheSameForEveryScope checks that one snapshot describes what every caller sees:
// tools/list does not vary from one connection to another, nor with what a token grants.
func TestToolsListIsTheSameForEveryScope(t *testing.T) {
	scopes := []string{
		oauth.ScopeRead, oauth.ScopeDataWrite, oauth.ScopePolicyWrite, oauth.ScopeDelete,
		oauth.ScopeAdmin,
	}
	h, err := server.NewHTTPServer(newServer(), config(server.HTTPConfig{}),
		server.Auth{Protect: signInWithScopes(scopes)})
	if err != nil {
		t.Fatal(err)
	}
	listening := httptest.NewServer(h.Handler())
	t.Cleanup(listening.Close)

	committed, err := os.ReadFile(surfaceFile)
	if err != nil {
		t.Fatal(err)
	}
	var want surface
	decoder := json.NewDecoder(bytes.NewReader(committed))
	decoder.UseNumber()
	if err := decoder.Decode(&want); err != nil {
		t.Fatal(err)
	}

	for mask := range 1 << len(scopes) {
		for _, version := range []string{latest, legacy} {
			client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
			session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
				Endpoint: listening.URL + "/mcp",
				HTTPClient: &http.Client{
					Transport: signedIn("scopes-" + strconv.Itoa(mask)),
				},
				DisableStandaloneSSE: true,
			}, &mcp.ClientSessionOptions{ProtocolVersion: version})
			if err != nil {
				t.Fatal(err)
			}
			got := encode(t, surface{Tools: toolsSeen(t, session)})
			if err := session.Close(); err != nil {
				t.Error(err)
			}
			if !bytes.Equal(got, encode(t, surface{Tools: want.Tools})) {
				t.Errorf(
					"a token with the scopes of mask %d sees other tools with %s. One snapshot"+
						" no longer says what clients see: keep one for each set of scopes that"+
						" sees another list, and have CI compare each of them.",
					mask,
					version,
				)
			}
		}
	}
}
