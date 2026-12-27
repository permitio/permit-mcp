package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/server"
)

// gatewayCheck is the type of Auth.Gateway.
type gatewayCheck = func(context.Context, []string) oauth.Gateway

// found stands in for the check of the token of a gateway: it finds gateway in a request that has
// a token.
func found(gateway oauth.Gateway) gatewayCheck {
	return func(_ context.Context, values []string) oauth.Gateway {
		if len(values) == 0 {
			return oauth.Gateway{}
		}
		return gateway
	}
}

// listenWith serves s with auth, to which it adds the Challenge.
func listenWith(t *testing.T, s *server.Server, cfg server.HTTPConfig, auth server.Auth) string {
	t.Helper()
	auth.Challenge = challenge
	h, err := server.NewHTTPServer(s, config(cfg), auth)
	if err != nil {
		t.Fatal(err)
	}
	listening := httptest.NewServer(h.Handler())
	t.Cleanup(listening.Close)
	return listening.URL
}

// TestTheTokenOfAGatewayReachesNoTool has a tool look at the headers that the SDK hands it.
func TestTheTokenOfAGatewayReachesNoTool(t *testing.T) {
	sent := []string{"Bearer planted-one", "Bearer planted-two"}
	for _, version := range []string{latest, legacy} {
		for _, checked := range []bool{true, false} {
			for times := 1; times <= len(sent); times++ {
				name := fmt.Sprintf("%s, checked %t, sent %d times", version, checked, times)
				t.Run(name, func(t *testing.T) {
					s := newServer()
					seen := make(chan http.Header, 1)
					mcp.AddTool(s.Server, &mcp.Tool{Name: "planted"}, func(
						_ context.Context, req *mcp.CallToolRequest, _ struct{},
					) (*mcp.CallToolResult, any, error) {
						seen <- req.Extra.Header.Clone()
						return &mcp.CallToolResult{}, nil, nil
					})
					got := make(chan []string, 1)
					auth := server.Auth{Protect: protect}
					if checked {
						auth.Gateway = func(_ context.Context, values []string) oauth.Gateway {
							got <- slices.Clone(values)
							return oauth.Gateway{}
						}
					}
					header := versioned(version)
					for _, value := range sent[:times] {
						header.Add(oauth.GatewayHeader, value)
					}
					base := listenWith(t, s, server.HTTPConfig{}, auth)
					res := send(t, base, request{header: header, body: call(version)})
					if res.status != http.StatusOK {
						t.Fatalf("status %d: %s", res.status, res.body)
					}
					headers := await(t, seen, "the tool to run")
					if headers.Get("Mcp-Protocol-Version") != version ||
						len(headers.Values(oauth.GatewayHeader)) > 0 {
						t.Errorf("the tool got the headers %v", headers)
					}
					if !checked {
						return
					}
					if values := await(t, got, "the check"); !slices.Equal(values, sent[:times]) {
						t.Errorf("the check got %q, want %q", values, sent[:times])
					}
				})
			}
		}
	}
}

// TestTheTokenOfAGatewayIsRemovedFromEveryRequest looks at the headers of requests that are no
// calls, once the server is done with them.
func TestTheTokenOfAGatewayIsRemovedFromEveryRequest(t *testing.T) {
	for name, r := range map[string]request{
		"GET":    {method: http.MethodGet, header: versioned(legacy)},
		"DELETE": {method: http.MethodDelete, header: versioned(legacy)},
		"a list": {
			header: versioned(legacy),
			body:   `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		},
		"no message": {header: versioned(legacy), body: "planted"},
	} {
		t.Run(name, func(t *testing.T) {
			left := make(chan []string, 1)
			watched := func(next http.Handler) http.Handler {
				return protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					next.ServeHTTP(w, r)
					left <- r.Header.Values(oauth.GatewayHeader)
				}))
			}
			base := listenWith(t, newServer(), server.HTTPConfig{}, server.Auth{Protect: watched})
			r.header.Set(oauth.GatewayHeader, "Bearer planted")
			send(t, base, r)
			if values := await(t, left, "the request to end"); len(values) > 0 {
				t.Errorf("the request still has %q", values)
			}
		})
	}
}

// toolRecord returns the one record of a call, and what it says of the gateway.
func toolRecord(t *testing.T, logs *lockedBuffer) (outcome string, gateway map[string]any) {
	t.Helper()
	var records []map[string]any
	for line := range strings.Lines(logs.String()) {
		record := map[string]any{}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		if record["msg"] == "tool call" {
			records = append(records, record)
		}
	}
	if len(records) != 1 {
		t.Fatalf("%d records, want 1: %s", len(records), logs)
	}
	gateway = map[string]any{}
	for name, value := range records[0] {
		if strings.HasPrefix(name, "gateway") {
			gateway[name] = value
		}
	}
	outcome, _ = records[0]["outcome"].(string)
	return outcome, gateway
}

// TestTheRecordOfACallNamesItsGateway makes calls that are served, refused for their scope and
// refused by the SDK. Each gets the same answer whatever becomes of the token of the gateway.
func TestTheRecordOfACallNamesItsGateway(t *testing.T) {
	read := []string{oauth.ScopeRead}
	search := toolCall(`,"params":{"name":"search_operations","arguments":{"query":"user"}}`)
	served := callOf(latest, "search_operations")
	served.body = strings.Replace(served.body, `{}`, `{"query":"user"}`, 1)
	calls := map[string]struct {
		scopes  []string
		request request
		outcome string
	}{
		"served, " + legacy: {read, request{header: versioned(legacy), body: search}, "ok"},
		"served, " + latest: {read, served, "ok"},
		"without the scope": {
			nil, request{header: versioned(legacy), body: search}, "missing_scope",
		},
		"refused by the SDK": {
			read, request{header: versioned(legacy), body: toolCall("")}, "invalid_input",
		},
	}
	valid := oauth.Gateway{
		State: oauth.GatewayValid, Host: "gateway.test", Person: "pat", TokenID: "token-1",
	}
	gateways := []struct {
		name  string
		check gatewayCheck
		sent  bool
		want  map[string]any
	}{
		{"nothing checks", nil, true, map[string]any{}},
		{"no token", found(valid), false, map[string]any{}},
		{"valid", found(valid), true, map[string]any{
			"gateway": "valid", "gateway_host": "gateway.test", "gateway_person": "pat",
			"gateway_token_id": "token-1",
		}},
		{
			"invalid", found(oauth.Gateway{State: oauth.GatewayInvalid}), true,
			map[string]any{"gateway": "invalid"},
		},
		{
			"unchecked", found(oauth.Gateway{State: oauth.GatewayUnchecked}), true,
			map[string]any{"gateway": "unchecked"},
		},
	}
	for name, tt := range calls {
		t.Run(name, func(t *testing.T) {
			var first response
			for i, gateway := range gateways {
				s, log, logs := audited()
				h, err := server.NewHTTPServer(s, config(server.HTTPConfig{Audit: log}),
					server.Auth{
						Protect: signInWith(tt.scopes...), Challenge: challenge,
						Gateway: gateway.check,
					})
				if err != nil {
					t.Fatal(err)
				}
				listening := httptest.NewServer(h.Handler())
				r := tt.request
				r.header = r.header.Clone()
				if gateway.sent {
					r.header.Set(oauth.GatewayHeader, "Bearer planted")
				}
				res := send(t, listening.URL, r)
				listening.Close() // It waits for the handler, whose last act is the record.
				if i == 0 {
					first = res
				}
				challenged := res.header.Values("WWW-Authenticate")
				if res.status != first.status || res.body != first.body ||
					!slices.Equal(challenged, first.header.Values("WWW-Authenticate")) {
					t.Errorf("%s: the answer is %d %s, want %d %s",
						gateway.name, res.status, res.body, first.status, first.body)
				}
				outcome, got := toolRecord(t, logs)
				if outcome != tt.outcome || !maps.Equal(got, gateway.want) {
					t.Errorf("%s: the outcome is %q and the gateway %v, want %q and %v",
						gateway.name, outcome, got, tt.outcome, gateway.want)
				}
			}
		})
	}
}

// TestTheGatewayIsCheckedOnlyForTheCallOfASignedInCaller counts the checks, which can fetch keys.
func TestTheGatewayIsCheckedOnlyForTheCallOfASignedInCaller(t *testing.T) {
	var checks atomic.Int64
	s, _ := planted()
	base := listenWith(t, s, server.HTTPConfig{}, server.Auth{
		Protect: protect,
		Gateway: func(context.Context, []string) oauth.Gateway {
			checks.Add(1)
			return oauth.Gateway{}
		},
	})
	for _, tt := range []struct {
		name   string
		body   string
		method string
		token  string
		status int
		checks int64
	}{
		{name: "a list", body: `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, status: 200},
		{name: "initialize", body: initialize(legacy), status: 200},
		{name: "GET", method: http.MethodGet, status: 405},
		{name: "no token", body: call(legacy), token: "none", status: 401},
		{name: "a call", body: call(legacy), status: 200, checks: 1},
	} {
		header := versioned(legacy, oauth.GatewayHeader, "Bearer planted")
		if tt.token != "" {
			header.Set("Authorization", tt.token)
		}
		res := send(t, base, request{method: tt.method, header: header, body: tt.body})
		if res.status != tt.status || checks.Load() != tt.checks {
			t.Errorf("%s: status %d and %d checks, want %d and %d: %s",
				tt.name, res.status, checks.Load(), tt.status, tt.checks, res.body)
		}
	}
}
