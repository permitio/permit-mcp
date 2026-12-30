package server_test

import (
	"io"
	"log" //nolint:depguard // To put back what slog.SetDefault changes in it.
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/server"
)

// lockedBuffer is a writer that the goroutines of a server share with the test.
type lockedBuffer struct {
	mu   sync.Mutex
	text strings.Builder
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.text.String()
}

// capture returns a logger of every level. Until the test ends, what is logged with the default
// loggers of slog and log goes to the same place.
func capture(t *testing.T) (*slog.Logger, *lockedBuffer) {
	t.Helper()
	logs := new(lockedBuffer)
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	previous, writer, flags := slog.Default(), log.Writer(), log.Flags()
	slog.SetDefault(logger)
	t.Cleanup(func() {
		slog.SetDefault(previous)
		log.SetOutput(writer)
		log.SetFlags(flags)
	})
	return logger, logs
}

// TestNothingSecretIsLogged sends requests that are served and requests that are refused, over
// both transports, and checks that no log or error has their token or any of their body.
func TestNothingSecretIsLogged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const secret = "planted-secret"
		logger, logs := capture(t)
		s := server.New("v9.9.9", noDeps, logger)
		addTool(s, "planted", func() string { return "done" })
		body := func(version string) string {
			return strings.Replace(call(version), `"arguments":{}`,
				`"arguments":{"value":"`+secret+`"}`, 1)
		}

		running := serve(t, newHTTPServer(t, s, server.HTTPConfig{
			Logger: logger, MaxRequestBodyBytes: 1 << 10,
		}))
		for _, tt := range []struct {
			request
			status int
		}{
			{request{header: versioned(legacy), body: body(legacy)}, http.StatusOK},
			{request{header: versioned(latest), body: body(latest)}, http.StatusOK},
			{
				request{
					header: versioned(legacy, "Authorization", token+secret),
					body:   body(legacy),
				},
				http.StatusUnauthorized,
			},
			{
				request{
					header: versioned(legacy, "Origin", "https://app.example"),
					body:   body(legacy),
				},
				http.StatusForbidden,
			},
			{request{header: versioned("2025-06-18"), body: body(legacy)}, http.StatusBadRequest},
			{
				request{header: versioned(legacy, "Mcp-Name", "other"), body: body(legacy)},
				http.StatusBadRequest,
			},
			{request{header: versioned(legacy), body: "no JSON " + secret}, http.StatusBadRequest},
			{
				request{header: versioned(legacy), body: `{"value":"` + secret + `"}`},
				http.StatusBadRequest,
			},
			{
				request{header: versioned(legacy), body: strings.Repeat(secret, 100)},
				http.StatusRequestEntityTooLarge,
			},
			{
				request{method: http.MethodGet, header: versioned(legacy)},
				http.StatusMethodNotAllowed,
			},
			{
				request{header: versioned(legacy), body: `{"jsonrpc":"2.0","id":1,` +
					`"method":"logging/setLevel","params":{"level":"` + secret + `"}}`},
				http.StatusOK,
			},
			{
				request{header: versioned(legacy), body: `{"jsonrpc":"2.0",` +
					`"method":"notifications/cancelled",` +
					`"params":{"requestId":"` + secret + `","reason":"` + secret + `"}}`},
				http.StatusAccepted,
			},
		} {
			if got := running.send(t, tt.request); got.status != tt.status {
				t.Errorf("status %d, want %d for %q: %s", got.status, tt.status, tt.body, got.body)
			}
		}
		running.stop()
		if err := <-running.done; err != nil {
			t.Error(err)
		}

		for _, line := range []string{
			"no JSON " + secret, `{"value":"` + secret + `"}`, "[" + body(legacy) + "]",
		} {
			err := server.ServeStdio(t.Context(), s, audit.New(logger, nil),
				strings.NewReader(line+"\n"), io.Discard)
			if err == nil || strings.Contains(err.Error(), secret) {
				t.Errorf("ServeStdio returned %v for %q", err, line)
			}
		}
		// A call that comes before initialize is one that the server logs.
		early := strings.NewReader(body(legacy) + "\n")
		err := server.ServeStdio(t.Context(), s, audit.New(logger, nil), early, io.Discard)
		if err != nil {
			t.Error(err)
		}

		got := logs.String()
		if !strings.Contains(got, "level=") {
			t.Errorf("nothing was logged: %q", got)
		}
		for _, leaked := range []string{secret, "permit_key_FAKE"} {
			if strings.Contains(got, leaked) {
				t.Errorf("the logs have %q:\n%s", leaked, got)
			}
		}
	})
}

// TestARemovedMethodIsNotLogged sends a method that 2026-07-28 does not have any more. The answer
// says so, and a client could fill the log with the line that the SDK writes for each.
func TestARemovedMethodIsNotLogged(t *testing.T) {
	logger, logs := capture(t)
	base := listen(t, server.New("v9.9.9", noDeps, logger), server.HTTPConfig{Logger: logger})
	res := send(t, base, request{
		header: http.Header{"Mcp-Protocol-Version": {latest}, "Mcp-Method": {"ping"}},
		body: `{"jsonrpc":"2.0","id":1,"method":"ping","params":{"_meta":{` +
			`"io.modelcontextprotocol/protocolVersion":"` + latest + `",` +
			`"io.modelcontextprotocol/clientCapabilities":{}}}}`,
	})
	if res.status != http.StatusNotFound || logs.String() != "" {
		t.Errorf("status %d: %s, and the log has %s", res.status, res.body, logs)
	}
}

// TestPanicOfATool checks that a tool that panics fails its own call and no other, and that the
// value of the panic, which may hold what the call did, is not logged.
func TestPanicOfATool(t *testing.T) {
	logger, logs := capture(t)
	s := server.New("v9.9.9", noDeps, logger)
	addTool(s, "planted", func() string { panic("planted-secret") })
	base := listen(t, s, server.HTTPConfig{Logger: logger})
	for range 2 {
		res := send(t, base, request{header: versioned(legacy), body: call(legacy)})
		if res.status != http.StatusOK ||
			!strings.Contains(res.body, `"error":{"code":-32603,"message":"internal error"}`) {
			t.Errorf("status %d: %s", res.status, res.body)
		}
	}
	got := logs.String()
	if !strings.Contains(got, "panicked") || strings.Contains(got, "planted-secret") {
		t.Errorf("the logs are:\n%s", got)
	}
}

// elsewhere is what a tool panics with that has caught a panic on another goroutine.
type elsewhere struct{}

func (elsewhere) Stack() []byte { return []byte("the-other-goroutine") }

// TestPanicOnAnotherGoroutine checks that the log has the stack that leads to the mistake.
func TestPanicOnAnotherGoroutine(t *testing.T) {
	logger, logs := capture(t)
	s := server.New("v9.9.9", noDeps, logger)
	addTool(s, "planted", func() string { panic(elsewhere{}) })
	base := listen(t, s, server.HTTPConfig{Logger: logger})
	send(t, base, request{header: versioned(legacy), body: call(legacy)})
	if got := logs.String(); !strings.Contains(got, "stack=the-other-goroutine") {
		t.Errorf("the logs are:\n%s", got)
	}
}
