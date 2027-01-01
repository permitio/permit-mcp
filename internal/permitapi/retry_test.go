package permitapi

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/permitio/permit-mcp/v2/internal/credentials"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// answer is what comes back for a request.
type answer func(*http.Request) (*http.Response, error)

// script is a transport that gives its answers in turn, and the last one from then on. It needs no
// network, so that a test can run it with the clock of synctest and see how long Read waits.
type script struct {
	answers []answer
	// at is when each request came.
	at []time.Time
}

func (s *script) RoundTrip(r *http.Request) (*http.Response, error) {
	s.at = append(s.at, time.Now())
	return s.answers[min(len(s.at), len(s.answers))-1](r)
}

// waits returns how long it took from each request to the next.
func (s *script) waits() []time.Duration {
	var waits []time.Duration
	for i := 1; i < len(s.at); i++ {
		waits = append(waits, s.at[i].Sub(s.at[i-1]))
	}
	return waits
}

func body(status int, header http.Header, text io.Reader) answer {
	return func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(text)}, nil
	}
}

// refusal is an answer with that status and Retry-After, which may be empty.
func refusal(status int, retryAfter string) answer {
	return body(status, http.Header{"Retry-After": {retryAfter}},
		strings.NewReader(`{"detail": "`+answerMarker+`"}`))
}

func failure(err error) answer {
	return func(*http.Request) (*http.Response, error) { return nil, err }
}

func noConnection() answer {
	return failure(&net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")})
}

// sessionOver returns an open session whose requests go to transport.
func sessionOver(t *testing.T, transport http.RoundTripper, source credentials.Source) *Session {
	t.Helper()
	client := newClientWith(t, "https://api.permit.test", source,
		&http.Client{Transport: transport})
	return &Session{
		client: client, caller: callerNamed("dana"), organization: Organization{ID: orgA},
	}
}

func within(wait, about time.Duration) bool {
	return wait >= about*3/4 && wait <= about*5/4
}

// TestReadTriesAgain has a Permit API that fails in one way each time, and counts the requests.
func TestReadTriesAgain(t *testing.T) {
	for name, tt := range map[string]struct {
		fails answer
		again bool
	}{
		"429": {refusal(429, ""), true},
		"500": {refusal(500, ""), true},
		"501": {refusal(501, ""), true},
		"502": {refusal(502, ""), true},
		"503": {refusal(503, ""), true},
		"504": {refusal(504, ""), true},

		"no connection": {noConnection(), true},
		"a connection that is reset": {
			failure(&net.OpError{Op: "read", Net: "tcp", Err: errors.New("reset by peer")}), true,
		},
		"a connection that is closed before the answer": {failure(io.EOF), true},
		"a connection that is closed in the answer": {
			body(200, nil, iotest.ErrReader(io.ErrUnexpectedEOF)), true,
		},
		"no HTTP": {failure(errors.New("malformed HTTP response " + answerMarker)), true},

		"400": {refusal(400, ""), false},
		"401": {refusal(401, ""), false},
		"403": {refusal(403, ""), false},
		"404": {refusal(404, ""), false},
		"409": {refusal(409, ""), false},
		"422": {refusal(422, "1"), false},
		"a redirect to another host": {
			body(307, http.Header{"Location": {"https://evil.test"}}, http.NoBody), false,
		},
		"an answer that is too long": {
			body(200, nil, strings.NewReader(strings.Repeat(" ", maxAnswerBytes+1))), false,
		},
		"an answer that is no JSON": {
			body(200, nil, strings.NewReader("<html>"+answerMarker)), false,
		},
		"a bad certificate": {
			failure(&tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}), false,
		},
		"an alert of TLS": {
			failure(&net.OpError{Op: "remote error", Err: errors.New("bad certificate")}), false,
		},
		"its own deadline": {
			func(r *http.Request) (*http.Response, error) {
				<-r.Context().Done()
				return nil, r.Context().Err()
			}, false,
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				api := &script{answers: []answer{tt.fails}}
				session := sessionOver(t, api, bySubject{})
				err := session.Read(t.Context(), &struct{}{}, nil, "v2", "users")
				if err == nil {
					t.Fatal("no error")
				}
				checkText(t, err)
				waits := api.waits()
				if !tt.again {
					if len(waits) != 0 {
						t.Errorf("%d requests, want 1: %v", len(api.at), err)
					}
					return
				}
				if !errors.Is(err, ErrUnavailable) {
					t.Errorf("the error is %v", err)
				}
				if len(waits) != 2 || !within(waits[0], 500*time.Millisecond) ||
					!within(waits[1], time.Second) || time.Since(api.at[2]) != 0 {
					t.Errorf("Read waited for %v before it gave up", waits)
				}
			})
		})
	}
}

// TestReadGivesTheLastError has failures that differ.
func TestReadGivesTheLastError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := &script{answers: []answer{noConnection(), refusal(500, ""), refusal(503, "9")}}
		err := sessionOver(t, api, bySubject{}).Read(t.Context(), &struct{}{}, nil, "v2", "users")
		status, ok := errors.AsType[*StatusError](err)
		if !ok || status.Code != 503 || status.RetryAfter != 9*time.Second {
			t.Errorf("the error is %v", err)
		}
	})
}

func TestReadSucceedsInTheEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := &script{answers: []answer{
			refusal(503, ""), noConnection(),
			func(r *http.Request) (*http.Response, error) {
				if r.URL.String() != "https://api.permit.test/v2/echo?page=2" {
					t.Errorf("the request is for %s", r.URL)
				}
				id := uuid.MustParse(r.Header.Get("X-Permit-Active-Org-Id"))
				return body(200, nil, strings.NewReader(organization(id)))(r)
			},
		}}
		var used Organization
		err := sessionOver(t, api, bySubject{}).
			Read(t.Context(), &used, map[string][]string{"page": {"2"}}, "v2", "echo")
		if err != nil || used.ID != orgA || len(api.at) != 3 {
			t.Errorf("got %+v, %v after %d requests", used, err, len(api.at))
		}
	})
}

// TestReadWaitsAsLongAsItIsAsked has a Retry-After that is longer than the first wait of Read and
// about as long as the second.
func TestReadWaitsAsLongAsItIsAsked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := &script{answers: []answer{refusal(429, "7"), refusal(503, "1")}}
		err := sessionOver(t, api, bySubject{}).Read(t.Context(), &struct{}{}, nil, "v2", "users")
		waits := api.waits()
		if len(waits) != 2 || waits[0] != 7*time.Second || waits[1] < time.Second ||
			waits[1] > 1250*time.Millisecond {
			t.Errorf("Read waited for %v: %v", waits, err)
		}
	})
}

// TestReadKeepsTheDeadline has waits that would end after the deadline of the call.
func TestReadKeepsTheDeadline(t *testing.T) {
	for name, tt := range map[string]struct {
		left       time.Duration
		retryAfter string
		requests   int
	}{
		"a long Retry-After": {20 * time.Second, "30", 1},
		"as long as is left": {20 * time.Second, "20", 1},
		"the first wait":     {300 * time.Millisecond, "", 1},
		"the second wait":    {time.Second, "", 2},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), tt.left)
				defer cancel()
				api := &script{answers: []answer{refusal(429, tt.retryAfter)}}
				err := sessionOver(t, api, bySubject{}).Read(ctx, &struct{}{}, nil, "v2", "users")
				if status, ok := errors.AsType[*StatusError](err); !ok || status.Code != 429 {
					t.Errorf("the error is %v", err)
				}
				if len(api.at) != tt.requests {
					t.Fatalf("%d requests, want %d", len(api.at), tt.requests)
				}
				if late := time.Since(api.at[tt.requests-1]); late != 0 {
					t.Errorf("Read returned %s after the last answer", late)
				}
			})
		})
	}
}

func TestReadEndsWithTheCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		begun := time.Now()
		time.AfterFunc(3*time.Second, cancel)
		api := &script{answers: []answer{refusal(429, "7")}}
		err := sessionOver(t, api, bySubject{}).Read(ctx, &struct{}{}, nil, "v2", "users")
		if !errors.Is(err, context.Canceled) || !errors.Is(err, ErrUnavailable) {
			t.Errorf("the error is %v", err)
		}
		if took := time.Since(begun); took != 3*time.Second || len(api.at) != 1 {
			t.Errorf("Read returned after %s and %d requests", took, len(api.at))
		}
	})
}

// TestReadDoesNotRepeatTheTokenExchange has an identity provider whose connections fail as those
// of the Permit API do, which is to be told apart.
func TestReadDoesNotRepeatTheTokenExchange(t *testing.T) {
	for name, fails := range map[string]answer{
		"no connection": noConnection(), "a closed one": failure(io.EOF), "503": refusal(503, ""),
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				provider := &script{answers: []answer{fails}}
				exchange, err := credentials.NewExchange(credentials.ExchangeConfig{
					MCPURL: mcpURL,
					Issuers: []credentials.Issuer{{
						URL: issuer, TokenEndpoint: issuer + "/token", ClientID: mcpURL,
						ClientSecret: logging.NewSecret("permit_key_FAKEsecret"),
						Audience:     audience,
					}},
				}, &http.Client{Transport: provider})
				if err != nil {
					t.Fatal(err)
				}
				api := &script{answers: []answer{refusal(500, "")}}
				session := sessionOver(t, api, exchange)
				session.caller.Issuer = issuer
				session.caller.Token = logging.NewSecret("permit_key_FAKEtoken")
				session.caller.ExpiresAt = time.Now().Add(time.Hour)
				err = session.Read(t.Context(), &struct{}{}, nil, "v2", "users")
				if !errors.Is(err, ErrUnavailable) {
					t.Errorf("the error is %v", err)
				}
				if len(provider.at) != 1 || len(api.at) != 0 {
					t.Errorf("%d exchanges and %d requests, want one exchange",
						len(provider.at), len(api.at))
				}
			})
		})
	}
}

// failingOnce passes each request on to handler, but the first one for a path gets a 503.
type failingOnce struct {
	handler http.Handler
	paths   []string
}

func (f *failingOnce) RoundTrip(r *http.Request) (*http.Response, error) {
	first := !slices.Contains(f.paths, r.URL.Path)
	f.paths = append(f.paths, r.URL.Path)
	if first {
		return refusal(503, "")(r)
	}
	recorder := httptest.NewRecorder()
	f.handler.ServeHTTP(recorder, r)
	return recorder.Result(), nil
}

// TestOpenTriesAgain has a Permit API that fails once for each request that opens a session, and
// for the one that lists the organizations.
func TestOpenTriesAgain(t *testing.T) {
	const memberPath, orgPath = "/v2/members/me", "/v2/orgs/active/org"
	const listPath, scopePath = "/v2/orgs", "/v2/api-key/scope"
	const projectsPath, orgAPath = "/v2/projects", "/v2/orgs/aaaaaaaa-0000-4000-8000-00000000000a"
	apiKey, err := credentials.NewAPIKey(logging.NewSecret(tokenOf("key")))
	if err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		api    *backend
		caller *oauth.Caller
		source credentials.Source
		paths  []string
	}{
		"a member": {
			member(me("dana", notSuperuser, grant(orgA, "read")), orgA),
			callerNamed("dana"),
			bySubject{},
			[]string{memberPath, memberPath, orgPath, orgPath, listPath, listPath},
		},
		"a superuser": {
			superuser(grant(orgA, "read")), callerNamed("dana"),
			bySubject{},
			[]string{
				memberPath, memberPath, orgPath, orgPath, projectsPath, projectsPath,
				orgAPath, orgAPath,
			},
		},
		"an API key": {
			&backend{accounts: map[string]account{
				tokenOf("key"): {scope: scope(orgA), orgs: []uuid.UUID{orgA}},
			}},
			nil, apiKey,
			[]string{scopePath, scopePath, listPath, listPath},
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				transport := &failingOnce{handler: tt.api}
				client := newClientWith(t, "https://api.permit.test", tt.source,
					&http.Client{Transport: transport})
				session, err := client.Open(t.Context(), tt.caller, "")
				if err != nil || session.Organization().ID != orgA {
					t.Fatalf("after the requests %q: %v", transport.paths, err)
				}
				if _, err = session.Organizations(t.Context()); err != nil ||
					!slices.Equal(transport.paths, tt.paths) {
					t.Errorf("after the requests %q: %v", transport.paths, err)
				}
			})
		})
	}
}

func TestGetDoesNotTryAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := &script{answers: []answer{refusal(503, "")}}
		session := sessionOver(t, api, bySubject{})
		err := session.Get(t.Context(), &struct{}{}, nil, "v2", "users")
		if !errors.Is(err, ErrUnavailable) || len(api.at) != 1 {
			t.Errorf("%d requests, want 1: %v", len(api.at), err)
		}
	})
}

// TestTheWaitsDiffer checks that callers who failed together do not come back together.
func TestTheWaitsDiffer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var first, second []time.Duration
		for range 100 {
			api := &script{answers: []answer{refusal(503, "")}}
			err := sessionOver(t, api, bySubject{}).
				Read(t.Context(), &struct{}{}, nil, "v2", "users")
			waits := api.waits()
			if len(waits) != 2 {
				t.Fatalf("Read waited %d times: %v", len(waits), err)
			}
			first, second = append(first, waits[0]), append(second, waits[1])
		}
		for about, waits := range map[time.Duration][]time.Duration{
			500 * time.Millisecond: first, time.Second: second,
		} {
			shortest, longest := slices.Min(waits), slices.Max(waits)
			if !within(shortest, about) || !within(longest, about) ||
				longest-shortest < about/10 {
				t.Errorf("the waits of about %s are from %s to %s", about, shortest, longest)
			}
		}
	})
}

// TestARealConnectionFails checks that what net/http says of a server that is down or closes the
// connection is what Read tries again after. It uses Get, which asks once.
func TestARealConnectionFails(t *testing.T) {
	for name, tt := range map[string]struct {
		down, http2 bool
		text        string
	}{
		"down":                          {down: true},
		"before the answer":             {},
		"in the answer":                 {text: "{"},
		"before the answer over HTTP/2": {http2: true},
		"in the answer over HTTP/2":     {http2: true, text: "{"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				server := httptest.NewUnstartedServer(http.HandlerFunc(
					func(w http.ResponseWriter, r *http.Request) {
						if (r.ProtoMajor == 2) != tt.http2 {
							t.Errorf("the request came over %s", r.Proto)
						}
						if tt.text != "" {
							_, _ = io.WriteString(w, tt.text)
							_ = http.NewResponseController(w).Flush()
						}
						panic(http.ErrAbortHandler)
					}))
				server.EnableHTTP2 = tt.http2
				server.StartTLS()
				t.Cleanup(server.Close)
				if tt.down {
					server.Close()
				}
				session := sessionOver(t, nil, bySubject{})
				session.client = newClientWith(t, server.URL, bySubject{}, server.Client())
				err := session.Get(t.Context(), &struct{}{}, nil, "v2", "users")
				if !errors.Is(err, errConnection) || !errors.Is(err, ErrUnavailable) ||
					!strings.Contains(err.Error(), "the connection to the Permit API failed: ") {
					t.Errorf("the error is %v", err)
				}
			})
		})
	}
}
