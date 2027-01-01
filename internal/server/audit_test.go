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
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/credentials"
	"github.com/permitio/permit-mcp/v2/internal/limits"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
	"github.com/permitio/permit-mcp/v2/internal/server"
	"github.com/permitio/permit-mcp/v2/internal/tools"
)

// audited returns a server that has every tool, its audit log, and the log that both write to.
func audited() (*server.Server, *audit.Log, *lockedBuffer) {
	logs := new(lockedBuffer)
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	log := audit.New(logger, nil)
	deps := writing
	deps.Audit = log
	return server.New("v9.9.9", deps, logger), log, logs
}

// outcomes returns how the calls of the audit records ended, and checks who they name.
func outcomes(t *testing.T, logs *lockedBuffer, member string) []string {
	t.Helper()
	var ended []string
	for line := range strings.Lines(logs.String()) {
		var record struct{ Msg, Member, Outcome string }
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		if record.Msg != "tool call" {
			continue
		}
		if record.Member != member {
			t.Errorf("the member is %q in %s", record.Member, line)
		}
		ended = append(ended, record.Outcome)
	}
	if strings.Contains(logs.String(), "planted") {
		t.Errorf("the log has what the client sent: %s", logs)
	}
	return ended
}

func toolCall(params string) string {
	return `{"jsonrpc":"2.0","id":7,"method":"tools/call"` + params + `}`
}

// TestEachCallOverHTTPHasOneRecord sends calls that are refused at every step after the sign-in:
// by the gate, by the SDK before and after its middleware, and by the tool.
func TestEachCallOverHTTPHasOneRecord(t *testing.T) {
	whoami := toolCall(`,"params":{"name":"whoami","arguments":{}}`)
	for name, tt := range map[string]struct {
		header http.Header
		body   string
		want   []string
	}{
		"an unknown tool": {
			versioned(legacy), toolCall(`,"params":{"name":"planted"}`), []string{"unknown_tool"},
		},
		"unknown input": {
			versioned(legacy),
			toolCall(`,"params":{"name":"whoami","arguments":{"planted":"planted"}}`),
			[]string{"invalid_input"},
		},
		"no params": {versioned(legacy), toolCall(""), []string{"invalid_input"}},
		"params as a list": {
			versioned(legacy), toolCall(`,"params":[1]`), []string{"invalid_input"},
		},
		"no id": {
			versioned(legacy), strings.Replace(whoami, `"id":7,`, "", 1), []string{"invalid_input"},
		},
		"a version that is not served": {
			versioned("2025-06-18"), whoami, []string{"invalid_input"},
		},
		"a header that names another tool": {
			versioned(legacy, "Mcp-Name", "planted"), whoami, []string{"invalid_input"},
		},
		"a body that is not said to be JSON": {
			versioned(legacy, "Content-Type", "text/plain"), whoami, []string{"invalid_input"},
		},
		"no header that names the method": {
			versioned(latest), whoami, []string{"invalid_input"},
		},
		"another method": {
			versioned(legacy), `{"jsonrpc":"2.0","id":7,"method":"tools/list"}`, nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, log, logs := audited()
			cfg := config(server.HTTPConfig{Audit: log})
			h, err := server.NewHTTPServer(s, cfg,
				server.Auth{Protect: signInWith(oauth.ScopeRead), Challenge: challenge})
			if err != nil {
				t.Fatal(err)
			}
			listening := httptest.NewServer(h.Handler())
			defer listening.Close()
			answer := send(t, listening.URL, request{header: tt.header, body: tt.body})
			listening.Close() // It waits for the handler, whose last act is the record.
			if got := outcomes(t, logs, "dana"); !slices.Equal(got, tt.want) {
				t.Errorf("the outcomes are %q, want %q; the answer is %d %s",
					got, tt.want, answer.status, answer.body)
			}
			if got := refusals(t, logs); got != nil {
				t.Errorf("the log has %q besides the record", got)
			}
		})
	}
}

// TestAClientThatIsGoneHasOneRecord sends calls whose client disconnects before they begin, or at
// about that time. The gate writes a record for a call that never began, so none may begin after
// that. The SDK sees to it: it closes the session of a request before it returns, and that waits
// for every call that it has taken.
func TestAClientThatIsGoneHasOneRecord(t *testing.T) {
	const calls = 300
	for _, version := range []string{legacy, latest} {
		t.Run(version, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, log, logs := audited()
				h, err := server.NewHTTPServer(s, config(server.HTTPConfig{
					Audit: log, CallerRequests: limits.Limit{PerMinute: calls, Burst: calls},
				}), server.Auth{Protect: signInWith(), Challenge: challenge})
				if err != nil {
					t.Fatal(err)
				}
				for i := range calls {
					ctx, disconnect := context.WithCancel(t.Context())
					r := httptest.NewRequestWithContext(ctx, http.MethodPost, publicURL,
						strings.NewReader(call(version)))
					r.Header = versioned(version, "Authorization", token,
						"Content-Type", "application/json",
						"Accept", "application/json, text/event-stream")
					if i%2 == 0 {
						disconnect()
					} else {
						go disconnect()
					}
					h.Handler().ServeHTTP(httptest.NewRecorder(), r)
				}
				synctest.Wait() // Whatever would still begin has begun.
				if got := outcomes(t, logs, "dana"); len(got) != calls {
					t.Errorf("%d records of %d calls", len(got), calls)
				}
			})
		})
	}
}

// TestEachCallOverStdioHasOneRecord does the same for stdio, where the SDK refuses calls that come
// before initialize too.
func TestEachCallOverStdioHasOneRecord(t *testing.T) {
	unknown := toolCall(`,"params":{"name":"planted"}`)
	for name, tt := range map[string]struct {
		lines []string
		want  []string
	}{
		"an unknown tool": {
			[]string{initialize(legacy), initialized, unknown}, []string{"unknown_tool"},
		},
		"no params": {
			[]string{initialize(legacy), initialized, toolCall("")}, []string{"invalid_input"},
		},
		"before initialize": {[]string{unknown}, []string{"invalid_input"}},
		"no id": {
			[]string{initialize(legacy), initialized, strings.Replace(unknown, `"id":7,`, "", 1)},
			[]string{"invalid_input"},
		},
		"no call": {[]string{initialize(legacy), initialized}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, log, logs := audited()
				in := strings.NewReader(strings.Join(tt.lines, "\n") + "\n")
				if err := server.ServeStdio(t.Context(), s, log, in, io.Discard); err != nil {
					t.Fatal(err)
				}
				if got := outcomes(t, logs, ""); !slices.Equal(got, tt.want) {
					t.Errorf("the outcomes are %q, want %q: %s", got, tt.want, logs)
				}
			})
		})
	}
}

// TestATraceNamesTheProtocol checks which version of the protocol the span of a call names: the one
// that the call is served with, and never another one that its client wrote.
func TestATraceNamesTheProtocol(t *testing.T) {
	type sender func(*testing.T, *server.Server, *audit.Log)
	overHTTP := func(version, tool string) sender {
		return func(t *testing.T, s *server.Server, log *audit.Log) {
			t.Helper()
			sendTo(t, s, log, signInWith(oauth.ScopeRead), callOf(version, tool))
		}
	}
	overStdio := func(lines ...string) sender {
		return func(t *testing.T, s *server.Server, log *audit.Log) {
			t.Helper()
			in := strings.NewReader(strings.Join(lines, "\n") + "\n")
			if err := server.ServeStdio(t.Context(), s, log, in, io.Discard); err != nil {
				t.Fatal(err)
			}
		}
	}
	older := toolCall(`,"params":{"name":"planted"}`)
	for name, tt := range map[string]struct {
		send sender
		want string
	}{
		"http, " + latest: {overHTTP(latest, "planted"), latest},
		"http, " + legacy: {overHTTP(legacy, "planted"), legacy},
		// These two are refused before the SDK gets them.
		"http, no scope, " + latest: {overHTTP(latest, "apply_data_change"), latest},
		"http, no scope, " + legacy: {overHTTP(legacy, "apply_data_change"), legacy},
		"http, not served":          {overHTTP("2025-06-18", "planted"), ""},
		"stdio, " + latest:          {overStdio(call(latest)), latest},
		"stdio, " + legacy: {
			overStdio(initialize(legacy), initialized, older), legacy,
		},
		// The server answers initialize with the version that it serves.
		"stdio, not served": {
			overStdio(initialize("planted"), initialized, older), legacy,
		},
		"stdio, " + latest + " has no initialize": {
			overStdio(initialize(latest), initialized, older), legacy,
		},
	} {
		t.Run(name, func(t *testing.T) {
			spans := tracetest.NewInMemoryExporter()
			logger := slog.New(slog.DiscardHandler)
			deps := writing
			deps.Audit = audit.New(logger, sdktrace.NewTracerProvider(sdktrace.WithSyncer(spans)))
			tt.send(t, server.New("v9.9.9", deps, logger), deps.Audit)
			got := spans.GetSpans()
			if len(got) != 1 {
				t.Fatalf("%d spans, want 1", len(got))
			}
			named := ""
			for _, attribute := range got[0].Attributes {
				if attribute.Key == "mcp.protocol.version" {
					named = attribute.Value.AsString()
				}
			}
			if named != tt.want {
				t.Errorf("the span names the version %q, want %q", named, tt.want)
			}
		})
	}
}

// TestARefusedCallHasItsRecordAtOnce checks that the record of a call that the SDK refuses does not
// wait for the end of the connection, which can be days away. The call has the id of one that was
// canceled, and the SDK answers that one too, but only before 2026-07-28.
func TestARefusedCallHasItsRecordAtOnce(t *testing.T) {
	for version, answers := range map[string]int{latest: 1, legacy: 2} {
		t.Run(version, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				logs, out := new(lockedBuffer), new(lockedBuffer)
				logger := slog.New(slog.NewJSONHandler(logs, nil))
				log := audit.New(logger, nil)
				deps, asked := slowAPI(t, log)
				in, client := io.Pipe()
				defer in.Close()
				done := make(chan error, 1)
				go func() {
					s := server.New("v1", deps, logger)
					done <- server.ServeStdio(t.Context(), s, log, in, out)
				}()
				send := func(line string) {
					if _, err := io.WriteString(client, line+"\n"); err != nil {
						t.Fatal(err)
					}
				}
				if version == legacy {
					send(strings.Replace(initialize(legacy), `"id":1`, `"id":0`, 1))
					send(initialized)
				}
				send(strings.Replace(call(version), "planted", "whoami", 1))
				<-asked
				send(`{"jsonrpc":"2.0","method":"notifications/cancelled",` +
					`"params":{"requestId":1}}`)
				time.Sleep(time.Second) // The call takes a moment to end.
				send(strings.Replace(call(version), `"planted"`, `7`, 1))
				synctest.Wait()
				want := []string{"canceled", "invalid_input"}
				if got := outcomes(t, logs, ""); !slices.Equal(got, want) {
					t.Errorf("the outcomes are %q while the connection is open, want %q", got, want)
				}
				if got := strings.Count(out.String(), `"id":1,`); got != answers {
					t.Errorf("%d of the two calls have an answer, want %d: %s", got, answers, out)
				}
				if err := client.Close(); err != nil {
					t.Fatal(err)
				}
				if err := <-done; err != nil {
					t.Errorf("ServeStdio returned %v", err)
				}
			})
		})
	}
}

// TestAPanicHasARecord has the Permit API client panic, as it is nil, in the middle of a call.
func TestAPanicHasARecord(t *testing.T) {
	logs := new(lockedBuffer)
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	log := audit.New(logger, nil)
	s := server.New("v9.9.9", tools.Deps{Audit: log, APIKey: true}, logger)
	_, err := connect(t, s, "").CallTool(t.Context(), &mcp.CallToolParams{Name: "whoami"})
	if err == nil || !strings.Contains(err.Error(), "internal error") {
		t.Errorf("the client sees %v", err)
	}
	if got := outcomes(t, logs, ""); !slices.Equal(got, []string{"failed"}) {
		t.Errorf("the outcomes are %q", got)
	}
}

// slowAPI has a Permit API that answers nothing, and calls that take a moment to end once they are
// canceled. It says when it got a request.
func slowAPI(t *testing.T, log *audit.Log) (tools.Deps, <-chan struct{}) {
	t.Helper()
	asked := make(chan struct{}, 1)
	key, err := credentials.NewAPIKey(logging.NewSecret("permit_key_FAKE"))
	if err != nil {
		t.Fatal(err)
	}
	api, err := permitapi.New("https://api.permit.test", key, &http.Client{Transport: roundTrip(
		func(r *http.Request) (*http.Response, error) {
			asked <- struct{}{}
			<-r.Context().Done()
			time.Sleep(50 * time.Millisecond)
			return nil, context.Cause(r.Context()) // As net/http does over HTTP/1.
		})})
	if err != nil {
		t.Fatal(err)
	}
	return tools.Deps{API: api, APIKey: true, Audit: log}, asked
}

// callWhoami is a call of whoami by a client of 2026-07-28.
func callWhoami() request {
	header := versioned(latest)
	header.Set("Mcp-Name", "whoami")
	return request{header: header, body: strings.Replace(call(latest), "planted", "whoami", 1)}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestACallThatIsGivenUpHasARecord checks that a server that ends while a call runs waits for the
// record of the call, which it cancels.
func TestACallThatIsGivenUpHasARecord(t *testing.T) {
	t.Run("stdio", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			logs := new(lockedBuffer)
			logger := slog.New(slog.NewJSONHandler(logs, nil))
			log := audit.New(logger, nil)
			deps, _ := slowAPI(t, log)
			lines := []string{
				initialize(legacy),
				initialized,
				toolCall(`,"params":{"name":"whoami"}`),
			}
			err := server.ServeStdio(t.Context(), server.New("v1", deps, logger), log,
				strings.NewReader(strings.Join(lines, "\n")), io.Discard)
			if err == nil || !strings.Contains(err.Error(), "not finished in time") {
				t.Errorf("ServeStdio returned %v", err)
			}
			if got := outcomes(t, logs, ""); len(got) != 1 {
				t.Errorf("the outcomes are %q", got)
			}
		})
	})
	t.Run("http", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			logs := new(lockedBuffer)
			logger := slog.New(slog.NewJSONHandler(logs, nil))
			log := audit.New(logger, nil)
			deps, asked := slowAPI(t, log)
			running := serve(t, newHTTPServer(t, server.New("v1", deps, logger),
				// A longer one would see the request to the Permit API end by its own deadline.
				server.HTTPConfig{DrainTimeout: time.Second, Audit: log}))
			cut := make(chan error, 1)
			go func() {
				_, err := running.do(t.Context(), callWhoami())
				cut <- err
			}()
			<-asked
			running.stop()
			if err := <-running.done; err == nil {
				t.Error("Serve returned no error for a call that it cut off")
			}
			if got := outcomes(t, logs, ""); !slices.Equal(got, []string{"canceled"}) {
				t.Errorf("the outcomes are %q", got)
			}
			if err := <-cut; err == nil {
				t.Error("the call was answered")
			}
		})
	})
}

// TestACallThatAPersonStops has a client that closes its response, as one of 2026-07-28 does to
// cancel a call. Nothing is wrong with the server then, so its log has nothing to alert anybody.
func TestACallThatAPersonStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logs := new(lockedBuffer)
		logger := slog.New(slog.NewJSONHandler(logs, nil))
		log := audit.New(logger, nil)
		deps, asked := slowAPI(t, log)
		running := serve(t, newHTTPServer(t, server.New("v1", deps, logger),
			server.HTTPConfig{Audit: log}))
		ctx, stop := context.WithCancel(t.Context())
		go func() {
			<-asked
			stop()
		}()
		if _, err := running.do(ctx, callWhoami()); err == nil {
			t.Error("the call was answered")
		}
		time.Sleep(time.Second) // The call takes a moment to end.
		if got := outcomes(t, logs, ""); !slices.Equal(got, []string{"canceled"}) {
			t.Errorf("the outcomes are %q", got)
		}
		for line := range strings.Lines(logs.String()) {
			if !strings.Contains(line, `"level":"INFO"`) {
				t.Errorf("the log has %s", line)
			}
		}
	})
}

// failing is an output that takes the answer to initialize and nothing after it.
type failing struct{ written int }

func (f *failing) Write(p []byte) (int, error) {
	f.written++
	if f.written > 1 {
		return 0, io.ErrClosedPipe
	}
	return len(p), nil
}

// TestACallThatNeverBeganIsCanceled has a client that reads no more answers while a call runs. The
// SDK starts none of its further calls then, and their records must not say that they were invalid.
func TestACallThatNeverBeganIsCanceled(t *testing.T) {
	for _, stdin := range []string{"open", "closed"} {
		t.Run("stdin is "+stdin, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				logs := new(lockedBuffer)
				logger := slog.New(slog.NewJSONHandler(logs, nil))
				log := audit.New(logger, nil)
				deps, asked := slowAPI(t, log)
				in, client := io.Pipe()
				defer in.Close()
				done := make(chan error, 1)
				go func() {
					done <- server.ServeStdio(t.Context(), server.New("v1", deps, logger), log, in,
						new(failing))
				}()
				send := func(line string) {
					if _, err := io.WriteString(client, line+"\n"); err != nil {
						t.Fatal(err)
					}
				}
				send(initialize(legacy))
				send(initialized)
				send(toolCall(`,"params":{"name":"whoami"}`))
				<-asked
				// The answer to this one is the first that fails.
				send(strings.Replace(toolCall(`,"params":{"name":"planted"}`), "7", "8", 1))
				synctest.Wait()
				send(strings.Replace(toolCall(`,"params":{"name":"whoami"}`), "7", "9", 1))
				if stdin == "closed" {
					_ = client.Close() // It never fails.
				}
				if err := <-done; err == nil {
					t.Error("ServeStdio returned no error for an output that fails")
				}
				want := []string{"unknown_tool", "canceled", "canceled"}
				if got := outcomes(t, logs, ""); !slices.Equal(got, want) {
					t.Errorf("the outcomes are %q, want %q", got, want)
				}
			})
		})
	}
}

// TestACallWithAnIDInUseHasARecord has two calls with one id at a time. The SDK does not answer the
// second one, so its record waits for the end of the connection. After an orderly one, it was
// refused. Any other end leaves calls that nobody refused too, such as one that comes at the moment
// of a signal, and their records must not say that they were invalid.
func TestACallWithAnIDInUseHasARecord(t *testing.T) {
	for name, tt := range map[string]struct {
		out  io.Writer
		end  func(hangUp, answer, signal func())
		want string
	}{
		"the client closes stdin": {
			io.Discard, func(hangUp, answer, _ func()) { hangUp(); answer() }, "invalid_input",
		},
		"a signal": {
			io.Discard,
			func(_, answer, signal func()) { answer(); synctest.Wait(); signal() },
			"canceled",
		},
		"the answer to the first one fails": {
			new(failing),
			func(hangUp, answer, _ func()) { hangUp(); synctest.Wait(); answer() },
			"canceled",
		},
		"the first one does not end": {
			io.Discard,
			func(hangUp, answer, _ func()) { hangUp(); time.Sleep(time.Minute); answer() },
			"canceled",
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s, log, logs := audited()
				started, release := make(chan struct{}), make(chan struct{})
				addTool(s, "planted", func() string {
					close(started)
					<-release
					return "done"
				})
				in, client := io.Pipe()
				defer in.Close()
				ctx, signal := context.WithCancel(t.Context())
				defer signal()
				done := make(chan struct{})
				go func() {
					defer close(done)
					_ = server.ServeStdio(ctx, s, log, in, tt.out)
				}()
				twice := toolCall(`,"params":{"name":"planted"}`)
				for _, line := range []string{initialize(legacy), initialized, twice, twice} {
					if _, err := io.WriteString(client, line+"\n"); err != nil {
						t.Fatal(err)
					}
				}
				<-started
				synctest.Wait()
				tt.end(func() { _ = client.Close() }, func() { close(release) }, signal)
				<-done
				synctest.Wait()
				got := outcomes(t, logs, "")
				slices.Sort(got)
				if !slices.Equal(got, []string{tt.want, "unknown_tool"}) {
					t.Errorf("the outcomes are %q, want %q for the second call", got, tt.want)
				}
			})
		})
	}
}

// TestALongIDDoesNotFloodTheLog has a client whose request id is as long as a request may be, and
// who does not take the answer. The SDK logs the id then.
func TestALongIDDoesNotFloodTheLog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, log, logs := audited()
		lines := []string{initialize(legacy), initialized, strings.Replace(
			toolCall(`,"params":{"name":"planted"}`), "7", `"`+strings.Repeat("x", 100_000)+`"`, 1)}
		err := server.ServeStdio(t.Context(), s, log,
			strings.NewReader(strings.Join(lines, "\n")), new(failing))
		if err == nil {
			t.Error("ServeStdio returned no error for an output that fails")
		}
		got := logs.String()
		if !strings.Contains(got, "failed to write response") || len(got) > 4096 {
			t.Errorf("the log has %d bytes and starts with %.300s", len(got), got)
		}
	})
}

// panicking is a log handler with a bug.
type panicking struct{ slog.Handler }

func (panicking) Handle(context.Context, slog.Record) error { panic("planted") }

// TestTheGuardCoversTheAuditLog has the middleware of the tools panic, outside of any tool. Where
// the guard does not cover it, that ends the process.
func TestTheGuardCoversTheAuditLog(t *testing.T) {
	broken := audit.New(slog.New(panicking{slog.NewTextHandler(io.Discard, nil)}), nil)
	s := server.New("v9.9.9", tools.Deps{Audit: broken}, slog.New(slog.DiscardHandler))
	_, err := connect(t, s, "").CallTool(t.Context(), &mcp.CallToolParams{Name: "whoami"})
	if err == nil || !strings.Contains(err.Error(), "internal error") {
		t.Errorf("the client sees %v", err)
	}
}

// TestWhatIsSentUpfront checks the size of what a client gives its model before the first call. The
// limit for all of it together is our own, as every session pays for these texts: shorten one
// before you raise it. Clients have limits for each text alone, such as 4,096 characters in Claude
// Code.
func TestWhatIsSentUpfront(t *testing.T) {
	session := connect(t, newKeyServer(), "")
	instructions := session.InitializeResult().Instructions
	listed, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	size := len(instructions)
	for _, tool := range listed.Tools {
		size += len(tool.Description)
	}
	if instructions == "" || len(listed.Tools) == 0 || size >= 5120 {
		t.Errorf("%d tools and %d characters of instructions and descriptions",
			len(listed.Tools), size)
	}
}
