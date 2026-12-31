package oauth

import (
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/golang-jwt/jwt/v5"
)

const (
	testConnectURL = "https://gateway.example.test/mcp/permit"
	// elsewhere is what everybody reads who does not come through a listed app.
	elsewhere = "This server is not used directly. Connect your app to " + testConnectURL +
		" instead.\n"
)

// listing returns the configuration of a server that accepts the tokens of these apps only, at the
// first issuer.
func listing(clients ...string) Config {
	config := testConfig()
	config.Issuers[0].Clients = clients
	config.ConnectURL = testConnectURL
	return config
}

// TestOnlyListedAppsGetIn sends tokens that differ in the app alone. An app that is not on the
// list gets a 403 without a challenge: with a 401 or a request for scopes it would have its user
// sign in again, for another token of the same kind.
func TestOnlyListedAppsGetIn(t *testing.T) {
	named := func(claim string, client any) jwt.MapClaims {
		return jwt.MapClaims{"azp": nil, claim: client}
	}
	beside := func(azp any) jwt.MapClaims {
		return jwt.MapClaims{"azp": azp, "client_id": "app-one"}
	}
	for _, tt := range []struct {
		name   string
		claims jwt.MapClaims
		status int
	}{
		{"a listed app", named("azp", "app-one"), http.StatusAccepted},
		{"another listed app", named("azp", "app-two"), http.StatusAccepted},
		{"a listed app in client_id", named("client_id", "app-one"), http.StatusAccepted},
		{"an app that is not listed", named("azp", "app-three"), http.StatusForbidden},
		{"one in client_id", named("client_id", "app-three"), http.StatusForbidden},
		{
			"one that has a listed app in client_id",
			jwt.MapClaims{"azp": "app-three", "client_id": "app-one"},
			http.StatusForbidden,
		},
		{"another case", named("azp", "App-One"), http.StatusForbidden},
		{"the start of an id", named("azp", "app"), http.StatusForbidden},
		{"more than an id", named("azp", "app-one2"), http.StatusForbidden},
		{"white space around an id", named("azp", " app-one"), http.StatusForbidden},
		{"two ids", named("azp", "app-one,app-two"), http.StatusForbidden},
		{"no app", named("azp", nil), http.StatusUnauthorized},
		{"an empty app", named("azp", ""), http.StatusUnauthorized},
		// Here client_id has a listed app. It counts only when there is no azp.
		{"an app as a list", beside([]string{"app-three"}), http.StatusUnauthorized},
		{"an app as a number", beside(3), http.StatusUnauthorized},
		{"an app as an object", beside(jwt.MapClaims{"id": "app-three"}), http.StatusUnauthorized},
		{"an empty app beside a listed one", beside(""), http.StatusUnauthorized},
		{
			"an app that is not listed, without the scope to read",
			jwt.MapClaims{"azp": "app-three", "scope": "openid"},
			http.StatusForbidden,
		},
		{
			"an app that is not listed, whose token has ended",
			jwt.MapClaims{"azp": "app-three", "exp": 1},
			http.StatusUnauthorized,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				env := newEnvironment(t, listing("app-one", "app-two"))
				token := env.goodToken()
				maps.Copy(token.claims, tt.claims)
				signed := token.sign(t)
				answer, reached := env.call(t, "Bearer "+signed)
				if answer.Code != tt.status ||
					(reached != nil) != (tt.status == http.StatusAccepted) {
					t.Fatalf("the answer is %d %q", answer.Code, answer.Body)
				}
				env.checkSecrecy(t, signed, answer)
				challenge := answer.Header().Values("WWW-Authenticate")
				switch tt.status {
				case http.StatusForbidden:
					if got := answer.Body.String(); len(challenge) > 0 ||
						got != elsewhere+"the app of the access token is not on the list\n" {
						t.Errorf("the challenge is %q and the text %q", challenge, got)
					}
				case http.StatusUnauthorized:
					if got := answer.Body.String(); len(challenge) != 1 ||
						got != elsewhere+"invalid token\n" {
						t.Errorf("the challenge is %q and the text %q", challenge, got)
					}
				}
			})
		})
	}
}

// TestAListedAppIsAskedForScopes has a listed app whose token lacks the scope to read. More scopes
// do help it, and it is at the right address.
func TestAListedAppIsAskedForScopes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		env := newEnvironment(t, listing(leak+"-client"))
		token := env.goodToken()
		token.claims["scope"] = "openid"
		answer, _ := env.call(t, "Bearer "+token.sign(t))
		if got := answer.Header().Get("WWW-Authenticate"); answer.Code != http.StatusForbidden ||
			got != `Bearer error="insufficient_scope", `+challengeParameters ||
			answer.Body.String() != "insufficient scope\n" {
			t.Errorf("the answer is %d %q with the challenge %q", answer.Code, answer.Body, got)
		}
	})
}

// TestAListIsOfOneIssuer has an app at the second issuer with the id of a listed one at the first.
// An issuer hands out its ids without looking at those of another.
func TestAListIsOfOneIssuer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		config := listing("app-one")
		config.Issuers[1].Clients = []string{"app-two"}
		env := newEnvironment(t, config)
		token := env.goodToken()
		token.method, token.key, token.header["kid"] = jwt.SigningMethodES256, env.ec, ecKeyID
		token.claims["iss"] = otherIssuer
		for client, want := range map[string]int{
			"app-one": http.StatusForbidden, "app-two": http.StatusAccepted,
		} {
			token.claims["azp"] = client
			if answer, _ := env.call(t, "Bearer "+token.sign(t)); answer.Code != want {
				t.Errorf("%s: the answer is %d %q", client, answer.Code, answer.Body)
			}
		}
	})
}

// TestNoTokenNamesTheAddress sends no token. The answer still makes a client sign in, and says
// to a person where to go instead.
func TestNoTokenNamesTheAddress(t *testing.T) {
	env := newEnvironment(t, listing("app-one"))
	answer, _ := env.call(t, "")
	if answer.Code != http.StatusUnauthorized ||
		answer.Header().Get("WWW-Authenticate") != "Bearer "+challengeParameters ||
		answer.Body.String() != elsewhere+"no bearer token\n" {
		t.Errorf("the answer is %d %q with the header %v",
			answer.Code, answer.Body, answer.Header())
	}

	answer = httptest.NewRecorder()
	env.server.MetadataHandler().ServeHTTP(answer, httptest.NewRequestWithContext(
		t.Context(), http.MethodGet, env.server.MetadataPath(), nil))
	var metadata map[string]any
	if err := json.Unmarshal(answer.Body.Bytes(), &metadata); err != nil {
		t.Fatal(err)
	}
	if metadata["resource_documentation"] != testConnectURL ||
		metadata["resource"] != testResource {
		t.Errorf("the metadata is %v", metadata)
	}
}

// TestTheLogNamesARefusedApp checks what an alert searches for: one line for a refusal, with the
// app, of which no more is written than fits.
func TestTheLogNamesARefusedApp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		env := newEnvironment(t, listing("app-one"))
		token := env.goodToken()
		for client, want := range map[string]string{
			"app-three":              "app-three",
			strings.Repeat("a", 999): strings.Repeat("a", 256),
		} {
			env.log.Reset()
			token.claims["azp"] = client
			signed := token.sign(t)
			answer, _ := env.call(t, "Bearer "+signed)
			line := `"level":"INFO","msg":"refused an access token",` +
				`"reason":"oauth: the app of the token is not on the list","client":"` + want + `"}`
			if strings.Count(env.log.String(), line) != 1 {
				t.Errorf("the log is %s", env.log)
			}
			env.checkSecrecy(t, signed, answer)
		}
	})
}

// TestTheLogSaysHowManyAppsAreListed looks at what is logged when a server starts, by which
// whoever runs it sees that the list is in use.
func TestTheLogSaysHowManyAppsAreListed(t *testing.T) {
	const line = "only the apps on the list are accepted"
	env := newEnvironment(t, listing("app-one", "app-two"))
	if got := env.log.String(); strings.Count(got, "\n") != 1 ||
		!strings.Contains(got, `"level":"INFO","msg":"`+line+`","issuer":"`+testIssuer+
			`","apps":2}`) {
		t.Errorf("the log is %q", got)
	}
	if got := newEnvironment(t, testConfig()).log.String(); got != "" {
		t.Errorf("without a list the log is %q", got)
	}
}

// TestNewRefusesAList starts the server with a list that would let in everybody or nobody, and
// with one whose refusals could not name an address.
func TestNewRefusesAList(t *testing.T) {
	at := func(address string, config Config) Config {
		config.ConnectURL = address
		return config
	}
	for name, tt := range map[string]struct {
		config Config
		want   string
	}{
		"no app":                    {listing([]string{}...), "Issuers[0].Clients"},
		"an app without an id":      {listing("app-one", ""), "Issuers[0].Clients"},
		"no address":                {at("", listing("app-one")), "ConnectURL"},
		"no URL":                    {at(leak, listing("app-one")), "ConnectURL"},
		"an address without a list": {at(testConnectURL, testConfig()), "ConnectURL"},
	} {
		server, err := New(tt.config, &http.Client{}, slog.New(slog.DiscardHandler))
		if err == nil || server != nil || !strings.Contains(err.Error(), tt.want) ||
			strings.Contains(err.Error(), leak) {
			t.Errorf("%s: New returned %v and the error %v", name, server, err)
		}
	}
}
