package oauth

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// The tests accept tokens for testResource of two issuers. The first signs with RS256. The second
// may sign with ES256 only, but publishes an RSA key too.
const (
	testResource       = "https://mcp.example.test/mcp"
	testIssuer         = "https://one.example.test/realms/main"
	otherIssuer        = "https://two.example.test/"
	testPermitAudience = "https://permit-api.example.test"
	rsaKeyID           = "rsa-1"
	ecKeyID            = "ec-1"

	// leak is part of every value of a token that the server does not know from its configuration.
	// It must show up neither in an answer nor in the log.
	leak = "leak"
)

// environment is a resource server with the two providers whose tokens it accepts.
type environment struct {
	server *ResourceServer
	log    *bytes.Buffer
	rsa    *rsa.PrivateKey
	ec     *ecdsa.PrivateKey
	// down makes the providers answer 500.
	down bool
	// requests are the URLs that the server asked for.
	requests []string
}

func testConfig() Config {
	return Config{
		Resource: testResource,
		Issuers: []Issuer{
			{
				URL:            testIssuer,
				JWKSURL:        "http://keycloak.internal.test/realms/main/certs",
				Algorithms:     []string{"RS256"},
				PermitAudience: testPermitAudience,
			},
			{
				URL:            otherIssuer,
				JWKSURL:        "https://two.example.test/.well-known/jwks.json",
				Algorithms:     []string{"ES256"},
				PermitAudience: testPermitAudience,
			},
		},
	}
}

func newEnvironment(t testing.TB, config Config) *environment {
	t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	env := &environment{log: &bytes.Buffer{}, rsa: rsaPrivateKey(), ec: private}
	keys := keySetJSON(t, rsaJWK(rsaKeyID), ecJWK(t, ecKeyID, &private.PublicKey))
	var mu sync.Mutex
	providers := httptest.NewTestServer(t, http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			defer mu.Unlock()
			env.requests = append(env.requests, r.Host+r.URL.Path)
			if env.down {
				http.Error(w, "down", http.StatusInternalServerError)
				return
			}
			_, _ = w.Write(keys)
		}))
	logger := slog.New(slog.NewJSONHandler(env.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	env.server, err = New(config, providers.Client(), logger)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

// testToken is a token before it is signed. A test changes one thing of a good one.
type testToken struct {
	method jwt.SigningMethod
	key    any
	header map[string]any
	claims jwt.MapClaims
}

// goodToken returns a token as Keycloak issues it, which the server accepts.
func (e *environment) goodToken() *testToken {
	return &testToken{
		method: jwt.SigningMethodRS256,
		key:    e.rsa,
		header: map[string]any{"kid": rsaKeyID},
		claims: jwt.MapClaims{
			"iss":   testIssuer,
			"aud":   testResource,
			"sub":   leak + "-user",
			"azp":   leak + "-client",
			"typ":   "Bearer",
			"scope": "openid " + ScopeRead,
			"exp":   time.Now().Add(5 * time.Minute).Unix(),
			"jti":   leak + "-id",
		},
	}
}

func (tt *testToken) sign(t testing.TB) string {
	t.Helper()
	token := jwt.NewWithClaims(tt.method, tt.claims)
	maps.Copy(token.Header, tt.header)
	signed, err := token.SignedString(tt.key)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

// call sends a request with the Authorization header to the protected endpoint. It returns the
// answer, and the request that reached the endpoint, if one did.
func (e *environment) call(
	t testing.TB, authorization ...string,
) (*httptest.ResponseRecorder, *http.Request) {
	t.Helper()
	var reached *http.Request
	endpoint := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = r
		w.WriteHeader(http.StatusAccepted)
	})
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, testResource, nil)
	for _, value := range authorization {
		if value != "" {
			request.Header.Add("Authorization", value)
		}
	}
	answer, headers := httptest.NewRecorder(), len(request.Header)
	e.server.Protect(endpoint).ServeHTTP(answer, request)
	if len(request.Header) != headers {
		t.Error("Protect changed the headers of its request")
	}
	return answer, reached
}

// checkSecrecy fails when the answer or the log holds a part of the token.
func (e *environment) checkSecrecy(
	t testing.TB, token string, answer *httptest.ResponseRecorder,
) {
	t.Helper()
	for name, text := range map[string]string{
		"body": answer.Body.String(), "challenge": answer.Header().Get("WWW-Authenticate"),
		"log": e.log.String(),
	} {
		for part := range strings.SplitSeq(token, ".") {
			if len(part) > 3 && strings.Contains(text, part) {
				t.Errorf("the %s holds a part of the token: %s", name, text)
			}
		}
		if strings.Contains(strings.ToLower(text), leak) {
			t.Errorf("the %s holds a value of the token: %s", name, text)
		}
	}
}
