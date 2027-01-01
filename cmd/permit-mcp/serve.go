package main

import (
	"context"
	"crypto/rand"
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
	"github.com/permitio/permit-mcp/v2/internal/docs"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
	"github.com/permitio/permit-mcp/v2/internal/plan"
	"github.com/permitio/permit-mcp/v2/internal/server"
	"github.com/permitio/permit-mcp/v2/internal/switches"
	"github.com/permitio/permit-mcp/v2/internal/tools"
	"github.com/permitio/permit-mcp/v2/internal/tracing"
	"github.com/permitio/permit-mcp/v2/internal/valkey"
)

// network is how a command listens and connects. The tests that need fake time have one in memory.
type network struct {
	listen func(ctx context.Context, network, address string) (net.Listener, error)
	dial   func(ctx context.Context, network, address string) (net.Conn, error)
	valkey func(url logging.Secret) (*valkey.Store, error)
}

func machineNetwork() network {
	return network{
		listen: new(net.ListenConfig).Listen,
		dial:   new(net.Dialer).DialContext,
		valkey: valkey.Open,
	}
}

// serveHTTP serves MCP to callers who sign in, until ctx ends. Every call acts as its caller.
func serveHTTP(
	ctx context.Context, getenv func(string) string, out *logging.Output, on network,
) error {
	settings, err := config.HTTP(getenv)
	if err != nil {
		return err
	}
	for _, secret := range settings.Secrets() {
		out.Hide(secret)
	}
	logger := out.JSON() // The logs of a deployed server are read by programs.
	traces, err := observe(ctx, getenv, out, logger)
	if err != nil {
		return err
	}
	defer traces.Stop(ctx)
	log := audit.New(logger, traces)

	client := newHTTPClient(on.dial)
	resource, err := oauth.New(settings.OAuth, client, logger)
	if err != nil {
		return err
	}
	// Without the URL of its keys, nothing is checked or recorded of a gateway.
	var gateway func(context.Context, []string) oauth.Gateway
	if settings.GatewayJWKSURL != "" {
		verifier, refused := oauth.NewGatewayVerifier(
			settings.GatewayJWKSURL, settings.MCPURL, client, logger)
		if refused != nil {
			return fmt.Errorf("%s: %w", config.GatewayJWKSURL, refused)
		}
		gateway = verifier.Verify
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
	pages, err := docs.Load()
	if err != nil {
		return err
	}
	pdp, err := permitapi.NewPDP(settings.PDPURL, client)
	if err != nil {
		return err
	}
	deps := tools.Deps{API: api, PDP: pdp, Catalog: operations, Docs: pages, Audit: log}
	if settings.ValkeyURL.Reveal() != "" {
		store, failed := on.valkey(settings.ValkeyURL)
		if failed != nil {
			return fmt.Errorf("%s: %w", config.ValkeyURL, failed)
		}
		defer store.Close()
		deps.Counter = store
		// With plan keys the server can change something. Each replica has to see which plans were
		// used, so config takes the keys only with a Valkey.
		if keys := settings.PlanKeys; len(keys) > 0 {
			signer, refused := plan.NewSigner(keys[0], keys[1:]...)
			if refused != nil {
				return fmt.Errorf("%s: %w", config.PlanKeys, refused)
			}
			deps.Changes = &tools.Changes{Plans: signer, Claims: store}
		}
	}
	if settings.SwitchesFile != "" {
		file, refused := switches.Open(settings.SwitchesFile, logger)
		if refused != nil {
			return fmt.Errorf("%s: %w", config.SwitchesFile, refused)
		}
		// Not when ctx ends: the switches still count for the last calls, which run after that.
		defer file.Close()
		deps.Switches = file
	}
	httpServer, err := server.NewHTTPServer(
		server.New(version(debug.ReadBuildInfo()), deps, logger),
		server.HTTPConfig{
			PublicURL:    settings.MCPURL,
			AllowedHosts: settings.AllowedHosts,
			Logger:       logger,
			Audit:        log,
		},
		server.Auth{
			Protect:   resource.Protect,
			Challenge: resource.Challenge,
			Metadata: map[string]http.Handler{
				resource.MetadataPath(): resource.MetadataHandler(),
			},
			Gateway: gateway,
		},
	)
	if err != nil {
		return err
	}

	listener, err := on.listen(ctx, "tcp", settings.Listen)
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
	pages, err := docs.Load()
	if err != nil {
		return err
	}
	changes, err := localChanges()
	if err != nil {
		return err
	}
	mcpServer := server.New(version(debug.ReadBuildInfo()), tools.Deps{
		API: api, PDP: pdp, APIKey: true, Catalog: operations, Docs: pages, Audit: log,
		Changes: changes,
	}, logger)
	return server.ServeStdio(ctx, mcpServer, log, stdin, stdout)
}

// localChanges returns what a server that runs alone changes things with: a key of this process
// only, and the claims in memory. A plan is so applied by the process that made it, or not at all.
func localChanges() (*tools.Changes, error) {
	// rand.Text has 26 characters now, and a key needs 32.
	signer, err := plan.NewSigner(logging.NewSecret(rand.Text() + rand.Text()))
	if err != nil {
		return nil, fmt.Errorf("the key of the plans: %w", err)
	}
	return &tools.Changes{Plans: signer, Claims: valkey.NewMemory()}, nil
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

// newHTTPClient returns the client for the identity provider, the Permit API, the PDP and the keys
// of a gateway. It connects with dial. Those who use it set the deadline of each request.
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
		ForceAttemptHTTP2: true,
		// All requests share one connection over HTTP/2. When it goes silent, without an end, they
		// would go on using it for many minutes, and so would the one that a breaker lets through.
		HTTP2: &http.HTTP2Config{
			SendPingTimeout: 5 * time.Second, PingTimeout: 5 * time.Second,
		},
		TLSHandshakeTimeout: 10 * time.Second,
		IdleConnTimeout:     90 * time.Second,
		// All requests go to a few hosts, so the default of 2 would close most connections.
		MaxIdleConnsPerHost: 32,
	}}
}
