package standin

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"testing"
	"time"
	"uuid"

	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

// sent says what each request was, and with which credential.
func sent(requests []Request) []string {
	lines := make([]string, len(requests))
	for i, r := range requests {
		lines[i] = fmt.Sprintf("%s %s %s %s", r.Service, r.Method, r.Path,
			r.Header.Get("Authorization"))
	}
	return lines
}

func ask(
	ctx context.Context, t *testing.T, s *Services, pdp *permitapi.PDP,
	session *permitapi.Session, project, environment string,
) {
	t.Helper()
	s.Answer(PDP, http.MethodPost, "/allowed", Answer{Body: `{"allow": true}`})
	decider, err := pdp.Open(ctx, session, project, environment)
	if err != nil {
		t.Fatal(err)
	}
	allowed, err := decider.Check(ctx, permitapi.Question{
		User: "dana", Action: "read",
		Resource: permitapi.Resource{Type: "document", Tenant: "default"},
	})
	if err != nil || !allowed {
		t.Fatalf("Check is %v, %v", allowed, err)
	}
}

func checkClean(t *testing.T, s *Services) {
	t.Helper()
	if err := s.Err(); err != nil {
		t.Error(err)
	}
	if leaked := s.Leaked(everything(s)); leaked != nil {
		t.Errorf("the records hold %v", leaked)
	}
}

func TestASignedInMember(t *testing.T) {
	s := start(t)
	before := time.Now()
	caller := s.SignIn(orgID, oauth.ScopeRead, oauth.ScopeAdmin)
	if caller.Issuer != s.idp.URL || caller.Subject == "" || caller.ClientID == "" ||
		!slices.Equal(caller.Scopes, []string{oauth.ScopeRead, oauth.ScopeAdmin}) ||
		caller.ExpiresAt.Before(before.Add(time.Hour)) ||
		caller.ExpiresAt.After(time.Now().Add(time.Hour)) ||
		!slices.Equal(s.Leaked(caller.Token.Reveal()), []Kind{SignInToken}) {
		t.Errorf("the caller is %+v", caller)
	}
	api, pdp, err := s.ExchangeClients()
	if err != nil {
		t.Fatal(err)
	}
	session, err := api.Open(t.Context(), caller, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := session.Organization(); got.ID.String() != orgID || got.Key == "" || got.Name == "" {
		t.Errorf("the organization is %+v", got)
	}
	if member := session.Member(); member == nil || member.Email == "" {
		t.Errorf("the member is %+v", member)
	}
	s.GiveEnvironmentKey(orgID, "shop", "prod")
	ask(t.Context(), t, s, pdp, session, "shop", "prod")
	checkClean(t, s)

	const exchangedToken = "Bearer exchanged member token"
	want := []string{
		"idp POST /token ",
		"api GET /v2/members/me " + exchangedToken,
		"api GET /v2/orgs/active/org " + exchangedToken,
		"api GET /v2/api-key/shop/prod " + exchangedToken,
		"pdp POST /allowed Bearer key of an environment",
	}
	got := s.Requests()
	if !slices.Equal(sent(got), want) {
		t.Fatalf("the requests are %q, want %q", sent(got), want)
	}
	form, err := url.ParseQuery(got[0].Body)
	if err != nil || form.Get("subject_token") != string(SignInToken) ||
		form.Get("client_secret") != string(ClientSecret) {
		t.Errorf("the exchange is %q, %v", got[0].Body, err)
	}
	header := http.Header{
		"Accept":                 {"application/json"},
		"Authorization":          {exchangedToken},
		"X-Permit-Active-Org-Id": {orgID},
	}
	if !reflect.DeepEqual(got[2].Header, header) {
		t.Errorf("the headers are %v, want %v", got[2].Header, header)
	}
}

func TestAServerWithAnAPIKey(t *testing.T) {
	for name, tt := range map[string]struct {
		project, environment string
		// key is what the PDP is asked with.
		key string
	}{
		"of an organization": {"", "", "Bearer key of an environment"},
		"of the environment": {projectID, envID, "Bearer API key of the server"},
	} {
		t.Run(name, func(t *testing.T) {
			s := start(t)
			key := s.GiveServerKey(orgID, tt.project, tt.environment)
			if !slices.Equal(s.Leaked(key.Reveal()), []Kind{ServerKey}) {
				t.Error("the key is not known")
			}
			api, pdp, err := s.APIKeyClients(key)
			if err != nil {
				t.Fatal(err)
			}
			session, err := api.Open(t.Context(), nil, "")
			if err != nil {
				t.Fatal(err)
			}
			if session.Organization().ID.String() != orgID || session.Member() != nil {
				t.Errorf("the session is of %+v", session.Organization())
			}
			grant := session.Grants()[0]
			if got := grant.ObjectType; (got == "env") != (tt.environment != "") {
				t.Errorf("the key is one of the %s", got)
			}
			s.GiveEnvironmentKey(orgID, projectID, envID)
			ask(t.Context(), t, s, pdp, session, projectID, envID)
			checkClean(t, s)

			got := sent(s.Requests())
			first, last := got[0], got[len(got)-1]
			if first != "api GET /v2/api-key/scope Bearer API key of the server" ||
				last != "pdp POST /allowed "+tt.key {
				t.Errorf("the requests are %q", got)
			}
		})
	}
}

// TestAKeyNamesItsEnvironment asks for one with the key of the project and the id of the
// environment. The server compares the ids that it asks with.
func TestAKeyNamesItsEnvironment(t *testing.T) {
	s := start(t)
	api, _, err := s.APIKeyClients(s.GiveServerKey(orgID, "", ""))
	if err != nil {
		t.Fatal(err)
	}
	session, err := api.Open(t.Context(), nil, "")
	if err != nil {
		t.Fatal(err)
	}
	s.GiveEnvironmentKey(orgID, "shop", envID)
	var answer struct {
		ProjectID     uuid.UUID `json:"project_id"`
		EnvironmentID uuid.UUID `json:"environment_id"`
	}
	if err := session.Get(t.Context(), &answer, nil, "v2", "api-key", "shop", envID); err != nil {
		t.Fatal(err)
	}
	if answer.ProjectID == uuid.Nil() || answer.EnvironmentID.String() != envID {
		t.Errorf("the key is one of %+v", answer)
	}
}

func TestAServerNeedsAKey(t *testing.T) {
	api, pdp, err := start(t).APIKeyClients(logging.Secret{})
	if err == nil || api != nil || pdp != nil {
		t.Errorf("the clients are %v, %v, %v", api, pdp, err)
	}
}
