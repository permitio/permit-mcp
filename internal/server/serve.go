package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// maxHeaderBytes is how long the header of a request can be. A token can have 16 KiB. The default
// of net/http is 1 MiB, which each connection could fill before the server knows its caller.
const maxHeaderBytes = 64 << 10

// Serve serves on l, with the timeouts of the configuration, until ctx ends. It then shuts down in
// order: readiness fails; requests are still accepted for ShutdownDelay, while load balancers
// learn of it; the listener closes; and the calls in flight have DrainTimeout to end. It returns
// nil when all of them did. When l fails it returns that error, once the calls in flight have had
// the same time to end.
func (h *HTTPServer) Serve(ctx context.Context, l net.Listener) error {
	srv := &http.Server{
		Handler:           h.Handler(),
		ReadHeaderTimeout: h.cfg.ReadHeaderTimeout,
		ReadTimeout:       h.cfg.ReadTimeout,
		WriteTimeout:      h.cfg.WriteTimeout,
		IdleTimeout:       h.cfg.IdleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		ErrorLog:          slog.NewLogLogger(h.cfg.Logger.Handler(), slog.LevelWarn),
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(l) }()
	var failed error
	select {
	case err := <-served:
		failed = fmt.Errorf("server: serving: %w", err)
		h.draining.Store(true)
	case <-ctx.Done():
		h.draining.Store(true)
		select {
		case err := <-served:
			failed = fmt.Errorf("server: serving during the shutdown: %w", err)
		case <-time.After(h.cfg.ShutdownDelay):
		}
	}
	// The calls in flight go on although ctx has ended.
	return errors.Join(failed, h.drain(context.WithoutCancel(ctx), srv))
}

// drain closes the listener of srv and gives the calls in flight DrainTimeout to end.
func (h *HTTPServer) drain(ctx context.Context, srv *http.Server) error {
	ctx, cancel := context.WithTimeout(ctx, h.cfg.DrainTimeout)
	defer cancel()
	err := srv.Shutdown(ctx)
	if err == nil {
		return nil
	}
	err = errors.Join(
		fmt.Errorf("server: calls were cut off after %s: %w", h.cfg.DrainTimeout, err),
		srv.Close())
	// Closing the connections cancels the calls of 2026-07-28. Those of 2025-11-25 go on.
	for begun := time.Now(); h.calls.Load() > 0 && time.Since(begun) < canceledCalls; {
		time.Sleep(10 * time.Millisecond)
	}
	return err
}
