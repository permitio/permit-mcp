package server_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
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

// sendAs has h answer a request of member.
func sendAs(
	t *testing.T, h http.Handler, member, method string, header http.Header, body io.Reader,
) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, publicURL, body)
	r.Header = header.Clone()
	r.Header.Set("Authorization", "Bearer "+member)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	answer := httptest.NewRecorder()
	h.ServeHTTP(answer, r)
	return answer
}

const ping = `{"jsonrpc":"2.0","id":1,"method":"ping"}`

// refusal is a line of the log for a request that is refused before anybody knows what it asks for.
type refusal struct{ Level, Msg, Member, Reason string }

// refusals returns those lines.
func refusals(t *testing.T, logs *lockedBuffer) []refusal {
	t.Helper()
	var found []refusal
	for line := range strings.Lines(logs.String()) {
		var record refusal
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		if record.Msg == "refused a request" {
			found = append(found, record)
		}
	}
	return found
}

// TestRefusalsAreLogged checks that the log says who sends requests that cannot be read or served,
// and why they are refused. It says so once, as the requests that follow would flood the log.
func TestRefusalsAreLogged(t *testing.T) {
	const tooLong = 64<<10 + 1
	// list returns a body that names its version, as those of 2026-07-28 do.
	list := func(version string) func() io.Reader {
		return func() io.Reader {
			return strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list",` +
				`"params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"` + version +
				`","io.modelcontextprotocol/clientCapabilities":{}}}}`)
		}
	}
	for name, tt := range map[string]struct {
		header http.Header
		body   func() io.Reader
		status int
		reason string
	}{
		"a body that is too long": {
			body:   func() io.Reader { return strings.NewReader(strings.Repeat(" ", tooLong)) },
			status: http.StatusRequestEntityTooLarge, reason: "the body is too long",
		},
		"a body that breaks off": {
			body: func() io.Reader {
				return io.MultiReader(strings.NewReader("{"), iotest.ErrReader(io.ErrUnexpectedEOF))
			},
			reason: "the body did not arrive in full",
		},
		"no JSON": {
			body:   func() io.Reader { return strings.NewReader("planted") },
			reason: "the body is not one JSON value",
		},
		"more than one value": {
			body:   func() io.Reader { return strings.NewReader(ping + ping) },
			reason: "the body is not one JSON value",
		},
		"a batch": {
			body:   func() io.Reader { return strings.NewReader("[" + ping + "," + ping + "]") },
			reason: "the body is not one JSON-RPC message",
		},
		"a body that is nested too deeply": {
			body:   func() io.Reader { return strings.NewReader(nested(33)) },
			reason: "the body is nested too deeply",
		},
		"no message": {
			body:   func() io.Reader { return strings.NewReader(`{"planted":1}`) },
			reason: "the body is not one JSON-RPC message",
		},
		"a version that is not served": {
			header: versioned("2025-06-18"),
			body:   func() io.Reader { return strings.NewReader(ping) },
			reason: "unsupported protocol version",
		},
		"a header that names another method": {
			header: versioned(legacy, "Mcp-Method", "planted"),
			body:   func() io.Reader { return strings.NewReader(ping) },
			reason: "header mismatch: Mcp-Method or Mcp-Name does not match the body",
		},
		"a header that names another method, for " + latest: {
			header: http.Header{"Mcp-Protocol-Version": {latest}, "Mcp-Method": {"planted"}},
			body:   list(latest),
			reason: "header mismatch: Mcp-Method or Mcp-Name does not match the body",
		},
		"a body of another version": {
			header: http.Header{"Mcp-Protocol-Version": {latest}, "Mcp-Method": {"tools/list"}},
			body:   list("planted"),
			reason: "header mismatch: Mcp-Protocol-Version does not match the body",
		},
		"a body of another version, for " + legacy: {
			body:   list(latest),
			reason: "header mismatch: Mcp-Protocol-Version does not match the body",
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, log, logs := audited()
				h, err := server.NewHTTPServer(s, config(server.HTTPConfig{Audit: log}),
					server.Auth{Protect: signInByToken, Challenge: challenge})
				if err != nil {
					t.Fatal(err)
				}
				if tt.header == nil {
					tt.header = versioned(legacy)
				}
				if tt.status == 0 {
					tt.status = http.StatusBadRequest
				}
				refuse := func(member string) {
					t.Helper()
					got := sendAs(t, h.Handler(), member, http.MethodPost, tt.header, tt.body())
					if got.Code != tt.status {
						t.Errorf("status %d, want %d: %s", got.Code, tt.status, got.Body)
					}
				}
				refuse("dana")
				refuse("dana")
				refuse("eve")
				time.Sleep(time.Minute)
				refuse("dana")

				want := []refusal{
					{"WARN", "refused a request", "dana", tt.reason},
					{"WARN", "refused a request", "eve", tt.reason},
					{"WARN", "refused a request", "dana", tt.reason},
				}
				if got := refusals(t, logs); !slices.Equal(got, want) {
					t.Errorf("the log has %q, want %q", got, want)
				}
				if strings.Contains(logs.String(), "planted") {
					t.Errorf("the log has what the client sent: %s", logs)
				}
			})
		})
	}
}

// TestACallerHasALimitOfRequests checks that every request of a caller counts, whatever it asks
// for, and that one over the limit is refused before its body is read.
func TestACallerHasALimitOfRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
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
			return sendAs(t, h.Handler(), member, method, versioned(legacy), body)
		}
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

		want := []refusal{
			{"WARN", "refused a request", "dana", "the body is not one JSON value"},
			{"WARN", "refused a request", "dana", "too many requests"},
		}
		if got := refusals(t, logs); !slices.Equal(got, want) {
			t.Errorf("the log has %q, want %q", got, want)
		}
	})
}

// brokenBody is a body that cannot be read without a panic.
type brokenBody struct{}

func (brokenBody) Read([]byte) (int, error) { panic("planted") }

// TestAPanicEndsItsRequest checks that a request which panics is not counted as served for good.
func TestAPanicEndsItsRequest(t *testing.T) {
	s, _ := planted()
	h, err := server.NewHTTPServer(s, config(server.HTTPConfig{CallerRequestsAtOnce: 1}),
		server.Auth{Protect: signInByToken, Challenge: challenge})
	if err != nil {
		t.Fatal(err)
	}
	send := func(body io.Reader) *httptest.ResponseRecorder {
		return sendAs(t, h.Handler(), "dana", http.MethodPost, versioned(legacy), body)
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the request did not panic")
			}
		}()
		send(brokenBody{})
	}()
	if got := send(strings.NewReader(ping)); got.Code != http.StatusOK {
		t.Errorf("the next request gets status %d", got.Code)
	}
}

// TestACallerHasALimitOfRequestsAtOnce holds as many calls as one caller may have, because each
// keeps its input in memory for as long as it runs.
func TestACallerHasALimitOfRequestsAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const atOnce = 20 // the default
		s := newServer()
		running, release := make(chan struct{}, atOnce+1), make(chan struct{})
		addTool(s, "planted", func() string {
			running <- struct{}{}
			<-release
			return "done"
		})
		// The burst is for the calls that are held and the one after them, so the one that is
		// refused is not to use any of it.
		h, err := server.NewHTTPServer(s, config(server.HTTPConfig{
			CallerRequests: limits.Limit{PerMinute: 1, Burst: atOnce + 1},
		}), server.Auth{Protect: signInByToken, Challenge: challenge})
		if err != nil {
			t.Fatal(err)
		}
		served := serve(t, h)
		plant := func(member string) <-chan response {
			answer := make(chan response, 1)
			go func() {
				res, err := served.do(t.Context(), request{
					header: versioned(legacy, "Authorization", "Bearer "+member),
					body:   call(legacy),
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
			<-running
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
		<-running // The call of another member has started.

		close(release)
		for _, answer := range held {
			if res := <-answer; res.status != http.StatusOK {
				t.Errorf("a call that was held ended with status %d", res.status)
			}
		}
		if res := <-plant("dana"); res.status != http.StatusOK {
			t.Errorf("after the calls ended: status %d", res.status)
		}
	})
}
