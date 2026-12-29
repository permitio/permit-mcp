package permitapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/permitio/permit-mcp/v2/internal/credentials"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// The environments of the stage: shop has prod and staging, and blog has a prod too.
var (
	shop        = uuid.MustParse("5a5a5a5a-0000-4000-8000-000000000001")
	blog        = uuid.MustParse("b1b1b1b1-0000-4000-8000-000000000002")
	shopProd    = uuid.MustParse("e1e1e1e1-0000-4000-8000-000000000003")
	shopStaging = uuid.MustParse("e2e2e2e2-0000-4000-8000-000000000004")
	blogProd    = uuid.MustParse("e3e3e3e3-0000-4000-8000-000000000005")
)

const shopProdKey, shopProdLookup = "/v2/api-key/shop/prod", "/v2/projects/shop/envs/prod"

// stage has a Permit API that gives the keys of environments, and a PDP that is asked with them.
type stage struct {
	client *Client
	pdp    *PDP

	mu sync.Mutex
	// now is the time that the cache of keys goes by.
	now time.Time
	// permit answers the requests for a key or an environment. It is answerKey at first.
	permit func(received) (int, string)
	// decide answers the questions. It allows everything at first.
	decide http.HandlerFunc
	// asked are the requests for a key or an environment, and used the keys that the PDP got.
	asked []received
	used  []string
}

// byCaller is a stand-in for the credentials: one for each caller, and one for the server.
type byCaller struct{}

func (byCaller) Token(_ context.Context, caller *oauth.Caller) (logging.Secret, error) {
	return logging.NewSecret(callerToken(caller)), nil
}

func (byCaller) Refused(*oauth.Caller, logging.Secret) bool { return false }

func callerToken(caller *oauth.Caller) string {
	if caller == nil {
		return tokenOf("server")
	}
	return tokenOf(caller.Subject + "@" + caller.Issuer)
}

// newStage returns a stage whose Permit API knows accounts besides dana, who is in A and B. Its
// servers are in memory, so that a test can run it in a synctest bubble.
func newStage(t *testing.T, source credentials.Source, accounts map[string]account) *stage {
	t.Helper()
	s := &stage{
		now: time.Now(), permit: answerKey,
		decide: answeringWith(http.StatusOK, `{"allow": true}`),
	}
	api := &backend{accounts: map[string]account{callerToken(callerNamed("dana")): {
		me:   me("dana", notSuperuser, grant(orgA, "admin"), grant(orgB, "admin")),
		orgs: []uuid.UUID{orgA, orgB},
	}}}
	maps.Copy(api.accounts, accounts)
	permit := httptest.NewTestServer(t, http.HandlerFunc(func(
		w http.ResponseWriter, r *http.Request,
	) {
		if !strings.HasPrefix(r.URL.Path, "/v2/projects/") &&
			(!strings.HasPrefix(r.URL.Path, "/v2/api-key/") || r.URL.Path == "/v2/api-key/scope") {
			api.ServeHTTP(w, r)
			return
		}
		got := received{
			path: r.URL.Path, token: strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "),
			org: r.Header.Get("X-Permit-Active-Org-Id"),
		}
		s.mu.Lock()
		s.asked = append(s.asked, got)
		answer := s.permit
		s.mu.Unlock()
		status, body := answer(got)
		answeringWith(status, body)(w, r)
	}))
	decide := httptest.NewTestServer(t, http.HandlerFunc(func(
		w http.ResponseWriter, r *http.Request,
	) {
		s.mu.Lock()
		s.used = append(s.used, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		answer := s.decide
		s.mu.Unlock()
		answer(w, r)
	}))

	// Client sends every request to its server, whatever the host is.
	s.client = newClientWith(t, "http://api.permit.test", source, permit.Client())
	pdp, err := NewPDP("http://pdp.permit.test", decide.Client())
	if err != nil {
		t.Fatal(err)
	}
	pdp.keys.now = func() time.Time {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.now
	}
	s.pdp = pdp
	return s
}

// change changes the stage while its servers run.
func (s *stage) change(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f()
}

func (s *stage) session(t *testing.T, caller *oauth.Caller, organization uuid.UUID) *Session {
	t.Helper()
	session, err := s.client.Open(t.Context(), caller, organization.String())
	if err != nil {
		t.Fatal(err)
	}
	return session
}

// ask asks the PDP one question about the environment, as a tool does.
func (s *stage) ask(t *testing.T, session *Session, project, environment string) error {
	t.Helper()
	decider, err := s.pdp.Open(t.Context(), session, project, environment)
	if err != nil {
		if decider != nil {
			t.Errorf("a Decider came with the error %v", err)
		}
		return err
	}
	_, err = decider.Check(t.Context(), Question{User: "dana", Action: "read", Resource: document})
	return err
}

// checkSent checks which paths of the Permit API were requested since the last check, and which
// keys the PDP got.
func (s *stage) checkSent(t *testing.T, paths, keys []string) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	requested := make([]string, len(s.asked))
	for i, r := range s.asked {
		requested[i] = r.path
	}
	if !slices.Equal(requested, paths) {
		t.Errorf("the Permit API got requests for %q, want %q", requested, paths)
	}
	if !slices.Equal(s.used, keys) {
		t.Errorf("the PDP got the keys %q, want %q", s.used, keys)
	}
	s.asked, s.used = nil, nil
}

// environmentKey is the key that the Permit API gives to token. It names all that it is for.
func environmentKey(token string, organization uuid.UUID, project, environment string) string {
	return strings.Join([]string{token, organization.String()[:1], project, environment}, "_")
}

// danasKey is the key that the Permit API gives to dana in A.
func danasKey(project, environment string) string {
	return environmentKey(callerToken(callerNamed("dana")), orgA, project, environment)
}

// answerKey is what the Permit API answers to a request for a key or an environment that it has.
func answerKey(r received) (int, string) {
	organization := uuid.MustParse(r.org)
	segments := strings.Split(r.path, "/")
	if segments[2] == "api-key" {
		return http.StatusOK, keyAnswer(quoted(organization), "null", "null",
			strconv.Quote(environmentKey(r.token, organization, segments[3], segments[4])))
	}
	project, environment := shop, shopProd
	switch segments[3] + "/" + segments[5] {
	case "shop/staging":
		environment = shopStaging
	case "blog/prod":
		project, environment = blog, blogProd
	}
	return http.StatusOK, environmentAnswer(
		quoted(organization), quoted(project), quoted(environment))
}

func quoted(id uuid.UUID) string {
	return strconv.Quote(hex(id))
}

// keyAnswer is the answer with a key. Each argument is the JSON of a field.
func keyAnswer(organization, project, environment, secret string) string {
	return fmt.Sprintf(`{"organization_id": %s, "project_id": %s, "environment_id": %s,
		"object_type": "env", "access_level": "admin", "owner_type": "pdp_config", "name": null,
		"id": "33333333000040008000000000000003", "secret": %s, "created_by_member": null,
		"created_at": "2026-01-01T00:00:00+00:00", "last_used_at": null, "env": null,
		"project": null}`, organization, project, environment, secret)
}

// environmentAnswer is the answer with an environment. Each argument is the JSON of a field.
func environmentAnswer(organization, project, environment string) string {
	return fmt.Sprintf(`{"key": "prod", "id": %s, "organization_id": %s, "project_id": %s,
		"created_at": "2026-01-01T00:00:00+00:00", "updated_at": "2026-01-01T00:00:00+00:00",
		"name": "Production", "description": null, "settings": null}`,
		environment, organization, project)
}

func answering(status int, body string) func(received) (int, string) {
	return func(received) (int, string) { return status, body }
}

func TestAKeyIsKeptForFiveMinutes(t *testing.T) {
	s := newStage(t, byCaller{}, nil)
	dana := s.session(t, callerNamed("dana"), orgA)
	start := s.now
	for _, step := range []struct {
		after   time.Duration
		fetches bool
	}{
		{0, true},
		{0, false},
		{3 * time.Minute, false},
		// Its use a moment ago does not make it last longer.
		{5*time.Minute - 1, false},
		{5 * time.Minute, true},
		{10*time.Minute - 1, false},
		{10 * time.Minute, true},
	} {
		s.change(func() { s.now = start.Add(step.after) })
		if err := s.ask(t, dana, "shop", "prod"); err != nil {
			t.Fatal(err)
		}
		var paths []string
		if step.fetches {
			paths = []string{shopProdKey}
		}
		s.checkSent(t, paths, []string{danasKey("shop", "prod")})
	}
}

// TestASlowAnswerDoesNotExtendAKey has an answer that takes a while: the member may have lost the
// access right after the request arrived.
func TestASlowAnswerDoesNotExtendAKey(t *testing.T) {
	s := newStage(t, byCaller{}, nil)
	dana := s.session(t, callerNamed("dana"), orgA)
	start := s.now
	s.permit = func(r received) (int, string) {
		s.change(func() { s.now = s.now.Add(9 * time.Second) })
		return answerKey(r)
	}
	if err := s.ask(t, dana, "shop", "prod"); err != nil {
		t.Fatal(err)
	}
	s.change(func() { s.now = start.Add(5 * time.Minute) })
	if err := s.ask(t, dana, "shop", "prod"); err != nil {
		t.Fatal(err)
	}
	key := danasKey("shop", "prod")
	s.checkSent(t, []string{shopProdKey, shopProdKey}, []string{key, key})
}

// TestKeysDoNotMix has callers, organizations, projects and environments that differ in one thing
// only. Each question names the key that the PDP has to get with it.
func TestKeysDoNotMix(t *testing.T) {
	// A subject is unique at its issuer only.
	otherDana := &oauth.Caller{Issuer: "https://other-idp.test", Subject: "dana"}
	noam := callerNamed("noam")
	answer := me("member", notSuperuser, grant(orgA, "admin"), grant(orgB, "admin"))
	both := []uuid.UUID{orgA, orgB}
	accounts := map[string]account{
		callerToken(noam):      {me: answer, orgs: both},
		callerToken(otherDana): {me: answer, orgs: both},
		callerToken(nil):       {scope: scope(orgA), orgs: both[:1]},
	}
	type place struct {
		session              *Session
		project, environment string
		key                  string
	}
	start := func(t *testing.T) (*stage, []place) {
		t.Helper()
		s := newStage(t, byCaller{}, accounts)
		s.decide = func(w http.ResponseWriter, r *http.Request) {
			var question struct {
				User struct{ Key string }
			}
			if err := json.NewDecoder(r.Body).Decode(&question); err != nil {
				t.Error(err)
			}
			if got := r.Header.Get("Authorization"); got != "Bearer "+question.User.Key {
				t.Errorf("the PDP got %q, want the key %q", got, question.User.Key)
			}
			_, _ = io.WriteString(w, `{"allow": true}`)
		}
		var places []place
		for _, caller := range []*oauth.Caller{callerNamed("dana"), noam, otherDana, nil} {
			for _, organization := range accountOrgs(caller) {
				session := s.session(t, caller, organization)
				for _, project := range []string{"shop", "blog"} {
					for _, environment := range []string{"prod", "staging"} {
						places = append(places, place{
							session, project, environment,
							environmentKey(callerToken(caller), organization, project, environment),
						})
					}
				}
			}
		}
		return s, places
	}
	ask := func(t *testing.T, s *stage, at place) {
		t.Helper()
		decider, err := s.pdp.Open(t.Context(), at.session, at.project, at.environment)
		if err != nil {
			t.Error(err)
			return
		}
		question := Question{User: at.key, Action: "read", Resource: document}
		if _, err = decider.Check(t.Context(), question); err != nil {
			t.Error(err)
		}
	}
	t.Run("in turns", func(t *testing.T) {
		s, places := start(t)
		for range 2 {
			for _, at := range places {
				ask(t, s, at)
			}
		}
		if len(places) != 28 || len(s.asked) != len(places) || len(s.used) != 2*len(places) {
			t.Errorf("%d places took %d fetches for %d questions", len(places), len(s.asked),
				len(s.used))
		}
	})
	t.Run("at the same time", func(t *testing.T) {
		s, places := start(t)
		var group sync.WaitGroup
		for range 4 {
			for _, at := range places {
				group.Go(func() { ask(t, s, at) })
			}
		}
		group.Wait()
		if len(s.used) != 4*len(places) {
			t.Errorf("the PDP got %d questions, want %d", len(s.used), 4*len(places))
		}
	})
}

// accountOrgs are the organizations that a caller of TestKeysDoNotMix has. The server has one key.
func accountOrgs(caller *oauth.Caller) []uuid.UUID {
	if caller == nil {
		return []uuid.UUID{orgA}
	}
	return []uuid.UUID{orgA, orgB}
}

// TestAFetchHoldsUpNoOther has an answer that comes only once another key has been fetched. Were
// that fetch held up, the request that waits for the answer would run into its deadline.
func TestAFetchHoldsUpNoOther(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newStage(t, byCaller{}, nil)
		dana := s.session(t, callerNamed("dana"), orgA)
		waiting, fetched := make(chan struct{}), make(chan struct{})
		s.permit = func(r received) (int, string) {
			if r.path == shopProdKey {
				close(waiting)
				<-fetched
			}
			return answerKey(r)
		}
		var group sync.WaitGroup
		group.Go(func() {
			defer close(fetched)
			<-waiting
			if _, err := s.pdp.Open(t.Context(), dana, "shop", "staging"); err != nil {
				t.Error(err)
			}
		})
		if err := s.ask(t, dana, "shop", "prod"); err != nil {
			t.Error(err)
		}
		group.Wait()
	})
}

// TestOpenWithoutAKey has answers with no key that can be used. No failure is remembered: each
// call asks again, and the one after the last failure gets the key.
func TestOpenWithoutAKey(t *testing.T) {
	secret := strconv.Quote(tokenOf("another"))
	a, project, environment := quoted(orgA), quoted(shop), quoted(shopProd)
	ids := [2]string{shop.String(), shopProd.String()}
	slugs := [2]string{"shop-NAMED", "prod-NAMED"}
	refused := `{"detail": "` + answerMarker + `"}`
	for name, tt := range map[string]struct {
		place  [2]string
		status int
		body   string
		want   error
	}{
		"no access":         {slugs, 403, refused, ErrNoKeyAccess},
		"no environment":    {slugs, 404, refused, ErrEnvironmentNotFound},
		"signed out":        {slugs, 401, refused, ErrCredentialRefused},
		"too many requests": {slugs, 429, refused, ErrUnavailable},
		"an error":          {slugs, 500, refused, ErrUnavailable},
		"unavailable":       {slugs, 503, refused, ErrUnavailable},
		"another organization": {
			slugs, 200, keyAnswer(quoted(orgB), project, environment, secret), ErrUnavailable,
		},
		"no organization": {slugs, 200, `{"secret": ` + secret + `}`, ErrUnavailable},
		"a null organization": {
			slugs, 200, keyAnswer("null", project, environment, secret), ErrUnavailable,
		},
		"another project": {
			ids, 200, keyAnswer(a, quoted(blog), environment, secret), ErrUnavailable,
		},
		"another environment": {
			ids, 200, keyAnswer(a, project, quoted(shopStaging), secret), ErrUnavailable,
		},
		"no secret":     {slugs, 200, `{"organization_id": ` + a + `}`, ErrUnavailable},
		"a null secret": {slugs, 200, keyAnswer(a, project, environment, "null"), ErrUnavailable},
		"an empty secret": {
			slugs, 200, keyAnswer(a, project, environment, `""`), ErrUnavailable,
		},
		"a secret in a list": {
			slugs, 200, keyAnswer(a, project, environment, "["+secret+"]"), ErrUnavailable,
		},
		"null":     {slugs, 200, "null", ErrUnavailable},
		"not JSON": {slugs, 200, "<html>" + answerMarker, ErrUnavailable},
		"cut off": {
			slugs, 200, strings.TrimSuffix(keyAnswer(a, project, environment, secret), "}"),
			ErrUnavailable,
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newStage(t, byCaller{}, nil)
				dana := s.session(t, callerNamed("dana"), orgA)
				path := "/v2/api-key/" + tt.place[0] + "/" + tt.place[1]
				s.permit = answering(tt.status, tt.body)
				for range 2 {
					err := s.ask(t, dana, tt.place[0], tt.place[1])
					checkKind(t, err, tt.want)
					status, ok := errors.AsType[*StatusError](err)
					if passed := tt.status != 200 && tt.status != 403 &&
						tt.status != 404; ok != passed ||
						(ok && status.Code != tt.status) {
						t.Errorf("the status of %v is %+v", err, status)
					}
					s.checkSent(t, tried(path, tt.status), nil)
				}
				s.change(func() { s.permit = answerKey })
				if err := s.ask(t, dana, tt.place[0], tt.place[1]); err != nil {
					t.Error(err)
				}
				s.checkSent(t, []string{path}, []string{danasKey(tt.place[0], tt.place[1])})
			})
		})
	}
}

// tried is path once for each request that Open sends when the answer is status, again and again.
func tried(path string, status int) []string {
	if status == http.StatusTooManyRequests || status >= http.StatusInternalServerError {
		return []string{path, path, path}
	}
	return []string{path}
}

// checkKind checks that err is of the kind want and no other, and that its text holds no key, no
// answer and no name of a project or an environment.
func checkKind(t *testing.T, err, want error) {
	t.Helper()
	for _, kind := range []error{
		ErrNoKeyAccess, ErrEnvironmentNotFound, ErrCredentialRefused, ErrUnavailable,
	} {
		if errors.Is(err, kind) != errors.Is(want, kind) {
			t.Errorf("got %v, want %v", err, want)
		}
	}
	checkText(t, err)
	if strings.Contains(fmt.Sprint(err), "NAMED") {
		t.Errorf("the error names what was asked about: %v", err)
	}
}

// TestOpenAcceptsAKey has answers that name what was asked for in another way.
func TestOpenAcceptsAKey(t *testing.T) {
	secret := tokenOf("accepted")
	named := keyAnswer(quoted(orgA), quoted(shop), quoted(shopProd), strconv.Quote(secret))
	for name, tt := range map[string]struct{ project, environment, body string }{
		"slugs":          {"shop", "prod", named},
		"ids":            {shop.String(), shopProd.String(), named},
		"upper-case ids": {strings.ToUpper(shop.String()), strings.ToUpper(hex(shopProd)), named},
		"ids that it does not name": {
			shop.String(), shopProd.String(),
			keyAnswer(quoted(orgA), "null", "null", strconv.Quote(secret)),
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStage(t, byCaller{}, nil)
			s.permit = answering(http.StatusOK, tt.body)
			dana := s.session(t, callerNamed("dana"), orgA)
			if err := s.ask(t, dana, tt.project, tt.environment); err != nil {
				t.Error(err)
			}
			path := "/v2/api-key/" + tt.project + "/" + tt.environment
			s.checkSent(t, []string{path}, []string{secret})
		})
	}
}

// TestOpenPassesOnAnErrorWithoutAnAnswer has a sign-in that ends and a call that is given up.
func TestOpenPassesOnAnErrorWithoutAnAnswer(t *testing.T) {
	var failure error
	s := newStage(t, sourceFunc(func() (logging.Secret, error) {
		return logging.NewSecret(callerToken(callerNamed("dana"))), failure
	}), nil)
	dana := s.session(t, callerNamed("dana"), orgA)
	failure = credentials.ErrRefused
	checkKind(t, s.ask(t, dana, "shop", "prod"), ErrCredentialRefused)
	s.checkSent(t, nil, nil)

	failure = nil
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	decider, err := s.pdp.Open(ctx, dana, "shop", "prod")
	checkKind(t, err, ErrUnavailable)
	if decider != nil || !errors.Is(err, context.Canceled) {
		t.Errorf("got %v, %v, want that the call was given up", decider, err)
	}
	if err = s.ask(t, dana, "shop", "prod"); err != nil {
		t.Error(err)
	}
	s.checkSent(t, []string{shopProdKey}, []string{danasKey("shop", "prod")})
}

// TestTheRefusalOfThePDPDropsAKey has a PDP that refuses the key, or fails in another way.
func TestTheRefusalOfThePDPDropsAKey(t *testing.T) {
	for name, tt := range map[string]struct {
		decide http.HandlerFunc
		drops  bool
	}{
		"401":        {answeringWith(http.StatusUnauthorized, answerMarker), true},
		"403":        {answeringWith(http.StatusForbidden, answerMarker), true},
		"400":        {answeringWith(http.StatusBadRequest, answerMarker), false},
		"404":        {answeringWith(http.StatusNotFound, answerMarker), false},
		"429":        {answeringWith(http.StatusTooManyRequests, answerMarker), false},
		"500":        {answeringWith(http.StatusInternalServerError, answerMarker), false},
		"unreadable": {answeringWith(http.StatusOK, answerMarker), false},
		"a denial":   {answeringWith(http.StatusOK, `{"allow": false}`), false},
		"slow": {func(_ http.ResponseWriter, r *http.Request) {
			// Only once it has read the question does the server see that nobody waits any more.
			_, _ = io.Copy(io.Discard, r.Body)
			<-r.Context().Done()
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newStage(t, byCaller{}, nil)
				dana := s.session(t, callerNamed("dana"), orgA)
				prod, staging := danasKey("shop", "prod"), danasKey("shop", "staging")
				if err := s.ask(t, dana, "shop", "staging"); err != nil {
					t.Fatal(err)
				}
				s.checkSent(t, []string{"/v2/api-key/shop/staging"}, []string{staging})

				allow := s.decide
				s.change(func() { s.decide = tt.decide })
				err := s.ask(t, dana, "shop", "prod")
				if _, failed := errors.AsType[*PDPError](err); failed == (name == "a denial") {
					t.Errorf("the error is %v", err)
				}
				checkText(t, err)
				// The same call does not try again.
				s.checkSent(t, []string{shopProdKey}, []string{prod})

				s.change(func() { s.decide = allow })
				for _, environment := range []string{"prod", "staging"} {
					if err := s.ask(t, dana, "shop", environment); err != nil {
						t.Error(err)
					}
				}
				var paths []string
				if tt.drops {
					paths = []string{shopProdKey}
				}
				s.checkSent(t, paths, []string{prod, staging})
			})
		})
	}
}

// TestAnOldDeciderDropsNoNewKey has a key that was rotated, and a Decider that still has it.
func TestAnOldDeciderDropsNoNewKey(t *testing.T) {
	const oldKey, newKey = "permit_key_FAKE-old", "permit_key_FAKE-new"
	s := newStage(t, byCaller{}, nil)
	dana := s.session(t, callerNamed("dana"), orgA)
	s.permit = answering(200, keyAnswer(quoted(orgA), "null", "null", strconv.Quote(oldKey)))
	s.decide = func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer "+oldKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = io.WriteString(w, `{"allow": true}`)
	}
	old, err := s.pdp.Open(t.Context(), dana, "shop", "prod")
	if err != nil {
		t.Fatal(err)
	}
	s.change(func() {
		s.now = s.now.Add(5 * time.Minute)
		s.permit = answering(200, keyAnswer(quoted(orgA), "null", "null", strconv.Quote(newKey)))
	})
	if err = s.ask(t, dana, "shop", "prod"); err != nil {
		t.Fatal(err)
	}
	allowed, err := old.Check(t.Context(), Question{User: "dana", Action: "read"})
	if failed := checkUndecided(t, allowed, err); failed.Status != http.StatusUnauthorized {
		t.Errorf("the status is %d", failed.Status)
	}
	if err = s.ask(t, dana, "shop", "prod"); err != nil {
		t.Error(err)
	}
	s.checkSent(t, []string{shopProdKey, shopProdKey}, []string{newKey, oldKey, newKey})
}

// newServerStage returns a stage of a server that acts with one API key, and a session of it. The
// key is for an organization, a project or an environment, as project and environment say.
func newServerStage(t *testing.T, project, environment string) (*stage, *Session) {
	t.Helper()
	own, err := credentials.NewAPIKey(logging.NewSecret(tokenOf("server")))
	if err != nil {
		t.Fatal(err)
	}
	s := newStage(t, own, serverAccount(project, environment))
	return s, s.session(t, nil, orgA)
}

func serverAccount(project, environment string) map[string]account {
	return map[string]account{tokenOf("server"): {
		scope: fmt.Sprintf(`{"organization_id": %s, "project_id": %s, "environment_id": %s}`,
			quoted(orgA), project, environment),
		orgs: []uuid.UUID{orgA},
	}}
}

// TestTheKeyOfTheServer has a server with an API key, which it asks the PDP with if it is the key
// of the environment. Else it fetches the key, as for a member.
func TestTheKeyOfTheServer(t *testing.T) {
	lookup := func(project, environment string) string {
		return "/v2/projects/" + project + "/envs/" + environment
	}
	id := func(id uuid.UUID) string { return id.String() }
	upper := func(id uuid.UUID) string { return strings.ToUpper(id.String()) }
	for name, tt := range map[string]struct {
		// scope is "org", "project" or "env": what of shop and prod the key is for.
		scope                string
		project, environment string
		// lookups are the requests for the ids of the environment.
		lookups []string
		own     bool
	}{
		"ids":               {"env", id(shop), id(shopProd), nil, true},
		"upper-case ids":    {"env", upper(shop), upper(shopProd), nil, true},
		"ids of hex digits": {"env", hex(shop), hex(shopProd), nil, true},
		"slugs":             {"env", "shop", "prod", []string{shopProdLookup}, true},
		"a slug and an id": {
			"env", "shop", id(shopProd), []string{lookup("shop", id(shopProd))}, true,
		},
		"an id and a slug": {
			"env", id(shop), "prod", []string{lookup(id(shop), "prod")}, true,
		},
		"another environment": {"env", id(shop), id(shopStaging), nil, false},
		"another project":     {"env", id(blog), id(shopProd), nil, false},
		"the slug of another environment": {
			"env", "shop", "staging", []string{lookup("shop", "staging")}, false,
		},
		"the slug of another project": {
			"env", "blog", "prod", []string{lookup("blog", "prod")}, false,
		},
		"the nil ids":            {"env", id(uuid.Nil()), id(uuid.Nil()), nil, false},
		"a project key, ids":     {"project", id(shop), id(shopProd), nil, false},
		"a project key, slugs":   {"project", "shop", "prod", nil, false},
		"a project key, nil id":  {"project", id(shop), id(uuid.Nil()), nil, false},
		"an organization's, ids": {"org", id(shop), id(shopProd), nil, false},
		"an organization's, slugs": {
			"org", "shop", "prod", nil, false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			project, environment := "null", "null"
			if tt.scope != "org" {
				project = quoted(shop)
			}
			if tt.scope == "env" {
				environment = quoted(shopProd)
			}
			s, server := newServerStage(t, project, environment)
			paths, key := tt.lookups, tokenOf("server")
			if !tt.own {
				paths = append(paths, "/v2/api-key/"+tt.project+"/"+tt.environment)
				key = environmentKey(key, orgA, tt.project, tt.environment)
			}
			if err := s.ask(t, server, tt.project, tt.environment); err != nil {
				t.Fatal(err)
			}
			s.checkSent(t, paths, []string{key})
			if kept := len(s.pdp.keys.kept); (kept == 0) != tt.own {
				t.Errorf("%d keys are kept", kept)
			}
			// A fetched key is kept. It also spares the lookup.
			if !tt.own {
				paths = nil
			}
			if err := s.ask(t, server, tt.project, tt.environment); err != nil {
				t.Fatal(err)
			}
			s.checkSent(t, paths, []string{key})
		})
	}
}

// TestTheKeyOfTheServerNeedsTheIDs has lookups that do not say that it is the environment of the
// key. The key of the environment is then fetched.
func TestTheKeyOfTheServerNeedsTheIDs(t *testing.T) {
	a, project, environment := quoted(orgA), quoted(shop), quoted(shopProd)
	for name, body := range map[string]string{
		"no organization":     environmentAnswer("null", project, environment),
		"another project":     environmentAnswer(a, quoted(blog), environment),
		"no project":          environmentAnswer(a, "null", environment),
		"another environment": environmentAnswer(a, project, quoted(shopStaging)),
		"no environment":      environmentAnswer(a, project, "null"),
		"nothing":             "{}",
		"null":                "null",
	} {
		t.Run(name, func(t *testing.T) {
			s, server := newServerStage(t, project, environment)
			s.permit = func(r received) (int, string) {
				if r.path == shopProdLookup {
					return http.StatusOK, body
				}
				return answerKey(r)
			}
			if err := s.ask(t, server, "shop", "prod"); err != nil {
				t.Fatal(err)
			}
			s.checkSent(t, []string{shopProdLookup, shopProdKey},
				[]string{environmentKey(tokenOf("server"), orgA, "shop", "prod")})
		})
	}
}

// TestAFailedLookupUsesNoKey has a Permit API that does not say which environment it is.
func TestAFailedLookupUsesNoKey(t *testing.T) {
	for name, tt := range map[string]struct {
		status int
		body   string
		want   error
	}{
		"401":        {401, answerMarker, ErrCredentialRefused},
		"403":        {403, answerMarker, ErrNoKeyAccess},
		"404":        {404, answerMarker, ErrEnvironmentNotFound},
		"429":        {429, answerMarker, ErrUnavailable},
		"500":        {500, answerMarker, ErrUnavailable},
		"unreadable": {200, "<html>" + answerMarker, ErrUnavailable},
		"another organization": {
			200, environmentAnswer(quoted(orgB), quoted(shop), quoted(shopProd)), ErrUnavailable,
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, server := newServerStage(t, quoted(shop), quoted(shopProd))
				s.permit = answering(tt.status, tt.body)
				checkKind(t, s.ask(t, server, "shop", "prod"), tt.want)
				s.checkSent(t, tried(shopProdLookup, tt.status), nil)

				s.change(func() { s.permit = answerKey })
				if err := s.ask(t, server, "shop", "prod"); err != nil {
					t.Error(err)
				}
				s.checkSent(t, []string{shopProdLookup}, []string{tokenOf("server")})
			})
		})
	}
}

// TestTheKeyOfTheServerIsNotGiven has credentials that fail once the session is open.
func TestTheKeyOfTheServerIsNotGiven(t *testing.T) {
	var failure error
	s := newStage(t, sourceFunc(func() (logging.Secret, error) {
		return logging.NewSecret(tokenOf("server")), failure
	}), serverAccount(quoted(shop), quoted(shopProd)))
	server := s.session(t, nil, orgA)
	failure = credentials.ErrUnavailable
	checkKind(t, s.ask(t, server, shop.String(), shopProd.String()), ErrUnavailable)
	s.checkSent(t, nil, nil)
}

// TestTheRefusalOfTheKeyOfTheServer checks that there is nothing to drop and nothing to fetch.
func TestTheRefusalOfTheKeyOfTheServer(t *testing.T) {
	s, server := newServerStage(t, quoted(shop), quoted(shopProd))
	s.decide = answeringWith(http.StatusUnauthorized, answerMarker)
	for range 2 {
		err := s.ask(t, server, shop.String(), shopProd.String())
		if failed := checkUndecided(t, false, err); failed.Status != http.StatusUnauthorized {
			t.Errorf("the status is %d", failed.Status)
		}
		s.checkSent(t, nil, []string{tokenOf("server")})
	}
}

// TestAMemberHasNoKeyOfTheirOwn has a member whose one grant looks like the scope of a key.
func TestAMemberHasNoKeyOfTheirOwn(t *testing.T) {
	noam := callerNamed("noam")
	s := newStage(t, byCaller{}, map[string]account{callerToken(noam): {
		me: me("noam", notSuperuser, fmt.Sprintf(`{"organization_id": %s, "project_id": %s,
			"environment_id": %s, "object_type": "env", "access_level": "admin"}`,
			quoted(orgA), quoted(shop), quoted(shopProd))),
		orgs: []uuid.UUID{orgA},
	}})
	project, environment := shop.String(), shopProd.String()
	if err := s.ask(t, s.session(t, noam, orgA), project, environment); err != nil {
		t.Fatal(err)
	}
	s.checkSent(t, []string{"/v2/api-key/" + project + "/" + environment},
		[]string{environmentKey(callerToken(noam), orgA, project, environment)})
}

func TestTheKeptKeysAreBounded(t *testing.T) {
	const bound = 1000
	start := time.Now()
	now := start
	c := newKeyCache()
	c.now = func() time.Time { return now }
	id := func(i int) keyID { return keyID{project: strconv.Itoa(i)} }
	add := func(i int, end time.Duration) {
		c.add(id(i), logging.NewSecret(tokenOf(strconv.Itoa(i))), start.Add(end))
	}
	has := func(i int) bool {
		key, ok := c.get(id(i))
		if ok && key.Reveal() != tokenOf(strconv.Itoa(i)) {
			t.Errorf("the key %d is another one", i)
		}
		return ok
	}
	// The key 700 ends first, then 701 and so on up to 999, and then 0.
	for i := range bound {
		add(i, time.Minute+time.Duration((i+300)%bound)*time.Second)
	}
	// One that is kept already takes no room of another.
	add(5, time.Hour)
	if len(c.kept) != bound || !has(700) {
		t.Errorf("%d keys are kept, and the one that ends first: %t", len(c.kept), has(700))
	}
	add(bound, time.Hour)
	if len(c.kept) != bound || has(700) || !has(701) || !has(699) || !has(bound) {
		t.Errorf("%d keys are kept, or another was removed than the one that ends first",
			len(c.kept))
	}
	// Then 701 to 710 have ended. They go, and no other has to.
	now = start.Add(time.Minute + 10*time.Second)
	add(bound+1, time.Hour)
	if len(c.kept) != bound-10+1 || !has(711) || has(710) {
		t.Errorf("%d keys are kept after 10 have ended", len(c.kept))
	}
}

// TestNothingShowsAKey prints all that holds a key, and the spans of the requests with it.
func TestNothingShowsAKey(t *testing.T) {
	spans := tracetest.NewInMemoryExporter()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spans))
	ctx, call := provider.Tracer("").Start(t.Context(), "call")
	defer call.End()
	s := newStage(t, byCaller{}, nil)
	const key = "permit_key_FAKE-planted"
	s.permit = answering(200, keyAnswer(quoted(orgA), "null", "null", strconv.Quote(key)))
	decider, err := s.pdp.Open(ctx, s.session(t, callerNamed("dana"), orgA), "shop", "prod")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = decider.Check(ctx, Question{User: "dana", Action: "read"}); err != nil {
		t.Fatal(err)
	}
	s.checkSent(t, []string{shopProdKey}, []string{key})
	if len(s.pdp.keys.kept) != 1 || len(spans.GetSpans()) != 2 {
		t.Fatalf("%d keys are kept, and %d spans", len(s.pdp.keys.kept), len(spans.GetSpans()))
	}
	var shown strings.Builder
	for _, handler := range []slog.Handler{
		slog.NewTextHandler(&shown, nil), slog.NewJSONHandler(&shown, nil),
	} {
		slog.New(handler).Info("all", "pdp", s.pdp, "keys", s.pdp.keys.kept, "decider", decider)
	}
	for _, value := range []any{
		s.pdp, *s.pdp, s.pdp.keys, s.pdp.keys.kept, decider, *decider, spans.GetSpans(),
	} {
		_, _ = fmt.Fprintf(
			&shown,
			"%v %+v %#v %s %q %x\n",
			value,
			value,
			value,
			value,
			value,
			value,
		)
	}
	if strings.Contains(shown.String(), "FAKE") ||
		strings.Contains(shown.String(), fmt.Sprintf("%x", key)) {
		t.Errorf("the key is shown: %q", shown.String())
	}
}
