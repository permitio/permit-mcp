package oauth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// challengeParameters end every challenge of the server.
const challengeParameters = `resource_metadata=` +
	`"https://mcp.example.test/.well-known/oauth-protected-resource/mcp", scope="permit:read"`

func TestNoToken(t *testing.T) {
	for _, authorization := range []string{
		"", "Bearer", "Bearer ", "Basic dXNlcjpwYXNz", "Bearer two parts", "permit_key_FAKE",
	} {
		env := newEnvironment(t, testConfig())
		answer, reached := env.call(t, authorization)
		if reached != nil {
			t.Fatalf("%q reached the endpoint", authorization)
		}
		if answer.Code != http.StatusUnauthorized || answer.Body.String() != "no bearer token\n" {
			t.Errorf("%q: the answer is %d %q", authorization, answer.Code, answer.Body)
		}
		// RFC 6750 wants no error code where no token was sent.
		want := []string{"Bearer " + challengeParameters}
		if got := answer.Header().Values("WWW-Authenticate"); !slices.Equal(got, want) {
			t.Errorf("%q: the challenge is %q, want %q", authorization, got, want)
		}
	}
}

// TestTwoAuthorizationHeaders sends a good token beside another one. A proxy may have checked
// either of them.
func TestTwoAuthorizationHeaders(t *testing.T) {
	env := newEnvironment(t, testConfig())
	token := env.goodToken().sign(t)
	good := "Bearer " + token
	for _, both := range [][]string{{good, "Bearer x"}, {"Bearer x", good}, {good, good}} {
		env.log.Reset()
		answer, reached := env.call(t, both...)
		if reached != nil {
			t.Fatal("the request reached the endpoint")
		}
		if answer.Code != http.StatusBadRequest ||
			answer.Body.String() != "more than one Authorization header\n" {
			t.Errorf("the answer is %d %q", answer.Code, answer.Body)
		}
		want := []string{`Bearer error="invalid_request"`}
		if got := answer.Header().Values("WWW-Authenticate"); !slices.Equal(got, want) {
			t.Errorf("the challenge is %q, want %q", got, want)
		}
		if !strings.Contains(env.log.String(), `"reason":"`+errTwoHeaders.Error()+`"`) {
			t.Errorf("the log is %s", env.log)
		}
		env.checkSecrecy(t, token, answer)
	}
}

func TestMissingScope(t *testing.T) {
	for _, scope := range []any{
		nil, "", "openid", "permit:reader", "PERMIT:READ",
		[]string{ScopeRead},
		1,
		// Only a space separates two scopes (RFC 6749).
		"x\u00a0" + ScopeRead, "x\t" + ScopeRead,
	} {
		synctest.Test(t, func(t *testing.T) {
			env := newEnvironment(t, testConfig())
			token := env.goodToken()
			token.claims["scope"] = scope
			signed := token.sign(t)
			answer, reached := env.call(t, "Bearer "+signed)
			if reached != nil {
				t.Fatalf("a token with the scope %v reached the endpoint", scope)
			}
			if answer.Code != http.StatusForbidden ||
				answer.Body.String() != "insufficient scope\n" {
				t.Errorf("scope %v: the answer is %d %q", scope, answer.Code, answer.Body)
			}
			want := []string{`Bearer error="insufficient_scope", ` + challengeParameters}
			if got := answer.Header().Values("WWW-Authenticate"); !slices.Equal(got, want) {
				t.Errorf("scope %v: the challenge is %q, want %q", scope, got, want)
			}
			line := `"msg":"refused an access token","reason":"insufficient scope"`
			if !strings.Contains(env.log.String(), line) {
				t.Errorf("scope %v: the log is %s", scope, env.log)
			}
			env.checkSecrecy(t, signed, answer)
		})
	}
}

// TestChallenge wants every scope that the call needs in the one challenge, as a client asks its
// user for what the challenge names, and with them those that the caller has allowed.
func TestChallenge(t *testing.T) {
	const metadata = "https://mcp.example.test/.well-known/oauth-protected-resource/mcp"
	for _, tt := range []struct {
		scope   string
		allowed []string
		scopes  string
	}{
		{ScopeRead, nil, "permit:read"},
		{ScopeDelete, []string{ScopeRead}, "permit:read permit:delete"},
		{
			ScopePolicyWrite,
			[]string{ScopeDelete, ScopeRead, ScopeDataWrite},
			"permit:read permit:data:write permit:policy:write permit:delete",
		},
		// A scope that is not one of this server is not repeated.
		{ScopeDataWrite, []string{ScopeRead, `other"`, "email"}, "permit:read permit:data:write"},
	} {
		answer := httptest.NewRecorder()
		newEnvironment(t, testConfig()).server.Challenge(
			answer, &Caller{Scopes: tt.allowed}, tt.scope)
		want := []string{`Bearer error="insufficient_scope", resource_metadata="` + metadata +
			`", scope="` + tt.scopes + `"`}
		if got := answer.Header().Values("WWW-Authenticate"); !slices.Equal(got, want) {
			t.Errorf("%s: the challenge is %q, want %q", tt.scope, got, want)
		}
		text := "insufficient scope: this needs " + tt.scope + ", which the access token does not" +
			" grant; sign in again and allow it\n"
		if answer.Code != http.StatusForbidden || answer.Body.String() != text {
			t.Errorf("%s: the answer is %d %q", tt.scope, answer.Code, answer.Body)
		}
	}
}

// TestATokenWithoutTheScopeToRead has a good token without the scope that every request needs. The
// challenge also names what the token does grant, as that of a call does, and the log says why the
// request was refused.
func TestATokenWithoutTheScopeToRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		env := newEnvironment(t, testConfig())
		token := env.goodToken()
		token.claims["scope"] = ScopeDelete + " openid " + ScopeDataWrite
		signed := token.sign(t)
		answer, reached := env.call(t, "Bearer "+signed)
		if reached != nil || answer.Code != http.StatusForbidden {
			t.Errorf("the answer is %d %q", answer.Code, answer.Body)
		}
		got := answer.Header().Get("WWW-Authenticate")
		if !strings.HasSuffix(got, `scope="permit:read permit:data:write permit:delete"`) {
			t.Errorf("the challenge is %q", got)
		}
		if !strings.Contains(env.log.String(), `"reason":"`+ErrInsufficientScope.Error()+`"`) {
			t.Errorf("the log is %s", env.log)
		}
		env.checkSecrecy(t, signed, answer)
	})
}

// TestRefusalsDoNotFillTheLog has someone who sends one bad token after the other.
func TestRefusalsDoNotFillTheLog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		env := newEnvironment(t, testConfig())
		// send returns how many lines the log gets from as many refusals.
		send := func(count int, authorization string) int {
			env.log.Reset()
			for range count {
				env.call(t, authorization)
			}
			return strings.Count(env.log.String(), "\n")
		}
		if got := send(100, "Bearer x"); got != 60 {
			t.Errorf("100 malformed tokens filled %d lines, want 60", got)
		}
		token := env.goodToken()
		token.claims["scope"] = "openid"
		if got := send(1, "Bearer "+token.sign(t)); got != 1 {
			t.Errorf("a refusal for another reason filled %d lines, want 1", got)
		}
		time.Sleep(time.Minute)
		if got := send(1, "Bearer x"); got != 1 {
			t.Errorf("a refusal a minute later filled %d lines, want 1", got)
		}
	})
}

// TestProviderDown wants an answer that does not send the client to sign in again: its token may
// well be good.
func TestProviderDown(t *testing.T) {
	env := newEnvironment(t, testConfig())
	env.down = true
	token := env.goodToken().sign(t)
	answer, reached := env.call(t, "Bearer "+token)
	if reached != nil {
		t.Fatal("the request reached the endpoint")
	}
	want := "the access token cannot be checked now, try again later\n"
	if answer.Code != http.StatusServiceUnavailable || answer.Body.String() != want {
		t.Errorf("the answer is %d %q", answer.Code, answer.Body)
	}
	if got := answer.Header().Get("Retry-After"); got != "10" {
		t.Errorf("Retry-After is %q", got)
	}
	if got := answer.Header().Values("WWW-Authenticate"); got != nil {
		t.Errorf("the challenge is %q, want none", got)
	}
	for _, want := range []string{
		`"reason":"` + errKeysUnavailable.Error() + `"`, `"issuer":"` + testIssuer + `"`,
	} {
		if !strings.Contains(env.log.String(), want) {
			t.Errorf("the log has no %s: %s", want, env.log)
		}
	}
	env.checkSecrecy(t, token, answer)
}

// TestAClientThatHangsUpIsNoOutage has one that leaves while it waits for the keys that another
// request fetches. Nothing has failed, so the log must not say that the keys cannot be had. A token
// that is no good is logged all the same.
func TestAClientThatHangsUpIsNoOutage(t *testing.T) {
	env := newEnvironment(t, testConfig())
	env.server.issuers[testIssuer].keys.refreshing <- struct{}{} // What the other request does.
	ctx, hangUp := context.WithCancel(t.Context())
	hangUp()
	for token, lines := range map[string]int{env.goodToken().sign(t): 0, "x": 1} {
		env.log.Reset()
		request := httptest.NewRequestWithContext(ctx, http.MethodPost, testResource, nil)
		request.Header.Set("Authorization", "Bearer "+token)
		env.server.Protect(http.NotFoundHandler()).ServeHTTP(httptest.NewRecorder(), request)
		if strings.Count(env.log.String(), "\n") != lines {
			t.Errorf("the log is %q, want %d lines", env.log, lines)
		}
	}
}

// TestCaller reads the caller that the endpoint gets, as a tool does.
func TestCaller(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		env := newEnvironment(t, testConfig())
		token := env.goodToken()
		expiry := time.Now().Add(time.Minute).Truncate(time.Second)
		token.claims["exp"] = expiry.Unix()
		token.claims["scope"] = "openid permit:read  permit:delete"
		signed := token.sign(t)
		_, reached := env.call(t, "Bearer "+signed)
		if reached == nil {
			t.Fatalf("the token was refused: %s", env.log)
		}
		//nolint:forbidigo // no tool: the test looks at what Protect put into the request
		info := auth.TokenInfoFromContext(reached.Context())
		caller, err := CallerFrom(info)
		if err != nil {
			t.Fatal(err)
		}
		if got := caller.Token.Reveal(); got != signed {
			t.Errorf("the token of the caller is %q", got)
		}
		got := *caller
		got.Token = Caller{}.Token
		want := Caller{
			Issuer: testIssuer, Subject: "leak-user", ClientID: "leak-client",
			Scopes: []string{"openid", ScopeRead, ScopeDelete}, ExpiresAt: expiry,
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("the caller is %+v, want %+v", got, want)
		}
		if !info.Expiration.Equal(expiry) || !slices.Equal(info.Scopes, want.Scopes) {
			t.Errorf("the token info is %+v", info)
		}
		// What the SDK hands to a tool holds the token as a Secret only.
		if got := reached.Header.Values("Authorization"); got != nil {
			t.Errorf("the endpoint got the Authorization header %q", got)
		}
		if text := fmt.Sprintf("%+v", info); strings.Contains(text, signed) {
			t.Errorf("printing the token info shows the token: %s", text)
		}
		if env.log.Len() > 0 {
			t.Errorf("a token that was accepted is in the log: %s", env.log)
		}
	})
}

// TestUserID gives the same subject to two issuers. The SDK ties a session to the UserID, so the
// one must not be able to use the session of the other.
func TestUserID(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		env := newEnvironment(t, testConfig())
		userID := func(change func(*testToken)) string {
			token := env.goodToken()
			change(token)
			_, reached := env.call(t, "Bearer "+token.sign(t))
			if reached == nil {
				t.Fatalf("the token was refused: %s", env.log)
			}
			//nolint:forbidigo // no tool: the test looks at what Protect put into the request
			return auth.TokenInfoFromContext(reached.Context()).UserID
		}
		first := userID(func(*testToken) {})
		if first == "" {
			t.Error("the UserID is empty")
		}
		if again := userID(
			func(token *testToken) { token.claims["azp"] = "client-2" },
		); again != first {
			t.Errorf("the same user has the UserIDs %q and %q", first, again)
		}
		if other := userID(func(token *testToken) { useOtherIssuer(env, token) }); other == first {
			t.Errorf("users of two issuers share the UserID %q", first)
		}
		if other := userID(
			func(token *testToken) { token.claims["sub"] = "user-2" },
		); other == first {
			t.Errorf("two users share the UserID %q", first)
		}
	})
}

// TestUserIDSeparator has two users whose issuer and subject give the same text side by side.
func TestUserIDSeparator(t *testing.T) {
	first := Caller{Issuer: "https://idp.example.test/", Subject: "b/user"}
	second := Caller{Issuer: "https://idp.example.test/b/", Subject: "user"}
	if id := first.tokenInfo().UserID; id == second.tokenInfo().UserID {
		t.Errorf("two users share the UserID %q", id)
	}
}

func TestCallerFromRefuses(t *testing.T) {
	var none *Caller
	for name, info := range map[string]*auth.TokenInfo{
		"no token info":     nil,
		"no caller":         {UserID: "user-1"},
		"another value":     {Extra: map[string]any{callerKey: "user-1"}},
		"a nil caller":      {Extra: map[string]any{callerKey: none}},
		"a caller by value": {Extra: map[string]any{callerKey: Caller{Subject: "user-1"}}},
	} {
		caller, err := CallerFrom(info)
		if !errors.Is(err, ErrNoCaller) || caller != nil {
			t.Errorf("%s: CallerFrom returned %v and the error %v", name, caller, err)
		}
	}
}

func TestRequireScope(t *testing.T) {
	caller := &Caller{Scopes: []string{ScopeRead}}
	if err := caller.RequireScope(ScopeRead); err != nil {
		t.Error(err)
	}
	for _, refused := range []*Caller{caller, nil} {
		err := refused.RequireScope(ScopeDelete)
		if !errors.Is(err, ErrInsufficientScope) || !strings.Contains(err.Error(), ScopeDelete) {
			t.Errorf("the error is %v", err)
		}
	}
}

// TestMetadata reads the metadata at the place where a client looks for it.
func TestMetadata(t *testing.T) {
	const path = "/.well-known/oauth-protected-resource"
	for _, tt := range []struct{ resource, origin, path string }{
		{"https://mcp.example.test/mcp", "https://mcp.example.test", path + "/mcp"},
		{"https://mcp.example.test/a/b", "https://mcp.example.test", path + "/a/b"},
		{"https://mcp.example.test", "https://mcp.example.test", path},
		{"https://mcp.example.test/", "https://mcp.example.test", path},
		{"http://127.0.0.1:8080/mcp", "http://127.0.0.1:8080", path + "/mcp"},
	} {
		t.Run(tt.resource, func(t *testing.T) {
			config := testConfig()
			config.Resource = tt.resource
			env := newEnvironment(t, config)
			if got := env.server.MetadataPath(); got != tt.path {
				t.Errorf("the path is %q, want %q", got, tt.path)
			}
			answer, _ := env.call(t, "")
			link := `resource_metadata="` + tt.origin + tt.path + `"`
			if got := answer.Header().Get("WWW-Authenticate"); !strings.Contains(got, link) {
				t.Errorf("the challenge is %q, want %s in it", got, link)
			}

			mux := http.NewServeMux()
			mux.Handle(env.server.MetadataPath(), env.server.MetadataHandler())
			answer = httptest.NewRecorder()
			mux.ServeHTTP(answer, httptest.NewRequestWithContext(
				t.Context(), http.MethodGet, tt.origin+tt.path, nil))
			var got map[string]any
			if err := json.Unmarshal(answer.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			want := map[string]any{
				"resource":                 tt.resource,
				"authorization_servers":    []any{testIssuer, otherIssuer},
				"scopes_supported":         []any{ScopeRead},
				"bearer_methods_supported": []any{"header"},
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("the metadata is %v, want %v", got, want)
			}
		})
	}
}

// bearer sends every request with a token.
type bearer struct {
	token string
	next  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.next.RoundTrip(r)
}

// TestTool calls a tool of an MCP server through the SDK's own client and HTTP transport.
func TestTool(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		env := newEnvironment(t, testConfig())
		server := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "1"}, nil)
		mcp.AddTool(server, &mcp.Tool{Name: "whoami"}, func(
			_ context.Context, request *mcp.CallToolRequest, _ struct{},
		) (*mcp.CallToolResult, any, error) {
			caller, err := CallerFrom(request.Extra.TokenInfo)
			if err != nil {
				return nil, nil, err
			}
			if header := request.Extra.Header.Get("Authorization"); header != "" {
				return nil, nil, errors.New("the tool got the Authorization header")
			}
			text := &mcp.TextContent{Text: caller.Subject}
			return &mcp.CallToolResult{Content: []mcp.Content{text}}, nil, nil
		})
		mcp.AddTool(server, &mcp.Tool{Name: "delete"}, func(
			_ context.Context, request *mcp.CallToolRequest, _ struct{},
		) (*mcp.CallToolResult, any, error) {
			caller, err := CallerFrom(request.Extra.TokenInfo)
			if err != nil {
				return nil, nil, err
			}
			return nil, nil, caller.RequireScope(ScopeDelete)
		})
		endpoint := httptest.NewTestServer(t, env.server.Protect(
			mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)))

		token := env.goodToken().sign(t)
		client := mcp.NewClient(&mcp.Implementation{Name: "client", Version: "1"}, nil)
		session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{
			Endpoint:   testResource,
			HTTPClient: &http.Client{Transport: bearer{token, endpoint.Client().Transport}},
		}, nil)
		if err != nil {
			t.Fatalf("%v; the log is %s", err, env.log)
		}
		defer func() { _ = session.Close() }()
		for tool, want := range map[string]struct {
			text   string
			failed bool
		}{
			"whoami": {"leak-user", false},
			"delete": {"insufficient scope: this needs permit:delete, which the access token does" +
				" not grant; sign in again and allow it", true},
		} {
			result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: tool})
			if err != nil {
				t.Fatal(err)
			}
			text, ok := result.Content[0].(*mcp.TextContent)
			if !ok || text.Text != want.text || result.IsError != want.failed {
				t.Errorf("%s returned %+v (failed: %v)", tool, result.Content[0], result.IsError)
			}
		}
	})
}
