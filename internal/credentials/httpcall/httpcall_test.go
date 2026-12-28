package httpcall

import (
	"context"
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
		if err == nil || errors.Is(err, context.DeadlineExceeded) {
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
