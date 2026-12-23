package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"runtime/debug"
	"time"

	"github.com/permitio/permit-mcp/v2/internal/config"
	"github.com/permitio/permit-mcp/v2/internal/credentials"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
	"github.com/permitio/permit-mcp/v2/internal/server"
	"github.com/permitio/permit-mcp/v2/internal/tools"
)

// serveHTTP serves MCP to callers who sign in, until ctx ends. Every call acts as its caller.
func serveHTTP(ctx context.Context, getenv func(string) string, logger *slog.Logger) error {
	settings, err := config.HTTP(getenv)
	if err != nil {
		return err
	}
	client := newHTTPClient()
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
	httpServer, err := server.NewHTTPServer(
		server.New(version(debug.ReadBuildInfo()), tools.Deps{API: api}, logger),
		server.HTTPConfig{
			PublicURL:    settings.MCPURL,
			AllowedHosts: settings.AllowedHosts,
			Logger:       logger,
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
		return fmt.Errorf("listening: %w", err)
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
	logger *slog.Logger,
) error {
	settings, err := config.Stdio(getenv)
	if err != nil {
		return err
	}
	key, err := credentials.NewAPIKey(settings.APIKey)
	if err != nil {
		return err
	}
	api, err := permitapi.New(settings.APIURL, key, newHTTPClient())
	if err != nil {
		return err
	}
	mcpServer := server.New(version(debug.ReadBuildInfo()), tools.Deps{API: api}, logger)
	return server.ServeStdio(ctx, mcpServer, stdin, stdout)
}

// newHTTPClient returns the client for the identity provider and the Permit API. Those who use it
// set the deadline of each request.
func newHTTPClient() *http.Client {
	return &http.Client{Transport: &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 10 * time.Second,
		IdleConnTimeout:     90 * time.Second,
		// All requests go to two hosts, so the default of 2 would close most connections.
		MaxIdleConnsPerHost: 32,
	}}
}
