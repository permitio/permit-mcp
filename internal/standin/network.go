package standin

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
)

// Network connects servers with their clients inside this process. It uses no port of the machine,
// and in a bubble of testing/synctest, time passes while a caller waits. The zero value is ready
// to use.
type Network struct {
	mu        sync.Mutex
	listeners map[string]*listener // by host and port
}

// listener takes the connections to one address.
type listener struct {
	address address
	taken   chan net.Conn
	closed  context.Context
	close   context.CancelFunc
}

// Listen returns a listener at address, which is a host and a port. For the port 0 it picks one.
// It has the form of the method of net.ListenConfig.
func (n *Network) Listen(_ context.Context, _, at string) (net.Listener, error) {
	host, port, err := net.SplitHostPort(at)
	if err != nil {
		return nil, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if port == "0" {
		at = net.JoinHostPort(host, strconv.Itoa(len(n.listeners)+1))
	}
	if _, taken := n.listeners[at]; taken {
		return nil, fmt.Errorf("standin: the address %s is in use", at)
	}
	return n.listen(at, at), nil
}

// listen adds a listener at the address at, which calls itself name.
func (n *Network) listen(at, name string) *listener {
	closed, stop := context.WithCancel(context.Background())
	l := &listener{address: address(name), taken: make(chan net.Conn), closed: closed, close: stop}
	if n.listeners == nil {
		n.listeners = map[string]*listener{}
	}
	n.listeners[at] = l
	return l
}

// serve starts a server on the network that has the URL http://host.
func (n *Network) serve(host string, handler http.Handler) *httptest.Server {
	n.mu.Lock()
	defer n.mu.Unlock()
	l := n.listen(net.JoinHostPort(host, "80"), host)
	config := &http.Server{Handler: handler} //nolint:gosec // only this process can connect to it
	server := &httptest.Server{Listener: l, Config: config}
	server.Start()
	return server
}

// client returns a client that reaches the services of the network and nothing else.
func (n *Network) client() *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: n.Dial}}
}

// Dial connects to a listener of the network. It has the form of DialContext of net.Dialer.
func (n *Network) Dial(ctx context.Context, _, address string) (net.Conn, error) {
	n.mu.Lock()
	l, ok := n.listeners[address]
	n.mu.Unlock()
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
func (l *listener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.taken:
		return conn, nil
	case <-l.closed.Done():
		return nil, net.ErrClosed
	}
}

// Close implements net.Listener.
func (l *listener) Close() error {
	l.close()
	return nil
}

// Addr implements net.Listener.
func (l *listener) Addr() net.Addr { return l.address }

// address is where a listener is, as a URL names it.
type address string

// Network implements net.Addr.
func (address) Network() string { return "standin" }

// String implements net.Addr.
func (a address) String() string { return string(a) }
