package oauth

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	gatewayKeysURL = "https://gateway.example.test/keys"
	gatewayKeyID   = "gateway-1"
)

func edKey(t testing.TB) ed25519.PrivateKey {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return private
}

// edJWK is the public half of key, as a gateway publishes it.
func edJWK(kid string, key ed25519.PrivateKey) jwk {
	return jwk{
		"kty": "OKP", "crv": "Ed25519", "x": b64(key[ed25519.SeedSize:]), "kid": kid,
		"alg": "EdDSA", "use": "sig",
	}
}

// gateway is a verifier with the gateway whose tokens it checks.
type gateway struct {
	verifier  *GatewayVerifier
	log       *logs
	published *keyServer
	key       ed25519.PrivateKey
}

// newGateway returns one whose keys can be fetched. A test that fetches them runs in a bubble: a
// slow computer would use up the two seconds that the verifier has for it.
func newGateway(t *testing.T, resource string) *gateway {
	t.Helper()
	g := &gateway{log: &logs{}, key: edKey(t)}
	g.published = &keyServer{body: keySetJSON(t, edJWK(gatewayKeyID, g.key))}
	client := httptest.NewTestServer(t, g.published).Client()
	logger := slog.New(slog.NewJSONHandler(g.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	var err error
	if g.verifier, err = NewGatewayVerifier(gatewayKeysURL, resource, client, logger); err != nil {
		t.Fatal(err)
	}
	return g
}

// goodToken returns a token as the gateway makes it for testResource.
func (g *gateway) goodToken() *testToken {
	now := time.Now()
	return &testToken{
		method: jwt.SigningMethodEdDSA,
		key:    g.key,
		header: map[string]any{"kid": gatewayKeyID},
		claims: jwt.MapClaims{
			"iss":    "agent-security-gateway",
			"sub":    leak + "-person",
			"aud":    testResource,
			"exp":    now.Add(5 * time.Minute).Unix(),
			"nbf":    now.Add(-30 * time.Second).Unix(),
			"iat":    now.Add(-30 * time.Second).Unix(),
			"jti":    leak + "-id",
			"tenant": leak + "-host",
		},
	}
}

var goodGateway = Gateway{
	State: GatewayValid, Host: leak + "-host", Person: leak + "-person", TokenID: leak + "-id",
}

// check verifies the values of the header. Whatever comes out, the log holds nothing of them.
func (g *gateway) check(t *testing.T, want Gateway, values ...string) {
	t.Helper()
	if got := g.verifier.Verify(t.Context(), values); got != want {
		t.Errorf("the gateway is %+v, want %+v; the log is %s", got, want, g.log)
	}
	text := g.log.String()
	for _, value := range values {
		for part := range strings.FieldsFuncSeq(value, func(r rune) bool { return r == '.' }) {
			if part = strings.TrimPrefix(part, "Bearer "); len(part) > 3 &&
				strings.Contains(text, part) {
				t.Errorf("the log holds a part of the token: %s", text)
			}
		}
	}
	if strings.Contains(strings.ToLower(text), leak) {
		t.Errorf("the log holds a value of the token: %s", text)
	}
}

// checkInvalid wants values to be refused, and the log to say why in one line and no more.
func (g *gateway) checkInvalid(t *testing.T, reason error, values ...string) {
	t.Helper()
	g.check(t, Gateway{State: GatewayInvalid}, values...)
	text := g.log.String()
	if !strings.Contains(text, `"reason":"`+reason.Error()) ||
		strings.Count(text, "\n") != 1 || !strings.Contains(text, `"level":"INFO"`) {
		t.Errorf("the log does not only say %q: %s", reason, text)
	}
}

func TestGatewayValid(t *testing.T) {
	tests := []struct {
		name, scheme string
		change       func(claims jwt.MapClaims)
	}{
		{"as the gateway sends it", "Bearer ", func(jwt.MapClaims) {}},
		{"a scheme in lower case", "bearer ", func(jwt.MapClaims) {}},
		{"a scheme in upper case and two spaces", "BEARER  ", func(jwt.MapClaims) {}},
		{"a list of audiences", "Bearer ", func(claims jwt.MapClaims) {
			claims["aud"] = []string{"https://other.example.test", testResource}
		}},
		{"expired within the clock skew", "Bearer ", func(claims jwt.MapClaims) {
			claims["exp"] = time.Now().Add(-clockSkew + 10*time.Second).Unix()
		}},
		{"valid soon, within the clock skew", "Bearer ", func(claims jwt.MapClaims) {
			claims["nbf"] = time.Now().Add(clockSkew - 10*time.Second).Unix()
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := newGateway(t, testResource)
				token := g.goodToken()
				tt.change(token.claims)
				value := tt.scheme + token.sign(t)
				g.check(t, goodGateway, value)
				// The gateway sends the same token with many requests.
				g.check(t, goodGateway, value)
				if got := g.published.requests(); got != 1 || g.log.String() != "" {
					t.Errorf("there were %d requests for keys, and the log is %s", got, g.log)
				}
			})
		})
	}
}

func TestGatewayWithoutToken(t *testing.T) {
	g := newGateway(t, testResource)
	g.check(t, Gateway{})
	if got := g.published.requests(); got != 0 || g.log.String() != "" {
		t.Errorf("there were %d requests for keys, and the log is %s", got, g.log)
	}
}

// TestGatewayRefuses changes one thing of a good token at a time.
func TestGatewayRefuses(t *testing.T) {
	claim := func(name string, value any) func(*gateway, *testToken) {
		return func(_ *gateway, token *testToken) { token.claims[name] = value }
	}
	header := func(name string, value any) func(*gateway, *testToken) {
		return func(_ *gateway, token *testToken) { token.header[name] = value }
	}
	without := func(name string) func(*gateway, *testToken) {
		return func(_ *gateway, token *testToken) { delete(token.claims, name) }
	}
	tests := []struct {
		name     string
		change   func(*gateway, *testToken)
		reason   error
		requests int // How often the keys are fetched for it.
	}{
		{"not signed", func(_ *gateway, token *testToken) {
			token.method, token.key = jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType
		}, errAlgorithm, 0},
		{"signed with RS256", func(_ *gateway, token *testToken) {
			token.method, token.key = jwt.SigningMethodRS256, rsaPrivateKey()
		}, errAlgorithm, 0},
		{"HS256 keyed with the public key", func(g *gateway, token *testToken) {
			token.method = jwt.SigningMethodHS256
			token.key = []byte(g.key[ed25519.SeedSize:])
		}, errAlgorithm, 0},
		{"another issuer", claim("iss", "https://"+leak+".test"), errIssuer, 0},
		{"an issuer in upper case", claim("iss", "Agent-Security-Gateway"), errIssuer, 0},
		{"an issuer in a list", claim("iss", []string{gatewayIssuer}), errIssuer, 0},
		{"no issuer", without("iss"), errIssuer, 0},

		{"signed with another key", func(_ *gateway, token *testToken) {
			token.key = edKey(t)
		}, jwt.ErrTokenSignatureInvalid, 1},
		{"an unknown key id", header("kid", leak), errUnknownKey, 1},
		{"no key id", header("kid", nil), errUnknownKey, 1},
		{"expired", func(_ *gateway, token *testToken) {
			token.claims["exp"] = time.Now().Add(-clockSkew - 10*time.Second).Unix()
		}, jwt.ErrTokenExpired, 1},
		{"no expiry", without("exp"), errNoExpiry, 1},
		{"not yet valid", func(_ *gateway, token *testToken) {
			token.claims["nbf"] = time.Now().Add(clockSkew + 10*time.Second).Unix()
		}, jwt.ErrTokenNotValidYet, 1},
		{"valid after the end of time", claim("nbf", 1e19), jwt.ErrTokenNotValidYet, 1},
		{"a critical header", header("crit", []string{"exp"}), errCriticalHeader, 1},
		{"for something else", claim("type", leak), errGatewayType, 1},
		{"a type that is null", claim("type", nil), errGatewayType, 1},
		{"another audience", claim("aud", "https://"+leak+".test"), errAudience, 1},
		{"an audience with a slash", claim("aud", testResource+"/"), errAudience, 1},
		{"no audience", without("aud"), errAudience, 1},
		{"no person", without("sub"), errGatewayClaims, 1},
		{"no host", without("tenant"), errGatewayClaims, 1},
		{"no token id", without("jti"), errGatewayClaims, 1},
		{"an empty person", claim("sub", ""), errGatewayClaims, 1},
		{"an empty host", claim("tenant", ""), errGatewayClaims, 1},
		{"an empty token id", claim("jti", ""), errGatewayClaims, 1},
		{"a host that is a list", claim("tenant", []string{leak}), errGatewayClaims, 1},
		{"a token id that is a number", claim("jti", 7), errGatewayClaims, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := newGateway(t, testResource)
				token := g.goodToken()
				tt.change(g, token)
				g.checkInvalid(t, tt.reason, "Bearer "+token.sign(t))
				if got := g.published.requests(); got != tt.requests {
					t.Errorf("there were %d requests for keys, want %d", got, tt.requests)
				}
			})
		})
	}
}

// TestGatewayRefusesOtherText sends headers that hold no single token.
func TestGatewayRefusesOtherText(t *testing.T) {
	good := newGateway(t, testResource).goodToken().sign(t)
	tests := []struct {
		name   string
		values []string
		reason error
	}{
		{"two values", []string{"Bearer " + good, "Bearer " + good}, errGatewayHeader},
		{"an empty value", []string{""}, errGatewayHeader},
		{"no scheme", []string{good}, errGatewayHeader},
		{"another scheme", []string{"Basic " + good}, errGatewayHeader},
		{"a scheme alone", []string{"Bearer"}, errGatewayHeader},
		{
			"two tokens in one value",
			[]string{"Bearer " + good + ", Bearer " + good},
			errMalformedToken,
		},
		{"no JWT", []string{"Bearer undefined"}, errMalformedToken},
		{"no base64 as the signature", []string{"Bearer " + good + "!"}, errMalformedToken},
		{
			"longer than is read",
			[]string{"Bearer " + good + strings.Repeat("A", maxTokenBytes)},
			errMalformedToken,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newGateway(t, testResource)
			g.checkInvalid(t, tt.reason, tt.values...)
			if got := g.published.requests(); got != 0 {
				t.Errorf("there were %d requests for keys", got)
			}
		})
	}
}

// TestGatewayAudience has the URL of the MCP endpoint, as the settings accept it, and the audience
// that the gateway makes from it.
func TestGatewayAudience(t *testing.T) {
	for resource, audience := range map[string]string{
		"https://mcp.example.com:8080/v1//": "https://mcp.example.com:8080/v1",
		"http://h:443/mcp":                  "http://h:443/mcp",
		"https://h/":                        "https://h",
		"https://h/MCP/":                    "https://h/MCP",
		"https://[::1]/mcp":                 "https://[::1]/mcp",
	} {
		synctest.Test(t, func(t *testing.T) {
			g := newGateway(t, resource)
			token := g.goodToken()
			token.claims["aud"] = audience
			g.check(t, goodGateway, "Bearer "+token.sign(t))
			token.claims["aud"] = audience + "/"
			g.checkInvalid(t, errAudience, "Bearer "+token.sign(t))
		})
	}
}

func TestGatewayKeysChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newGateway(t, testResource)
		g.check(t, goodGateway, "Bearer "+g.goodToken().sign(t))

		g.key = edKey(t)
		g.published.set(func() { g.published.body = keySetJSON(t, edJWK("new", g.key)) })
		token := g.goodToken()
		token.header["kid"] = "new"
		time.Sleep(refreshEvery - time.Nanosecond)
		g.checkInvalid(t, errUnknownKey, "Bearer "+token.sign(t))
		if got := g.published.requests(); got != 1 {
			t.Errorf("within the limit there were %d requests for keys, want 1", got)
		}
		time.Sleep(time.Nanosecond)
		g.check(t, goodGateway, "Bearer "+token.sign(t))
		if got := g.published.requests(); got != 2 {
			t.Errorf("after the limit there were %d requests for keys, want 2", got)
		}
	})
}

func TestGatewayKeysUnavailable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newGateway(t, testResource)
		g.published.set(func() { g.published.status = http.StatusInternalServerError })
		value := "Bearer " + g.goodToken().sign(t)
		g.check(t, Gateway{State: GatewayUnchecked}, value)
		g.check(t, Gateway{State: GatewayUnchecked}, value)
		if g.published.requests() != 1 || strings.Count(g.log.String(), "\n") != 1 ||
			g.log.warnings() != 1 {
			t.Errorf("there were %d requests, and the log is %s", g.published.requests(), g.log)
		}

		// The gateway is back.
		g.published.set(func() { g.published.status = 0 })
		time.Sleep(refreshEvery)
		g.check(t, goodGateway, value)
	})
}

// TestGatewayKeysHang bounds how long a call waits. Only the one that fetches the keys does: each
// call that waits takes one of the few that its caller can have at once.
func TestGatewayKeysHang(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newGateway(t, testResource)
		g.published.set(func() { g.published.hang = true })
		value := "Bearer " + g.goodToken().sign(t)
		check := func(want time.Duration) {
			start := time.Now()
			g.check(t, Gateway{State: GatewayUnchecked}, value)
			if got := time.Since(start); got != want {
				t.Errorf("a call took %v, want %v", got, want)
			}
		}
		var first sync.WaitGroup
		first.Go(func() { check(2 * time.Second) })
		synctest.Wait()
		check(0)
		first.Wait()
		check(0)
		if got := g.published.requests(); got != 1 {
			t.Errorf("there were %d requests for keys, want 1", got)
		}
	})
}

// TestGatewayKeysHangForAnotherToken has a caller make up a key ID, for which the keys are fetched
// again. Good tokens stay valid in the meantime, and wait for nothing.
func TestGatewayKeysHangForAnotherToken(t *testing.T) {
	for name, age := range map[string]time.Duration{
		"fresh keys": refreshEvery, "keys that are only usable": keysFreshFor + time.Second,
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				g := newGateway(t, testResource)
				g.check(t, goodGateway, "Bearer "+g.goodToken().sign(t))
				time.Sleep(age)
				g.published.set(func() { g.published.hang = true })
				madeUp, good := g.goodToken(), "Bearer "+g.goodToken().sign(t)
				madeUp.header["kid"] = "made-up"
				value := "Bearer " + madeUp.sign(t)
				var other sync.WaitGroup
				other.Go(func() { g.check(t, Gateway{State: GatewayUnchecked}, value) })
				synctest.Wait()
				start := time.Now()
				g.check(t, goodGateway, good)
				if waited := time.Since(start); waited != 0 {
					t.Errorf("a good token waited %v for the keys of another", waited)
				}
				other.Wait()
				if got := g.published.requests(); got != 2 {
					t.Errorf("there were %d requests for keys, want 2", got)
				}
			})
		})
	}
}

// TestGatewayTokenIsNoAccessToken sends the token of a gateway in place of the one of the person.
func TestGatewayTokenIsNoAccessToken(t *testing.T) {
	env := newEnvironment(t, testConfig())
	env.checkRefused(t, newGateway(t, testResource).goodToken().sign(t), errIssuer)
}

// TestIssuerSignsWithoutEdDSA has an issuer that publishes an Ed25519 key too. EdDSA is for the
// tokens of a gateway alone.
func TestIssuerSignsWithoutEdDSA(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		key := edKey(t)
		published := &keyServer{body: keySetJSON(t, rsaJWK(rsaKeyID), edJWK("ed-1", key))}
		env := &environment{log: &bytes.Buffer{}, rsa: rsaPrivateKey()}
		var err error
		env.server, err = New(testConfig(), httptest.NewTestServer(t, published).Client(),
			slog.New(slog.NewJSONHandler(env.log, nil)))
		if err != nil {
			t.Fatal(err)
		}
		answer, reached := env.call(t, "Bearer "+env.goodToken().sign(t))
		if reached == nil {
			t.Fatalf("the answer to a good token is %d; the log is %s", answer.Code, env.log)
		}

		token := env.goodToken()
		token.method, token.key, token.header["kid"] = jwt.SigningMethodEdDSA, key, "ed-1"
		env.checkRefused(t, token.sign(t), errAlgorithm)
		refuse(t, env.server.issuers[testIssuer].keys, "ed-1", "EdDSA", errUnknownKey)
	})
}

func TestNewGatewayVerifierRefuses(t *testing.T) {
	client, logger := &http.Client{}, slog.New(slog.DiscardHandler)
	for _, tt := range []struct {
		name, keys, resource string
		client               *http.Client
		logger               *slog.Logger
		want                 string
	}{
		{"no URL of the keys", "", testResource, client, logger, "GatewayJWKSURL"},
		{"a password", "https://u:leak@gw.test/", testResource, client, logger, "GatewayJWKSURL"},
		{"another scheme", "file:///leak", testResource, client, logger, "GatewayJWKSURL"},
		{"no resource", gatewayKeysURL, "", client, logger, "Resource"},
		{"a query", gatewayKeysURL, "https://mcp.test/?leak", client, logger, "Resource"},
		{"no client", gatewayKeysURL, testResource, nil, logger, "HTTP client"},
		{"no logger", gatewayKeysURL, testResource, client, nil, "logger"},
	} {
		verifier, err := NewGatewayVerifier(tt.keys, tt.resource, tt.client, tt.logger)
		if err == nil || verifier != nil {
			t.Errorf("%s: the verifier is %v and the error %v", tt.name, verifier, err)
			continue
		}
		if !strings.Contains(err.Error(), tt.want) || strings.Contains(err.Error(), leak) {
			t.Errorf("%s: the error is %v", tt.name, err)
		}
	}
}
