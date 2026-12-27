package credentials_test

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/permitio/permit-mcp/v2/internal/config"
	"github.com/permitio/permit-mcp/v2/internal/credentials"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// The settings of an on-prem Keycloak, which the server reaches by another host name than users
// do, and the member who signed in there.
const (
	keycloakMCPURL = "https://mcp.example.com/mcp"
	keycloakIssuer = "https://keycloak.example.com/realms/permit"
	keycloakOIDC   = "https://keycloak.internal.example.com/realms/permit/protocol/openid-connect"
	keycloakAPI    = "permit-api"
	memberSubject  = "302dae51-7a16-4096-9d17-c9fdff3e2043"
	keycloakSecret = "permit_key_FAKEsecret" //nolint:gosec // a fake

	keycloakAccessToken = "urn:ietf:params:oauth:token-type:access_token" //nolint:gosec // a URN
)

var keycloakSigningKey = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
})

// keycloakSign returns a token of the realm, which signs with RS256.
func keycloakSign(t *testing.T, claims jwt.MapClaims) string {
	t.Helper()
	signed, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).
		SignedString(keycloakSigningKey())
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

// keycloakClaims are all the claims of a token that the server got by token exchange at Keycloak
// 26.8.4, with the issuer and the client id of the settings above.
func keycloakClaims() jwt.MapClaims {
	now := time.Now().Unix()
	return jwt.MapClaims{
		"exp":            now + 300,
		"iat":            now,
		"jti":            "ntrtte:568fb8f9-352f-d81e-9050-cd1f0fbaba1f",
		"iss":            keycloakIssuer,
		"aud":            keycloakAPI,
		"sub":            memberSubject,
		"typ":            "Bearer",
		"azp":            keycloakMCPURL,
		"sid":            "m9A4Nt9OBnLCfsbUItD7JgAc",
		"scope":          "profile email",
		"email_verified": true,
		"name":           "Alice Example",
		"given_name":     "Alice",
		"family_name":    "Example",
		"email":          "alice@example.com",
	}
}

// keycloakAnswer is the whole answer of the token endpoint, with the token in it.
func keycloakAnswer(t *testing.T, token string) string {
	t.Helper()
	answer, err := json.Marshal(map[string]any{
		"access_token":       token,
		"expires_in":         300,
		"refresh_expires_in": 0,
		"token_type":         "Bearer",
		"not-before-policy":  0,
		"session_state":      "m9A4Nt9OBnLCfsbUItD7JgAc",
		"scope":              "profile email",
		"issued_token_type":  keycloakAccessToken,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(answer)
}

// keycloakExchange returns the Exchange that the documented variables give. Only the token
// endpoint of the realm, at its address inside the cluster, can be reached: it answers with
// status and body, and passes on the form that it got.
func keycloakExchange(
	t *testing.T, status int, body string,
) (*credentials.Exchange, <-chan url.Values) {
	t.Helper()
	forms := make(chan url.Values, 1)
	endpoint := httptest.NewTestServer(t, http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			if "https://"+r.Host+r.URL.Path != keycloakOIDC+"/token" ||
				r.Method != http.MethodPost || r.ParseForm() != nil {
				http.NotFound(w, r)
				return
			}
			forms <- r.PostForm
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = io.WriteString(w, body)
		}))
	variables := map[string]string{
		config.MCPURL:       keycloakMCPURL,
		config.Issuer:       keycloakIssuer,
		config.JWKSURL:      keycloakOIDC + "/certs",
		config.Algorithms:   "RS256",
		config.APIAudience:  keycloakAPI,
		config.TokenURL:     keycloakOIDC + "/token",
		config.ClientID:     keycloakMCPURL,
		config.ClientSecret: keycloakSecret,
	}
	settings, err := config.HTTP(func(name string) string { return variables[name] })
	if err != nil {
		t.Fatal(err)
	}
	exchange, err := credentials.NewExchange(settings.Exchange, endpoint.Client())
	if err != nil {
		t.Fatal(err)
	}
	return exchange, forms
}

// keycloakCaller is the member, as the server has them after it accepted their token.
func keycloakCaller(t *testing.T) *oauth.Caller {
	t.Helper()
	expires := time.Now().Add(5 * time.Minute)
	token := keycloakSign(t, jwt.MapClaims{
		"iss": keycloakIssuer, "sub": memberSubject, "aud": keycloakMCPURL,
		"exp": expires.Unix(),
	})
	return &oauth.Caller{
		Issuer: keycloakIssuer, Subject: memberSubject, ExpiresAt: expires,
		Token: logging.NewSecret(token),
	}
}

// keycloakRefuses asks for the token of the member, which must fail with want. The error must
// hold none of the hidden texts, nor the secret or the token of the member. It returns the error.
func keycloakRefuses(
	t *testing.T, exchange *credentials.Exchange, want error, hidden ...string,
) string {
	t.Helper()
	caller := keycloakCaller(t)
	token, err := exchange.Token(t.Context(), caller)
	if !errors.Is(err, want) || token.Reveal() != "" {
		t.Fatalf("got a credential %t, the error %v; want %v", token.Reveal() != "", err, want)
	}
	for _, text := range append(hidden, keycloakSecret, caller.Token.Reveal()) {
		if strings.Contains(err.Error(), text) {
			t.Errorf("the error holds %q: %v", text, err)
		}
	}
	return err.Error()
}

func TestKeycloakExchange(t *testing.T) {
	minted := keycloakSign(t, keycloakClaims())
	exchange, forms := keycloakExchange(t, http.StatusOK, keycloakAnswer(t, minted))
	caller := keycloakCaller(t)

	token, err := exchange.Token(t.Context(), caller)
	if err != nil {
		t.Fatal(err)
	}
	if token.Reveal() != minted {
		t.Error("the credential is not the token of the Permit API")
	}
	// Neither a resource nor a scope is sent.
	want := url.Values{
		"grant_type":           {"urn:ietf:params:oauth:grant-type:token-exchange"},
		"client_id":            {keycloakMCPURL},
		"client_secret":        {keycloakSecret},
		"subject_token":        {caller.Token.Reveal()},
		"subject_token_type":   {keycloakAccessToken},
		"requested_token_type": {keycloakAccessToken},
		"audience":             {keycloakAPI},
	}
	if form := <-forms; !reflect.DeepEqual(form, want) {
		t.Errorf("the request has the fields %v", form)
	}
}

// TestKeycloakExchangeRefusesTheToken changes one claim of the accepted token at a time.
func TestKeycloakExchangeRefusesTheToken(t *testing.T) {
	const audience = "aud is not for the Permit API alone"
	tests := []struct {
		name, claim string
		value       any
		reason      string
	}{
		{
			"another person", "sub", "9b0c5d1e-2f3a-4b5c-8d6e-7f8a9b0c1d2e",
			"sub is not the subject of the caller",
		},
		{"another audience", "aud", "account", audience},
		{"the MCP URL too", "aud", []string{keycloakAPI, keycloakMCPURL}, audience},
		{"another client", "azp", "mcp-client", "azp is not the client id of this server"},
		{
			"another realm", "iss", "https://keycloak.example.com/realms/other",
			"iss is not the issuer",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			claims := keycloakClaims()
			claims[tt.claim] = tt.value
			minted := keycloakSign(t, claims)
			exchange, _ := keycloakExchange(t, http.StatusOK, keycloakAnswer(t, minted))
			message := keycloakRefuses(t, exchange, credentials.ErrRefused, minted)
			if !strings.HasSuffix(message, "the exchanged token: "+tt.reason) {
				t.Errorf("the error says %q", message)
			}
		})
	}
}

// TestKeycloakExchangeRefused gives the answers of Keycloak that hold no token.
func TestKeycloakExchangeRefused(t *testing.T) {
	tests := []struct {
		name              string
		status            int
		code, description string
		want              error
	}{
		// The same answer for a token that expired, was revoked or signed out, and for a member
		// who was disabled.
		{
			"the token of the member", http.StatusBadRequest,
			"invalid_request", "Invalid token", credentials.ErrRefused,
		},
		{
			"the server not in its audience", http.StatusForbidden,
			"access_denied", "Client is not within the token audience", credentials.ErrRefused,
		},
		{
			"the Permit API not allowed", http.StatusBadRequest,
			"invalid_request", "Requested audience not available", credentials.ErrRefused,
		},
		{
			"no such Permit API", http.StatusBadRequest,
			"invalid_client", "Audience not found", credentials.ErrRefused,
		},
		// Only the status of this one was recorded, so its body is made up.
		{
			"a wrong secret", http.StatusUnauthorized,
			"unauthorized_client", "a made up description", credentials.ErrUnavailable,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := `{"error":"` + tt.code + `","error_description":"` + tt.description + `"}`
			exchange, forms := keycloakExchange(t, tt.status, body)
			keycloakRefuses(t, exchange, tt.want, tt.code, tt.description)
			if len(forms) != 1 {
				t.Error("the request did not reach the token endpoint")
			}
		})
	}
}
