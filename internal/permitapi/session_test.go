package permitapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/permitio/permit-mcp/v2/internal/credentials"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

var (
	orgA = uuid.MustParse("aaaaaaaa-0000-4000-8000-00000000000a")
	orgB = uuid.MustParse("bbbbbbbb-0000-4000-8000-00000000000b")
	orgC = uuid.MustParse("cccccccc-0000-4000-8000-00000000000c")
)

// answerMarker is in every error answer of the backend. No error may hold it.
const answerMarker = "MARKER-of-an-answer"

// account is who a credential belongs to at the backend.
type account struct {
	// me is the answer of /v2/members/me, for a member.
	me string
	// scope is the answer of /v2/api-key/scope, for an API key.
	scope string
	// orgs are the organizations that the backend lets the account be active in.
	orgs []uuid.UUID
}

// backend is a stand-in for the Permit API. Like the real one, it ignores an active organization
// that the account has no grant in and uses another, or none when it knows of none. It writes a
// UUID as 32 hex digits, and sets a cookie that names the organization.
type backend struct {
	accounts map[string]account
	// status, when it is set, is the answer to every request for the path.
	status map[string]int
	// active, when it is set, is the answer of /v2/orgs/active/org.
	active string
	// answers, when they are set, are the answers by path.
	answers map[string]string
	// retryAfter is the header of that name in every refusal.
	retryAfter string

	mu       sync.Mutex
	requests []received
}

// received returns the requests that arrived so far.
func (b *backend) received() []received {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.requests)
}

type received struct {
	path, token, org, cookie string
}

func (b *backend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	b.mu.Lock()
	b.requests = append(b.requests, received{
		r.URL.Path, token, r.Header.Get("X-Permit-Active-Org-Id"), r.Header.Get("Cookie"),
	})
	b.mu.Unlock()

	who, known := b.accounts[token]
	if status := b.status[r.URL.Path]; status != 0 {
		if b.retryAfter != "" {
			w.Header().Set("Retry-After", b.retryAfter)
		}
		refuse(w, status)
		return
	}
	if !known {
		refuse(w, http.StatusUnauthorized)
		return
	}
	var active uuid.UUID
	if len(who.orgs) > 0 {
		active = who.orgs[0]
	}
	if asked, err := uuid.Parse(r.Header.Get("X-Permit-Active-Org-Id")); err == nil &&
		slices.Contains(who.orgs, asked) {
		active = asked
	}
	w.Header().
		Set("Set-Cookie", "permit_active_org="+hex(active)+"; HttpOnly; Path=/; SameSite=lax")
	switch {
	case b.answers[r.URL.Path] != "":
		_, _ = io.WriteString(w, b.answers[r.URL.Path])
	case r.URL.Path == "/v2/projects":
		_, _ = io.WriteString(w, "["+projectIn(active)+"]")
	case r.URL.Path == "/v2/members/me" && who.me != "":
		_, _ = fmt.Fprint(w, who.me)
	case r.URL.Path == "/v2/api-key/scope" && who.scope != "":
		_, _ = fmt.Fprint(w, who.scope)
	case r.URL.Path == "/v2/orgs/active/org" && b.active != "":
		_, _ = io.WriteString(w, b.active)
	case r.URL.Path == "/v2/orgs":
		listed := make([]string, len(who.orgs))
		for i, id := range who.orgs {
			listed[i] = organization(id)
		}
		_, _ = io.WriteString(w, "["+strings.Join(listed, ",")+"]")
	case r.URL.Path == "/v2/orgs/active/org" && len(who.orgs) == 0:
		refuse(w, http.StatusNotFound)
	case r.URL.Path == "/v2/orgs/active/org", r.URL.Path == "/v2/echo":
		_, _ = io.WriteString(w, organization(active))
	case strings.HasPrefix(r.URL.Path, "/v2/orgs/"):
		id, err := uuid.Parse(strings.Split(r.URL.Path, "/")[3])
		if err != nil || !slices.Contains(who.orgs, id) {
			refuse(w, http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, organization(id))
	default:
		refuse(w, http.StatusForbidden)
	}
}

func refuse(w http.ResponseWriter, status int) {
	http.Error(w, `{"detail": "`+answerMarker+`"}`, status)
}

func hex(id uuid.UUID) string {
	return strings.ReplaceAll(id.String(), "-", "")
}

func organization(id uuid.UUID) string {
	return fmt.Sprintf(`{"id": %q, "key": "key-%c", "name": "Org %[2]c", "settings": null,
		"is_enterprise": false, "usage_limits": {"mau": 5000, "tenants": 20},
		"created_at": "2026-01-01T00:00:00+00:00", "updated_at": "2026-01-01T00:00:00+00:00"}`,
		hex(id), id.String()[0])
}

func projectIn(org uuid.UUID) string {
	return fmt.Sprintf(`{"id": %q, "organization_id": %q, "key": "shop", "name": "Shop"}`,
		hex(uuid.New()), hex(org))
}

func grant(org uuid.UUID, level string) string {
	return fmt.Sprintf(`{"organization_id": %q, "project_id": null, "environment_id": null,
		"object_type": "org", "access_level": %q, "organization_key": null, "project_key": null,
		"environment_key": null, "organization_name": null, "project_name": null,
		"environment_name": null}`, hex(org), level)
}

// me is the answer of /v2/members/me. superuser is the JSON of that field, with its name.
func me(name, superuser string, grants ...string) string {
	return fmt.Sprintf(`{"settings": {}, "id": "11111111000040008000000000000001",
		"email": "%s@permit.test", "email_verified": true, "name": %[1]q, "given_name": null,
		"family_name": null, "picture": null, %s "is_onboarding": false, "onboarding_step": "done",
		"created_at": "2026-01-01T00:00:00+00:00", "last_login": null, "last_ip": "0.0.0.0",
		"logins_count": 0, "identities": [], "invite": null, "grants": [%s]}`,
		name, superuser, strings.Join(grants, ","))
}

const (
	notSuperuser = `"is_superuser": false,`
	aSuperuser   = `"is_superuser": true,`
)

// bySubject is a stand-in for the credentials of signed-in callers: one for each subject.
type bySubject struct{}

func (bySubject) Token(_ context.Context, caller *oauth.Caller) (logging.Secret, error) {
	return logging.NewSecret(tokenOf(caller.Subject)), nil
}

func (bySubject) Refused(*oauth.Caller, logging.Secret) bool { return false }

func tokenOf(subject string) string {
	return "permit_key_FAKE-" + subject
}

func callerNamed(subject string) *oauth.Caller {
	return &oauth.Caller{Issuer: "https://idp.test", Subject: subject}
}

// serve starts the backend and returns a client for it. Its network is in memory, which synctest
// needs.
func serve(t *testing.T, b *backend, source credentials.Source) *Client {
	t.Helper()
	server := httptest.NewTestServer(t, b)
	return newClientWith(t, server.URL, source, server.Client())
}

func newClientWith(
	t *testing.T, baseURL string, source credentials.Source, httpClient *http.Client,
) *Client {
	t.Helper()
	client, err := New(baseURL, source, httpClient)
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// member returns a backend with the one member dana.
func member(answer string, orgs ...uuid.UUID) *backend {
	return &backend{accounts: map[string]account{tokenOf("dana"): {me: answer, orgs: orgs}}}
}

// checkRefused checks the kind of an error and that no secret and no answer is in its text.
func checkRefused(t *testing.T, session *Session, err, want error) {
	t.Helper()
	if session != nil || !errors.Is(err, want) {
		t.Errorf("got %v, %v, want no session and %v", session, err, want)
	}
	checkText(t, err)
}

// checkKnown checks whether the error says who the member is. It has to once the Permit API has.
func checkKnown(t *testing.T, err error, want bool) {
	t.Helper()
	known, ok := errors.AsType[*MemberError](err)
	if ok != want || ok && known.ID != uuid.MustParse("11111111-0000-4000-8000-000000000001") {
		t.Errorf("the error %v says who the member is: %t, want %t", err, ok, want)
	}
}

func checkText(t *testing.T, err error) {
	t.Helper()
	text := fmt.Sprintf("%v %+v %#v", err, err, err)
	if strings.Contains(text, "FAKE") || strings.Contains(text, answerMarker) {
		t.Errorf("the error holds a credential or an answer: %s", text)
	}
}

func TestOpenForAMember(t *testing.T) {
	tests := []struct {
		name, asked string
		grants      []string
		want        uuid.UUID
	}{
		{"the only organization", "", []string{grant(orgA, "read")}, orgA},
		{
			"one of several",
			orgB.String(),
			[]string{grant(orgA, "admin"), grant(orgB, "read")},
			orgB,
		},
		{"without dashes", hex(orgB), []string{grant(orgA, "admin"), grant(orgB, "read")}, orgB},
		{"several grants in one", "", []string{grant(orgA, "read"), grant(orgA, "write")}, orgA},
		{
			"no access is no grant", "",
			[]string{grant(orgB, "no_access"), grant(orgA, "read")},
			orgA,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			api := member(me("dana", notSuperuser, tt.grants...), orgB, orgA)
			session, err := serve(
				t,
				api,
				bySubject{},
			).Open(t.Context(), callerNamed("dana"), tt.asked)
			if err != nil {
				t.Fatal(err)
			}
			if got := session.Organization(); got.ID != tt.want ||
				!strings.HasPrefix(got.Name, "Org ") {
				t.Errorf("the organization is %+v, want %s", got, tt.want)
			}
			who := session.Member()
			if who == nil || who.Email != "dana@permit.test" || who.Name != "dana" ||
				who.ID.String() != "11111111-0000-4000-8000-000000000001" {
				t.Errorf("the member is %+v", who)
			}
			if got := session.Grants(); len(got) != len(tt.grants) || got[0].ObjectType != "org" {
				t.Errorf("the grants are %+v", got)
			}
			var used struct{ ID uuid.UUID }
			if err := session.Get(
				t.Context(),
				&used,
				nil,
				"v2",
				"echo",
			); err != nil ||
				used.ID != tt.want {
				t.Errorf("a call ran in %s, %v, want %s", used.ID, err, tt.want)
			}
			requests := api.received()
			if len(requests) != 3 {
				t.Fatalf("two requests should open a session: %+v", requests)
			}
			if tt.asked == "" && requests[0].org != "" {
				t.Errorf("the first request names an organization: %+v", requests[0])
			}
			for _, r := range requests[1:] {
				if r.org != tt.want.String() || r.token != tokenOf("dana") {
					t.Errorf("the request is %+v", r)
				}
			}
		})
	}
}

func TestOpenRefusesAMember(t *testing.T) {
	inA := grant(orgA, "admin")
	tests := []struct {
		name, answer, asked string
		want                error
	}{
		{
			"no id",
			strings.Replace(me("dana", notSuperuser, inA), `"id"`, `"_id"`, 1),
			"",
			ErrUnavailable,
		},
		{
			"an id that is null",
			`{"id": null, "is_superuser": false, "grants": [` + inA + `]}`,
			"",
			ErrUnavailable,
		},
		{"no superuser field", me("dana", "", inA), "", ErrUnavailable},
		{"a null superuser field", me("dana", `"is_superuser": null,`, inA), "", ErrUnavailable},
		{"a superuser field as text", me("dana", `"is_superuser": "no",`, inA), "", ErrUnavailable},
		{"an answer that is not JSON", "<html>" + answerMarker, "", ErrUnavailable},
		{"an answer that is JSON null", "null", "", ErrUnavailable},
		{"no organization", me("dana", notSuperuser), "", ErrNoOrganization},
		{
			"no access to its organization", me("dana", notSuperuser, grant(orgA, "no_access")), "",
			ErrNoOrganization,
		},
		{
			"no access to the one asked for", me("dana", notSuperuser, grant(orgA, "no_access")),
			orgA.String(), ErrOrganizationNotGranted,
		},
		{
			"another organization", me("dana", notSuperuser, inA), orgB.String(),
			ErrOrganizationNotGranted,
		},
		{"not an id", me("dana", notSuperuser, inA), "key-a", ErrOrganizationNotGranted},
		{
			"the nil id", me("dana", notSuperuser, inA), uuid.Nil().String(),
			ErrOrganizationNotGranted,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := serve(t, member(tt.answer, orgA), bySubject{})
				session, err := client.Open(t.Context(), callerNamed("dana"), tt.asked)
				checkRefused(t, session, err, tt.want)
				_, wrong := uuid.Parse(tt.asked)
				checkKnown(t, err, errors.Is(tt.want, ErrNoOrganization) ||
					errors.Is(tt.want, ErrOrganizationNotGranted) && wrong == nil &&
						tt.asked != uuid.Nil().String())
			})
		})
	}
}

// superuser returns a backend with a superuser who has the grants. As the real one does, it lets
// them be active in every organization, and lists all of them.
func superuser(grants ...string) *backend {
	return member(me("dana", aSuperuser, grants...), orgC, orgB, orgA)
}

func TestASuperuserReadsWhereTheyHaveAGrant(t *testing.T) {
	api := superuser(grant(orgA, "read"), grant(orgB, "no_access"))
	client := serve(t, api, bySubject{})
	for _, asked := range []string{"", orgA.String()} {
		session, err := client.Open(t.Context(), callerNamed("dana"), asked)
		if err != nil {
			t.Fatal(err)
		}
		var used Organization
		err = session.Get(t.Context(), &used, nil, "v2", "orgs", "active", "org")
		if err != nil || used.ID != orgA || session.Organization().ID != orgA {
			t.Errorf("a call ran in %s, %v, want %s", used.ID, err, orgA)
		}
	}
	for _, asked := range []uuid.UUID{orgB, orgC} {
		session, err := client.Open(t.Context(), callerNamed("dana"), asked.String())
		checkRefused(t, session, err, ErrOrganizationNotGranted)
	}
	for _, r := range api.received() {
		// Who the caller is comes first, and is the same in every organization.
		if r.path != "/v2/members/me" && r.org != orgA.String() {
			t.Errorf("a request ran in an organization without a grant: %+v", r)
		}
	}
	session, err := serve(t, superuser(), bySubject{}).Open(t.Context(), callerNamed("dana"), "")
	checkRefused(t, session, err, ErrNoOrganization)
}

// opened returns a session of the member dana in the organization A.
func opened(t *testing.T, api *backend) *Session {
	t.Helper()
	session, err := serve(t, api, bySubject{}).Open(t.Context(), callerNamed("dana"), orgA.String())
	if err != nil {
		t.Fatal(err)
	}
	return session
}

// TestASuperuserChangesNothing sends the requests of a member too, to show that it is not for
// another reason that those of a superuser are refused.
func TestASuperuserChangesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, method := range []string{
			http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, "get", "",
		} {
			send := func(api *backend) (sent int, err error) {
				session := opened(t, api)
				before := len(api.received())
				_, err = session.Write(t.Context(), method, nil, nil, "v2", "projects")
				return len(api.received()) - before, err
			}
			if sent, err := send(superuser(grant(orgA, "admin"))); sent != 0 ||
				!errors.Is(err, ErrSuperuser) || !errors.Is(err, ErrNotSent) {
				t.Errorf("%q of a superuser: %d requests, %v", method, sent, err)
			}
			if sent, err := send(
				member(me("dana", notSuperuser, grant(orgA, "admin")), orgA),
			); sent != 1 ||
				err != nil {
				t.Errorf("%q of a member: %d requests, %v", method, sent, err)
			}
		}
	})
}

func TestSuperuser(t *testing.T) {
	source, err := credentials.NewAPIKey(logging.NewSecret(tokenOf("key")))
	if err != nil {
		t.Fatal(err)
	}
	key := &backend{accounts: map[string]account{
		tokenOf("key"): {scope: scope(orgA), orgs: []uuid.UUID{orgA}},
	}}
	withKey, err := serve(t, key, source).Open(t.Context(), nil, "")
	if err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		session *Session
		want    bool
	}{
		"a superuser": {opened(t, superuser(grant(orgA, "admin"))), true},
		"a member": {
			opened(t, member(me("dana", notSuperuser, grant(orgA, "admin")), orgA)), false,
		},
		"an API key": {withKey, false},
	} {
		if got := tt.session.Superuser(); got != tt.want {
			t.Errorf("%s is a superuser: %t", name, got)
		}
	}
}

// TestASuperuserSeesNoOtherOrganization asks for what the Permit API answers a superuser about
// organizations that they have no grant in, whatever the active one is.
func TestASuperuserSeesNoOtherOrganization(t *testing.T) {
	api := superuser(grant(orgA, "admin"), grant(orgB, "no_access"))
	session := opened(t, api)
	before := len(api.received())
	for _, segments := range [][]string{
		{"v2", "orgs"},
		{"v2", "orgs", orgB.String()},
		{"v2", "orgs", orgC.String()},
		{"v2", "orgs", hex(orgC), "stats"},
		{"v2", "orgs", "key-c"},
		{"v2", "orgs", "key-c", "invites"},
		{"v2", "orgs", uuid.Nil().String()},
		// Only the active organization itself goes by this name.
		{"v2", "orgs", "active"},
		{"v2", "orgs", "active", "stats"},
		// This names no environment.
		{"v2", "api-key", uuid.New().String()},
		{"v2", "internal", "things"},
		{"v1", "projects"},
		{"v2"},
		nil,
	} {
		err := session.Get(t.Context(), &struct{}{}, nil, segments...)
		if !errors.Is(err, ErrSuperuser) {
			t.Errorf("%q gave %v", segments, err)
		}
	}
	if sent := api.received()[before:]; len(sent) != 0 {
		t.Errorf("the requests were sent: %+v", sent)
	}
	for _, segments := range [][]string{
		{"v2", "orgs", orgA.String()}, {"v2", "orgs", hex(orgA)}, {"v2", "orgs", "active", "org"},
	} {
		var got Organization
		if err := session.Get(t.Context(), &got, nil, segments...); err != nil || got.ID != orgA {
			t.Errorf("%q gave %s, %v", segments, got.ID, err)
		}
	}
	// The backend has none of these, so its answer shows that the request was sent.
	for _, group := range []string{
		"activity", "api-key", "elements", "facts", "history", "members", "pdps", "policy_guards",
		"projects", "schema",
	} {
		err := session.Get(t.Context(), &struct{}{}, nil, "v2", group, "project", "environment")
		if !hasStatus(err, http.StatusForbidden) {
			t.Errorf("%s gave %v", group, err)
		}
	}
}

// TestASuperuserGetsNoProjectsOfOthers has a Permit API that shows a project of another
// organization in the one of the session.
func TestASuperuserGetsNoProjectsOfOthers(t *testing.T) {
	const projects = "/v2/projects"
	mixed := "[" + projectIn(orgA) + "," + projectIn(orgC) + "]"
	for name, tt := range map[string]struct {
		superuser, projects string
		want                error
	}{
		"a superuser":                    {aSuperuser, mixed, ErrUnavailable},
		"a project that says too little": {aSuperuser, `[{"id": null}]`, ErrUnavailable},
		"no projects":                    {aSuperuser, "[]", nil},
		"another member":                 {notSuperuser, mixed, nil},
	} {
		t.Run(name, func(t *testing.T) {
			api := member(me("dana", tt.superuser, grant(orgA, "read")), orgA)
			api.answers = map[string]string{projects: tt.projects}
			session, err := serve(t, api, bySubject{}).Open(t.Context(), callerNamed("dana"), "")
			if tt.want != nil {
				checkRefused(t, session, err, tt.want)
			} else if err != nil {
				t.Error(err)
			}
		})
	}
	synctest.Test(t, func(t *testing.T) {
		api := superuser(grant(orgA, "read"))
		api.status = map[string]int{projects: http.StatusBadGateway}
		session, err := serve(t, api, bySubject{}).Open(t.Context(), callerNamed("dana"), "")
		checkRefused(t, session, err, ErrUnavailable)
	})
}

// TestOrganizationsOfASuperuser has one of their organizations deleted, which leaves the grant.
func TestOrganizationsOfASuperuser(t *testing.T) {
	deleted := uuid.MustParse("dddddddd-0000-4000-8000-00000000000d")
	session := opened(t, superuser(
		grant(orgA, "admin"), grant(deleted, "admin"), grant(orgB, "read"), grant(orgA, "read")))
	checkOrganizations(t, &session.Account, orgA, orgB)
}

// TestOrganizationsOfASuperuserAreBounded has more grants than are looked up. Those that are not
// come without a name: one that is left out counts as gone.
func TestOrganizationsOfASuperuserAreBounded(t *testing.T) {
	grants, ids := []string{grant(orgA, "admin")}, []uuid.UUID{orgA}
	for range 3 * maxNamed {
		id := uuid.New()
		grants, ids = append(grants, grant(id, "read")), append(ids, id)
	}
	want := []Organization{{ID: orgA, Key: "key-a", Name: "Org a"}}
	for _, id := range ids[maxNamed:] {
		want = append(want, Organization{ID: id})
	}
	api := superuser(grants...)
	session := opened(t, api)
	before := len(api.received())
	listed, err := session.Organizations(t.Context())
	if err != nil || !slices.Equal(listed, want) {
		t.Errorf("got %+v, %v", listed, err)
	}
	if sent := len(api.received()) - before; sent != maxNamed {
		t.Errorf("%d requests were sent, want %d", sent, maxNamed)
	}
}

func TestOrganizationsOfASuperuserFailAsAWhole(t *testing.T) {
	path := "/v2/orgs/" + orgB.String()
	for want, api := range map[string]*backend{
		"502":                  {status: map[string]int{path: http.StatusBadGateway}},
		"another organization": {answers: map[string]string{path: organization(orgC)}},
	} {
		t.Run(want, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				api.accounts = superuser(grant(orgA, "admin"), grant(orgB, "read")).accounts
				listed, err := opened(t, api).Organizations(t.Context())
				if listed != nil || !errors.Is(err, ErrUnavailable) ||
					!strings.Contains(err.Error(), want) {
					t.Errorf("got %+v, %v, want an error that says %q", listed, err, want)
				}
			})
		})
	}
}

func TestOpenAsksToChooseAnOrganization(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		answer := me(
			"dana",
			notSuperuser,
			grant(
				orgB,
				"read",
			),
			grant(orgA, "admin"),
			grant(orgB, "write"),
			grant(orgC, "no_access"),
		)
		client := serve(t, member(answer, orgA, orgB, orgC), bySubject{})
		session, err := client.Open(t.Context(), callerNamed("dana"), "")
		choose, ok := errors.AsType[*ChooseOrganizationError](err)
		if session != nil || !ok || !slices.Equal(choose.Organizations, []uuid.UUID{orgB, orgA}) {
			t.Fatalf("got %v, %v", session, err)
		}
		if !strings.Contains(err.Error(), orgA.String()) ||
			!strings.Contains(err.Error(), orgB.String()) {
			t.Errorf("the error does not say what to choose from: %v", err)
		}
		checkKnown(t, err, true)
		// What the member can choose from is known without a session.
		account := choose.Account
		if account.Member() == nil || account.Member().Name != "dana" ||
			len(account.Grants()) != 4 {
			t.Errorf("the account is %+v with the grants %+v", account.Member(), account.Grants())
		}
		checkOrganizations(t, account, orgA, orgB, orgC)
		if strings.Contains(fmt.Sprintf("%v %+v", err, err), "dana") {
			t.Errorf("the error names the member: %+v", err)
		}
	})
}

// checkOrganizations checks which organizations the Permit API lists for an account.
func checkOrganizations(t *testing.T, account *Account, want ...uuid.UUID) {
	t.Helper()
	listed, err := account.Organizations(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != len(want) {
		t.Fatalf("the organizations are %+v", listed)
	}
	for i, id := range want {
		letter := id.String()[:1]
		if listed[i] != (Organization{ID: id, Key: "key-" + letter, Name: "Org " + letter}) {
			t.Errorf("the organization %d is %+v", i, listed[i])
		}
	}
}

func TestOrganizationsOfASession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := member(
			me("dana", notSuperuser, grant(orgA, "admin"), grant(orgB, "read")), orgA, orgB)
		client := serve(t, api, bySubject{})
		session, err := client.Open(t.Context(), callerNamed("dana"), orgB.String())
		if err != nil {
			t.Fatal(err)
		}
		checkOrganizations(t, &session.Account, orgA, orgB)

		api.status = map[string]int{"/v2/orgs": http.StatusBadGateway}
		if _, err := session.Organizations(t.Context()); !errors.Is(err, ErrUnavailable) {
			t.Errorf("the error is %v", err)
		}
	})
}

// TestOpenAnOrganizationThatTheBackendDoesNotKnowOfYet has a member whose grant in B is new. The
// backend uses A and does not say so, or finds none when B is the first one of the member.
func TestOpenAnOrganizationThatTheBackendDoesNotKnowOfYet(t *testing.T) {
	inA, inB := grant(orgA, "admin"), grant(orgB, "admin")
	for _, tt := range []struct {
		name, asked string
		grants      []string
		known       []uuid.UUID
	}{
		{"asked for", orgB.String(), []string{inA, inB}, []uuid.UUID{orgA}},
		{"in place of another", "", []string{inB}, []uuid.UUID{orgA}},
		{"the first", "", []string{inB}, nil},
		{"the first, asked for", orgB.String(), []string{inB}, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			api := member(me("dana", notSuperuser, tt.grants...), tt.known...)
			session, err := serve(t, api, bySubject{}).
				Open(t.Context(), callerNamed("dana"), tt.asked)
			checkRefused(t, session, err, ErrOrganizationNotActive)
		})
	}
}

// TestOpenNeedsTheIDOfAnOrganization has answers without one, which must not match each other.
func TestOpenNeedsTheIDOfAnOrganization(t *testing.T) {
	api := member(me("dana", notSuperuser, `{"object_type": "org", "access_level": "read"}`), orgA)
	api.active = `{"key": "key-a", "name": "Org a"}`
	session, err := serve(t, api, bySubject{}).Open(t.Context(), callerNamed("dana"), "")
	checkRefused(t, session, err, ErrNoOrganization)
}

// TestOpenByStatus has a backend that refuses one of the requests that open a session.
func TestOpenByStatus(t *testing.T) {
	const (
		memberPath = "/v2/members/me"
		orgPath    = "/v2/orgs/active/org"
		keyPath    = "/v2/api-key/scope"
	)
	apiKey, err := credentials.NewAPIKey(logging.NewSecret(tokenOf("key")))
	if err != nil {
		t.Fatal(err)
	}
	dana := callerNamed("dana")
	tests := []struct {
		path   string
		caller *oauth.Caller
		status int
		want   error
	}{
		{memberPath, dana, http.StatusUnauthorized, ErrSignInFirst},
		{memberPath, dana, http.StatusTooManyRequests, ErrUnavailable},
		{memberPath, dana, http.StatusInternalServerError, ErrUnavailable},
		{memberPath, dana, http.StatusNotFound, ErrUnavailable},
		{orgPath, dana, http.StatusUnauthorized, ErrCredentialRefused},
		{orgPath, dana, http.StatusForbidden, ErrOrganizationNotActive},
		{orgPath, dana, http.StatusNotFound, ErrOrganizationNotActive},
		{orgPath, dana, http.StatusBadGateway, ErrUnavailable},
		{keyPath, nil, http.StatusUnauthorized, ErrCredentialRefused},
		{keyPath, nil, http.StatusForbidden, ErrCredentialRefused},
		{keyPath, nil, http.StatusServiceUnavailable, ErrUnavailable},
		{keyPath, nil, http.StatusNotFound, ErrUnavailable},
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s %d", tt.path, tt.status), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				api := &backend{
					accounts: map[string]account{
						tokenOf("dana"): {
							me:   me("dana", notSuperuser, grant(orgA, "admin")),
							orgs: []uuid.UUID{orgA},
						},
						tokenOf("key"): {scope: scope(orgA), orgs: []uuid.UUID{orgA}},
					},
					status: map[string]int{tt.path: tt.status},
				}
				var source credentials.Source = apiKey
				if tt.caller != nil {
					source = bySubject{}
				}
				session, err := serve(t, api, source).Open(t.Context(), tt.caller, "")
				checkRefused(t, session, err, tt.want)
				checkKnown(t, err, tt.path == orgPath)
				first := tt.path == memberPath && tt.status == http.StatusUnauthorized
				if errors.Is(err, ErrSignInFirst) != first {
					t.Errorf("the error tells to sign in first, or does not: %v", err)
				}
			})
		})
	}
}

// TestOpenAnOrganizationThatIsGone has a member ask for the only organization that they have a
// grant in, which is not there any more. TestOpenByStatus asks for none.
func TestOpenAnOrganizationThatIsGone(t *testing.T) {
	api := member(me("dana", notSuperuser, grant(orgA, "admin")), orgA)
	api.status = map[string]int{"/v2/orgs/active/org": http.StatusNotFound}
	client := serve(t, api, bySubject{})
	session, err := client.Open(t.Context(), callerNamed("dana"), orgA.String())
	checkRefused(t, session, err, ErrOrganizationNotActive)
}

func scope(org uuid.UUID) string {
	return fmt.Sprintf(`{"organization_id": %q, "project_id": "22222222000040008000000000000002",
		"environment_id": null}`, hex(org))
}

func TestOpenWithAnAPIKey(t *testing.T) {
	source, err := credentials.NewAPIKey(logging.NewSecret(tokenOf("key")))
	if err != nil {
		t.Fatal(err)
	}
	for name, asked := range map[string]string{"none asked for": "", "its own": orgA.String()} {
		t.Run(name, func(t *testing.T) {
			api := &backend{accounts: map[string]account{
				tokenOf("key"): {scope: scope(orgA), orgs: []uuid.UUID{orgA}},
			}}
			session, err := serve(t, api, source).Open(t.Context(), nil, asked)
			if err != nil {
				t.Fatal(err)
			}
			if got := session.Organization().ID; got != orgA || session.Member() != nil {
				t.Errorf("the organization is %s, the member %+v", got, session.Member())
			}
			got := session.Grants()
			if len(got) != 1 || got[0].OrganizationID != orgA || got[0].ObjectType != "project" ||
				got[0].ProjectID.String() != "22222222-0000-4000-8000-000000000002" {
				t.Errorf("the grants are %+v", got)
			}
			if err := session.Get(t.Context(), &struct{}{}, nil, "v2", "echo"); err != nil {
				t.Error(err)
			}
			if got := api.received(); len(got) != 2 || got[1].org != orgA.String() {
				t.Errorf("one request should open a session: %+v", got)
			}
		})
	}
}

func TestOpenSaysWhatAnAPIKeyIsFor(t *testing.T) {
	source, err := credentials.NewAPIKey(logging.NewSecret(tokenOf("key")))
	if err != nil {
		t.Fatal(err)
	}
	const id = `"22222222000040008000000000000002"`
	for want, ids := range map[string][2]string{
		"org": {"null", "null"}, "project": {id, "null"}, "env": {id, id},
	} {
		api := &backend{accounts: map[string]account{tokenOf("key"): {
			scope: fmt.Sprintf(`{"organization_id": %q, "project_id": %s, "environment_id": %s}`,
				hex(orgA), ids[0], ids[1]),
			orgs: []uuid.UUID{orgA},
		}}}
		session, err := serve(t, api, source).Open(t.Context(), nil, "")
		if err != nil {
			t.Fatal(err)
		}
		if got := session.Grants(); len(got) != 1 || got[0].ObjectType != want {
			t.Errorf("the grants are %+v, want one for %s", got, want)
		}
	}
}

func TestOpenRefusesAnAPIKey(t *testing.T) {
	source, err := credentials.NewAPIKey(logging.NewSecret(tokenOf("key")))
	if err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		asked, scope string
		want         error
	}{
		"another organization": {orgB.String(), scope(orgA), ErrOrganizationNotGranted},
		"the nil id":           {uuid.Nil().String(), scope(orgA), ErrOrganizationNotGranted},
		"no organization":      {"", `{}`, ErrUnavailable},
		"nothing readable":     {"", answerMarker, ErrUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			api := &backend{accounts: map[string]account{
				tokenOf("key"): {scope: tt.scope, orgs: []uuid.UUID{orgA, orgB}},
			}}
			session, err := serve(t, api, source).Open(t.Context(), nil, tt.asked)
			checkRefused(t, session, err, tt.want)
		})
	}
}

// TestOpenPassesOnTheErrorOfTheCredentials checks that a refused exchange does not read as a
// member who never signed in, and that nothing is sent without a credential.
func TestOpenPassesOnTheErrorOfTheCredentials(t *testing.T) {
	apiKey, err := credentials.NewAPIKey(logging.NewSecret(tokenOf("key")))
	if err != nil {
		t.Fatal(err)
	}
	api := member(me("dana", notSuperuser, grant(orgA, "admin")), orgA)
	session, err := serve(t, api, apiKey).Open(t.Context(), callerNamed("dana"), "")
	checkRefused(t, session, err, ErrCredentialRefused)
	if got := api.received(); errors.Is(err, ErrSignInFirst) || len(got) != 0 {
		t.Errorf("the error is %v and the backend received %+v", err, got)
	}
}

// sourceFunc is a source of credentials whose answer a test can change.
type sourceFunc func() (logging.Secret, error)

func (f sourceFunc) Token(context.Context, *oauth.Caller) (logging.Secret, error) {
	return f()
}

func (sourceFunc) Refused(*oauth.Caller, logging.Secret) bool { return false }

// TestGetAsksForTheCredentialEachTime has a sign-in that ends after the session was opened.
func TestGetAsksForTheCredentialEachTime(t *testing.T) {
	ended := false
	api := member(me("dana", notSuperuser, grant(orgA, "admin")), orgA)
	client := serve(t, api, sourceFunc(func() (logging.Secret, error) {
		if ended {
			return logging.Secret{}, credentials.ErrRefused
		}
		return logging.NewSecret(tokenOf("dana")), nil
	}))
	session, err := client.Open(t.Context(), callerNamed("dana"), "")
	if err != nil {
		t.Fatal(err)
	}
	ended = true
	before := len(api.received())
	err = session.Get(t.Context(), &struct{}{}, nil, "v2", "echo")
	if !errors.Is(err, ErrCredentialRefused) || len(api.received()) != before {
		t.Errorf("a request was sent after the sign-in ended: %v", err)
	}
}

// TestAnswersOfAnotherOrganization has a member lose the grant in the organization of a session.
// The Permit API runs the next requests in another organization of theirs and does not say so, but
// most of its answers name the organization.
func TestAnswersOfAnotherOrganization(t *testing.T) {
	const path = "/v2/planted"
	item := func(id uuid.UUID) string {
		return fmt.Sprintf(`{"organization_id": %q, "id": 1}`, hex(id))
	}
	logged := func(id uuid.UUID) string {
		return fmt.Sprintf(`{"org_id": %q, "id": 1}`, hex(id))
	}
	for answer, refused := range map[string]bool{
		item(orgA): false,
		item(orgB): true,
		"[" + item(orgA) + "," + item(orgA) + "]":             false,
		"[" + item(orgA) + "," + item(orgB) + "]":             true,
		`{"data": [` + item(orgA) + `], "total_count": 1}`:    false,
		`{"data": [` + item(orgA) + "," + item(orgB) + `]}`:   true,
		fmt.Sprintf(`{"organization_id": %q}`, orgA.String()): false,
		`{"organization_id": "no id"}`:                        true,
		// The logs name it org_id.
		logged(orgB):                       true,
		`{"data": [` + logged(orgA) + `]}`: false,
		`{"data": [` + logged(orgA) + "," + logged(orgB) + `]}`: true,
		// These say nothing of the organization.
		`{"organization_id": null}`:        false,
		`{"data": [{"org_id": null}]}`:     false,
		`{"id": 1, "data": "text"}`:        false,
		`[1, null, "text"]`:                false,
		`{"grants": [` + item(orgB) + `]}`: false,
		`{"parent": ` + item(orgB) + `}`:   false,
	} {
		api := member(me("dana", notSuperuser, grant(orgA, "admin")), orgA)
		api.answers = map[string]string{path: answer}
		session, err := serve(t, api, bySubject{}).Open(t.Context(), callerNamed("dana"), "")
		if err != nil {
			t.Fatal(err)
		}
		var got json.RawMessage
		err = session.Get(t.Context(), &got, nil, "v2", "planted")
		if refused && (!errors.Is(err, ErrUnavailable) || got != nil) {
			t.Errorf("%s gave %s, %v", answer, got, err)
		}
		if !refused && (err != nil || string(got) != answer) {
			t.Errorf("%s gave %s, %v", answer, got, err)
		}
	}
}

// inTurn is a source of credentials that has several for a caller, and gives the next one when one
// was refused.
type inTurn struct {
	names []string
	// refused is how many tokens the client said were refused.
	refused int
}

func (s *inTurn) Token(context.Context, *oauth.Caller) (logging.Secret, error) {
	return logging.NewSecret(tokenOf(s.names[0])), nil
}

func (s *inTurn) Refused(_ *oauth.Caller, token logging.Secret) bool {
	s.refused++
	if len(s.names) == 1 || token.Reveal() != tokenOf(s.names[0]) {
		return false
	}
	s.names = s.names[1:]
	return true
}

// TestARefusedTokenIsReplacedOnce has the Permit API refuse a token that it accepted before, as it
// does with one that was revoked.
func TestARefusedTokenIsReplacedOnce(t *testing.T) {
	for name, tt := range map[string]struct {
		tokens []string
		sent   []string
		want   error
	}{
		"by one that is accepted": {
			[]string{"revoked", "dana"}, []string{"revoked", "dana"}, nil,
		},
		"by one that is refused": {
			[]string{"revoked", "refused", "dana"},
			[]string{"revoked", "refused"},
			ErrCredentialRefused,
		},
		"by none": {[]string{"revoked"}, []string{"revoked"}, ErrCredentialRefused},
	} {
		t.Run(name, func(t *testing.T) {
			api := member(me("dana", notSuperuser, grant(orgA, "admin")), orgA)
			api.accounts[tokenOf("revoked")] = api.accounts[tokenOf("dana")]
			session, err := serve(t, api, &inTurn{names: tt.tokens}).
				Open(t.Context(), callerNamed("dana"), "")
			if err != nil {
				t.Fatal(err)
			}
			delete(api.accounts, tokenOf("revoked"))
			before := len(api.received())

			var got Organization
			err = session.Get(t.Context(), &got, nil, "v2", "echo")
			if !errors.Is(err, tt.want) || (err == nil) != (got.ID == orgA) {
				t.Errorf("got %+v, %v", got, err)
			}
			var sent []string
			for _, request := range api.received()[before:] {
				sent = append(sent, strings.TrimPrefix(request.token, tokenOf("")))
				if request.org != orgA.String() || request.path != "/v2/echo" {
					t.Errorf("a request is %+v", request)
				}
			}
			if !slices.Equal(sent, tt.sent) {
				t.Errorf("the tokens that were sent are %v, want %v", sent, tt.sent)
			}
		})
	}
}

func TestGetErrors(t *testing.T) {
	api := member(me("dana", notSuperuser, grant(orgA, "admin")), orgA)
	api.status = map[string]int{"/v2/gone": 404, "/v2/later": 429, "/v2/out": 401, "/v2/down": 503}
	source := &inTurn{names: []string{"dana"}}
	session, err := serve(t, api, source).Open(t.Context(), callerNamed("dana"), "")
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]error{
		"gone": nil, "later": ErrUnavailable, "out": ErrCredentialRefused, "down": ErrUnavailable,
	} {
		err := session.Get(t.Context(), &struct{}{}, nil, "v2", path)
		status, ok := errors.AsType[*StatusError](err)
		if !ok || status.Code != api.status["/v2/"+path] || (want != nil && !errors.Is(err, want)) {
			t.Errorf("%s gave %v", path, err)
		}
		if want == nil && (errors.Is(err, ErrUnavailable) || errors.Is(err, ErrCredentialRefused)) {
			t.Errorf("%s gave the kind of another error: %v", path, err)
		}
		checkText(t, err)
	}
	if source.refused != 1 {
		t.Errorf("%d answers said that the token was refused, not only the 401", source.refused)
	}
	before := len(api.received())
	left := session.Get(t.Context(), &struct{}{}, nil, "v2", "..")
	if !errors.Is(left, ErrSegment) || len(api.received()) != before {
		t.Errorf("a path that leaves its level gave %v", left)
	}
}

// TestErrorCode checks that a StatusError has the code of the answer, and nothing else that is
// where the code should be.
func TestErrorCode(t *testing.T) {
	long := strings.Repeat("A", 64)
	for name, tt := range map[string]struct{ answer, want string }{
		"a code": {
			`{"error_code": "POLICY_GUARD_PROTECTED", "message": "` + answerMarker + `"}`,
			"POLICY_GUARD_PROTECTED",
		},
		"one letter":       {`{"error_code": "E"}`, "E"},
		"64 characters":    {`{"error_code": "` + long + `"}`, long},
		"65 characters":    {`{"error_code": "` + long + `A"}`, ""},
		"no code":          {`{"detail": "NOT_IT"}`, ""},
		"an empty one":     {`{"error_code": ""}`, ""},
		"lowercase":        {`{"error_code": "not_found"}`, ""},
		"a digit first":    {`{"error_code": "4XX"}`, ""},
		"a line after it":  {`{"error_code": "CODE\n"}`, ""},
		"a sentence":       {`{"error_code": "CODE ` + answerMarker + `"}`, ""},
		"not a string":     {`{"error_code": ["CODE"]}`, ""},
		"nested":           {`{"error": {"error_code": "CODE"}}`, ""},
		"in a list":        {`[{"error_code": "CODE"}]`, ""},
		"not JSON":         {`error_code: CODE`, ""},
		"JSON and no more": {`{"error_code": "CODE"} ` + answerMarker, ""},
		"nothing":          {``, ""},
	} {
		t.Run(name, func(t *testing.T) {
			api := &script{answers: []answer{body(403, nil, strings.NewReader(tt.answer))}}
			err := sessionOver(t, api, bySubject{}).Get(t.Context(), &struct{}{}, nil, "v2")
			status, ok := errors.AsType[*StatusError](err)
			if !ok || status.Code != 403 || status.ErrorCode != tt.want {
				t.Fatalf("got %#v, want the code %q", err, tt.want)
			}
			if err.Error() != "the Permit API answered with the status 403" {
				t.Errorf("the text is %q", err)
			}
			checkText(t, err)
		})
	}
}

// TestRetryAfter checks that an answer of 429 says when to try again, if the Permit API does.
func TestRetryAfter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		in := func(wait time.Duration) string {
			return time.Now().Add(wait).UTC().Format(http.TimeFormat)
		}
		for header, want := range map[string]time.Duration{
			"": 0, "7": 7 * time.Second, in(time.Minute): time.Minute, "0": 0, "-1": 0, "soon": 0,
			in(-time.Minute): 0,
			// Nobody waits for longer than a day. The last one is 6 seconds once it has
			// overflowed.
			"86401": 0, "18446744080": 0, in(48 * time.Hour): 0,
			"86400": 24 * time.Hour, in(24 * time.Hour): 24 * time.Hour,
		} {
			api := member(me("dana", notSuperuser, grant(orgA, "admin")), orgA)
			api.status = map[string]int{"/v2/later": http.StatusTooManyRequests}
			api.retryAfter = header
			client := newClientWith(t, "http://api.test", bySubject{},
				httptest.NewTestServer(t, api).Client())
			session, err := client.Open(t.Context(), callerNamed("dana"), "")
			if err != nil {
				t.Fatal(err)
			}
			err = session.Get(t.Context(), &struct{}{}, nil, "v2", "later")
			status, ok := errors.AsType[*StatusError](err)
			if !ok || !errors.Is(err, ErrUnavailable) || status.RetryAfter != want {
				t.Errorf("Retry-After %q gave %+v, want %s", header, status, want)
			}
		}
	})
}

// TestSpans checks that each request has a span in the trace of its call, which says how it went
// and nothing of what it was about.
func TestSpans(t *testing.T) {
	spans := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spans))
	ctx, call := provider.Tracer("").Start(t.Context(), "call")
	defer call.End()
	api := member(me("dana", notSuperuser, grant(orgA, "admin")), orgA)
	api.status = map[string]int{
		"/v2/planted": http.StatusBadGateway, "/v2/refused": http.StatusBadRequest,
	}
	session, err := serve(t, api, bySubject{}).Open(ctx, callerNamed("dana"), orgA.String())
	if err != nil {
		t.Fatal(err)
	}
	query := url.Values{"planted": {"planted"}}
	for _, path := range []string{"planted", "refused"} {
		if err := session.Get(ctx, &struct{}{}, query, "v2", path); err == nil {
			t.Errorf("the request for %s gave no error", path)
		}
	}
	gone, leave := context.WithCancel(ctx)
	leave()
	if err := session.Get(gone, &struct{}{}, query, "v2", "planted"); err == nil {
		t.Error("a request without an answer gave no error")
	}
	ended := spans.GetSpans()
	if len(ended) != 5 {
		t.Fatalf("%d spans, want one for each of 5 requests", len(ended))
	}
	for i, wantStatus := range []int{200, 200, 502, 400, 0} {
		span := ended[i]
		want := []attribute.KeyValue{attribute.String("http.request.method", "GET")}
		if wantStatus != 0 {
			want = append(want, attribute.Int("http.response.status_code", wantStatus))
		}
		if span.Name != "Permit API GET" || !slices.Equal(span.Attributes, want) ||
			len(span.Events) > 0 || span.Status.Description != "" {
			t.Errorf("the span is %+v", span)
		}
		if failed := span.Status.Code == codes.Error; failed != (wantStatus != 200) {
			t.Errorf("status %d gave a span with %v", wantStatus, span.Status)
		}
		if span.SpanContext.TraceID() != call.SpanContext().TraceID() {
			t.Error("the span is not in the trace of the call")
		}
	}
}

// TestARequestHasADeadline has a server that does not answer.
func TestARequestHasADeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		hanging := httptest.NewTestServer(t, http.HandlerFunc(
			func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
		client := newClientWith(t, "http://api.test", bySubject{}, hanging.Client())
		begun := time.Now()
		session, err := client.Open(t.Context(), callerNamed("dana"), "")
		took := time.Since(begun)
		checkRefused(t, session, err, ErrUnavailable)
		if took != 10*time.Second || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("after %s the error is %v", took, err)
		}
	})
}

// TestGetIsBounded has servers that answer too much or send the client elsewhere.
func TestGetIsBounded(t *testing.T) {
	elsewhere := make(chan string, 1)
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		elsewhere <- r.Header.Get("Authorization")
	}))
	t.Cleanup(other.Close)

	for name, handler := range map[string]http.HandlerFunc{
		"long": func(w http.ResponseWriter, _ *http.Request) {
			// It is right in everything but its length.
			_, _ = io.WriteString(w, me("dana", notSuperuser, grant(orgA, "admin"))+
				strings.Repeat(" ", maxAnswerBytes))
		},
		"elsewhere": http.RedirectHandler(other.URL, http.StatusTemporaryRedirect).ServeHTTP,
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(handler)
			t.Cleanup(server.Close)
			client := newClientWith(t, server.URL, bySubject{}, &http.Client{})
			session, err := client.Open(t.Context(), callerNamed("dana"), "")
			checkRefused(t, session, err, ErrUnavailable)
		})
	}
	if len(elsewhere) > 0 {
		t.Errorf("another host received the authorization %q", <-elsewhere)
	}
}

// TestMembersDoNotMix opens sessions of two members at the same time, through an HTTP client that
// keeps cookies.
func TestMembersDoNotMix(t *testing.T) {
	api := &backend{accounts: map[string]account{
		tokenOf("dana"): {
			me:   me("dana", notSuperuser, grant(orgA, "admin")),
			orgs: []uuid.UUID{orgA},
		},
		tokenOf("noam"): {
			me:   me("noam", notSuperuser, grant(orgB, "admin")),
			orgs: []uuid.UUID{orgB},
		},
	}}
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := newClientWith(t, server.URL, bySubject{}, &http.Client{Jar: jar})

	var group sync.WaitGroup
	for i := range 40 {
		name, org := "dana", orgA
		if i%2 == 1 {
			name, org = "noam", orgB
		}
		group.Go(func() {
			session, err := client.Open(t.Context(), callerNamed(name), "")
			if err != nil {
				t.Error(err)
				return
			}
			var used struct{ ID uuid.UUID }
			err = session.Get(t.Context(), &used, url.Values{"page": {"1"}}, "v2", "echo")
			if err != nil || used.ID != org || session.Member().Name != name {
				t.Errorf("%s got the member %+v in %s, %v", name, session.Member(), used.ID, err)
			}
		})
	}
	group.Wait()
	for _, r := range api.received() {
		if r.cookie != "" {
			t.Fatalf("a cookie was sent: %+v", r)
		}
	}
}

// TestWhetherMCPIsOn has an owner who turns MCP on and off while a session is open. Confirm sees
// it, and a Permit API that does not say it counts as off.
func TestWhetherMCPIsOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := member(me("dana", notSuperuser, grant(orgA, "admin")), orgA)
		client := serve(t, api, bySubject{})
		answer := func(field string) string {
			return fmt.Sprintf(`{"id": %q, "key": "key-a", "name": "Org a"%s}`, hex(orgA), field)
		}
		api.active = answer("")
		session, err := client.Open(t.Context(), callerNamed("dana"), "")
		if err != nil {
			t.Fatal(err)
		}
		for _, tt := range []struct {
			field string
			want  bool
		}{
			{"", false},
			{`, "mcp_enabled": true`, true},
			{`, "mcp_enabled": false`, false},
			{`, "mcp_enabled": true`, true},
			{`, "mcp_enabled": null`, false},
			{`, "mcp_enabled": true`, true},
			// It is not what it was when the session was opened, or confirmed before.
			{"", false},
		} {
			api.active = answer(tt.field)
			if err := session.Confirm(t.Context()); err != nil {
				t.Fatal(err)
			}
			if got := session.Organization().MCPEnabled; got != tt.want {
				t.Errorf("with %q MCP is on: %t", tt.field, got)
			}
		}
	})
}
