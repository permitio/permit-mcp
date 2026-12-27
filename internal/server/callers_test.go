package server_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/limits"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/server"
)

// signInByToken is Protect for the members whose names are the tokens.
func signInByToken(next http.Handler) http.Handler {
	verify := func(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		return &auth.TokenInfo{Expiration: time.Now().Add(time.Hour), Extra: map[string]any{
			"permit.caller": &oauth.Caller{Issuer: "https://issuer.test", Subject: token},
		}}, nil
	}
	return auth.RequireBearerToken(verify, nil)(next)
}

// unread is a body that nobody may read.
type unread struct{ t *testing.T }

func (u unread) Read([]byte) (int, error) {
	u.t.Error("the body is read")
	return 0, io.EOF
}

// TestACallerHasALimitOfRequests checks that every request of a caller counts, whatever it asks
// for, and that one over the limit is refused before its body is read.
func TestACallerHasALimitOfRequests(t *testing.T) {
	logs := new(lockedBuffer)
	s, _ := planted()
	h, err := server.NewHTTPServer(s, config(server.HTTPConfig{
		CallerRequests: limits.Limit{PerMinute: 1, Burst: 3},
		Audit:          audit.New(slog.New(slog.NewJSONHandler(logs, nil)), nil),
	}), server.Auth{Protect: signInByToken, Challenge: challenge})
	if err != nil {
		t.Fatal(err)
	}
	send := func(member, method string, body io.Reader) *httptest.ResponseRecorder {
		r := httptest.NewRequestWithContext(t.Context(), method, publicURL, body)
		r.Header = versioned(legacy, "Authorization", "Bearer "+member,
			"Content-Type", "application/json", "Accept", "application/json, text/event-stream")
		answer := httptest.NewRecorder()
		h.Handler().ServeHTTP(answer, r)
		return answer
	}

	const ping = `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	for _, tt := range []struct {
		method, body string
		status       int
	}{
		{http.MethodPost, ping, http.StatusOK},
		{http.MethodGet, "", http.StatusMethodNotAllowed},
		{http.MethodPost, "not JSON", http.StatusBadRequest},
	} {
		if got := send("dana", tt.method, strings.NewReader(tt.body)); got.Code != tt.status {
			t.Fatalf("status %d, want %d: %s", got.Code, tt.status, got.Body)
		}
	}
	for range 2 {
		got := send("dana", http.MethodPost, unread{t})
		if wait := got.Header().Get("Retry-After"); got.Code != http.StatusTooManyRequests ||
			wait != "60" {
			t.Errorf("over the limit: status %d, Retry-After %q", got.Code, wait)
		}
	}
	if got := send("eve", http.MethodPost, strings.NewReader(ping)); got.Code != http.StatusOK {
		t.Errorf("another member is limited too: status %d", got.Code)
	}

	// It is written once, as the requests that follow would flood the log.
	var record struct{ Level, Msg, Member string }
	if err := json.Unmarshal([]byte(logs.String()), &record); err != nil {
		t.Fatalf("%v: %s", err, logs)
	}
	if record.Level != "WARN" || record.Msg != "too many requests" || record.Member != "dana" {
		t.Errorf("the record is %s", logs)
	}
}

// TestACallerHasALimitOfRequestsAtOnce holds as many calls as one caller may have, because each
// keeps its input in memory for as long as it runs.
func TestACallerHasALimitOfRequestsAtOnce(t *testing.T) {
	const atOnce = 20 // the default
	s := newServer()
	running, release := make(chan struct{}, atOnce+1), make(chan struct{})
	addTool(s, "planted", func() string {
		running <- struct{}{}
		<-release
		return "done"
	})
	h, err := server.NewHTTPServer(s, config(server.HTTPConfig{}),
		server.Auth{Protect: signInByToken, Challenge: challenge})
	if err != nil {
		t.Fatal(err)
	}
	listening := httptest.NewServer(h.Handler())
	t.Cleanup(listening.Close)
	letGo := sync.OnceFunc(func() { close(release) })
	t.Cleanup(letGo)
	plant := func(member string) <-chan response {
		answer := make(chan response, 1)
		go func() {
			res, err := do(t.Context(), listening.URL, request{
				header: versioned(legacy, "Authorization", "Bearer "+member), body: call(legacy),
			})
			if err != nil {
				t.Error(err)
			}
			answer <- res
		}()
		return answer
	}

	var held []<-chan response
	for range atOnce {
		held = append(held, plant("dana"))
	}
	for range atOnce {
		await(t, running, "a call to start")
	}
	select {
	case res := <-plant("dana"):
		if res.status != http.StatusTooManyRequests || res.header.Get("Retry-After") != "1" {
			t.Errorf("one more: status %d, Retry-After %q", res.status,
				res.header.Get("Retry-After"))
		}
	case <-running:
		t.Error("one more call runs")
	}
	held = append(held, plant("eve"))
	await(t, running, "the call of another member to start")

	letGo()
	for _, answer := range held {
		if res := await(t, answer, "a call to end"); res.status != http.StatusOK {
			t.Errorf("a call that was held ended with status %d", res.status)
		}
	}
	if res := await(t, plant("dana"), "a call after them"); res.status != http.StatusOK {
		t.Errorf("after the calls ended: status %d", res.status)
	}
}
