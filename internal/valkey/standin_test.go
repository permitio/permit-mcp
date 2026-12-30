package valkey

import (
	"bufio"
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/permitio/permit-mcp/v2/internal/logging"
)

const (
	// cut is the answer that closes the connection after a command was carried out.
	cut = "cut"

	ok   = "+OK\r\n"
	null = "_\r\n"
)

// standin is a small server that speaks as much of the protocol of Valkey as the tests need. To
// add a command, add it to run.
type standin struct {
	t        *testing.T
	listener net.Listener
	// dial connects to a stand-in in memory.
	dial    func(context.Context, *net.Dialer, string) (net.Conn, error)
	serving sync.WaitGroup

	mu       sync.Mutex
	conns    []net.Conn
	commands [][]string
	// answers has the reply to a command, by its name, that takes the place of the usual one.
	answers map[string]string
	// held has the commands that get their answer only once the channel is closed. Until then the
	// connection is silent.
	held map[string]<-chan struct{}
	// expires has the keys that are set, and values what each of them holds.
	expires map[string]time.Time
	values  map[string]string
}

// newStandin starts a stand-in on a network in memory.
func newStandin(t *testing.T) *standin {
	t.Helper()
	network := &pipes{arriving: make(chan net.Conn), closed: make(chan struct{})}
	network.close = sync.OnceFunc(func() { close(network.closed) })
	s := serveAt(t, network)
	s.dial = network.dial
	return s
}

// listenAt starts a stand-in at address on the real network, with TLS when config is not nil.
func listenAt(t *testing.T, address string, config *tls.Config) *standin {
	t.Helper()
	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", address)
	if err != nil {
		t.Fatal(err)
	}
	if config != nil {
		listener = tls.NewListener(listener, config)
	}
	return serveAt(t, listener)
}

func serveAt(t *testing.T, listener net.Listener) *standin {
	t.Helper()
	s := &standin{
		t: t, listener: listener, answers: map[string]string{},
		held: map[string]<-chan struct{}{}, expires: map[string]time.Time{},
		values: map[string]string{},
	}
	s.serving.Go(s.accept)
	t.Cleanup(s.stop)
	return s
}

// pipes is a network in memory. Fake time goes on while everything waits for it, unlike for a real
// one, so an answer that never comes ends in a timeout at once.
type pipes struct {
	arriving chan net.Conn
	closed   chan struct{}
	close    func()
}

// inMemory returns a stand-in and a Store that reaches it in memory. parameters end the URL.
func inMemory(t *testing.T, parameters string) (*standin, *Store) {
	t.Helper()
	server := newStandin(t)
	return server, server.open(server.url() + parameters)
}

// open returns one more Store that reaches the stand-in in memory.
func (s *standin) open(url string) *Store {
	s.t.Helper()
	store, err := openOver(logging.NewSecret(url), s.dial)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(store.Close)
	return store
}

func (p *pipes) dial(ctx context.Context, _ *net.Dialer, _ string) (net.Conn, error) {
	client, server := net.Pipe()
	select {
	case p.arriving <- server:
		return client, nil
	case <-p.closed:
		return nil, net.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *pipes) Accept() (net.Conn, error) {
	select {
	case conn := <-p.arriving:
		return conn, nil
	case <-p.closed:
		return nil, net.ErrClosed
	}
}

func (p *pipes) Close() error {
	p.close()
	return nil
}

func (p *pipes) Addr() net.Addr {
	return &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 6379}
}

func (s *standin) address() string {
	return s.listener.Addr().String()
}

func (s *standin) url() string {
	return "valkey://" + s.address()
}

// stop closes the stand-in and its connections, as when Valkey goes down.
func (s *standin) stop() {
	_ = s.listener.Close()
	s.disconnect()
	s.serving.Wait()
}

func (s *standin) disconnect() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, conn := range s.conns {
		_ = conn.Close()
	}
}

// answer makes reply the answer to every command called name from now on.
func (s *standin) answer(name, reply string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answers[name] = reply
}

// hold keeps the answer to every command called name until the channel is closed. A nil channel
// never is.
func (s *standin) hold(name string, until <-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.held[name] = until
}

// reset gives the commands that come from now on their usual answers.
func (s *standin) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.answers)
	clear(s.held)
}

func (s *standin) connections() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.conns)
}

// received returns the commands called one of names that came, in their order, each with its
// arguments.
func (s *standin) received(names ...string) [][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var found [][]string
	for _, command := range s.commands {
		if slices.Contains(names, command[0]) {
			found = append(found, command)
		}
	}
	return found
}

func (s *standin) accept() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns = append(s.conns, conn)
		s.mu.Unlock()
		s.serving.Go(func() { s.serve(conn) })
	}
}

func (s *standin) serve(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	r := bufio.NewReader(conn)
	for {
		command, err := readCommand(r)
		if err != nil {
			return
		}
		reply, held := s.take(command)
		if held != nil {
			select {
			case <-*held:
			case <-s.t.Context().Done():
			}
		}
		if reply == cut {
			return
		}
		if _, err := io.WriteString(conn, reply); err != nil {
			return
		}
	}
}

// take records command and returns its reply, and what to wait for before it is sent.
func (s *standin) take(command []string) (reply string, held *<-chan struct{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commands = append(s.commands, command)
	if until, found := s.held[command[0]]; found {
		held = &until
	}
	reply, found := s.answers[command[0]]
	if !found {
		return s.run(command), held
	}
	if reply == cut {
		s.run(command)
	}
	return reply, held
}

// run carries out command and returns the reply. The caller holds the lock.
func (s *standin) run(command []string) string {
	switch command[0] {
	case "HELLO":
		return "%3\r\n+server\r\n+valkey\r\n+version\r\n+9.0.1\r\n+proto\r\n:3\r\n"
	case "AUTH", "CLIENT", "SELECT":
		return ok
	case "PING":
		return "+PONG\r\n"
	case "SET":
		return s.set(command)
	case "INCR":
		return s.incr(command)
	}
	return "-ERR unknown command\r\n"
}

// set carries out SET key value NX PX milliseconds, which is the only form that it knows.
func (s *standin) set(command []string) string {
	if len(command) != 6 || !slices.Equal(command[3:5], []string{"NX", "PX"}) {
		return "-ERR syntax error\r\n"
	}
	milliseconds, err := strconv.ParseInt(command[5], 10, 64)
	if err != nil || milliseconds <= 0 {
		return "-ERR invalid expire time in 'set' command\r\n"
	}
	if time.Now().Before(s.expires[command[1]]) {
		return null
	}
	s.expires[command[1]] = time.Now().Add(time.Duration(milliseconds) * time.Millisecond)
	s.values[command[1]] = command[2]
	return ok
}

// incr carries out INCR key. A key that is not there counts from zero, and gets no expiry.
func (s *standin) incr(command []string) string {
	if len(command) != 2 {
		return "-ERR wrong number of arguments for 'incr' command\r\n"
	}
	key := command[1]
	if expires, known := s.expires[key]; known && !time.Now().Before(expires) {
		delete(s.expires, key)
		delete(s.values, key)
	}
	count, err := strconv.ParseInt(cmp.Or(s.values[key], "0"), 10, 64)
	if err != nil {
		return "-ERR value is not an integer or out of range\r\n"
	}
	s.values[key] = strconv.FormatInt(count+1, 10)
	return ":" + s.values[key] + "\r\n"
}

// readCommand reads a command, which is an array of strings.
func readCommand(r *bufio.Reader) ([]string, error) {
	count, err := readLength(r, "*")
	if err != nil {
		return nil, err
	}
	command := make([]string, count)
	for i := range command {
		length, err := readLength(r, "$")
		if err != nil {
			return nil, err
		}
		text := make([]byte, length+len("\r\n"))
		if _, err := io.ReadFull(r, text); err != nil {
			return nil, err
		}
		command[i] = string(text[:length])
	}
	return command, nil
}

func readLength(r *bufio.Reader, kind string) (int, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return 0, err
	}
	digits, found := strings.CutPrefix(strings.TrimSpace(line), kind)
	if !found {
		return 0, errors.New("not a command")
	}
	return strconv.Atoi(digits)
}
