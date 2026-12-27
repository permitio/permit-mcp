package standin

import (
	"net/http"
	"net/url"
	"testing"
)

func TestOtherwiseAnswersWhatNoAnswerDoes(t *testing.T) {
	s := start(t)
	key := s.GiveServerKey(orgID, "", "")
	s.Answer(API, http.MethodGet, "/v2/set", Answer{Body: "set"})
	s.Otherwise(func(
		service Service, method, path string, query url.Values, body string,
	) (Answer, bool) {
		return Answer{Body: string(service) + " " + method + " " + path + " " + query.Encode() +
			" " + body}, path != "/v2/unknown"
	})

	for _, tt := range []struct {
		method, path, body string
		status             int
		want               string
	}{
		{http.MethodGet, "/v2/set", "", http.StatusOK, "set"},
		{http.MethodPost, "/v2/a%20b", "{}", http.StatusOK, "api POST /v2/a%20b  {}"},
		{http.MethodGet, "/v2/b?c=d&a=b", "", http.StatusOK, "api GET /v2/b a=b&c=d "},
		{http.MethodGet, "/v2/unknown", "", http.StatusBadRequest, ""},
	} {
		got := send(t, s, API, tt.method, tt.path, bearer(key.Reveal()), tt.body)
		if got.status != tt.status || got.body != tt.want {
			t.Errorf("%s %s answered %d %q, want %d %q", tt.method, tt.path, got.status,
				got.body, tt.status, tt.want)
		}
	}
	want := "standin: api GET /v2/unknown: nothing expects it"
	if err := s.Err(); err == nil || err.Error() != want {
		t.Errorf("Err is %v, want %s", err, want)
	}
}

// TestOtherwiseComesAfterTheChecks keeps a request with a wrong credential, and every token
// exchange, from being answered by the fallback.
func TestOtherwiseComesAfterTheChecks(t *testing.T) {
	s := start(t)
	caller := s.SignIn(orgID)
	s.Otherwise(func(Service, string, string, url.Values, string) (Answer, bool) {
		return Answer{Body: "otherwise"}, true
	})

	got := send(t, s, API, http.MethodGet, "/v2/projects", bearer(unknown), "")
	if got.status != http.StatusUnauthorized || got.body != "" {
		t.Errorf("an unknown credential got %d %q", got.status, got.body)
	}
	if exchanged(t, s, caller.Token.Reveal()) == "" {
		t.Error("the exchange gave no token")
	}
	form := exchangeForm(s, caller.Token.Reveal())
	form.Set("audience", "another")
	got = send(t, s, IDP, http.MethodPost, "/token", formHeader(), form.Encode())
	if got.status != http.StatusBadRequest || got.body != "" {
		t.Errorf("a wrong exchange got %d %q", got.status, got.body)
	}
}
