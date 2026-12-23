package permitapi

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/golang-jwt/jwt/v5"

	"github.com/permitio/permit-mcp/v2/internal/credentials"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

const (
	issuer   = "https://idp.test/realms/permit"
	mcpURL   = "https://mcp.permit.test/mcp"
	audience = "permit-api"
)

func mint(t *testing.T, subject, forAudience string) string {
	t.Helper()
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS512, jwt.MapClaims{
		"iss": issuer, "sub": subject, "aud": forAudience, "azp": mcpURL,
		"exp": time.Now().Add(5 * time.Minute).Unix(),
	}).SignedString([]byte("permit_key_FAKE signing key"))
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// TestHostedMode joins the real exchange to a session, for two members at the same time. The
// backend knows the exchanged tokens only.
func TestHostedMode(t *testing.T) {
	names := map[string]uuid.UUID{"dana": orgA, "noam": orgB}
	signedIn, exchanged := map[string]string{}, map[string]string{}
	api := &backend{accounts: map[string]account{}}
	for name, org := range names {
		signedIn[name] = mint(t, name, mcpURL)
		exchanged[signedIn[name]] = mint(t, name, audience)
		api.accounts[exchanged[signedIn[name]]] = account{
			me: me(name, notSuperuser, grant(org, "admin")), orgs: []uuid.UUID{org},
		}
	}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"access_token": "`+exchanged[r.PostFormValue("subject_token")]+
			`", "issued_token_type": "urn:ietf:params:oauth:token-type:access_token",
			"token_type": "Bearer", "expires_in": 300}`)
	}))
	t.Cleanup(provider.Close)
	source, err := credentials.NewExchange(credentials.ExchangeConfig{
		MCPURL: mcpURL,
		Issuers: []credentials.Issuer{{
			URL: issuer, TokenEndpoint: provider.URL + "/token", ClientID: mcpURL,
			ClientSecret: logging.NewSecret("permit_key_FAKEsecret"), Audience: audience,
		}},
	}, provider.Client())
	if err != nil {
		t.Fatal(err)
	}
	client := serve(t, api, source)
	open := func(name string) (*Session, error) {
		return client.Open(t.Context(), &oauth.Caller{
			Issuer: issuer, Subject: name, Token: logging.NewSecret(signedIn[name]),
			ExpiresAt: time.Now().Add(5 * time.Minute),
		}, "")
	}

	var group sync.WaitGroup
	for range 20 {
		for name, org := range names {
			group.Go(func() {
				s, failed := open(name)
				if failed != nil {
					t.Error(failed)
					return
				}
				if s.Member().Name != name || s.Organization().ID != org {
					t.Errorf("%s got a session of %+v in %+v", name, s.Member(), s.Organization())
				}
			})
		}
	}
	group.Wait()
	for _, r := range api.received() {
		if _, known := api.accounts[r.token]; !known {
			t.Fatal("the Permit API received a token that is not an exchanged one")
		}
	}

	before := len(api.received())
	session, err := client.Open(t.Context(), nil, "")
	checkRefused(t, session, err, ErrCredentialRefused)
	if after := len(api.received()); after != before {
		t.Error("a request was sent without a signed-in caller")
	}
}
