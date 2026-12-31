package standin

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
)

// network connects the services with their clients inside this process. It uses no port of the
// machine, and in a bubble of testing/synctest, time passes while a caller waits.
type network map[string]listener

// listener takes the connections to one service.
type listener struct {
	host   string
	taken  chan net.Conn
	closed context.Context
	close  context.CancelFunc
}

// serve starts a server on the network that has the URL http://host.
func (n network) serve(host string, handler http.Handler) *httptest.Server {
	closed, stop := context.WithCancel(context.Background())
	n[host] = listener{host: host, taken: make(chan net.Conn), closed: closed, close: stop}
	config := &http.Server{Handler: handler} //nolint:gosec // only this process can connect to it
	server := &httptest.Server{Listener: n[host], Config: config}
	server.Start()
	return server
}

// client returns a client that reaches the services of the network and nothing else.
func (n network) client() *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: n.dial}}
}

func (n network) dial(ctx context.Context, _, address string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	l, ok := n[host]
	if !ok {
		return nil, fmt.Errorf("standin: no service has the address %s", address)
	}
	ours, theirs := net.Pipe()
	select {
	case l.taken <- theirs:
		return ours, nil
	case <-l.closed.Done():
		return nil, net.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Accept implements net.Listener.
func (l listener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.taken:
		return conn, nil
	case <-l.closed.Done():
		return nil, net.ErrClosed
	}
}

// Close implements net.Listener.
func (l listener) Close() error {
	l.close()
	return nil
}

// Addr implements net.Listener.
func (l listener) Addr() net.Addr { return address(l.host) }

// address is the host of a service.
type address string

// Network implements net.Addr.
func (address) Network() string { return "standin" }

// String implements net.Addr.
func (a address) String() string { return string(a) }
