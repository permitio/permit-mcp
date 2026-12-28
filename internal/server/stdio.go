package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// stdioDrain is how long the calls in flight have to end once a client has closed its end.
const stdioDrain = 10 * time.Second

// canceledCalls is how long calls that are canceled at the end have to return, and to leave their
// audit records.
const canceledCalls = time.Second

// stdioWrites is the same over stdio, where the process ends after it. A call that has begun to
// change something is not canceled, and takes up to 20s more.
const stdioWrites = 22 * time.Second

// ServeStdio serves s over in and out, one message to a line, until ctx or in ends. It writes
// nothing but messages to out. It does not close in or out, and may still be reading in when it
// returns.
//
// A connection comes to its end when ctx or in does, or with a line of in that is not one message.
// No further message is then taken, and the calls in flight have 10s to be answered, or until ctx
// ends. Those that are not are canceled and have another 22s to return. It returns an error for
// such a line, and for calls that were not answered in time.
//
// log writes the records of the calls that are refused before a tool is looked for. It is the one
// of the tools.
func ServeStdio(
	ctx context.Context, s *Server, log *audit.Log, in io.Reader, out io.Writer,
) error {
	lines := bufio.NewScanner(in)
	lines.Buffer(nil, mcp.DefaultMaxLineLength)
	// The connection outlives ctx, until the calls in flight are answered.
	alive, hangUp := context.WithCancel(context.WithoutCancel(ctx))
	defer hangUp()
	connection, pending := log.Follow(alive, nil, oauth.Gateway{})
	// It takes the calls that never began for refused ones, unless hangUp was called.
	defer pending.Close(connection)
	open := &calls{
		open: map[jsonrpc.ID]bool{}, changed: make(chan struct{}, 1), pending: pending,
	}
	input := &messages{
		read: make(chan []byte), calls: open, stop: ctx.Done(),
		ended: make(chan error, 1), release: make(chan struct{}),
	}
	session, err := s.Connect(connection, &mcp.IOTransport{
		Reader: io.NopCloser(input),
		Writer: &answers{out: out, calls: open},
	}, nil)
	if err != nil {
		return fmt.Errorf("server: stdio: %w", err)
	}
	go input.scan(connection, lines)
	var lost error // why the session has ended, to be read once closed is
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		lost = session.Wait()
	}()
	var refused error
	select {
	case <-closed: // The SDK gave the connection up, as it does when out fails.
		hangUp()
		close(input.release)
		if lost != nil && ctx.Err() == nil {
			return fmt.Errorf("server: stdio: %w", lost)
		}
		return nil
	case refused = <-input.ended:
	case <-ctx.Done():
	}

	drain, cancel := context.WithTimeout(context.WithoutCancel(ctx), stdioDrain)
	defer cancel()
	// A client ends ctx with a signal when it waits no longer, and soon kills the process. The
	// calls are canceled before that, so that they leave their audit records.
	defer context.AfterFunc(ctx, cancel)()
	answered, broken := open.wait(drain.Done())
	// The SDK learns now that there is no more input, and cancels the calls that still run.
	close(input.release)
	// Close fails only where closing in or out does, which the wrappers never do.
	go func() { _ = session.Close() }()
	// It does not matter what lost is by now: it can be about the answer to a call that its client
	// has canceled, and nobody waits for that one.
	returned := true
	select {
	case <-closed:
	case <-drain.Done():
		select {
		case <-closed:
		case <-time.After(stdioWrites):
			returned = false
		}
	}
	if !answered && broken == nil {
		// The last answer can have been on its way out when the time was over.
		answered, broken = open.state()
	}
	// A call can come at the moment of the signal, too late to be waited for.
	if !answered || ctx.Err() != nil {
		hangUp()
	}
	switch {
	case broken != nil:
		return fmt.Errorf("server: stdio: %w", broken)
	case !answered || !returned:
		return errors.New("server: stdio: calls were still running and were canceled")
	case refused != nil:
		return fmt.Errorf("server: stdio: %w", refused)
	}
	return nil
}

// messages gives the SDK the lines of a stream that each hold one message, and ends at a line that
// does not. The SDK would serve a batch, which only 2025-03-26 has, when it comes before
// initialize.
type messages struct {
	read    chan []byte // the lines, once each is checked
	calls   *calls
	stop    <-chan struct{} // closed when no further message is to be taken
	ended   chan error      // gets why there are no more messages, nil at the end of the stream
	release chan struct{}   // closed when the SDK may be told that there are none
	rest    []byte          // of the line that is being read
}

// Read reads the next message. After the last one it waits to be released: once the SDK learns
// that there is nothing more to read, it cancels the calls in flight and answers none.
func (m *messages) Read(p []byte) (int, error) {
	if len(m.rest) == 0 {
		select {
		case m.rest = <-m.read:
		case <-m.release:
			return 0, io.EOF
		}
	}
	n := copy(p, m.rest)
	m.rest = m.rest[n:]
	return n, nil
}

// scan hands the messages of lines to Read until there are no more to serve. It has a goroutine of
// its own, as nothing ends a read of the stdin of a process: Read has to return without it.
func (m *messages) scan(ctx context.Context, lines *bufio.Scanner) {
	for lines.Scan() {
		select {
		case <-m.stop:
			return
		case <-m.release:
			return
		default:
		}
		line := bytes.TrimSpace(lines.Bytes())
		if len(line) == 0 {
			continue
		}
		message, err := jsonrpc.DecodeMessage(line)
		// DecodeMessage passes over what follows the first value of a line.
		if err != nil || !json.Valid(line) {
			m.ended <- errors.New("a line of input is not one JSON-RPC message")
			return
		}
		if request, ok := message.(*jsonrpc.Request); ok {
			m.calls.note(ctx, request)
		}
		select {
		// The line is in the buffer of the scanner, which the next Scan reuses.
		case m.read <- append(bytes.Clone(line), '\n'):
		case <-m.release:
			return
		}
	}
	m.ended <- lines.Err()
}

// calls follows the calls of a connection until their answers are out.
type calls struct {
	mu      sync.Mutex
	open    map[jsonrpc.ID]bool // those that have no answer yet
	writing int                 // answers on their way out
	broken  error               // why nothing more can be written
	changed chan struct{}       // gets a value, when it has room, as any of these changes
	pending *audit.Pending      // the calls of tools that have no audit record yet
}

func (c *calls) update(change func()) {
	c.mu.Lock()
	change()
	c.mu.Unlock()
	select {
	case c.changed <- struct{}{}:
	default:
	}
}

// note takes a request or a notification of the client into account.
func (c *calls) note(ctx context.Context, request *jsonrpc.Request) {
	c.pending.Read(ctx, request)
	if request.IsCall() {
		c.update(func() { c.open[request.ID] = true })
		return
	}
	// The SDK sends no answer to some calls that their client cancels, so none is waited for.
	if id, ok := audit.CanceledCall(request); ok {
		c.update(func() { delete(c.open, id) })
	}
}

// state reports whether the answer to every call is out, and why none can be sent any more.
func (c *calls) state() (answered bool, broken error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.open) == 0 && c.writing == 0 && c.broken == nil, c.broken
}

// wait waits until the answer to every call is out, until none can be sent any more, or until done
// is closed.
func (c *calls) wait(done <-chan struct{}) (answered bool, broken error) {
	for {
		if answered, broken = c.state(); answered || broken != nil {
			return answered, broken
		}
		select {
		case <-c.changed:
		case <-done:
			return false, nil
		}
	}
}

// answers writes the messages of the server, one to a Write, and notes the calls that they answer.
type answers struct {
	out   io.Writer
	calls *calls
}

func (a *answers) Write(p []byte) (int, error) {
	message, decodeErr := jsonrpc.DecodeMessage(p)
	if response, ok := message.(*jsonrpc.Response); ok && decodeErr == nil {
		// The call is off the open ones before its answer goes out, as a client that has read
		// the answer may use the id again at once.
		a.calls.update(func() {
			delete(a.calls.open, response.ID)
			a.calls.writing++
		})
		defer a.calls.update(func() { a.calls.writing-- })
		a.calls.pending.Answered(context.Background(), response.ID)
	}
	n, err := a.out.Write(p)
	if err != nil {
		// The SDK writes nothing more after a failure.
		a.calls.update(func() { a.calls.broken = err })
	}
	return n, err
}

// Close leaves out open.
func (a *answers) Close() error { return nil }
