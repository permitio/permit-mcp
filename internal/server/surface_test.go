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

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/server"
)

// surfaceFile holds what clients see of the server. CI compares it with the one of the base branch
// and says which changes are breaking.
const surfaceFile = "testdata/surface.json"

var update = flag.Bool("update", false, "write the snapshot of what clients see")

// surface is what a client sees of the server when its token grants every scope: the instructions,
// and each tool as tools/list sends it, with the scope of the tool.
type surface struct {
	Instructions string                    `json:"instructions"`
	Tools        map[string]map[string]any `json:"tools"`
}

// scopesOfTools is the scope of each tool.
func scopesOfTools() map[string]string {
	scopes := map[string]string{}
	for _, info := range newWritingServer().Tools {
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

// signedIn sends the public host of the tests and a token with every request of a client.
type signedIn struct{ http.RoundTripper }

func (c signedIn) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(context.WithoutCancel(r.Context()))
	r.Host = publicHost
	r.Header.Set("Authorization", token)
	return c.RoundTripper.RoundTrip(r)
}

// connectWithEveryScope connects a client to a server, with a token that grants every scope.
func connectWithEveryScope(t *testing.T) *mcp.ClientSession {
	t.Helper()
	h, err := server.NewHTTPServer(newWritingServer(), config(server.HTTPConfig{}), server.Auth{
		Protect: signInWith(oauth.ScopeRead, oauth.ScopeDataWrite, oauth.ScopePolicyWrite,
			oauth.ScopeDelete, oauth.ScopeAdmin),
		Challenge: challenge,
	})
	if err != nil {
		t.Fatal(err)
	}
	listening := httptest.NewServer(h.Handler())
	t.Cleanup(listening.Close)
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
		Endpoint:             listening.URL + "/mcp",
		HTTPClient:           &http.Client{Transport: signedIn{listening.Client().Transport}},
		DisableStandaloneSSE: true,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closed := session.Close(); closed != nil {
			t.Error(closed)
		}
	})
	return session
}

// TestSurfaceSnapshot checks that the committed snapshot is what a client sees now. Its token
// grants every scope, so it sees every tool. One that grants less sees the tools of the snapshot
// whose scope it grants, as the tests of internal/tools check.
func TestSurfaceSnapshot(t *testing.T) {
	session := connectWithEveryScope(t)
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
