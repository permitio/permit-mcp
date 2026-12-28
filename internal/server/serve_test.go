package server_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/server"
)

// patience is how long a test waits for what it expects to happen at once.
const patience = 10 * time.Second

// watched is a listener that reports the connections that the server closes. It never waits for
// the test to read a report, which would hold up the server.
type watched struct {
	net.Listener
	closed chan struct{}
}

func (w watched) Accept() (net.Conn, error) {
	conn, err := w.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &watchedConn{Conn: conn, report: sync.OnceFunc(func() {
		select {
		case w.closed <- struct{}{}:
		default:
		}
	})}, nil
}

type watchedConn struct {
	net.Conn
	report func()
}

func (c *watchedConn) Close() error {
	c.report()
	return c.Conn.Close()
}

// served is a running Serve.
type served struct {
	addr   string
	closed <-chan struct{} // gets a value for each connection that the server closes
	stop   context.CancelFunc
	done   <-chan error // gets what Serve returned
}

func (s served) url() string { return "http://" + s.addr }

func loopback(t *testing.T) net.Listener {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return listener
}

func serve(t *testing.T, h *server.HTTPServer) served {
	t.Helper()
	listener := loopback(t)
	ctx, stop := context.WithCancel(t.Context())
	closed, done := make(chan struct{}, 1), make(chan error, 1)
	ended := make(chan struct{})
	go func() {
		done <- h.Serve(ctx, watched{Listener: listener, closed: closed})
		close(ended)
	}()
	t.Cleanup(func() {
		stop()
		select {
		case <-ended:
		case <-time.After(patience):
			t.Error("Serve did not return")
		}
	})
	return served{addr: listener.Addr().String(), closed: closed, stop: stop, done: done}
}

func await[T any](t *testing.T, c <-chan T, what string) T {
	t.Helper()
	select {
	case value := <-c:
		return value
	case <-time.After(patience):
		t.Fatalf("waited %s for %s", patience, what)
		panic("unreachable")
	}
}

// eventually tries until ok is true.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(patience); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("waited %s for %s", patience, what)
		}
	}
}

// TestSlowClients checks that the server closes the connection of a client that does not go on,
// while the client keeps it open.
func TestSlowClients(t *testing.T) {
	const head = "POST /mcp HTTP/1.1\r\nHost: " + publicHost + "\r\nAuthorization: " + token +
		"\r\nAccept: application/json, text/event-stream\r\n" +
		"Content-Type: application/json\r\nMcp-Protocol-Version: " + legacy + "\r\n"
	tests := []struct {
		name string
		cfg  server.HTTPConfig
		send string
	}{
		{
			name: "a header that does not end",
			cfg:  server.HTTPConfig{ReadHeaderTimeout: 200 * time.Millisecond},
			send: head,
		},
		{
			name: "a body that does not end",
			cfg:  server.HTTPConfig{ReadTimeout: 500 * time.Millisecond},
			send: head + "Content-Length: 1000\r\n\r\n{",
		},
		{
			name: "a connection that waits for nothing",
			cfg:  server.HTTPConfig{IdleTimeout: 200 * time.Millisecond},
			send: "GET /livez HTTP/1.1\r\nHost: probe\r\n\r\n",
		},
		{
			name: "a response that is not read",
			cfg:  server.HTTPConfig{WriteTimeout: time.Second},
			send: head + "Content-Length: " + strconv.Itoa(
				len(call(legacy)),
			) + "\r\n\r\n" + call(
				legacy,
			),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newServer()
			// More than the buffers of a connection hold.
			addTool(s, "planted", func() string { return strings.Repeat("a", 8<<20) })
			tt.cfg.ShutdownDelay = time.Millisecond
			running := serve(t, newHTTPServer(t, s, tt.cfg))
			conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", running.addr)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = conn.Close() })
			if tcp, ok := conn.(*net.TCPConn); ok {
				if err := tcp.SetReadBuffer(4 << 10); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := io.WriteString(conn, tt.send); err != nil {
				t.Fatal(err)
			}
			await(t, running.closed, "the server to close the connection")
		})
	}
}

// TestHeaderIsBounded checks that the server does not go on reading a header that is far longer
// than a token needs. It keeps the header in memory before it knows who sends it.
func TestHeaderIsBounded(t *testing.T) {
	running := serve(t, newHTTPServer(t, newServer(), server.HTTPConfig{
		ShutdownDelay: time.Millisecond,
	}))
	for size, want := range map[int]int{
		32 << 10: http.StatusOK,
		80 << 10: http.StatusRequestHeaderFieldsTooLarge,
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
			running.url()+server.LivenessPath, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+strings.Repeat("a", size))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if err := resp.Body.Close(); err != nil {
			t.Error(err)
		}
		if resp.StatusCode != want {
			t.Errorf("a header of %d bytes was answered with %d, not %d",
				size, resp.StatusCode, want)
		}
	}
}

// TestShutdown checks the order of a shutdown: readiness fails while requests are still accepted,
// then the listener closes, and Serve returns only once the call in flight was answered.
func TestShutdown(t *testing.T) {
	for _, version := range []string{latest, legacy} {
		t.Run(version, func(t *testing.T) {
			s := newServer()
			started, release := make(chan struct{}), make(chan struct{})
			addTool(s, "planted", func() string {
				started <- struct{}{}
				<-release
				return "done"
			})
			running := serve(t, newHTTPServer(t, s, server.HTTPConfig{ShutdownDelay: time.Second}))
			answered := make(chan response, 1)
			go func() {
				res, err := do(t.Context(), running.url(),
					request{header: versioned(version), body: call(version)})
				if err != nil {
					t.Error(err)
				}
				answered <- res
			}()
			await(t, started, "the call to start")
			status := func(path string) int {
				return send(t, running.url(), request{method: http.MethodGet, path: path}).status
			}
			if got := status(server.ReadinessPath); got != http.StatusOK {
				t.Fatalf("readiness is %d before the shutdown", got)
			}

			stopped := time.Now()
			running.stop()
			eventually(t, "readiness to fail", func() bool {
				return status(server.ReadinessPath) == http.StatusServiceUnavailable
			})
			// A load balancer has not seen it yet, and its requests are still served.
			if got := status(server.LivenessPath); got != http.StatusOK {
				t.Errorf("liveness is %d during the shutdown", got)
			}
			eventually(t, "the listener to close", func() bool {
				conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", running.addr)
				if err == nil {
					_ = conn.Close()
				}
				return err != nil
			})
			if waited := time.Since(stopped); waited < time.Second {
				t.Errorf("the listener closed after %s, before the delay", waited)
			}
			select {
			case err := <-running.done:
				t.Fatalf("Serve returned with a call in flight: %v", err)
			case <-time.After(100 * time.Millisecond):
			}

			close(release)
			res := await(t, answered, "the answer")
			if res.status != http.StatusOK || !strings.Contains(res.body, "done") {
				t.Errorf("the call in flight was answered %d %s", res.status, res.body)
			}
			if err := await(t, running.done, "Serve to return"); err != nil {
				t.Errorf("Serve returned %v", err)
			}
		})
	}
}

// TestShutdownEndsConnections checks that a server that shuts down has its clients take a new
// connection for their next request, so that none sends one as the server closes the old one.
func TestShutdownEndsConnections(t *testing.T) {
	s, _ := planted()
	running := serve(t, newHTTPServer(t, s, server.HTTPConfig{ShutdownDelay: time.Second}))
	client := &http.Client{Transport: &http.Transport{}}
	t.Cleanup(client.CloseIdleConnections)
	get := func(path string) (status int, ends bool) {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, running.url()+path, nil)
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
		return res.StatusCode, res.Close
	}
	if _, ends := get(server.LivenessPath); ends {
		t.Error("the connection ends before the shutdown")
	}
	running.stop()
	eventually(t, "readiness to fail", func() bool {
		status, _ := get(server.ReadinessPath)
		return status == http.StatusServiceUnavailable
	})
	for _, path := range []string{server.LivenessPath, server.ReadinessPath, "/mcp"} {
		if _, ends := get(path); !ends {
			t.Errorf("the connection of a request for %s is kept", path)
		}
	}
}

// TestServeDrainsWhenAcceptFails checks that the calls in flight end although no new connection
// can be accepted.
func TestServeDrainsWhenAcceptFails(t *testing.T) {
	s := newServer()
	started, release := make(chan struct{}), make(chan struct{})
	addTool(s, "planted", func() string {
		started <- struct{}{}
		<-release
		return "done"
	})
	h := newHTTPServer(t, s, server.HTTPConfig{})
	listener := loopback(t)
	done := make(chan error, 1)
	go func() { done <- h.Serve(t.Context(), listener) }()
	answered := make(chan response, 1)
	go func() {
		res, err := do(t.Context(), "http://"+listener.Addr().String(),
			request{header: versioned(legacy), body: call(legacy)})
		if err != nil {
			t.Error(err)
		}
		answered <- res
	}()
	await(t, started, "the call to start")
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		t.Errorf("Serve returned with a call in flight: %v", err)
		done <- err
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	if res := await(t, answered, "the answer"); !strings.Contains(res.body, "done") {
		t.Errorf("the call in flight was answered %d %s", res.status, res.body)
	}
	if err := await(t, done, "Serve to return"); err == nil {
		t.Error("Serve returned no error for a listener that failed")
	}
}

// TestShutdownGivesUp checks that a call that outlives the drain timeout does not keep the server.
func TestShutdownGivesUp(t *testing.T) {
	s := newServer()
	started, release := make(chan struct{}), make(chan struct{})
	addTool(s, "planted", func() string {
		started <- struct{}{}
		<-release
		return "done"
	})
	running := serve(t, newHTTPServer(t, s, server.HTTPConfig{
		ShutdownDelay: time.Millisecond, DrainTimeout: 100 * time.Millisecond,
	}))
	t.Cleanup(func() { close(release) })
	cut := make(chan error, 1)
	go func() {
		_, err := do(t.Context(), running.url(),
			request{header: versioned(legacy), body: call(legacy)})
		cut <- err
	}()
	await(t, started, "the call to start")
	running.stop()
	if err := await(t, running.done, "Serve to return"); err == nil {
		t.Error("Serve returned no error for a call that it cut off")
	}
	if err := await(t, cut, "the call to end"); err == nil {
		t.Error("the call was answered")
	}
}

func TestServeFails(t *testing.T) {
	s, _ := planted()
	listener := loopback(t)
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
	s := newServer()
	started, ended := make(chan struct{}, 1), make(chan error, 1)
	release := make(chan struct{})
	mcp.AddTool(s.Server, &mcp.Tool{Name: "planted"}, func(
		ctx context.Context, _ *mcp.CallToolRequest, _ struct{},
	) (*mcp.CallToolResult, any, error) {
		started <- struct{}{}
		select {
		case <-ctx.Done():
		case <-release:
		}
		ended <- ctx.Err()
		return &mcp.CallToolResult{}, nil, nil
	})
	running := serve(t, newHTTPServer(t, s, server.HTTPConfig{
		ReadTimeout: 200 * time.Millisecond, ShutdownDelay: time.Millisecond,
	}))
	asked := request{header: versioned(latest), body: call(latest)}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	gone := make(chan error, 1)
	go func() {
		_, err := do(ctx, running.url(), asked)
		gone <- err
	}()
	await(t, started, "the call to start")
	select {
	case err := <-ended:
		t.Fatalf("the call ended with %v while its client waited for it", err)
	case <-time.After(600 * time.Millisecond):
	}
	cancel()
	if err := await(t, ended, "the call to be cancelled"); err == nil {
		t.Error("the context of the call did not end")
	}
	if err := await(t, gone, "the request to end"); err == nil {
		t.Error("the cancelled request was answered")
	}
	close(release)
}

// TestWriteTimeoutBoundsAResponse checks that a call that outlives the write timeout is not
// answered, whether its response is JSON or a stream that has already begun.
func TestWriteTimeoutBoundsAResponse(t *testing.T) {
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
		time.Sleep(600 * time.Millisecond)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "done"}}}, nil, nil
	})
	running := serve(t, newHTTPServer(t, s, server.HTTPConfig{
		WriteTimeout: 300 * time.Millisecond, ShutdownDelay: time.Millisecond,
	}))
	streamed := strings.Replace(call(legacy), `"arguments":{}`,
		`"arguments":{},"_meta":{"progressToken":"p"}`, 1)
	for name, body := range map[string]string{"JSON": call(legacy), "a stream": streamed} {
		res, err := do(t.Context(), running.url(),
			request{header: versioned(legacy), body: body})
		if err == nil || strings.Contains(res.body, "done") {
			t.Errorf("%s: got %d %q and %v", name, res.status, res.body, err)
		}
		if name == "a stream" && !strings.Contains(res.body, "notifications/progress") {
			t.Errorf("the stream had not begun: %q", res.body)
		}
	}
}
