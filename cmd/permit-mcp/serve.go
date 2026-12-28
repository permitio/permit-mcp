package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os/signal"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/config"
	"github.com/permitio/permit-mcp/v2/internal/credentials"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
	"github.com/permitio/permit-mcp/v2/internal/server"
	"github.com/permitio/permit-mcp/v2/internal/tools"
	"github.com/permitio/permit-mcp/v2/internal/tracing"
)

// serveHTTP serves MCP to callers who sign in, until ctx ends. Every call acts as its caller.
func serveHTTP(ctx context.Context, getenv func(string) string, out *logging.Output) error {
	settings, err := config.HTTP(getenv)
	if err != nil {
		return err
	}
	for _, issuer := range settings.Exchange.Issuers {
		out.Hide(issuer.ClientSecret)
	}
	logger := out.JSON() // The logs of a deployed server are read by programs.
	traces, err := observe(ctx, getenv, out, logger)
	if err != nil {
		return err
	}
	defer traces.Stop(ctx)
	log := audit.New(logger, traces)

	client := newHTTPClient(new(net.Dialer).DialContext)
	resource, err := oauth.New(settings.OAuth, client, logger)
	if err != nil {
		return err
	}
	exchange, err := credentials.NewExchange(settings.Exchange, client)
	if err != nil {
		return err
	}
	api, err := permitapi.New(settings.APIURL, exchange, client)
	if err != nil {
		return err
	}
	operations, err := catalog.Default()
	if err != nil {
		return err
	}
	pdp, err := permitapi.NewPDP(settings.PDPURL, client)
	if err != nil {
		return err
	}
	deps := tools.Deps{API: api, PDP: pdp, Catalog: operations, Audit: log}
	httpServer, err := server.NewHTTPServer(
		server.New(version(debug.ReadBuildInfo()), deps, logger),
		server.HTTPConfig{
			PublicURL:    settings.MCPURL,
			AllowedHosts: settings.AllowedHosts,
			Logger:       logger,
			Audit:        log,
		},
		server.Auth{
			Protect: resource.Protect,
			Metadata: map[string]http.Handler{
				resource.MetadataPath(): resource.MetadataHandler(),
			},
		},
	)
	if err != nil {
		return err
	}

	listener, err := new(net.ListenConfig).Listen(ctx, "tcp", settings.Listen)
	if err != nil {
		return fmt.Errorf("%s: %w", config.Listen, err)
	}
	logger.InfoContext(ctx, "serving MCP over HTTP",
		"address", listener.Addr().String(), "url", settings.MCPURL)
	return httpServer.Serve(ctx, listener)
}

// serveStdio serves MCP to the one client that started the process, until ctx or stdin ends. Every
// call acts with the API key of the settings.
func serveStdio(
	ctx context.Context,
	getenv func(string) string,
	stdin io.Reader,
	stdout io.Writer,
	out *logging.Output,
) error {
	// The client can be gone before its calls have ended. A write to it then fails and does not end
	// the process, so that each call still leaves its audit record.
	signal.Ignore(syscall.SIGPIPE)
	settings, err := config.Stdio(getenv)
	if err != nil {
		return err
	}
	out.Hide(settings.APIKey)
	logger := out.Text()
	traces, err := observe(ctx, getenv, out, logger)
	if err != nil {
		return err
	}
	defer traces.Stop(ctx)
	log := audit.New(logger, traces)

	key, err := credentials.NewAPIKey(settings.APIKey)
	if err != nil {
		return fmt.Errorf("%s: %w", config.APIKey, err)
	}
	client := newHTTPClient(new(net.Dialer).DialContext)
	api, err := permitapi.New(settings.APIURL, key, client)
	if err != nil {
		return err
	}
	pdp, err := permitapi.NewPDP(settings.PDPURL, client)
	if err != nil {
		return err
	}
	operations, err := catalog.Default()
	if err != nil {
		return err
	}
	mcpServer := server.New(version(debug.ReadBuildInfo()),
		tools.Deps{API: api, PDP: pdp, APIKey: true, Catalog: operations, Audit: log}, logger)
	return server.ServeStdio(ctx, mcpServer, log, stdin, stdout)
}

// observe makes logger the one of the whole process, and starts the traces as the variables of
// OpenTelemetry ask for. Those can hold a key for the collector, which out hides.
func observe(
	ctx context.Context, getenv func(string) string, out *logging.Output, logger *slog.Logger,
) (*tracing.Provider, error) {
	settings, err := tracing.Read(getenv)
	if err != nil {
		return nil, err
	}
	for _, secret := range settings.Secrets {
		out.Hide(secret)
	}
	// It is also where the package log writes to from now on. net/http uses that one, for example
	// for what a server sends unasked, which can repeat a credential.
	slog.SetDefault(logger)
	return tracing.Start(ctx, settings, version(debug.ReadBuildInfo()), logger)
}

// connectTimeout is how long connecting to a host may take. The addresses of the host share it, so
// that one that does not answer leaves time for the next.
const connectTimeout = 5 * time.Second

// newHTTPClient returns the client for the identity provider, the Permit API and the PDP. It
// connects with dial. Those who use it set the deadline of each request.
func newHTTPClient(
	dial func(ctx context.Context, network, address string) (net.Conn, error),
) *http.Client {
	return &http.Client{Transport: &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		// The deadline of a request does not limit the dial for it: a later request can use the
		// connection too.
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			ctx, cancel := context.WithTimeout(ctx, connectTimeout)
			defer cancel()
			return dial(ctx, network, address)
		},
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 10 * time.Second,
		IdleConnTimeout:     90 * time.Second,
		// All requests go to three hosts at most, so the default of 2 would close most connections.
		MaxIdleConnsPerHost: 32,
		// HTTP/2 sends all requests to a host over one connection. When a load balancer or a NAT
		// gateway forgets that one, each of them would fail until TCP gives up after minutes.
		HTTP2: &http.HTTP2Config{SendPingTimeout: 10 * time.Second, PingTimeout: 5 * time.Second},
	}}
}
