package server_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/server"
)

// stdioEnv makes the test binary serve stdio on its own stdin and stdout in place of running the
// tests.
const stdioEnv = "PERMIT_MCP_TEST_STDIO"

func TestMain(m *testing.M) {
	if os.Getenv(stdioEnv) == "" {
		os.Exit(m.Run())
	}
	// With no logger the server logs to stderr, never to stdout.
	s := server.New("v1", noDeps, nil)
	addTool(s, "planted", func() string { return "done" })
	err := server.ServeStdio(
		context.Background(), s, audit.New(nil, nil), os.Stdin, os.Stdout)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

// initialize opens a connection that asks for version.
func initialize(version string) string {
	return `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"` +
		version + `","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`
}

const initialized = `{"jsonrpc":"2.0","method":"notifications/initialized"}`

// messages reads the lines of out and fails the test on a line that is no JSON-RPC response.
func messages(t *testing.T, out *bufio.Scanner) (string, bool) {
	t.Helper()
	if !out.Scan() {
		return "", false
	}
	message, err := jsonrpc.DecodeMessage(out.Bytes())
	if _, ok := message.(*jsonrpc.Response); err != nil || !ok {
		t.Fatalf("stdout has a line that is no response: %q", out.Text())
	}
	return out.Text(), true
}

// TestStdoutOfTheProcess runs the server on the real stdin and stdout of a process and checks
// that stdout has the answers and nothing else.
func TestStdoutOfTheProcess(t *testing.T) {
	//nolint:gosec // G702: the test binary runs itself.
	cmd := exec.CommandContext(t.Context(), os.Args[0])
	cmd.Env = append(os.Environ(), stdioEnv+"=1")
	var logs strings.Builder
	cmd.Stderr = &logs
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	out := bufio.NewScanner(stdout)
	for _, exchange := range []struct{ send, want string }{
		// The server logs this call, which comes too early.
		{send: `{"jsonrpc":"2.0","id":9,"method":"tools/list"}`, want: `"error"`},
		{send: initialize(legacy), want: `"protocolVersion":"` + legacy},
		{
			send: initialized + "\n" + call(legacy),
			want: `"text":"done"`,
		},
	} {
		if _, err := io.WriteString(in, exchange.send+"\n"); err != nil {
			t.Fatal(err)
		}
		if got, ok := messages(t, out); !ok || !strings.Contains(got, exchange.want) {
			t.Fatalf("sent %s, got %q, want %s; stderr: %s", exchange.send, got, exchange.want,
				logs.String())
		}
	}
	if err := in.Close(); err != nil {
		t.Fatal(err)
	}
	for {
		if _, more := messages(t, out); !more {
			break
		}
	}
	if err := cmd.Wait(); err != nil {
		t.Fatalf("%v; stderr: %s", err, logs.String())
	}
	if !strings.Contains(logs.String(), "level=") {
		t.Errorf("stderr has no logs: %q", logs.String())
	}
}

// stdio is a running ServeStdio.
type stdio struct {
	in   *io.PipeWriter
	out  *bufio.Scanner
	stop context.CancelFunc
	done <-chan error
}

func serveStdio(t *testing.T, planted func() string) stdio {
	t.Helper()
	s := newServer()
	addTool(s, "planted", planted)
	return serveStdioOn(t, s)
}

func serveStdioOn(t *testing.T, s *server.Server) stdio {
	t.Helper()
	return serveStdioThrough(t, s, func(out io.Writer) io.Writer { return out })
}

// serveStdioThrough is serveStdioOn with what wrap makes of the output of the server.
func serveStdioThrough(t *testing.T, s *server.Server, wrap func(io.Writer) io.Writer) stdio {
	t.Helper()
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	out := wrap(outWriter)
	go func() {
		done <- server.ServeStdio(ctx, s, discard, inReader, out)
		// A server that has returned reads and writes no more, and the test must not wait.
		_ = inReader.Close()
		_ = outWriter.Close()
	}()
	t.Cleanup(func() {
		stop()
		_ = inWriter.Close()
		_ = outReader.Close()
	})
	return stdio{in: inWriter, out: bufio.NewScanner(outReader), stop: stop, done: done}
}

func (s stdio) send(t *testing.T, line string) {
	t.Helper()
	if _, err := io.WriteString(s.in, line+"\n"); err != nil {
		t.Fatal(err)
	}
}

func (s stdio) receive(t *testing.T, want string) {
	t.Helper()
	got, ok := messages(t, s.out)
	if !ok || !strings.Contains(got, want) {
		t.Fatalf("got %q, want %s", got, want)
	}
}

// TestStdioEnds checks the two ordinary ends of a connection.
func TestStdioEnds(t *testing.T) {
	for _, end := range []string{"the context ends", "the client closes stdin"} {
		t.Run(end, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				s := serveStdio(t, func() string { return "" })
				// A blank line is not a message and is passed over.
				s.send(t, "\n"+initialize(legacy)+"\r")
				s.receive(t, legacy)
				if end == "the context ends" {
					s.stop()
				} else if err := s.in.Close(); err != nil {
					t.Fatal(err)
				}
				if err := <-s.done; err != nil {
					t.Errorf("ServeStdio returned %v", err)
				}
			})
		})
	}
}

// TestStdioReadsAhead sends long messages in one go, so that the server reads the next ones while
// it still hands out the first. Each has to arrive as it was sent.
func TestStdioReadsAhead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var in strings.Builder
		in.WriteString(initialize(legacy) + "\n" + initialized + "\n")
		want := []string{"1"}
		for number := range 100 {
			id := fmt.Sprintf("ping-%d", number)
			want = append(want, id)
			in.WriteString(`{"jsonrpc":"2.0","id":"` + id + `","method":"ping","params":{"_meta":` +
				`{"note":"` + strings.Repeat("a", 3000) + `"}}}` + "\n")
		}
		out := new(lockedBuffer)
		if err := server.ServeStdio(
			t.Context(), newServer(), discard, strings.NewReader(in.String()), out); err != nil {
			t.Fatal(err)
		}
		var got []string
		for line := range strings.Lines(out.String()) {
			message, err := jsonrpc.DecodeMessage([]byte(line))
			response, ok := message.(*jsonrpc.Response)
			if err != nil || !ok || response.Error != nil {
				t.Fatalf("the server wrote %q", line)
			}
			got = append(got, fmt.Sprint(response.ID.Raw()))
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%d of %d calls have their answer", len(got), len(want))
		}
	})
}

// TestStdioPassesOnWhatIsNoCall has a client that answers a request nobody made, and a server that
// tells of the progress of a call before it answers. The server follows the calls by both streams.
func TestStdioPassesOnWhatIsNoCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		srv := newServer()
		mcp.AddTool(srv.Server, &mcp.Tool{Name: "planted"}, func(
			ctx context.Context, req *mcp.CallToolRequest, _ struct{},
		) (*mcp.CallToolResult, any, error) {
			return &mcp.CallToolResult{}, nil, req.Session.NotifyProgress(ctx,
				&mcp.ProgressNotificationParams{ProgressToken: req.Params.GetProgressToken()})
		})
		s := serveStdioOn(t, srv)
		s.send(t, initialize(legacy))
		s.receive(t, legacy)
		s.send(t, initialized)
		s.send(t, `{"jsonrpc":"2.0","id":9,"result":{}}`)
		s.send(t, tracked())
		if !s.out.Scan() || !strings.Contains(s.out.Text(), "notifications/progress") {
			t.Errorf("the server wrote %q before its answer", s.out.Text())
		}
		s.receive(t, `"id":1`)
		if err := s.in.Close(); err != nil {
			t.Fatal(err)
		}
		if err := <-s.done; err != nil {
			t.Errorf("ServeStdio returned %v", err)
		}
	})
}

// connectionEnds are the ways that a connection comes to its end.
var connectionEnds = []struct {
	name  string
	end   func(t *testing.T, s stdio)
	drain time.Duration // how long the calls in flight have to be answered
	fails bool
}{
	{name: "a signal", end: func(_ *testing.T, s stdio) { s.stop() }},
	{name: "the client closes stdin", drain: 10 * time.Second, end: func(t *testing.T, s stdio) {
		t.Helper()
		if err := s.in.Close(); err != nil {
			t.Fatal(err)
		}
	}},
	{
		name: "a line is no message", drain: 10 * time.Second, fails: true,
		end: func(t *testing.T, s stdio) {
			t.Helper()
			s.send(t, "hello")
		},
	},
}

// TestStdioAnswersTheCallInFlight checks that a call that runs when its connection comes to an end
// is not cut off, unless by a signal, and that its answer is sent.
func TestStdioAnswersTheCallInFlight(t *testing.T) {
	for _, tt := range connectionEnds {
		if tt.drain == 0 {
			continue
		}
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started, release := make(chan struct{}), make(chan struct{})
				s := serveStdio(t, func() string {
					close(started)
					<-release
					return "done"
				})
				s.send(t, initialize(legacy))
				s.receive(t, legacy)
				s.send(t, initialized)
				s.send(t, call(legacy))
				<-started
				tt.end(t, s)
				stillServes(t, s.done)
				close(release)
				s.receive(t, `"text":"done"`)
				if err := <-s.done; (err != nil) != tt.fails {
					t.Errorf("ServeStdio returned %v", err)
				}
			})
		})
	}
}

// TestStdioGivesUp checks that a call that does not end, although it is canceled, does not keep the
// server for longer than one that has just begun to change something. Its client can have canceled
// it before, and waits for no answer then. Nor does an answer that nobody reads.
func TestStdioGivesUp(t *testing.T) {
	const canceled, unread = "a call that its client canceled", "an answer that nobody reads"
	for _, tt := range connectionEnds {
		for _, left := range []string{"a call", canceled, unread} {
			t.Run(tt.name+", with "+left, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					started, release := make(chan struct{}), make(chan struct{})
					s := serveStdio(t, func() string {
						close(started)
						<-release
						return "done"
					})
					s.send(t, initialize(legacy))
					s.receive(t, legacy)
					s.send(t, initialized)
					s.send(t, call(legacy))
					<-started
					switch left {
					case canceled:
						s.send(t, `{"jsonrpc":"2.0","method":"notifications/cancelled",`+
							`"params":{"requestId":1}}`)
					case unread:
						release <- struct{}{}
					}
					synctest.Wait()
					before := time.Now()
					tt.end(t, s)
					// The clock of the test moves on once everything waits.
					err := <-s.done
					waited := time.Since(before)
					if err == nil || !strings.Contains(err.Error(), "not finished in time") ||
						waited != tt.drain+22*time.Second {
						t.Errorf("ServeStdio returned %v after %s", err, waited)
					}
					close(release)
				})
			})
		}
	}
}

// addEndlessTool adds a tool that runs until its call is canceled, and returns what is closed once
// it runs, and once it has ended. It takes one call.
func addEndlessTool(s *mcp.Server) (started, ended <-chan struct{}) {
	runs, over := make(chan struct{}), make(chan struct{})
	mcp.AddTool(s, &mcp.Tool{Name: "planted"}, func(
		ctx context.Context, _ *mcp.CallToolRequest, _ struct{},
	) (*mcp.CallToolResult, any, error) {
		close(runs)
		defer close(over)
		<-ctx.Done()
		return nil, nil, ctx.Err()
	})
	return runs, over
}

// TestStdioStopsAtASignal ends the server as MCP clients do. Some close its stdin first and wait
// for some seconds, others do not. Either way they soon kill a server that goes on after the
// signal. The calls have to be canceled before that, as they would leave no audit record.
func TestStdioStopsAtASignal(t *testing.T) {
	for _, stdin := range []string{"open", "closed"} {
		t.Run("stdin is "+stdin, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				srv := newServer()
				started, ended := addEndlessTool(srv.Server)
				inReader, inWriter := io.Pipe()
				outReader, outWriter := io.Pipe()
				ctx, stop := context.WithCancel(t.Context())
				done := make(chan error, 1)
				// serveStdio would close stdin once the server has returned. That of a process
				// stays open.
				go func() { done <- server.ServeStdio(ctx, srv, discard, inReader, outWriter) }()
				s := stdio{in: inWriter, out: bufio.NewScanner(outReader), stop: stop, done: done}
				s.send(t, initialize(legacy))
				s.receive(t, legacy)
				s.send(t, initialized)
				s.send(t, call(legacy))
				<-started
				if stdin == "closed" {
					if err := s.in.Close(); err != nil {
						t.Fatal(err)
					}
				}
				time.Sleep(2 * time.Second)
				stillServes(t, s.done)
				before := time.Now()
				s.stop()
				err := <-s.done
				if waited := time.Since(before); waited != 0 || err == nil ||
					!strings.Contains(err.Error(), "not finished in time") {
					t.Errorf("ServeStdio returned %v, %s after the signal", err, waited)
				}
				select {
				case <-ended:
				default:
					t.Error("the call still runs")
				}
				// A client that has not learned of the end goes on calling.
				go func() { _, _ = io.WriteString(s.in, call(legacy)+"\n") }()
				synctest.Wait()
				_ = s.in.Close()
				_ = outReader.Close()
			})
		})
	}
}

// TestStdioForgetsCancelledCalls checks that the server does not wait to answer a call that its
// client has cancelled. The SDK sends no answer to one of 2026-07-28.
func TestStdioForgetsCancelledCalls(t *testing.T) {
	const large = "9007199254740993" // A float64 cannot hold it.
	for _, tt := range []struct {
		name, version, id string
		leaves            bool // The client closes stdin before the call has ended.
	}{
		{name: latest, version: latest, id: "1"},
		{name: legacy, version: legacy, id: "1"},
		{name: "a large id", version: latest, id: large},
		{name: latest + ", and leaves", version: latest, id: "1", leaves: true},
		{name: legacy + ", and leaves", version: legacy, id: "1", leaves: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				srv := newServer()
				started, _ := addEndlessTool(srv.Server)
				s := serveStdioOn(t, srv)
				meta := ""
				if tt.version == legacy {
					s.send(t, initialize(legacy))
					s.receive(t, legacy)
					s.send(t, initialized)
				} else {
					meta = `,"_meta":{"io.modelcontextprotocol/protocolVersion":"` + latest + `",` +
						`"io.modelcontextprotocol/clientCapabilities":{}}`
				}
				s.send(t, strings.Replace(call(tt.version), `"id":1`, `"id":`+tt.id, 1))
				<-started
				go func() {
					for s.out.Scan() {
					}
				}()
				s.send(t, `{"jsonrpc":"2.0","method":"notifications/cancelled",`+
					`"params":{"requestId":`+tt.id+meta+`}}`)
				if !tt.leaves {
					synctest.Wait()
				}
				before := time.Now()
				if err := s.in.Close(); err != nil {
					t.Fatal(err)
				}
				if err := <-s.done; err != nil || time.Since(before) != 0 {
					t.Errorf("ServeStdio returned %v after %s", err, time.Since(before))
				}
			})
		})
	}
}

// heldOut sends the bytes of its second Write and then holds that Write back, as a loaded machine
// may.
type heldOut struct {
	out    io.Writer
	writes atomic.Int64
	resume <-chan struct{}
}

func (h *heldOut) Write(p []byte) (int, error) {
	n, err := h.out.Write(p)
	if h.writes.Add(1) == 2 {
		<-h.resume
	}
	return n, err
}

// TestStdioAnswersACallThatReusesAnID checks that the answer to a call is not lost when its client
// gives it the id of the call before, as soon as it has read that one's answer.
func TestStdioAnswersACallThatReusesAnID(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, release, resume := make(chan struct{}), make(chan struct{}), make(chan struct{})
		var runs atomic.Int64
		srv := newServer()
		addTool(srv, "planted", func() string {
			if runs.Add(1) == 2 {
				close(started)
				<-release
			}
			return "done"
		})
		s := serveStdioThrough(t, srv, func(out io.Writer) io.Writer {
			return &heldOut{out: out, resume: resume}
		})
		s.send(t, initialize(legacy))
		s.receive(t, legacy)
		s.send(t, initialized)
		s.send(t, call(legacy))
		s.receive(t, `"text":"done"`)
		s.send(t, call(legacy))
		<-started
		close(resume)
		if err := s.in.Close(); err != nil {
			t.Fatal(err)
		}
		stillServes(t, s.done)
		close(release)
		s.receive(t, `"text":"done"`)
		if err := <-s.done; err != nil {
			t.Errorf("ServeStdio returned %v", err)
		}
	})
}

var errBroken = errors.New("planted: the output failed")

// failingOut fails every Write once broken is set, after a wait of slow.
type failingOut struct {
	out    io.Writer
	broken atomic.Bool
	slow   time.Duration
}

func (f *failingOut) Write(p []byte) (int, error) {
	if f.broken.Load() {
		time.Sleep(f.slow)
		return 0, errBroken
	}
	return f.out.Write(p)
}

// TestStdioEndsWhenItsOutputFails checks that the server does not wait for answers that can no
// longer be sent, and says why.
func TestStdioEndsWhenItsOutputFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started, release := make(chan struct{}, 2), make(chan struct{})
		srv := newServer()
		addTool(srv, "planted", func() string {
			started <- struct{}{}
			<-release
			return "done"
		})
		out := new(failingOut)
		s := serveStdioThrough(t, srv, func(w io.Writer) io.Writer {
			out.out = w
			return out
		})
		s.send(t, initialize(legacy))
		s.receive(t, legacy)
		s.send(t, initialized)
		s.send(t, call(legacy))
		s.send(t, strings.Replace(call(legacy), `"id":1`, `"id":2`, 1))
		<-started
		<-started
		out.broken.Store(true)
		if err := s.in.Close(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		before := time.Now()
		// One call ends, and its answer fails. The SDK then keeps the other's to itself.
		release <- struct{}{}
		synctest.Wait()
		close(release)
		err := <-s.done
		if waited := time.Since(before); !errors.Is(err, errBroken) || waited != 0 {
			t.Errorf("ServeStdio returned %v after %s", err, waited)
		}
	})
}

// TestStdioSaysThatAnAnswerFailed has one call, whose answer cannot be sent. The server ends and
// says so, whether its client still writes or not, and also when it learns that only after the call
// had its time.
func TestStdioSaysThatAnAnswerFailed(t *testing.T) {
	for name, tt := range map[string]struct {
		stdin string
		slow  time.Duration
	}{
		"stdin is open":              {"open", time.Second},
		"stdin is closed":            {"closed", time.Second},
		"stdin is closed for longer": {"closed", 10*time.Second + 500*time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				release := make(chan struct{})
				srv := newServer()
				addTool(srv, "planted", func() string { <-release; return "done" })
				out := &failingOut{slow: tt.slow}
				s := serveStdioThrough(t, srv, func(w io.Writer) io.Writer {
					out.out = w
					return out
				})
				s.send(t, initialize(legacy))
				s.receive(t, legacy)
				s.send(t, initialized)
				s.send(t, call(legacy))
				if tt.stdin == "closed" {
					if err := s.in.Close(); err != nil {
						t.Fatal(err)
					}
				}
				synctest.Wait()
				out.broken.Store(true)
				close(release)
				if err := <-s.done; !errors.Is(err, errBroken) {
					t.Errorf("ServeStdio returned %v", err)
				}
			})
		})
	}
}

// TestStdioRefuses checks that a line that is not one message ends the connection. A batch, which
// only 2025-03-26 has, would be served by the SDK when it comes before initialize.
func TestStdioRefuses(t *testing.T) {
	tests := []struct{ name, line string }{
		{name: "a batch", line: "[" + initialize("2025-03-26") + "]"},
		{name: "a batch of calls of " + latest, line: "[" + call(latest) + "]"},
		{name: "a batch after a message", line: initialized + "\r[" + call(latest) + "]"},
		{name: "two messages on a line", line: initialized + initialized},
		{name: "no JSON", line: "hello"},
		{name: "a line that is too long", line: strings.Repeat(" ", mcp.DefaultMaxLineLength)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ran := false
				s := serveStdio(t, func() string { ran = true; return "" })
				// The server may end the connection before it has read all of the line.
				go func() { _, _ = io.WriteString(s.in, tt.line+"\n") }()
				if got, ok := messages(t, s.out); ok {
					t.Errorf("answered %s", got)
				}
				if err := <-s.done; err == nil || ran {
					t.Errorf("ServeStdio returned %v; the tool ran: %v", err, ran)
				}
			})
		})
	}
}
