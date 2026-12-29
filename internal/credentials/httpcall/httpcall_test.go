package httpcall

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

const secret = "permit_key_FAKEsecret" //nolint:gosec // a fake

// call sends a request to path at the server, whose answer may have 10 bytes.
func call(ctx context.Context, t *testing.T, client *http.Client, url string) (int, string, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"/"+secret, nil)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := Do(client, req, "test", 10)
	return answer.Status, string(answer.Body), err
}

func answering(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func TestReturnsTheStatusAndTheBody(t *testing.T) {
	server := answering(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = io.WriteString(w, "0123456789")
	})
	status, body, err := call(t.Context(), t, server.Client(), server.URL)
	if status != http.StatusTeapot || body != "0123456789" || err != nil {
		t.Errorf("got %d, %q, %v", status, body, err)
	}
}

// TestHalfAnAnswerIsAnError has a server that sends less than it announces. Half of an answer can
// be valid JSON.
func TestHalfAnAnswerIsAnError(t *testing.T) {
	server := answering(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Length", "9")
		_, _ = io.WriteString(w, "[]")
	})
	if _, body, err := call(t.Context(), t, server.Client(), server.URL); err == nil {
		t.Errorf("got %q and no error", body)
	}
}

// TestStopsReadingALongAnswer has a server whose answer does not end, so a client that reads all of
// it runs into the deadline. The server goes on until the client hangs up.
func TestStopsReadingALongAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var hungUp bool
		server := httptest.NewTestServer(t, http.HandlerFunc(
			func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, "0123456789+")
				_ = http.NewResponseController(w).Flush()
				<-r.Context().Done()
				hungUp = true
			}))
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		status, body, err := call(ctx, t, server.Client(), "http://api.test")
		if !errors.Is(err, ErrTooLong) || status != 0 || body != "" {
			t.Errorf("got %d, %q, %v", status, body, err)
		}
		time.Sleep(time.Second) // net/http first looks for a while whether the rest is short.
		synctest.Wait()
		if !hungUp {
			t.Error("the connection is still open")
		}
	})
}

// TestTheDeadlineCoversTheWholeAnswer has servers that stop before the answer and within it.
func TestTheDeadlineCoversTheWholeAnswer(t *testing.T) {
	for name, start := range map[string]string{"before the answer": "", "in the body": "01"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				server := httptest.NewTestServer(t, http.HandlerFunc(
					func(w http.ResponseWriter, r *http.Request) {
						if start != "" {
							_, _ = io.WriteString(w, start)
							_ = http.NewResponseController(w).Flush()
						}
						<-r.Context().Done()
					}))
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				begun := time.Now()
				_, _, err := call(ctx, t, server.Client(), "http://api.test")
				if took := time.Since(begun); took != 10*time.Second ||
					!errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("after %s the error is %v", took, err)
				}
				if strings.Contains(err.Error(), secret) {
					t.Errorf("the error holds the URL: %v", err)
				}
			})
		})
	}
}

// TestACanceledRequestSaysSo cancels a request with a cause, as the SDK does with a call when its
// client is gone. Over HTTP/1, net/http returns that cause and not that the request was canceled,
// and io.EOF looks like the end of the body.
func TestACanceledRequestSaysSo(t *testing.T) {
	for name, begin := range map[string]string{"before the answer": "", "in its body": "{"} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				server := httptest.NewTestServer(t, http.HandlerFunc(
					func(w http.ResponseWriter, r *http.Request) {
						if begin != "" {
							_, _ = io.WriteString(w, begin)
							_ = http.NewResponseController(w).Flush()
						}
						<-r.Context().Done()
					}))
				ctx, cancel := context.WithCancelCause(t.Context())
				go func() {
					synctest.Wait()
					cancel(io.EOF)
				}()
				if _, _, err := call(ctx, t, server.Client(), server.URL); !errors.Is(
					err, context.Canceled) {
					t.Errorf("the error is %v", err)
				}
			})
		})
	}
}

// TestErrorsSayWhy checks that an operator can see why nothing was reached.
func TestErrorsSayWhy(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	unknownIssuer := httptest.NewUnstartedServer(http.NotFoundHandler())
	unknownIssuer.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, 0)
	unknownIssuer.StartTLS()
	t.Cleanup(unknownIssuer.Close)
	leaving := answering(t, http.RedirectHandler("/away", http.StatusFound).ServeHTTP)
	rule := ErrRedirect
	client := &http.Client{
		// The transport that is the default ends a handshake that takes 10 seconds.
		Transport:     &http.Transport{},
		CheckRedirect: func(*http.Request, []*http.Request) error { return rule },
	}

	for name, tt := range map[string]struct {
		url, want string
		rule      error
	}{
		"nothing listens":            {url: closed.URL, want: "connection refused"},
		"an unknown certificate":     {url: unknownIssuer.URL, want: "certificate"},
		"a redirect that is refused": {leaving.URL, "to another host or scheme", ErrRedirect},
		"a redirect too many":        {leaving.URL, "too many redirects", ErrRedirects},
	} {
		t.Run(name, func(t *testing.T) {
			rule = tt.rule
			_, _, err := call(t.Context(), t, client, tt.url)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("the error is %v, want it to say %q", err, tt.want)
			}
			if err != nil && strings.Contains(err.Error(), secret) {
				t.Errorf("the error holds the URL: %v", err)
			}
		})
	}
}

// TestConnectionFailed has servers that end the connection too early, and other failures, which are
// told apart from that.
func TestConnectionFailed(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return ErrRedirect
	}}
	// secure returns a server with TLS that asks for the certificate of its client.
	secure := func(t *testing.T) *httptest.Server {
		server := httptest.NewUnstartedServer(http.NotFoundHandler())
		server.Config.ErrorLog = slog.NewLogLogger(slog.DiscardHandler, 0)
		server.TLS = &tls.Config{ClientAuth: tls.RequireAnyClientCert, MinVersion: tls.VersionTLS13}
		server.StartTLS()
		t.Cleanup(server.Close)
		return server
	}
	// open returns the URL of a server that answers with text and ends the connection as end does.
	open := func(t *testing.T, text string, end func(*net.TCPConn) error) string {
		return answering(t, func(w http.ResponseWriter, _ *http.Request) {
			conn, _, err := http.NewResponseController(w).Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = io.WriteString(conn, text)
			if tcp, ok := conn.(*net.TCPConn); !ok || end(tcp) != nil {
				t.Error("the connection did not end")
			}
		}).URL
	}
	reset := func(conn *net.TCPConn) error {
		return errors.Join(conn.SetLinger(0), conn.Close())
	}
	const head = "HTTP/1.1 200 OK\r\nSecret: " + secret + "\r\nContent-Length: 9\r\n"

	for name, tt := range map[string]struct {
		server func(*testing.T) (*http.Client, string)
		want   bool
	}{
		"nothing listens": {
			func(*testing.T) (*http.Client, string) { return client, closed.URL }, true,
		},
		"closed before the answer": {func(t *testing.T) (*http.Client, string) {
			return client, open(t, "", (*net.TCPConn).Close)
		}, true},
		"closed in the headers": {func(t *testing.T) (*http.Client, string) {
			return client, open(t, head, (*net.TCPConn).Close)
		}, true},
		"closed in the body": {func(t *testing.T) (*http.Client, string) {
			return client, open(t, head+"\r\nFAKE", (*net.TCPConn).Close)
		}, true},
		"reset": {func(t *testing.T) (*http.Client, string) {
			return client, open(t, "", reset)
		}, true},
		"no HTTP": {func(t *testing.T) (*http.Client, string) {
			return client, open(t, secret+"\r\n\r\n", (*net.TCPConn).Close)
		}, false},
		"an answer that is too long": {func(t *testing.T) (*http.Client, string) {
			return client, answering(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, "0123456789+")
			}).URL
		}, false},
		"a redirect that is refused": {func(t *testing.T) (*http.Client, string) {
			return client, answering(t, http.RedirectHandler("/", http.StatusFound).ServeHTTP).URL
		}, false},
		"a certificate that the client refuses": {func(t *testing.T) (*http.Client, string) {
			return client, secure(t).URL
		}, false},
		"a certificate that the server misses": {func(t *testing.T) (*http.Client, string) {
			server := secure(t)
			return server.Client(), server.URL
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			client, url := tt.server(t)
			_, _, err := call(t.Context(), t, client, url)
			if err == nil || ConnectionFailed(err) != tt.want {
				t.Errorf("ConnectionFailed(%v) is not %v", err, tt.want)
			}
			if err != nil && strings.Contains(err.Error(), "FAKE") {
				t.Errorf("the error holds the URL or the answer: %v", err)
			}
		})
	}
	if ConnectionFailed(nil) {
		t.Error("no error is a failed connection")
	}
}

// TestADeadlineIsNoFailedConnection has a server that is connected and does not answer.
func TestADeadlineIsNoFailedConnection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		server := httptest.NewTestServer(t, http.HandlerFunc(
			func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
		))
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		_, _, err := call(ctx, t, server.Client(), "http://server.test")
		if !errors.Is(err, context.DeadlineExceeded) || ConnectionFailed(err) {
			t.Errorf("ConnectionFailed(%v) is %v", err, ConnectionFailed(err))
		}
	})
}

// TestAnAddressThatDoesNotAnswerIsNamed has a client that gives up connecting before the deadline
// of the request. The operator has to see which address that was.
func TestAnAddressThatDoesNotAnswerIsNamed(t *testing.T) {
	client := &http.Client{Transport: &http.Transport{DialContext: func(
		ctx context.Context, network, address string,
	) (net.Conn, error) {
		ctx, cancel := context.WithDeadline(ctx, time.Now())
		defer cancel()
		return new(net.Dialer).DialContext(ctx, network, address)
	}}}
	_, _, err := call(t.Context(), t, client, "http://127.0.0.1:1")
	if err == nil || err.Error() != "dial tcp 127.0.0.1:1: i/o timeout" {
		t.Errorf("the error is %v", err)
	}
}

// TestErrorsDoNotQuoteTheAnswer has a server that answers with something other than HTTP, which
// net/http quotes in its error.
func TestErrorsDoNotQuoteTheAnswer(t *testing.T) {
	for name, answer := range map[string]string{
		"not HTTP":           secret + "\r\n\r\n",
		"a malformed header": "HTTP/1.1 200 OK\r\n" + secret + "\r\n\r\n",
		"a malformed status": "HTTP/1.1 " + secret + "\r\n\r\n",
		"a malformed length": "HTTP/1.1 200 OK\r\nContent-Length: " + secret + "\r\n\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = listener.Close() }()
			go func() {
				conn, failed := listener.Accept()
				if failed != nil {
					return
				}
				_, _ = conn.Read(make([]byte, 1024))
				_, _ = io.WriteString(conn, answer)
				_ = conn.Close()
			}()
			_, _, err = call(t.Context(), t, &http.Client{}, "http://"+listener.Addr().String())
			if err == nil {
				t.Error("the answer was accepted")
			}
			for ; err != nil; err = errors.Unwrap(err) {
				if strings.Contains(err.Error(), "FAKEsecret") {
					t.Errorf("the error quotes the answer: %v", err)
				}
			}
		})
	}
}
