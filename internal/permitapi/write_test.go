package permitapi

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/permitio/permit-mcp/v2/internal/credentials"
	"github.com/permitio/permit-mcp/v2/internal/credentials/httpcall"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// arrival is a request as the server got it.
type arrival struct {
	method, target, body, proto, from string
	header                            http.Header
}

// recorder is a stand-in for the Permit API that keeps what arrives and answers with answer.
type recorder struct {
	answer http.HandlerFunc

	mu       sync.Mutex
	arrivals []arrival
}

func (a *recorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	sent, err := io.ReadAll(r.Body)
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	a.mu.Lock()
	a.arrivals = append(a.arrivals, arrival{
		r.Method, r.RequestURI, string(sent), r.Proto, r.RemoteAddr, r.Header,
	})
	a.mu.Unlock()
	a.answer.ServeHTTP(w, r)
}

func (a *recorder) arrived() []arrival {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.arrivals)
}

// checkArrived checks how many requests arrived.
func (a *recorder) checkArrived(t *testing.T, want int) {
	t.Helper()
	if got := a.arrived(); len(got) != want {
		t.Errorf("%d requests arrived, want %d: %+v", len(got), want, got)
	}
}

func replying(status int, text string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, text)
	}
}

// breaking answers with text and ends the connection, as end does.
func breaking(t *testing.T, text string, end func(*net.TCPConn) error) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = io.WriteString(conn, text)
		if tcp, ok := conn.(*net.TCPConn); !ok || end(tcp) != nil {
			t.Error("the connection did not end")
		}
	}
}

// sessionAt returns an open session of dana with the server at baseURL.
func sessionAt(t *testing.T, baseURL string, httpClient *http.Client) *Session {
	t.Helper()
	session := sessionOver(t, nil, bySubject{})
	session.client = newClientWith(t, baseURL, bySubject{}, httpClient)
	return session
}

// recording starts a recorder and returns an open session with it.
func recording(t *testing.T, answer http.HandlerFunc) (*recorder, *Session) {
	t.Helper()
	api := &recorder{answer: answer}
	server := httptest.NewServer(api)
	t.Cleanup(server.Close)
	return api, sessionAt(t, server.URL, server.Client())
}

// recordingInMemory is recording without a real network, so that a test can run it in a synctest
// bubble.
func recordingInMemory(t *testing.T, answer http.HandlerFunc) (*recorder, *Session) {
	t.Helper()
	api := &recorder{answer: answer}
	server := httptest.NewTestServer(t, api)
	return api, sessionAt(t, server.URL, server.Client())
}

func write(ctx context.Context, session *Session) error {
	_, err := session.Write(ctx, http.MethodPost, json.RawMessage(`{"key":"editor"}`), nil,
		"v2", "schema", "roles")
	return err
}

// The ways in which a write ends.
const (
	done      = "done"
	refused   = "refused"
	notSent   = "not sent"
	unknown   = "unknown"
	elsewhere = "elsewhere"
)

// checkEnd checks which of these ways err is, and that it is no other one too.
func checkEnd(t *testing.T, err error, want string) {
	t.Helper()
	var is []string
	if err == nil {
		is = append(is, done)
	}
	if errors.Is(err, ErrNotSent) {
		is = append(is, notSent)
	}
	if errors.Is(err, ErrOutcomeUnknown) {
		is = append(is, unknown)
	}
	if errors.Is(err, ErrChangedElsewhere) {
		is = append(is, elsewhere)
	}
	if _, ok := errors.AsType[*StatusError](err); ok && len(is) == 0 {
		is = append(is, refused)
	}
	if len(is) != 1 || is[0] != want {
		t.Errorf("the write ended as %q, want %q: %v", is, want, err)
	}
	if err != nil {
		checkText(t, err)
	}
}

func TestWriteSendsWhatItIsGiven(t *testing.T) {
	// No JSON encoder writes this body, so it shows that nobody encodes it again.
	const text = `{"name": "Zo\u00eb <&>",` + "\n\t" + `"n":  12345678901234567890, "n": 1.0} `
	for name, tt := range map[string]struct {
		method   string
		body     json.RawMessage
		query    url.Values
		segments []string
		target   string
	}{
		"POST": {
			http.MethodPost, json.RawMessage(text), nil,
			[]string{"v2", "facts", "users"},
			"/v2/facts/users",
		},
		"PATCH with a query": {
			http.MethodPatch, json.RawMessage(text),
			url.Values{"b": {"x y"}, "a": {"1", "2"}},
			[]string{"v2", "facts", "users", "a b?c"},
			"/v2/facts/users/a%20b%3Fc?a=1&a=2&b=x+y",
		},
		"PUT": {
			http.MethodPut, json.RawMessage(text), nil, []string{"v2", "users", "u"}, "/v2/users/u",
		},
		"DELETE with a body": {
			http.MethodDelete, json.RawMessage(text), nil, []string{"v2", "roles"}, "/v2/roles",
		},
		"DELETE without one": {
			http.MethodDelete, nil, nil, []string{"v2", "users", "u"}, "/v2/users/u",
		},
		"POST without one": {http.MethodPost, nil, nil, []string{"v2", "sync"}, "/v2/sync"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				api, session := recordingInMemory(t, replying(200, `{"id": 9007199254740993}`))
				answer, err := session.Write(
					t.Context(), tt.method, tt.body, tt.query, tt.segments...)
				checkEnd(t, err, done)
				if string(answer) != `{"id": 9007199254740993}` {
					t.Errorf("the answer is %s", answer)
				}
				arrived := api.arrived()
				if len(arrived) != 1 {
					t.Fatalf("%d requests arrived, want 1", len(arrived))
				}
				got := arrived[0]
				if got.method != tt.method || got.target != tt.target ||
					got.body != string(tt.body) {
					t.Errorf("got %s %s with %q", got.method, got.target, got.body)
				}
				want := map[string]string{
					"Accept":                 "application/json",
					"Authorization":          "Bearer " + tokenOf("dana"),
					"X-Permit-Active-Org-Id": orgA.String(),
					"Content-Type":           "application/json",
				}
				if tt.body == nil {
					want["Content-Type"] = ""
				}
				for header, value := range want {
					if got.header.Get(header) != value {
						t.Errorf("%s is %q, want %q", header, got.header.Get(header), value)
					}
				}
			})
		})
	}
}

// TestWriteByAnswer has every kind of answer. Each comes to one request, and a second one would
// get the same answer.
func TestWriteByAnswer(t *testing.T) {
	const (
		// This is how the Permit API writes its own errors, and how a proxy in front of it may.
		ofPermit = `{"id": "1", "title": "` + answerMarker + `", "error_code": "UNEXPECTED_ERROR"}`
		ofProxy  = "upstream connect error " + answerMarker
	)
	for name, tt := range map[string]struct {
		status int
		body   string
		want   string
	}{
		"200":                       {200, `{"id": "1"}`, done},
		"200 without a body":        {200, "", done},
		"201":                       {201, `{"id": "1"}`, done},
		"204":                       {204, "", done},
		"200 that is no JSON":       {200, "<html>" + answerMarker, unknown},
		"200 with a part of a JSON": {200, `{"id": "1`, unknown},
		"200 that is too long": {
			200, "[" + strings.Repeat(" ", maxAnswerBytes) + "]", unknown,
		},

		"400": {400, ofPermit, refused},
		"401": {401, ofPermit, refused},
		"403": {403, ofPermit, refused},
		"404": {404, ofPermit, refused},
		"409": {409, ofPermit, refused},
		"422": {422, `{"detail": [{"msg": "` + answerMarker + `"}]}`, refused},
		"429": {429, ofProxy, refused},
		// These two say that the request broke off, and not how far it had come.
		"408": {408, ofProxy, unknown},
		"499": {499, "", unknown},

		"503 of the Permit API":         {503, ofPermit, refused},
		"503 of a proxy":                {503, ofProxy, unknown},
		"503 without a body":            {503, "", unknown},
		"503 without an error code":     {503, `{"detail": "` + answerMarker + `"}`, unknown},
		"503 with an unreadable answer": {503, ofPermit[:len(ofPermit)-1], unknown},

		"500": {500, ofPermit, unknown},
		"501": {501, ofPermit, unknown},
		"502": {502, ofPermit, unknown},
		"504": {504, ofPermit, unknown},

		"301": {301, "", unknown},
		"302": {302, "", unknown},
		"303": {303, "", unknown},
		"304": {304, "", unknown},
		"307": {307, "", unknown},
		"308": {308, "", unknown},
	} {
		t.Run(name, func(t *testing.T) {
			api, session := recording(t, func(w http.ResponseWriter, r *http.Request) {
				// It is the same host, where a read follows a redirect.
				w.Header().Set("Location", "/v2/elsewhere")
				replying(tt.status, tt.body)(w, r)
			})
			err := write(t.Context(), session)
			checkEnd(t, err, tt.want)
			api.checkArrived(t, 1)
			status, ok := errors.AsType[*StatusError](err)
			if succeeded := tt.status < 300; ok == succeeded || ok && status.Code != tt.status {
				t.Errorf("the error does not say the status: %v", err)
			}
		})
	}
}

// TestWriteInAnotherOrganization has a member who lost the grant in the organization of the session
// just before the write. The Permit API then makes the change in another one of theirs, and only
// its answer can tell.
func TestWriteInAnotherOrganization(t *testing.T) {
	for status, answers := range map[int]map[string]string{
		200: {
			`{"organization_id": "` + orgA.String() + `"}`: done,
			`{"organization_id": "` + orgB.String() + `"}`: elsewhere,
		},
		// Nothing has changed there either.
		409: {`{"organization_id": "` + orgB.String() + `"}`: refused},
	} {
		for answer, want := range answers {
			api, session := recording(t, replying(status, answer))
			checkEnd(t, write(t.Context(), session), want)
			api.checkArrived(t, 1)
		}
	}
}

// TestWriteWithARefusedToken has a source that could give another token. A read is sent again with
// that one, but a write is sent once.
func TestWriteWithARefusedToken(t *testing.T) {
	api, session := recording(t, replying(401, `{}`))
	source := &inTurn{names: []string{"revoked", "dana"}}
	session.client.credentials = source
	checkEnd(t, write(t.Context(), session), refused)
	api.checkArrived(t, 1)
	if source.refused != 0 {
		t.Error("the source was asked for another token")
	}
}

// TestDeleteThatFindsNothing has a DELETE that gets a 404. A proxy may send one twice, and then the
// first one deleted what the second did not find.
func TestDeleteThatFindsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for status, want := range map[int]string{404: unknown, 403: refused} {
			_, session := recordingInMemory(t, replying(status, `{}`))
			_, err := session.Write(t.Context(), http.MethodDelete, nil, nil, "v2", "users", "dana")
			checkEnd(t, err, want)
		}
	})
}

// TestWriteLosesTheConnection has a server that got the request and ends the connection.
func TestWriteLosesTheConnection(t *testing.T) {
	const head = "HTTP/1.1 200 OK\r\nContent-Length: 9\r\n"
	for name, tt := range map[string]struct {
		text string
		end  func(*net.TCPConn) error
	}{
		"before the answer": {"", (*net.TCPConn).Close},
		"in the headers":    {head, (*net.TCPConn).Close},
		"in the body":       {head + "\r\n{}", (*net.TCPConn).Close},
		"with a reset": {"", func(conn *net.TCPConn) error {
			return errors.Join(conn.SetLinger(0), conn.Close())
		}},
		"after what is no HTTP": {answerMarker + "\r\n\r\n", (*net.TCPConn).Close},
	} {
		t.Run(name, func(t *testing.T) {
			api, session := recording(t, breaking(t, tt.text, tt.end))
			checkEnd(t, write(t.Context(), session), unknown)
			api.checkArrived(t, 1)
		})
	}
}

func TestWriteWithoutAnAnswer(t *testing.T) {
	silent := func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }
	t.Run("the time runs out", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			api, session := recordingInMemory(t, silent)
			begun := time.Now()
			err := write(t.Context(), session)
			checkEnd(t, err, unknown)
			if took := time.Since(begun); !errors.Is(err, context.DeadlineExceeded) ||
				took != callTimeout {
				t.Errorf("the error is %v after %s", err, took)
			}
			api.checkArrived(t, 1)
		})
	})
	t.Run("the client gives up", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			api, session := recordingInMemory(t, func(w http.ResponseWriter, r *http.Request) {
				cancel()
				silent(w, r)
			})
			err := write(ctx, session)
			checkEnd(t, err, unknown)
			if !errors.Is(err, context.Canceled) {
				t.Errorf("the error is %v", err)
			}
			api.checkArrived(t, 1)
		})
	})
}

// TestWriteWithoutAConnection has what goes wrong before there is a connection to the Permit API.
func TestWriteWithoutAConnection(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	untrusted := &recorder{answer: replying(200, `{}`)}
	secure := httptest.NewUnstartedServer(untrusted)
	secure.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, 0)
	secure.StartTLS()
	t.Cleanup(secure.Close)

	dialing := func(dial func(context.Context) error) http.RoundTripper {
		return &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return nil, dial(ctx)
			},
		}
	}
	for name, tt := range map[string]struct {
		url       string
		transport http.RoundTripper
	}{
		"nothing listens":        {closed.URL, &http.Transport{}},
		"an unknown certificate": {secure.URL, &http.Transport{}},
		"no such host": {closed.URL, dialing(func(context.Context) error {
			return &net.DNSError{Err: "no such host", Name: "api.permit.test", IsNotFound: true}
		})},
	} {
		t.Run(name, func(t *testing.T) {
			session := sessionAt(t, tt.url, &http.Client{Transport: tt.transport})
			checkEnd(t, write(t.Context(), session), notSent)
		})
	}
	untrusted.checkArrived(t, 0)

	t.Run("no connection in time", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			session := sessionAt(t, closed.URL, &http.Client{
				// The transport goes on with a dial that nobody waits for any more.
				Transport: dialing(func(context.Context) error {
					<-t.Context().Done()
					return t.Context().Err()
				}),
			})
			begun := time.Now()
			// The error is the one of a request that got no answer in time.
			checkEnd(t, write(t.Context(), session), notSent)
			if took := time.Since(begun); took != callTimeout {
				t.Errorf("it took %s, want %s", took, callTimeout)
			}
		})
	})
}

// TestWriteDoesNotTrustTheLooksOfAnError has errors that look as if there was no connection.
func TestWriteDoesNotTrustTheLooksOfAnError(t *testing.T) {
	t.Run("a handshake that the server refuses", func(t *testing.T) {
		// With TLS 1.3 the client is done with the handshake before the server refuses it.
		server := httptest.NewUnstartedServer(http.NotFoundHandler())
		server.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, 0)
		server.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert, MinVersion: tls.VersionTLS13}
		server.StartTLS()
		t.Cleanup(server.Close)
		session := sessionAt(t, server.URL, server.Client())
		checkEnd(t, write(t.Context(), session), unknown)
	})
	t.Run("a transport that does not tell", func(t *testing.T) {
		api := &script{answers: []answer{noConnection()}}
		checkEnd(t, write(t.Context(), sessionOver(t, api, bySubject{})), unknown)
	})
}

// failingSource is a source of credentials that gives none.
type failingSource func(context.Context) error

func (f failingSource) Token(ctx context.Context, _ *oauth.Caller) (logging.Secret, error) {
	return logging.Secret{}, f(ctx)
}

func (failingSource) Refused(*oauth.Caller, logging.Secret) bool { return false }

// TestWriteThatIsNotSent has what keeps a write from the Permit API, which could be reached.
func TestWriteThatIsNotSent(t *testing.T) {
	t.Run("no credential", func(t *testing.T) {
		// The identity provider is reached, which is no connection to the Permit API.
		provider := httptest.NewServer(replying(503, ""))
		t.Cleanup(provider.Close)
		api, session := recording(t, replying(200, `{}`))
		session.client.credentials = failingSource(func(ctx context.Context) error {
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, provider.URL, nil)
			if err != nil {
				return err
			}
			if _, err = httpcall.Do(provider.Client(), req, "test", 10); err != nil {
				return err
			}
			return credentials.ErrUnavailable
		})
		err := write(t.Context(), session)
		checkEnd(t, err, notSent)
		if !errors.Is(err, credentials.ErrUnavailable) {
			t.Errorf("the error is %v", err)
		}
		api.checkArrived(t, 0)
	})
	t.Run("a segment that is refused", func(t *testing.T) {
		api, session := recording(t, replying(200, `{}`))
		_, err := session.Write(t.Context(), http.MethodDelete, nil, nil, "v2", "users", "a/b")
		checkEnd(t, err, notSent)
		if !errors.Is(err, ErrSegment) {
			t.Errorf("the error is %v", err)
		}
		api.checkArrived(t, 0)
	})
	t.Run("a call that is over", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		api, session := recording(t, replying(200, `{}`))
		err := write(ctx, session)
		checkEnd(t, err, notSent)
		if !errors.Is(err, context.Canceled) {
			t.Errorf("the error is %v", err)
		}
		api.checkArrived(t, 0)
	})
}

// TestWritesAndReadsShareABreaker has a Permit API that is down for one and then for the other.
func TestWritesAndReadsShareABreaker(t *testing.T) {
	t.Run("reads stop writes", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			api, session := recordingInMemory(t, replying(502, ""))
			for range failures {
				_ = get(t.Context(), session)
			}
			err := write(t.Context(), session)
			checkEnd(t, err, notSent)
			if !errors.Is(err, httpcall.ErrOpen) {
				t.Errorf("the error is %v", err)
			}
			api.checkArrived(t, failures)
		})
	})
	t.Run("writes stop reads", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			api, session := recordingInMemory(t, replying(502, ""))
			for range failures {
				checkEnd(t, write(t.Context(), session), unknown)
			}
			if err := get(t.Context(), session); !errors.Is(err, httpcall.ErrOpen) {
				t.Errorf("the error is %v", err)
			}
			api.checkArrived(t, failures)
		})
	})
}

// TestWriteTakesNoUsedConnection has a server that closes each connection on its second request, as
// one does that had just closed an idle connection. Nobody could tell what became of a write there.
func TestWriteTakesNoUsedConnection(t *testing.T) {
	var used sync.Map
	api, session := recording(t, func(w http.ResponseWriter, r *http.Request) {
		if _, again := used.LoadOrStore(r.RemoteAddr, true); again {
			panic(http.ErrAbortHandler)
		}
		replying(200, `{}`)(w, r)
	})
	if err := get(t.Context(), session); err != nil {
		t.Fatal(err)
	}
	checkEnd(t, write(t.Context(), session), done)
	checkEnd(t, write(t.Context(), session), done)
	api.checkArrived(t, 3)
}

// TestWriteDoesNotUseHTTP2 has a server that speaks it, which the reads use. net/http sends a
// request without a body again when an HTTP/2 server refuses its stream or shuts down.
func TestWriteDoesNotUseHTTP2(t *testing.T) {
	for name, before := range map[string]int{"a new client": 0, "a client in use": 1} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				api := &recorder{answer: replying(200, `{}`)}
				server := httptest.NewUnstartedServer(api)
				server.EnableHTTP2 = true
				server.StartTLS()
				t.Cleanup(server.Close)
				for range before {
					_ = get(t.Context(), sessionAt(t, server.URL, server.Client()))
				}
				session := sessionAt(t, server.URL, server.Client())
				if err := get(t.Context(), session); err != nil {
					t.Fatal(err)
				}
				_, err := session.Write(t.Context(), http.MethodDelete, nil, nil, "v2", "u")
				checkEnd(t, err, done)
				if err := get(t.Context(), session); err != nil {
					t.Fatal(err)
				}
				var protocols []string
				for _, r := range api.arrived()[before:] {
					protocols = append(protocols, r.method+" "+r.proto)
				}
				want := []string{"GET HTTP/2.0", "DELETE HTTP/1.1", "GET HTTP/2.0"}
				if !slices.Equal(protocols, want) {
					t.Errorf("got %q, want %q", protocols, want)
				}
			})
		})
	}
}
