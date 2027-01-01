package oauth

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// useOtherIssuer makes the token one of the second issuer, signed with its ES256 key.
func useOtherIssuer(env *environment, token *testToken) {
	token.method, token.key = jwt.SigningMethodES256, env.ec
	token.header["kid"] = ecKeyID
	token.claims["iss"] = otherIssuer
	delete(token.claims, "typ") // Only Keycloak writes this claim.
}

// TestAccepts sends good tokens, so that each refusal below is known to come from what it changes.
func TestAccepts(t *testing.T) {
	tests := []struct {
		name   string
		change func(*environment, *testToken)
	}{
		{"a token of Keycloak", func(*environment, *testToken) {}},
		{"the other issuer", useOtherIssuer},
		{"a list with one audience", func(_ *environment, token *testToken) {
			token.claims["aud"] = []string{testResource}
		}},
		{"other audiences too", func(_ *environment, token *testToken) {
			token.claims["aud"] = []string{"exchanger", testResource, testIssuer + "/userinfo"}
		}},
		{"the access token type of RFC 9068", func(_ *environment, token *testToken) {
			token.header["typ"] = "at+jwt"
			token.claims["client_id"] = token.claims["azp"]
			delete(token.claims, "azp")
		}},
		{"the same type as a full media type", func(_ *environment, token *testToken) {
			token.header["typ"] = "application/AT+JWT"
		}},
		{"valid soon, within the clock skew", func(_ *environment, token *testToken) {
			token.claims["nbf"] = time.Now().Add(clockSkew - 10*time.Second).Unix()
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				env := newEnvironment(t, testConfig())
				token := env.goodToken()
				tt.change(env, token)
				answer, reached := env.call(t, "Bearer "+token.sign(t))
				if answer.Code != http.StatusAccepted || reached == nil {
					t.Errorf("the answer is %d %s; the log is %s",
						answer.Code, answer.Body, env.log)
				}
			})
		})
	}
}

// TestATokenHasOneText changes the bits of the last character that are no part of the signature.
// What is kept for a token, such as that its exchange was refused, is found by its text.
func TestATokenHasOneText(t *testing.T) {
	const base64URL = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	env := newEnvironment(t, testConfig())
	signed := env.goodToken().sign(t)
	end := len(signed) - 1
	other := signed[:end] + string(base64URL[strings.IndexByte(base64URL, signed[end])+1])
	answer, reached := env.call(t, "Bearer "+other)
	if answer.Code != http.StatusUnauthorized || reached != nil {
		t.Errorf("another text of a good token is answered with %d", answer.Code)
	}
}

// TestRefuses changes one thing of a good token at a time. The client learns only that the token
// is invalid. The log says why, without a part of the token.
func TestRefuses(t *testing.T) {
	claim := func(name string, value any) func(*environment, *testToken) {
		return func(_ *environment, token *testToken) { token.claims[name] = value }
	}
	header := func(name string, value any) func(*environment, *testToken) {
		return func(_ *environment, token *testToken) { token.header[name] = value }
	}
	without := func(name string) func(*environment, *testToken) {
		return func(_ *environment, token *testToken) { delete(token.claims, name) }
	}
	tests := []struct {
		name   string
		change func(*environment, *testToken)
		reason error
	}{
		{"expired long ago", func(_ *environment, token *testToken) {
			token.claims["exp"] = time.Now().Add(-time.Hour).Unix()
		}, jwt.ErrTokenExpired},
		{"expired a moment ago", func(_ *environment, token *testToken) {
			token.claims["exp"] = time.Now().Add(-time.Second).Unix()
		}, jwt.ErrTokenExpired},
		{"no expiry", without("exp"), errNoExpiry},
		{"an expiry that is a text", claim("exp", leak), errMalformedToken},
		{"not yet valid", func(_ *environment, token *testToken) {
			token.claims["nbf"] = time.Now().Add(clockSkew + 10*time.Second).Unix()
		}, jwt.ErrTokenNotValidYet},

		{"valid after the end of time", claim("nbf", 1e19), jwt.ErrTokenNotValidYet},
		{"valid after a larger number", claim("nbf", 1e300), jwt.ErrTokenNotValidYet},

		{"signed with another key", func(_ *environment, token *testToken) {
			forged, err := rsa.GenerateKey(rand.Reader, 2048)
			if err != nil {
				t.Fatal(err)
			}
			token.key = forged
		}, jwt.ErrTokenSignatureInvalid},
		{"not signed", func(_ *environment, token *testToken) {
			token.method, token.key = jwt.SigningMethodNone, jwt.UnsafeAllowNoneSignatureType
		}, errAlgorithm},
		{"HS256 keyed with the public key", func(env *environment, token *testToken) {
			der, err := x509.MarshalPKIXPublicKey(env.rsa.Public())
			if err != nil {
				t.Fatal(err)
			}
			token.method = jwt.SigningMethodHS256
			token.key = pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
		}, errAlgorithm},
		{"another algorithm of the same key", func(_ *environment, token *testToken) {
			token.method = jwt.SigningMethodPS256
		}, errAlgorithm},
		{"the algorithm of the other issuer", func(env *environment, token *testToken) {
			token.method, token.key = jwt.SigningMethodES256, env.ec
			token.header["kid"] = ecKeyID
		}, errAlgorithm},
		{
			"the other issuer with the algorithm of this one",
			func(_ *environment, token *testToken) { token.claims["iss"] = otherIssuer },
			errAlgorithm,
		},

		{"no key id", func(_ *environment, token *testToken) {
			delete(token.header, "kid")
		}, errUnknownKey},
		{"a key id that is a number", header("kid", 1), errUnknownKey},
		{"an unknown key id", header("kid", leak), errUnknownKey},
		{"the id of a key of another type", header("kid", ecKeyID), errUnknownKey},

		{"an unknown issuer", claim("iss", "https://"+leak+".test"), errIssuer},
		{"an issuer without its slash", func(env *environment, token *testToken) {
			useOtherIssuer(env, token)
			token.claims["iss"] = strings.TrimSuffix(otherIssuer, "/")
		}, errIssuer},
		{"an issuer with a slash too many", claim("iss", testIssuer+"/"), errIssuer},
		{"an issuer that is a list", claim("iss", []string{testIssuer}), errIssuer},
		{"no issuer", without("iss"), errIssuer},

		{"another audience", claim("aud", "https://"+leak+".test"), errAudience},
		{"no audience", without("aud"), errAudience},
		{"an empty list of audiences", claim("aud", []string{}), errAudience},
		{
			"an audience that is an object", claim("aud", map[string]any{testResource: leak}),
			errAudience,
		},
		{"an audience with a trailing slash", claim("aud", testResource+"/"), errAudience},
		{"an audience in upper case", claim("aud", strings.ToUpper(testResource)), errAudience},
		{"the origin of the resource", claim("aud", "https://mcp.example.test"), errAudience},
		{"the Permit API", claim("aud", testPermitAudience), errAudience},
		{
			"the Permit API too", claim("aud", []string{testResource, testPermitAudience}),
			errPermitAudience,
		},

		{"no subject", without("sub"), errSubject},
		{"an empty subject", claim("sub", ""), errSubject},
		{"a subject that is a number", claim("sub", 7), errSubject},
		{"no client", without("azp"), errClient},
		{"a client that is no text, beside another", func(_ *environment, token *testToken) {
			token.claims["azp"], token.claims["client_id"] = []string{leak}, "client"
		}, errClient},

		{"bound to a key", claim("cnf", map[string]any{"jkt": leak}), errBoundToken},
		{"bound to nothing", claim("cnf", nil), errBoundToken},

		{"an ID token of Keycloak", claim("typ", "ID"), errNotAccessToken},
		// Auth0 marks its ID tokens in no way, but they name no client. The audience is right only
		// for a client whose id is the MCP URL.
		{"an ID token of Auth0", func(_ *environment, token *testToken) {
			for _, name := range []string{"typ", "azp", "scope"} {
				delete(token.claims, name)
			}
			token.claims["nonce"] = leak
		}, errClient},
		{"a refresh token of Keycloak", claim("typ", "Refresh"), errNotAccessToken},
		{"a logout token of Keycloak", claim("typ", "Logout"), errNotAccessToken},
		{"a type that is null", claim("typ", nil), errNotAccessToken},
		{"the header of a logout token", header("typ", "logout+jwt"), errNotAccessToken},
		{"the header of a DPoP proof", header("typ", "dpop+jwt"), errNotAccessToken},
		{"no type in the header", header("typ", nil), errNotAccessToken},
		{
			"a header that has to be understood", header("crit", []string{"exp"}),
			errCriticalHeader,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				env := newEnvironment(t, testConfig())
				token := env.goodToken()
				tt.change(env, token)
				env.checkRefused(t, token.sign(t), tt.reason)
			})
		})
	}
}

// checkRefused sends token, and wants the one answer that every bad token gets.
func (e *environment) checkRefused(t *testing.T, token string, reason error) {
	t.Helper()
	answer, reached := e.call(t, "Bearer "+token)
	if reached != nil {
		t.Fatal("the request reached the endpoint")
	}
	if answer.Code != http.StatusUnauthorized || answer.Body.String() != "invalid token\n" {
		t.Errorf("the answer is %d %q", answer.Code, answer.Body)
	}
	want := `Bearer error="invalid_token", ` + challengeParameters
	if got := answer.Header().Values("WWW-Authenticate"); !slices.Equal(got, []string{want}) {
		t.Errorf("the challenge is %q, want %q", got, want)
	}
	if !strings.Contains(e.log.String(), `"reason":"`+reason.Error()) {
		t.Errorf("the log does not say %q: %s", reason, e.log)
	}
	e.checkSecrecy(t, token, answer)
}

// TestRefusesOtherText sends what no provider signed.
func TestRefusesOtherText(t *testing.T) {
	part := func(token string, number int) string { return strings.Split(token, ".")[number] }
	for _, tt := range []struct {
		name string
		// text makes the text out of a good token and one for administrators.
		text   func(good, admin string) string
		reason error
	}{
		{"an API key", func(string, string) string {
			return "permit_key_FAKE" + strings.Repeat("a", 40)
		}, errMalformedToken},
		{"another text", func(string, string) string { return "undefined" }, errMalformedToken},
		{"claims of another token", func(good, admin string) string {
			return part(good, 0) + "." + part(admin, 1) + "." + part(good, 2)
		}, jwt.ErrTokenSignatureInvalid},
		{"no signature", func(good, _ string) string {
			return part(good, 0) + "." + part(good, 1) + "."
		}, jwt.ErrTokenSignatureInvalid},
		{"a longer token than is read", func(good, _ string) string {
			return good + strings.Repeat("A", maxTokenBytes)
		}, errMalformedToken},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				env := newEnvironment(t, testConfig())
				admin := env.goodToken()
				admin.claims["scope"] = ScopeAdmin
				env.checkRefused(t, tt.text(env.goodToken().sign(t), admin.sign(t)), tt.reason)
			})
		})
	}
}

// TestTokenNamesNoURL checks that the server asks only the configured address for keys, whatever
// addresses a token brings along.
func TestTokenNamesNoURL(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		env := newEnvironment(t, testConfig())
		token := env.goodToken()
		token.header["kid"] = leak
		token.header["jku"] = "https://" + leak + ".test/keys"
		token.header["x5u"] = "https://" + leak + ".test/certificate"
		token.header["jwk"] = rsaJWK(leak)
		env.checkRefused(t, token.sign(t), errUnknownKey)

		token = env.goodToken()
		token.claims["iss"] = "https://" + leak + ".test"
		env.checkRefused(t, token.sign(t), errIssuer)

		want := []string{"keycloak.internal.test/realms/main/certs"}
		if !slices.Equal(env.requests, want) {
			t.Errorf("the server asked for %q, want %q", env.requests, want)
		}
	})
}

// TestAlgorithmList changes the list of an issuer. The same token passes only while its algorithm
// is on it.
func TestAlgorithmList(t *testing.T) {
	for _, tt := range []struct {
		method  jwt.SigningMethod
		list    []string
		accepts bool
	}{
		{jwt.SigningMethodRS256, []string{"RS256"}, true},
		{jwt.SigningMethodRS256, []string{"PS256"}, false},
		{jwt.SigningMethodRS256, []string{"RS512", "PS256"}, false},
		{jwt.SigningMethodPS256, []string{"RS256", "PS256"}, true},
		{jwt.SigningMethodPS256, []string{"RS256"}, false},
	} {
		t.Run(tt.method.Alg()+" and "+strings.Join(tt.list, " "), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				config := testConfig()
				config.Issuers[0].Algorithms = tt.list
				env := newEnvironment(t, config)
				token := env.goodToken()
				token.method = tt.method
				if tt.accepts {
					if answer, reached := env.call(t, "Bearer "+token.sign(t)); reached == nil {
						t.Errorf("the answer is %d; the log is %s", answer.Code, env.log)
					}
					return
				}
				env.checkRefused(t, token.sign(t), errAlgorithm)
			})
		})
	}
}
