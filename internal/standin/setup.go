package standin

import (
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/url"
	"time"
	"uuid"

	"github.com/golang-jwt/jwt/v5"

	"github.com/permitio/permit-mcp/v2/internal/credentials"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

// What the server and the identity provider know of each other.
const (
	mcpURL    = "https://mcp.standin.test/mcp"
	clientID  = "permit-mcp"
	audience  = "permit-api"
	tokenPath = "/token"

	grantTokenExchange = "urn:ietf:params:oauth:grant-type:token-exchange" //nolint:gosec // a URN
	typeAccessToken    = "urn:ietf:params:oauth:token-type:access_token"   //nolint:gosec // a URN
)

// madeAt is when everything that the stand-ins make up was made.
const madeAt = "2026-01-02T03:04:05Z"

// signingKey signs the exchanged tokens. The server does not verify the signature, and the
// stand-ins know their tokens by value.
var signingKey = []byte("permit_key_FAKE_signing_key")

// SignIn signs in a member of organization, which is an id, and returns them as a caller with
// scopes, whose sign-in ends in an hour. It sets what the Permit API answers about the member, for
// one member at a time: the next SignIn replaces that.
func (s *Services) SignIn(organization string, scopes ...string) *oauth.Caller {
	const subject = "member"
	s.Answer(API, http.MethodGet, "/v2/members/me", jsonAnswer(map[string]any{
		"id": "11111111-0000-4000-8000-000000000001", "email": "member@standin.test",
		"name": "Member", "is_superuser": false, "email_verified": true,
		"is_onboarding": false, "onboarding_step": "done", "created_at": madeAt,
		"identities": []string{}, "settings": map[string]string{},
		"grants": []map[string]string{{
			"object_type": "org", "access_level": "admin", "organization_id": organization,
		}},
	}))
	s.Answer(API, http.MethodGet, "/v2/orgs/active/org", jsonAnswer(map[string]any{
		"id": organization, "key": "standin", "name": "Stand-in", "is_enterprise": false,
		"created_at": madeAt, "updated_at": madeAt,
	}))
	s.mu.Lock()
	defer s.mu.Unlock()
	return &oauth.Caller{
		Issuer: s.idp.URL, Subject: subject, ClientID: "client", Scopes: scopes,
		ExpiresAt: time.Now().Add(time.Hour),
		Token:     logging.NewSecret(s.give(SignInToken, subject)),
	}
}

// GiveServerKey returns a new API key of the server, and sets what the Permit API answers about
// its scope. The arguments are ids. project and environment are empty for a key that is not for
// one.
func (s *Services) GiveServerKey(organization, project, environment string) logging.Secret {
	scope := map[string]string{"organization_id": organization}
	if project != "" {
		scope["project_id"] = project
	}
	if environment != "" {
		scope["environment_id"] = environment
	}
	s.Answer(API, http.MethodGet, "/v2/api-key/scope", jsonAnswer(scope))
	s.mu.Lock()
	defer s.mu.Unlock()
	return logging.NewSecret(s.give(ServerKey, ""))
}

// GiveEnvironmentKey sets the Permit API to give a new key of organization, which is an id, when
// asked for the one of the environment. project and environment are each an id or a key.
func (s *Services) GiveEnvironmentKey(organization, project, environment string) {
	s.mu.Lock()
	key := s.give(EnvironmentKey, "")
	s.mu.Unlock()
	path := "/v2/api-key/" + url.PathEscape(project) + "/" + url.PathEscape(environment)
	s.Answer(API, http.MethodGet, path, jsonAnswer(map[string]string{
		"id": "22222222-0000-4000-8000-000000000001", "organization_id": organization,
		"project_id":     idOf(project, "22222222-0000-4000-8000-000000000002"),
		"environment_id": idOf(environment, "22222222-0000-4000-8000-000000000003"),
		"owner_type":     "pdp_config", "secret": key, "created_at": madeAt,
	}))
}

// idOf returns given when it is an id, and otherwise madeUp, as the id of what has the key given.
func idOf(given, madeUp string) string {
	if _, err := uuid.Parse(given); err != nil {
		return madeUp
	}
	return given
}

// ExchangeClients returns the clients of a server that callers sign in to. They exchange the
// token of a caller at the identity provider, as cmd/permit-mcp does.
func (s *Services) ExchangeClients() (*permitapi.Client, *permitapi.PDP, error) {
	source, err := credentials.NewExchange(credentials.ExchangeConfig{
		MCPURL: mcpURL,
		Issuers: []credentials.Issuer{{
			URL: s.idp.URL, TokenEndpoint: s.idp.URL + tokenPath, ClientID: clientID,
			ClientSecret: logging.NewSecret(s.secret), Audience: audience,
		}},
	}, s.api.Client())
	if err != nil {
		return nil, nil, err
	}
	return s.clients(source)
}

// APIKeyClients returns the clients of a server that acts with key, as cmd/permit-mcp does.
func (s *Services) APIKeyClients(key logging.Secret) (*permitapi.Client, *permitapi.PDP, error) {
	source, err := credentials.NewAPIKey(key)
	if err != nil {
		return nil, nil, err
	}
	return s.clients(source)
}

func (s *Services) clients(source credentials.Source) (*permitapi.Client, *permitapi.PDP, error) {
	api, err := permitapi.New(s.api.URL, source, s.api.Client())
	if err != nil {
		return nil, nil, err
	}
	pdp, err := permitapi.NewPDP(s.pdp.URL, s.api.Client())
	if err != nil {
		return nil, nil, err
	}
	return api, pdp, nil
}

// checkExchange says what is wrong with the credentials of a token exchange, and the status of the
// refusal. The caller holds the lock.
func (s *Services) checkExchange(form url.Values) (int, string) {
	if form.Get("client_id") != clientID ||
		s.given[form.Get("client_secret")].kind != ClientSecret {
		return http.StatusUnauthorized, "the client id or secret is not the one of the server"
	}
	if s.given[form.Get("subject_token")].kind != SignInToken {
		return http.StatusBadRequest, "the subject token is no sign-in token"
	}
	return 0, ""
}

// exchange answers a token exchange (RFC 8693) with an access token for the Permit API. The
// caller holds the lock.
func (s *Services) exchange(subjectToken string) Answer {
	// Signing with HMAC and a key of bytes cannot fail.
	token, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"iss": s.idp.URL, "sub": s.given[subjectToken].subject, "aud": audience, "azp": clientID,
		"exp": time.Now().Add(time.Hour).Unix(), "jti": rand.Text(),
	}).SignedString(signingKey)
	s.given[token] = credential{kind: ExchangedToken}
	return jsonAnswer(map[string]string{
		"access_token": token, "issued_token_type": typeAccessToken, "token_type": "Bearer",
	})
}

// jsonAnswer is a success with value as JSON. value is made of strings, booleans, maps and slices,
// which can always be written.
func jsonAnswer(value any) Answer {
	body, _ := json.Marshal(value)
	return Answer{Body: string(body)}
}
