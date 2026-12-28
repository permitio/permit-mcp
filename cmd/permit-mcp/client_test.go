package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// silencedConn loses what is written once it is silent, and its peer hears nothing more, so that
// nothing arrives either. It stays open, as when a load balancer forgets a connection.
type silencedConn struct {
	net.Conn
	silent *atomic.Bool
}

func (c silencedConn) Write(p []byte) (int, error) {
	if c.silent.Load() {
		return len(p), nil
	}
	return c.Conn.Write(p)
}

// inMemory is a listener for connections in memory: fake time stands still during a real one.
type inMemory chan net.Conn

func (l inMemory) Accept() (net.Conn, error) {
	conn, open := <-l
	if !open {
		return nil, net.ErrClosed
	}
	return conn, nil
}

func (inMemory) Close() error   { return nil }
func (inMemory) Addr() net.Addr { return &net.TCPAddr{} }

// TestASilentConnectionIsReplaced has a connection over HTTP/2 that goes silent. All requests use
// it, so without a check of its health they would fail for very long.
func TestASilentConnectionIsReplaced(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		listener := make(inMemory)
		server := httptest.NewUnstartedServer(http.HandlerFunc(
			func(http.ResponseWriter, *http.Request) {}))
		_ = server.Listener.Close()
		server.Listener, server.EnableHTTP2 = listener, true
		server.StartTLS()
		defer server.Config.Close()
		defer close(listener)

		client := newHTTPClient()
		transport, ok := client.Transport.(*http.Transport)
		trusting, known := server.Client().Transport.(*http.Transport)
		if !ok || !known {
			t.Fatalf("the transports are %T and %T", client.Transport, server.Client().Transport)
		}
		transport.TLSClientConfig = trusting.TLSClientConfig
		transport.TLSClientConfig.ServerName = "example.com"
		defer transport.CloseIdleConnections()
		var last *atomic.Bool
		transport.DialContext = func(context.Context, string, string) (net.Conn, error) {
			near, far := net.Pipe()
			last = new(atomic.Bool)
			listener <- far
			return silencedConn{near, last}, nil
		}
		get := func() error {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://example.com", nil)
			if err != nil {
				return err
			}
			answer, err := client.Do(req)
			if err != nil {
				return err
			}
			defer answer.Body.Close()
			if answer.ProtoMajor != 2 {
				t.Errorf("the answer came over %s, want HTTP/2", answer.Proto)
			}
			return nil
		}
		if err := get(); err != nil {
			t.Fatal(err)
		}
		last.Store(true)
		_ = get() // It can be the one that finds out.
		time.Sleep(time.Second)
		if err := get(); err != nil {
			t.Errorf("a request after the silence fails: %v", err)
		}
	})
}
