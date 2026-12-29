package server_test

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
	"github.com/permitio/permit-mcp/v2/internal/server"
	"github.com/permitio/permit-mcp/v2/internal/tools"
)

// pipes is a listener whose connections are in memory, for a server in a bubble of synctest. A
// pipe holds nothing back: what one side writes waits until the other one reads it.
type pipes struct {
	conns   chan net.Conn
	gone    chan struct{} // closed with the listener
	dropped chan struct{} // gets a value when the server closes a connection, if it has room
	close   func()
}

func newPipes() *pipes {
	p := &pipes{
		conns: make(chan net.Conn), gone: make(chan struct{}), dropped: make(chan struct{}, 1),
	}
	p.close = sync.OnceFunc(func() { close(p.gone) })
	return p
}

func (p *pipes) Accept() (net.Conn, error) {
	select {
	case conn := <-p.conns:
		return conn, nil
	case <-p.gone:
		return nil, net.ErrClosed
	}
}

func (p *pipes) Close() error {
	p.close()
	return nil
}

func (p *pipes) Addr() net.Addr { return &net.TCPAddr{} }

// dial opens a connection. It goes into the DialContext of an http.Transport too.
func (p *pipes) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	client, conn := net.Pipe()
	select {
	case p.conns <- &pipe{Conn: conn, dropped: p.dropped}:
		return client, nil
	case <-p.gone:
		return nil, net.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// pipe is the side of a connection that the server has.
type pipe struct {
	net.Conn

	dropped chan<- struct{}
}

func (p *pipe) Close() error {
	select {
	case p.dropped <- struct{}{}:
	default:
	}
	return p.Conn.Close()
}

// served is a running Serve.
type served struct {
	*pipes

	client *http.Client // opens a connection for each request
	stop   context.CancelFunc
	done   <-chan error // gets what Serve returned
}

// serve runs Serve until t ends, which is to be the test of a bubble.
func serve(t *testing.T, h *server.HTTPServer) served {
	t.Helper()
	listener := newPipes()
	ctx, stop := context.WithCancel(t.Context())
	done, ended := make(chan error, 1), make(chan struct{})
	go func() {
		defer close(ended)
		done <- h.Serve(ctx, listener)
	}()
	t.Cleanup(func() {
		stop()
		<-ended
	})
	return served{pipes: listener, stop: stop, done: done, client: &http.Client{
		Transport: &http.Transport{DialContext: listener.dial, DisableKeepAlives: true},
	}}
}

func (s served) send(t *testing.T, r request) response {
	t.Helper()
	res, err := s.do(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// do is send for a goroutine of a test, which may not end the test.
func (s served) do(ctx context.Context, r request) (response, error) {
	return do(ctx, s.client, "http://"+publicHost, r)
}

// stillServes checks that a server, which sends what it returns to done, has not returned once
// everything in the bubble waits.
func stillServes(t *testing.T, done <-chan error) {
	t.Helper()
	synctest.Wait()
	select {
	case err := <-done:
		t.Fatalf("the server returned with a call in flight: %v", err)
	default:
	}
}

// closedAfter returns how long a server with cfg leaves the connection of a client open that sends
// text and then nothing. The client takes what the server sends if it reads.
func closedAfter(
	t *testing.T, cfg server.HTTPConfig, text string, reads bool,
) (waited time.Duration) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		s, _ := planted()
		running := serve(t, newHTTPServer(t, s, cfg))
		conn, err := running.dial(t.Context(), "", "")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = conn.Close() }()
		if reads {
			go func() { _, _ = io.Copy(io.Discard, conn) }()
		}
		begun := time.Now()
		if _, err := io.WriteString(conn, text); err != nil {
			t.Fatal(err)
		}
		<-running.dropped
		// After an answer net/http leaves the client half a second to read it.
		waited = time.Since(begun).Truncate(time.Second)
	})
	return waited
}

// TestSlowClients checks how long the server waits for a client that does not go on, by default
// and with other timeouts.
func TestSlowClients(t *testing.T) {
	others := server.HTTPConfig{
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second,
		WriteTimeout: 7 * time.Second, IdleTimeout: 9 * time.Second,
	}
	const head = "POST /mcp HTTP/1.1\r\nHost: " + publicHost + "\r\nAuthorization: " + token +
		"\r\nAccept: application/json, text/event-stream\r\n" +
		"Content-Type: application/json\r\nMcp-Protocol-Version: " + legacy + "\r\n"
	for name, tt := range map[string]struct {
		send              string
		reads             bool
		byDefault, others time.Duration
	}{
		"a header that does not end": {
			send: head, reads: true, byDefault: 10 * time.Second, others: others.ReadHeaderTimeout,
		},
		"a body that does not end": {
			send: head + "Content-Length: 1000\r\n\r\n{", reads: true,
			byDefault: 30 * time.Second, others: others.ReadTimeout,
		},
		"a connection that waits for nothing": {
			send: "GET /livez HTTP/1.1\r\nHost: probe\r\n\r\n", reads: true,
			byDefault: 620 * time.Second, others: others.IdleTimeout,
		},
		"a response that is not read": {
			send: head + "Content-Length: " + strconv.Itoa(len(call(legacy))) + "\r\n\r\n" +
				call(legacy),
			byDefault: 2 * time.Minute, others: others.WriteTimeout,
		},
	} {
		t.Run(name, func(t *testing.T) {
			if got := closedAfter(t, server.HTTPConfig{}, tt.send, tt.reads); got != tt.byDefault {
				t.Errorf("by default the connection was closed after %s", got)
			}
			if got := closedAfter(t, others, tt.send, tt.reads); got != tt.others {
				t.Errorf("the connection was closed after %s, not %s", got, tt.others)
			}
		})
	}
}

// TestHeaderIsBounded checks that the server does not go on reading a header that is far longer
// than a token needs. It keeps the header in memory before it knows who sends it.
func TestHeaderIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		running := serve(t, newHTTPServer(t, newServer(), server.HTTPConfig{}))
		for size, want := range map[int]int{
			32 << 10: http.StatusOK,
			80 << 10: http.StatusRequestHeaderFieldsTooLarge,
		} {
			res := running.send(t, request{
				method: http.MethodGet, path: server.LivenessPath,
				header: http.Header{"Authorization": {"Bearer " + strings.Repeat("a", size)}},
			})
			if res.status != want {
				t.Errorf("a header of %d bytes: status %d, want %d", size, res.status, want)
			}
		}
	})
}

// addHeldTool adds a tool named planted whose calls run until release is closed. It returns what
// gets a value as a call starts.
func addHeldTool(s *server.Server, release <-chan struct{}) <-chan struct{} {
	started := make(chan struct{}, 1)
	addTool(s, "planted", func() string {
		started <- struct{}{}
		<-release
		return "done"
	})
	return started
}

// TestShutdown checks the order of a shutdown: readiness fails while requests are still accepted,
// then the listener closes, and Serve returns only once the call in flight was answered.
func TestShutdown(t *testing.T) {
	for version, tt := range map[string]struct{ configured, delay time.Duration }{
		latest: {0, 5 * time.Second},
		legacy: {3 * time.Second, 3 * time.Second},
	} {
		t.Run(version, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, release := newServer(), make(chan struct{})
				started := addHeldTool(s, release)
				running := serve(t, newHTTPServer(t, s,
					server.HTTPConfig{ShutdownDelay: tt.configured}))
				answered := make(chan response, 1)
				go func() {
					res, err := running.do(t.Context(),
						request{header: versioned(version), body: call(version)})
					if err != nil {
						t.Error(err)
					}
					answered <- res
				}()
				<-started
				status := func(path string) int {
					return running.send(t, request{method: http.MethodGet, path: path}).status
				}
				if got := status(server.ReadinessPath); got != http.StatusOK {
					t.Errorf("readiness is %d before the shutdown", got)
				}

				stopped := time.Now()
				running.stop()
				synctest.Wait()
				if got := status(server.ReadinessPath); got != http.StatusServiceUnavailable {
					t.Errorf("readiness is %d during the shutdown", got)
				}
				// A load balancer has not seen it yet, and its requests are still served.
				if got := status(server.LivenessPath); got != http.StatusOK {
					t.Errorf("liveness is %d during the shutdown", got)
				}
				<-running.gone
				if waited := time.Since(stopped); waited != tt.delay {
					t.Errorf("the listener closed after %s", waited)
				}
				stillServes(t, running.done)

				close(release)
				res := <-answered
				if res.status != http.StatusOK || !strings.Contains(res.body, "done") {
					t.Errorf("the call in flight was answered %d %s", res.status, res.body)
				}
				if err := <-running.done; err != nil {
					t.Errorf("Serve returned %v", err)
				}
			})
		})
	}
}

// TestShutdownEndsConnections checks that a server that shuts down has its clients take a new
// connection for their next request, so that none sends one as the server closes the old one.
func TestShutdownEndsConnections(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := planted()
		running := serve(t, newHTTPServer(t, s, server.HTTPConfig{}))
		client := &http.Client{Transport: &http.Transport{DialContext: running.dial}}
		defer client.CloseIdleConnections()
		ends := func(path string) bool {
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
				"http://"+publicHost+path, nil)
			if err != nil {
				t.Fatal(err)
			}
			res, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if _, err := io.Copy(io.Discard, res.Body); err != nil {
				t.Fatal(err)
			}
			return res.Close
		}
		if ends(server.LivenessPath) {
			t.Error("the connection ends before the shutdown")
		}
		running.stop()
		synctest.Wait()
		for _, path := range []string{server.LivenessPath, server.ReadinessPath, "/mcp"} {
			if !ends(path) {
				t.Errorf("the connection of a request for %s is kept", path)
			}
		}
	})
}

// TestServeDrainsWhenAcceptFails checks that the calls in flight end although no new connection
// can be accepted, and that the server is not ready for others by then.
func TestServeDrainsWhenAcceptFails(t *testing.T) {
	for name, stopped := range map[string]bool{
		"as it serves": false, "in the delay of a shutdown": true,
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, release := newServer(), make(chan struct{})
				started := addHeldTool(s, release)
				h := newHTTPServer(t, s, server.HTTPConfig{})
				running := serve(t, h)
				answered := make(chan response, 1)
				go func() {
					res, err := running.do(t.Context(),
						request{header: versioned(legacy), body: call(legacy)})
					if err != nil {
						t.Error(err)
					}
					answered <- res
				}()
				<-started
				if stopped {
					running.stop()
					synctest.Wait()
				}
				if err := running.Close(); err != nil {
					t.Fatal(err)
				}
				stillServes(t, running.done)
				ready := httptest.NewRecorder()
				h.Handler().ServeHTTP(ready, httptest.NewRequestWithContext(t.Context(),
					http.MethodGet, server.ReadinessPath, nil))
				if ready.Code != http.StatusServiceUnavailable {
					t.Errorf("readiness is %d", ready.Code)
				}

				close(release)
				if res := <-answered; !strings.Contains(res.body, "done") {
					t.Errorf("the call in flight was answered %d %s", res.status, res.body)
				}
				if err := <-running.done; err == nil {
					t.Error("Serve returned no error for a listener that failed")
				}
			})
		})
	}
}

// TestShutdownGivesUp checks that a call that outlives the drain timeout does not keep the server.
// The end of its connection cancels a call of 2026-07-28, and the server waits until it is over.
// One of 2025-11-25 goes on, and the server waits a second for it.
func TestShutdownGivesUp(t *testing.T) {
	for version, more := range map[string]time.Duration{latest: 0, legacy: time.Second} {
		t.Run(version, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newServer()
				started, ended := addEndlessTool(s.Server)
				// A call has 50 seconds, so none that ends with its context outlives the default.
				running := serve(t, newHTTPServer(t, s,
					server.HTTPConfig{DrainTimeout: 30 * time.Second}))
				cut := make(chan error, 1)
				go func() {
					_, err := running.do(t.Context(),
						request{header: versioned(version), body: call(version)})
					cut <- err
				}()
				<-started
				stopped := time.Now()
				running.stop()
				if err := <-running.done; err == nil {
					t.Error("Serve returned no error for a call that it cut off")
				}
				waited := time.Since(stopped).Truncate(100 * time.Millisecond)
				if waited != 35*time.Second+more {
					t.Errorf("Serve returned after %s", waited)
				}
				if err := <-cut; err == nil {
					t.Error("the call was answered")
				}
				<-ended
			})
		})
	}
}

// crowded is a listener that cannot open a connection at first, as when the process has too many
// files open.
type crowded struct {
	*pipes

	once sync.Once
}

func (c *crowded) Accept() (conn net.Conn, err error) {
	c.once.Do(func() { err = syscall.EMFILE })
	if err != nil {
		return nil, err
	}
	return c.pipes.Accept()
}

// TestTheLogHasWhatTheListenerSays checks that the server goes on when a connection fails, and that
// its operators read of it where they read the rest.
func TestTheLogHasWhatTheListenerSays(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := planted()
		// Without capture, as the listener writes to the default logger when it has no other.
		logs := new(lockedBuffer)
		logger := slog.New(slog.NewTextHandler(logs, nil))
		h := newHTTPServer(t, s, server.HTTPConfig{Logger: logger})
		listener := &crowded{pipes: newPipes()}
		ctx, stop := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- h.Serve(ctx, listener) }()
		conn, err := listener.dial(ctx, "", "")
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.Close()
		stop()
		if err := <-done; err != nil {
			t.Errorf("Serve returned %v", err)
		}
		if got := logs.String(); !strings.Contains(got, "too many open files") {
			t.Errorf("the log has %q", got)
		}
	})
}

func TestServeFails(t *testing.T) {
	s, _ := planted()
	listener := newPipes()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	if err := newHTTPServer(t, s, server.HTTPConfig{}).Serve(t.Context(), listener); err == nil {
		t.Error("Serve returned no error for a closed listener")
	}
}

// TestCallAndItsRequest checks what ends the context of a running call. A client of 2026-07-28
// cancels a call by closing its response, and the timeout for reading the request has no say.
func TestCallAndItsRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := newServer()
		started, ended := make(chan struct{}), make(chan error, 1)
		mcp.AddTool(s.Server, &mcp.Tool{Name: "planted"}, func(
			ctx context.Context, _ *mcp.CallToolRequest, _ struct{},
		) (*mcp.CallToolResult, any, error) {
			close(started)
			<-ctx.Done()
			ended <- ctx.Err()
			return &mcp.CallToolResult{}, nil, nil
		})
		running := serve(t, newHTTPServer(t, s, server.HTTPConfig{}))
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		gone := make(chan error, 1)
		go func() {
			_, err := running.do(ctx, request{header: versioned(latest), body: call(latest)})
			gone <- err
		}()
		<-started
		time.Sleep(40 * time.Second) // A client has 30 seconds to send a request, and a call 50.
		synctest.Wait()
		select {
		case err := <-ended:
			t.Fatalf("the call ended with %v while its client waited for it", err)
		default:
		}
		left := time.Now()
		cancel()
		if err := <-ended; err == nil || time.Since(left) != 0 {
			t.Errorf("the call ended with %v, %s after its client left", err, time.Since(left))
		}
		if err := <-gone; err == nil {
			t.Error("the cancelled request was answered")
		}
	})
}

// TestWriteTimeoutBoundsAResponse checks that a call that outlives the write timeout, which is two
// minutes, is not answered, whether its response is JSON or a stream that has already begun.
func TestWriteTimeoutBoundsAResponse(t *testing.T) {
	for name, body := range map[string]string{"JSON": call(legacy), "a stream": tracked()} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := newServer()
				mcp.AddTool(s.Server, &mcp.Tool{Name: "planted"}, func(
					ctx context.Context, req *mcp.CallToolRequest, _ struct{},
				) (*mcp.CallToolResult, any, error) {
					if progress := req.Params.GetProgressToken(); progress != nil {
						if err := req.Session.NotifyProgress(ctx,
							&mcp.ProgressNotificationParams{ProgressToken: progress}); err != nil {
							return nil, nil, err
						}
					}
					time.Sleep(2*time.Minute + time.Second)
					return &mcp.CallToolResult{
						Content: []mcp.Content{&mcp.TextContent{Text: "done"}},
					}, nil, nil
				})
				running := serve(t, newHTTPServer(t, s, server.HTTPConfig{}))
				res, err := running.do(t.Context(),
					request{header: versioned(legacy), body: body})
				if err == nil || strings.Contains(res.body, "done") {
					t.Errorf("got %d %q and %v", res.status, res.body, err)
				}
				if name == "a stream" && !strings.Contains(res.body, "notifications/progress") {
					t.Errorf("the stream had not begun: %q", res.body)
				}
			})
		})
	}
}

// stuck are credentials that never come, so that a call takes all the time that it has.
type stuck struct{}

func (stuck) Token(ctx context.Context, _ *oauth.Caller) (logging.Secret, error) {
	<-ctx.Done()
	return logging.Secret{}, ctx.Err()
}

func (stuck) Refused(*oauth.Caller, logging.Secret) bool { return false }

// TestTheLongestCallIsAnswered has a call that takes all its time, after a body that did too. A
// client gets the answer with the timeouts that the server has by default. One that does not ask
// for progress hears nothing until then, which is less than the 5 minutes that the Permit MCP
// Gateway waits. So the server needs no keep-alives of its own.
func TestTheLongestCallIsAnswered(t *testing.T) {
	for name, meta := range map[string]string{
		"JSON": "", "a stream": `,"_meta":{"progressToken":"p"}`,
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				api, err := permitapi.New("https://api.permit.test", stuck{}, http.DefaultClient)
				if err != nil {
					t.Fatal(err)
				}
				s := server.New("v9.9.9", tools.Deps{API: api, APIKey: true},
					slog.New(slog.DiscardHandler))
				conn, err := serve(t, newHTTPServer(t, s, server.HTTPConfig{})).
					dial(t.Context(), "", "")
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = conn.Close() }()

				body := strings.NewReplacer(`"planted"`, `"whoami"`, `"arguments":{}`,
					`"arguments":{}`+meta).Replace(call(legacy))
				begun := time.Now()
				send := func(text string) {
					if _, sendErr := io.WriteString(conn, text); sendErr != nil {
						t.Error(sendErr)
					}
				}
				send("POST /mcp HTTP/1.1\r\nHost: " + publicHost + "\r\nAuthorization: " + token +
					"\r\nContent-Type: application/json\r\nAccept: application/json," +
					" text/event-stream\r\nMcp-Protocol-Version: " + legacy +
					"\r\nContent-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n")
				time.Sleep(29 * time.Second)
				send(body)
				res, err := http.ReadResponse(bufio.NewReader(conn), nil)
				if err != nil {
					t.Fatalf("no answer after %s: %v", time.Since(begun), err)
				}
				defer func() { _ = res.Body.Close() }()
				answer, err := io.ReadAll(res.Body)
				if err != nil || !strings.Contains(string(answer), `"isError":true`) {
					t.Errorf("the answer is %d %q (%v)", res.StatusCode, answer, err)
				}
				if took := time.Since(begun); took < 75*time.Second || took > 2*time.Minute {
					t.Errorf("the answer came after %s", took)
				}
			})
		})
	}
}
