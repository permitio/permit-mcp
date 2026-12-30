package standin

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

const (
	orgID     = "aaaaaaaa-0000-4000-8000-00000000000a"
	projectID = "bbbbbbbb-0000-4000-8000-00000000000b"
	envID     = "cccccccc-0000-4000-8000-00000000000c"
	// unknown is a credential that no stand-in gave out.
	unknown = "permit_key_FAKE_unknown"
)

func start(t *testing.T) *Services {
	t.Helper()
	s := Start()
	t.Cleanup(s.Close)
	return s
}

// reply is what a service answered to a request.
type reply struct {
	status int
	header http.Header
	body   string
}

// send sends a request to a service as anybody could.
func send(
	t *testing.T, s *Services, service Service, method, target string, header http.Header,
	body string,
) reply {
	t.Helper()
	base := map[Service]string{API: s.api.URL, PDP: s.pdp.URL, IDP: s.idp.URL}[service]
	req, err := http.NewRequestWithContext(t.Context(), method, base+target,
		strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	maps.Copy(req.Header, header)
	response, err := s.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return reply{response.StatusCode, response.Header, string(answer)}
}

func bearer(value string) http.Header {
	return http.Header{"Authorization": {"Bearer " + value}}
}

// exchangeForm is a token exchange as the server asks for it.
func exchangeForm(s *Services, subjectToken string) url.Values {
	return url.Values{
		"grant_type":    {"urn:ietf:params:oauth:grant-type:token-exchange"},
		"client_id":     {clientID},
		"client_secret": {s.secret},
		"subject_token": {subjectToken},
		"audience":      {audience},
	}
}

func formHeader() http.Header {
	return http.Header{"Content-Type": {"application/x-www-form-urlencoded"}}
}

// secretOf returns the key that the Permit API stand-in gives for an environment.
func secretOf(t *testing.T, s *Services, serverKey string) string {
	t.Helper()
	s.GiveEnvironmentKey(orgID, "shop", "prod")
	body := send(t, s, API, http.MethodGet, "/v2/api-key/shop/prod", bearer(serverKey), "").body
	var answer struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal([]byte(body), &answer); err != nil || answer.Secret == "" {
		t.Fatalf("no key in %q: %v", body, err)
	}
	return answer.Secret
}

// exchanged returns the token that the identity provider stand-in gives for a sign-in token.
func exchanged(t *testing.T, s *Services, signIn string) string {
	t.Helper()
	got := send(
		t,
		s,
		IDP,
		http.MethodPost,
		"/token",
		formHeader(),
		exchangeForm(s, signIn).Encode(),
	)
	var answer struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.Unmarshal([]byte(got.body), &answer); err != nil || answer.AccessToken == "" {
		t.Fatalf("no token in %d %q: %v", got.status, got.body, err)
	}
	return answer.AccessToken
}

// everything is all that the stand-ins say about the requests that they got.
func everything(s *Services) string {
	return fmt.Sprint(s.Requests(), s.Err())
}

func TestARequestThatNothingExpectsFails(t *testing.T) {
	for name, tt := range map[string]struct {
		service      Service
		method, path string
	}{
		"the Permit API":        {API, http.MethodGet, "/v2/projects"},
		"the PDP":               {PDP, http.MethodPost, "/allowed"},
		"the identity provider": {IDP, http.MethodGet, "/keys"},
		"another method":        {API, http.MethodDelete, "/v2/api-key/scope"},
	} {
		t.Run(name, func(t *testing.T) {
			s := start(t)
			key := s.GiveServerKey(orgID, "", "")
			if err := s.Err(); err != nil {
				t.Fatal(err)
			}
			got := send(t, s, tt.service, tt.method, tt.path, bearer(key.Reveal()), "")
			if got.status != http.StatusBadRequest || got.body != "" {
				t.Errorf("the answer is %d %q", got.status, got.body)
			}
			want := fmt.Sprintf("standin: %s %s %s: nothing expects it", tt.service, tt.method,
				tt.path)
			if err := s.Err(); err == nil || err.Error() != want {
				t.Errorf("Err is %v, want %s", err, want)
			}
			if got := s.Requests(); len(got) != 1 || got[0].Path != tt.path {
				t.Errorf("the requests are %v", got)
			}
		})
	}
}

func TestEveryFailureIsReported(t *testing.T) {
	s := start(t)
	send(t, s, API, http.MethodGet, "/v2/one", nil, "")
	send(t, s, PDP, http.MethodPost, "/two", nil, "")
	err := s.Err()
	if err == nil {
		t.Fatal("no failure")
	}
	for _, want := range []string{"api GET /v2/one", "pdp POST /two"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q is not in %v", want, err)
		}
	}
}

func TestAnAnswerIsGivenAsItWasSet(t *testing.T) {
	s := start(t)
	key := s.GiveServerKey(orgID, "", "").Reveal()
	const path = "/v2/facts/a%2Cb%20c"
	s.Answer(API, http.MethodGet, path, Answer{Body: "one"})
	got := send(t, s, API, http.MethodGet, path, bearer(key), "")
	if got.status != http.StatusOK || got.body != "one" {
		t.Errorf("the answer is %d %q", got.status, got.body)
	}
	s.Answer(API, http.MethodGet, path, Answer{
		Status: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {"7"}}, Body: "two",
	})
	got = send(t, s, API, http.MethodGet, path, bearer(key), "")
	if got.status != http.StatusTooManyRequests || got.body != "two" ||
		got.header.Get("Retry-After") != "7" {
		t.Errorf("the answer is %+v", got)
	}
	if err := s.Err(); err != nil {
		t.Error(err)
	}
}

func TestACredentialIsNeeded(t *testing.T) {
	type attempt struct {
		service Service
		header  http.Header
		// authorization is what is recorded of the header.
		authorization []string
		failure       string
	}
	for name, build := range map[string]func(s *Services, signIn, serverKey string) attempt{
		"none at the Permit API": func(*Services, string, string) attempt {
			return attempt{API, nil, nil, "no credential"}
		},
		"none at the PDP": func(*Services, string, string) attempt {
			return attempt{PDP, nil, nil, "no credential"}
		},
		"an unknown one": func(*Services, string, string) attempt {
			return attempt{API, bearer(unknown), []string{"unknown credential"}, "unknown"}
		},
		"one that is no bearer token": func(_ *Services, _, key string) attempt {
			header := http.Header{"Authorization": {"Basic " + key}}
			return attempt{API, header, []string{"unknown credential"}, "unknown"}
		},
		"two of them": func(_ *Services, _, key string) attempt {
			header := http.Header{"Authorization": {"Bearer " + key, "Bearer " + unknown}}
			return attempt{
				API, header,
				[]string{"Bearer API key of the server", "unknown credential"},
				"two credentials",
			}
		},
		"a sign-in token at the Permit API": func(_ *Services, signIn, _ string) attempt {
			return attempt{
				API, bearer(signIn),
				[]string{"Bearer sign-in token of a member"},
				"the sign-in token of a member is not for it",
			}
		},
		"an exchanged token at the PDP": func(s *Services, signIn, _ string) attempt {
			return attempt{
				PDP, bearer(exchanged(t, s, signIn)),
				[]string{"Bearer exchanged member token"},
				"the exchanged member token is not for it",
			}
		},
		"the key of an environment at the Permit API": func(
			s *Services, _, key string,
		) attempt {
			return attempt{
				API, bearer(secretOf(t, s, key)),
				[]string{"Bearer key of an environment"},
				"the key of an environment is not for it",
			}
		},
		"the client secret at the PDP": func(s *Services, _, _ string) attempt {
			return attempt{
				PDP, bearer(s.secret),
				[]string{"Bearer client secret of the server"},
				"the client secret of the server is not for it",
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := start(t)
			caller := s.SignIn(orgID)
			key := s.GiveServerKey(orgID, "", "").Reveal()
			tt := build(s, caller.Token.Reveal(), key)
			// An answer that is set does not let anybody in without a credential.
			s.Answer(tt.service, http.MethodPost, "/asked", Answer{Body: "told"})
			answer := send(t, s, tt.service, http.MethodPost, "/asked", tt.header, "")
			if answer.status != http.StatusUnauthorized || answer.body != "" {
				t.Errorf("the answer is %d %q", answer.status, answer.body)
			}
			got := s.Requests()
			last := got[len(got)-1]
			if !slices.Equal(last.Header.Values("Authorization"), tt.authorization) {
				t.Errorf("Authorization is %q", last.Header.Values("Authorization"))
			}
			err := s.Err()
			if err == nil || !strings.Contains(err.Error(), tt.failure) ||
				!strings.Contains(err.Error(), "POST /asked") {
				t.Errorf("Err is %v, want %q", err, tt.failure)
			}
			all := everything(s)
			if leaked := s.Leaked(all); leaked != nil || strings.Contains(all, unknown) {
				t.Errorf("the records hold %v: %s", leaked, all)
			}
		})
	}
}

func TestAnExchangeWithAnUnknownCredentialFails(t *testing.T) {
	for name, tt := range map[string]struct {
		field, value string
		status       int
		failure      string
	}{
		"an unknown subject token": {"subject_token", unknown, 400, "subject token"},
		"no subject token":         {"subject_token", "", 400, "subject token"},
		"an unknown client secret": {"client_secret", unknown, 401, "client id or secret"},
		"another client id":        {"client_id", "other", 401, "client id or secret"},
		"another grant":            {"grant_type", "password", 400, "nothing expects it"},
		"another audience":         {"audience", "other", 400, "nothing expects it"},
	} {
		t.Run(name, func(t *testing.T) {
			s := start(t)
			form := exchangeForm(s, s.SignIn(orgID).Token.Reveal())
			form.Set(tt.field, tt.value)
			answer := send(t, s, IDP, http.MethodPost, "/token", formHeader(), form.Encode())
			if answer.status != tt.status || answer.body != "" {
				t.Errorf("the answer is %d %q", answer.status, answer.body)
			}
			err := s.Err()
			if err == nil || !strings.Contains(err.Error(), "idp POST /token") ||
				!strings.Contains(err.Error(), tt.failure) {
				t.Errorf("Err is %v", err)
			}
			got := s.Requests()
			if len(got) != 1 || got[0].Body != "" {
				t.Errorf("the body of a refused exchange is recorded: %v", got)
			}
			all := everything(s)
			if leaked := s.Leaked(all); leaked != nil || strings.Contains(all, unknown) {
				t.Errorf("the records hold %v: %s", leaked, all)
			}
		})
	}
}

func TestACredentialIsRecordedByItsKindWhereverItIs(t *testing.T) {
	s := start(t)
	signIn := s.SignIn(orgID).Token.Reveal()
	key := s.GiveServerKey(orgID, "", "").Reveal()
	s.Answer(API, http.MethodPost, "/v2/"+key, Answer{})

	header := bearer(key)
	header.Set("Cookie", "session="+signIn)
	header.Set("User-Agent", "probe "+s.secret)
	header.Set("Accept-Encoding", "identity")
	send(t, s, API, http.MethodPost,
		"/v2/"+key+"?token="+signIn+"&token=plain&"+s.secret+"=1", header,
		`{"secret": "`+s.secret+`", "key": "`+key+`"}`)

	want := []Request{{
		Service: API, Method: http.MethodPost, Path: "/v2/API key of the server",
		Query: url.Values{
			"token":                       {"sign-in token of a member", "plain"},
			"client secret of the server": {"1"},
		},
		Header: http.Header{
			"Authorization":   {"Bearer API key of the server"},
			"Cookie":          {"session=sign-in token of a member"},
			"User-Agent":      {"probe client secret of the server"},
			"Accept-Encoding": {"identity"},
		},
		Body: `{"secret": "client secret of the server", "key": "API key of the server"}`,
	}}
	if got := s.Requests(); !reflect.DeepEqual(got, want) {
		t.Errorf("the requests are\n%#v, want\n%#v", got, want)
	}
	if err := s.Err(); err != nil {
		t.Error(err)
	}
}

func TestWhatNetHTTPSendsByItselfIsNotRecorded(t *testing.T) {
	s := start(t)
	send(t, s, API, http.MethodPost, "/v2/one", nil, "a body")
	got := s.Requests()
	if len(got) != 1 || len(got[0].Header) != 0 || got[0].Body != "a body" {
		t.Errorf("the requests are %#v", got)
	}
}

func TestLeaked(t *testing.T) {
	s := start(t)
	signIn := s.SignIn(orgID, oauth.ScopeRead).Token.Reveal()
	key := s.GiveServerKey(orgID, "", "").Reveal()
	for kind, value := range map[Kind]string{
		SignInToken:    signIn,
		ExchangedToken: exchanged(t, s, signIn),
		ClientSecret:   s.secret,
		ServerKey:      key,
		EnvironmentKey: secretOf(t, s, key),
	} {
		if got := s.Leaked("before " + value + " after"); !slices.Equal(got, []Kind{kind}) {
			t.Errorf("Leaked is %v, want %s", got, kind)
		}
	}
	got := s.Leaked(signIn + key + s.SignIn(orgID).Token.Reveal() + signIn)
	if want := []Kind{ServerKey, SignInToken}; !slices.Equal(got, want) {
		t.Errorf("Leaked is %q, want %q", got, want)
	}
	for _, text := range []string{"", unknown, "permit_key_FAKE_", string(ServerKey)} {
		if got := s.Leaked(text); got != nil {
			t.Errorf("Leaked(%q) is %v", text, got)
		}
	}
}

// TestServicesInABubble has a caller wait between two requests. No service is on a real network,
// where the clock of the bubble would stand still, and the wait never end.
func TestServicesInABubble(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		s := start(t)
		s.Answer(API, http.MethodGet, "/v2/first", Answer{Body: "1"})
		header := bearer(s.GiveServerKey(orgID, "", "").Reveal())
		for range 2 {
			if got := send(t, s, API, http.MethodGet, "/v2/first", header, ""); got.body != "1" {
				t.Errorf("the answer is %+v", got)
			}
			time.Sleep(time.Hour)
		}
	})
}
