package tools_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/server"
	"github.com/permitio/permit-mcp/v2/internal/tools"
)

const publicURL = "https://mcp.example.test/mcp"

// everyScope are the scopes that a token can grant.
var everyScope = []string{
	oauth.ScopeRead, oauth.ScopeDataWrite, oauth.ScopePolicyWrite, oauth.ScopeDelete,
	oauth.ScopeAdmin,
}

// plantedOverHTTP returns the HTTP server of the planted tools, and what there is to know of them.
// A token is the scopes that it grants, separated by commas. The real Protect lets nobody through
// without the scope to read.
func plantedOverHTTP(t *testing.T, records io.Writer, ran func()) (http.Handler, []tools.Info) {
	t.Helper()
	discard := slog.New(slog.DiscardHandler)
	resource, err := oauth.New(oauth.Config{
		Resource: publicURL,
		Issuers: []oauth.Issuer{{
			URL: "https://issuer.test", JWKSURL: "https://issuer.test/keys",
			Algorithms: []string{"RS256"}, PermitAudience: "https://api.permit.test",
		}},
	}, new(http.Client), discard)
	if err != nil {
		t.Fatal(err)
	}
	signIn := func(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		return &auth.TokenInfo{Expiration: time.Now().Add(time.Hour), Extra: map[string]any{
			"permit.caller": &oauth.Caller{Subject: "dana", Scopes: strings.Split(token, ",")},
		}}, nil
	}
	log := audit.New(slog.New(slog.NewJSONHandler(records, nil)), nil)
	s := newServer()
	registered := tools.RegisterPlanted(s, tools.Deps{Audit: log, Logger: discard}, ran)
	h, err := server.NewHTTPServer(
		&server.Server{Server: s, Tools: registered},
		server.HTTPConfig{PublicURL: publicURL, Audit: log, Logger: discard},
		server.Auth{
			Protect: auth.RequireBearerToken(signIn, nil), Challenge: resource.Challenge,
		})
	if err != nil {
		t.Fatal(err)
	}
	return h.Handler(), registered
}

// callOverHTTP calls one of the planted tools over HTTP, as a member who granted a scope. It
// returns the answer, how often a tool ran and the audit records.
func callOverHTTP(
	t *testing.T, version, tool, params, granted string,
) (*httptest.ResponseRecorder, int, string) {
	t.Helper()
	var records bytes.Buffer
	ran := 0
	h, _ := plantedOverHTTP(t, &records, func() { ran++ })
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `",` +
		params + `"_meta":{"io.modelcontextprotocol/protocolVersion":"` + version + `",` +
		`"io.modelcontextprotocol/clientCapabilities":{}}}}`
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, publicURL,
		strings.NewReader(body))
	r.Header = http.Header{
		"Authorization":        {"Bearer " + cmp.Or(granted, "none")},
		"Accept":               {"application/json, text/event-stream"},
		"Content-Type":         {"application/json"},
		"Mcp-Protocol-Version": {version},
		"Mcp-Method":           {"tools/call"},
		"Mcp-Name":             {tool},
	}
	answer := httptest.NewRecorder()
	h.ServeHTTP(answer, r) // Its last act is the record.
	return answer, ran, records.String()
}

// TestACallIsChallengedForTheScopeItNeeds calls the planted tools with each scope alone, and with
// none. A call gets a challenge exactly when it lacks the scope that its tier or its input needs.
func TestACallIsChallengedForTheScopeItNeeds(t *testing.T) {
	type planted struct {
		tool, params, scope string
		// refused says that the SDK refuses the input.
		refused bool
	}
	cases := []planted{
		{"change", `"arguments":{"delete":true},`, oauth.ScopeDelete, false},
		{"change", `"arguments":{"delete":false},`, oauth.ScopePolicyWrite, false},
		{"change", `"arguments":{},`, oauth.ScopePolicyWrite, false},
		{"change", `"arguments":null,`, oauth.ScopePolicyWrite, false},
		{"change", ``, oauth.ScopePolicyWrite, false},
		{"change", `"arguments":{"delete":"yes"},`, oauth.ScopePolicyWrite, true},
		{"change", `"arguments":{"delete":true,"x":1},`, oauth.ScopePolicyWrite, true},
		{"change", `"arguments":{"Delete":true},`, oauth.ScopePolicyWrite, true},
		{
			"change", `"arguments":{"delete":true},"Arguments":{"delete":false},`,
			oauth.ScopeDelete, false,
		},
	}
	for _, tier := range tools.PlantedTiers {
		cases = append(cases, planted{string(tier), `"arguments":{},`, tier.Scope(), false})
	}
	for _, tt := range cases {
		for _, version := range []string{"2026-07-28", "2025-11-25"} {
			for _, granted := range append([]string{""}, everyScope...) {
				t.Run(version+" "+tt.tool+" "+tt.params+" "+granted, func(t *testing.T) {
					t.Parallel()
					answer, ran, records := callOverHTTP(t, version, tt.tool, tt.params, granted)
					status, outcome, runs, challenges := http.StatusOK, "ok", 1, []string(nil)
					switch {
					case granted != tt.scope:
						var scopes []string
						for _, scope := range everyScope {
							if scope == oauth.ScopeRead || scope == tt.scope || scope == granted {
								scopes = append(scopes, scope)
							}
						}
						status, outcome, runs = http.StatusForbidden, "missing_scope", 0
						challenges = []string{`Bearer error="insufficient_scope", ` +
							`resource_metadata="https://mcp.example.test/.well-known/` +
							`oauth-protected-resource/mcp", scope="` +
							strings.Join(scopes, " ") + `"`}
					case tt.refused:
						outcome, runs = "invalid_input", 0
					}
					got := answer.Header().Values("WWW-Authenticate")
					if answer.Code != status || ran != runs || !slices.Equal(got, challenges) {
						t.Errorf("status %d, %d runs, challenge %q: %s",
							answer.Code, ran, got, answer.Body)
					}
					var record struct{ Tool, Operation, Outcome string }
					// It fails when there is not exactly one record.
					if err := json.Unmarshal([]byte(records), &record); err != nil {
						t.Fatalf("%v: %s", err, records)
					}
					if record.Tool != tt.tool || record.Operation != "test."+tt.tool ||
						record.Outcome != outcome {
						t.Errorf("the record is %s, want the outcome %s", records, outcome)
					}
				})
			}
		}
	}
}

// tokens sends the public host and the token that it holds with every request of a client.
type tokens struct{ now atomic.Pointer[string] }

func (s *tokens) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(context.WithoutCancel(r.Context()))
	r.Host = "mcp.example.test"
	r.Header.Set("Authorization", "Bearer "+*s.now.Load())
	return http.DefaultTransport.RoundTrip(r)
}

// TestEachSetOfScopesListsItsTools has one client send a token for each set of scopes in turn. It
// sees exactly the tools whose scope the token of the request grants, whatever it saw before.
func TestEachSetOfScopesListsItsTools(t *testing.T) {
	h, registered := plantedOverHTTP(t, io.Discard, func() {})
	listening := httptest.NewServer(h)
	t.Cleanup(listening.Close)
	for _, version := range []string{"2026-07-28", "2025-11-25"} {
		t.Run(version, func(t *testing.T) {
			sent := new(tokens)
			sent.now.Store(new("none"))
			client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
			session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
				Endpoint: listening.URL + "/mcp", HTTPClient: &http.Client{Transport: sent},
				DisableStandaloneSSE: true,
			}, &mcp.ClientSessionOptions{ProtocolVersion: version})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if closed := session.Close(); closed != nil {
					t.Error(closed)
				}
			})
			if got := session.InitializeResult().ProtocolVersion; got != version {
				t.Fatalf("the protocol version is %s, want %s", got, version)
			}
			for set := range 1 << len(everyScope) {
				var granted, want []string
				for i, scope := range everyScope {
					if set&(1<<i) != 0 {
						granted = append(granted, scope)
					}
				}
				for _, tool := range registered {
					if slices.Contains(granted, tool.Scope) {
						want = append(want, tool.Name)
					}
				}
				slices.Sort(want)
				sent.now.Store(new(cmp.Or(strings.Join(granted, ","), "none")))
				listed, err := session.ListTools(t.Context(), nil)
				if err != nil {
					t.Fatal(err)
				}
				var got []string
				for _, tool := range listed.Tools {
					got = append(got, tool.Name)
				}
				if !slices.Equal(got, want) {
					t.Errorf("a token with %q lists %q, want %q", granted, got, want)
				}
			}
		})
	}
}
