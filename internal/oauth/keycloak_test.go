package oauth_test

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/permitio/permit-mcp/v2/internal/config"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// The settings of an on-prem Keycloak, which the server reaches by another host name than users
// do, and the member who signed in there.
const (
	keycloakMCPURL = "https://mcp.example.com/mcp"
	keycloakIssuer = "https://keycloak.example.com/realms/permit"
	keycloakInside = "https://keycloak.internal.example.com/realms/permit"
	keycloakOIDC   = keycloakInside + "/protocol/openid-connect"
	keycloakAPI    = "permit-api"
	memberSubject  = "302dae51-7a16-4096-9d17-c9fdff3e2043"

	keycloakSigningKeyID    = "signing"
	keycloakEncryptionKeyID = "encryption"
)

// keycloakKeys makes the two RSA keys of a realm, which signs with one and encrypts with the other.
var keycloakKeys = sync.OnceValues(func() (signing, encryption *rsa.PrivateKey) {
	keys := [2]*rsa.PrivateKey{}
	for i := range keys {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		keys[i] = key
	}
	return keys[0], keys[1]
})

// keycloakKey is a key as Keycloak publishes it.
func keycloakKey(id, use, alg string, key *rsa.PrivateKey) map[string]string {
	encode := base64.RawURLEncoding.EncodeToString
	return map[string]string{
		"kid": id, "kty": "RSA", "alg": alg, "use": use,
		"n": encode(key.N.Bytes()), "e": encode(big.NewInt(int64(key.E)).Bytes()),
	}
}

// keycloakServer returns the resource server that the documented variables give, with its log.
// Only the key set of the realm, at its address inside the cluster, can be fetched.
func keycloakServer(t *testing.T) (*oauth.ResourceServer, *bytes.Buffer) {
	t.Helper()
	signing, encryption := keycloakKeys()
	keys, err := json.Marshal(map[string]any{"keys": []any{
		keycloakKey(keycloakEncryptionKeyID, "enc", "RSA-OAEP", encryption),
		keycloakKey(keycloakSigningKeyID, "sig", "RS256", signing),
	}})
	if err != nil {
		t.Fatal(err)
	}
	certs := httptest.NewTestServer(t, http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if "https://"+r.Host+r.URL.Path != keycloakOIDC+"/certs" {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(keys)
		}))
	variables := map[string]string{
		config.MCPURL:       keycloakMCPURL,
		config.Issuer:       keycloakIssuer,
		config.JWKSURL:      keycloakOIDC + "/certs",
		config.Algorithms:   "RS256",
		config.APIAudience:  keycloakAPI,
		config.TokenURL:     keycloakOIDC + "/token",
		config.ClientID:     keycloakMCPURL,
		config.ClientSecret: "permit_key_FAKEsecret",
	}
	settings, err := config.HTTP(func(name string) string { return variables[name] })
	if err != nil {
		t.Fatal(err)
	}
	log := &bytes.Buffer{}
	server, err := oauth.New(
		settings.OAuth,
		certs.Client(),
		slog.New(slog.NewJSONHandler(log, nil)),
	)
	if err != nil {
		t.Fatal(err)
	}
	return server, log
}

// keycloakClaims are all the claims of a token that an MCP client got at Keycloak 26.8.4, with
// the issuer and the audience of the settings above.
func keycloakClaims() jwt.MapClaims {
	now := time.Now().Unix()
	return jwt.MapClaims{
		"exp":   now + 300,
		"iat":   now,
		"jti":   "onrtac:080184b0-5c0b-3094-f761-e6cb0bbfa2f1",
		"iss":   keycloakIssuer,
		"aud":   keycloakMCPURL,
		"sub":   memberSubject,
		"typ":   "Bearer",
		"azp":   "mcp-client",
		"sid":   "m9A4Nt9OBnLCfsbUItD7JgAc",
		"scope": "openid " + oauth.ScopeRead,
	}
}

// keycloakCall sends a token with claims, signed by the key that keyID names. It returns the
// answer, and the caller if the request reached the endpoint.
func keycloakCall(
	t *testing.T, server *oauth.ResourceServer, claims jwt.MapClaims, keyID string,
) (*httptest.ResponseRecorder, *oauth.Caller) {
	t.Helper()
	key, encryption := keycloakKeys()
	if keyID == keycloakEncryptionKeyID {
		key = encryption
	}
	token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	token.Header["kid"] = keyID
	signed, err := token.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	var caller *oauth.Caller
	endpoint := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		//nolint:forbidigo // no tool: the test looks at what Protect put into the request
		got, err := oauth.CallerFrom(auth.TokenInfoFromContext(r.Context()))
		if err != nil {
			t.Error(err)
		}
		caller = got
	})
	request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, keycloakMCPURL, nil)
	request.Header.Set("Authorization", "Bearer "+signed)
	answer := httptest.NewRecorder()
	server.Protect(endpoint).ServeHTTP(answer, request)
	return answer, caller
}

func TestKeycloakToken(t *testing.T) {
	for name, audience := range map[string]any{
		"one audience, as a string": keycloakMCPURL,
		"a list with account too":   []string{keycloakMCPURL, "account"},
	} {
		t.Run(name, func(t *testing.T) {
			server, log := keycloakServer(t)
			claims := keycloakClaims()
			claims["aud"] = audience
			answer, caller := keycloakCall(t, server, claims, keycloakSigningKeyID)
			if caller == nil {
				t.Fatalf("the answer is %d %q; the log is %s", answer.Code, answer.Body, log)
			}
			if caller.Issuer != keycloakIssuer || caller.Subject != memberSubject ||
				caller.ClientID != "mcp-client" ||
				!slices.Equal(caller.Scopes, []string{"openid", oauth.ScopeRead}) {
				t.Errorf("the caller is %+v", caller)
			}
		})
	}
}

// TestKeycloakTokenRefused changes one thing of the accepted token at a time.
func TestKeycloakTokenRefused(t *testing.T) {
	const (
		issuer     = "oauth: the issuer of the token is not configured"
		audience   = "oauth: the token is not for this server"
		permitToo  = "oauth: the token is for the Permit API too"
		unknownKey = "oauth: the issuer has no such signing key"
	)
	tests := []struct {
		name, claim string
		value       any
		keyID       string // The signing key, when empty.
		reason      string
	}{
		{
			name: "another realm", claim: "iss",
			value: "https://keycloak.example.com/realms/other", reason: issuer,
		},
		{
			name: "the issuer with a slash", claim: "iss",
			value: keycloakIssuer + "/", reason: issuer,
		},
		// A Keycloak without a pinned hostname names the host that it was asked at.
		{
			name: "the host inside the cluster", claim: "iss",
			value: keycloakInside, reason: issuer,
		},
		{
			name: "another MCP server", claim: "aud",
			value: "https://other.example.com/mcp", reason: audience,
		},
		{name: "account", claim: "aud", value: "account", reason: audience},
		{
			name: "the MCP URL with a slash", claim: "aud",
			value: keycloakMCPURL + "/", reason: audience,
		},
		{name: "the Permit API", claim: "aud", value: keycloakAPI, reason: audience},
		{
			name: "the Permit API too", claim: "aud",
			value: []string{keycloakAPI, keycloakMCPURL}, reason: permitToo,
		},
		{name: "signed by the encryption key", keyID: keycloakEncryptionKeyID, reason: unknownKey},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server, log := keycloakServer(t)
			claims := keycloakClaims()
			if tt.claim != "" {
				claims[tt.claim] = tt.value
			}
			keyID := tt.keyID
			if keyID == "" {
				keyID = keycloakSigningKeyID
			}
			answer, caller := keycloakCall(t, server, claims, keyID)
			if caller != nil || answer.Code != http.StatusUnauthorized {
				t.Errorf("the answer is %d %q", answer.Code, answer.Body)
			}
			if !strings.Contains(log.String(), `"reason":"`+tt.reason+`"`) {
				t.Errorf("the log does not say %q: %s", tt.reason, log)
			}
		})
	}
}
