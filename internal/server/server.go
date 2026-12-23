// Package server builds the MCP server, registers its tools and serves it over stateless HTTP and
// over stdio.
package server

import (
	"context"
	"log/slog"
	"os"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/tools"
)

// The versions of the protocol that the server serves.
const (
	version20260728 = "2026-07-28"
	version20251125 = "2025-11-25"
)

// protocolVersions returns the versions of the protocol that the server serves, the newest first.
func protocolVersions() []string {
	return []string{version20260728, version20251125}
}

// New returns the MCP server of the build that version names, with the tools registered. It logs
// to logger, and to stderr when logger is nil.
func New(version string, deps tools.Deps, logger *slog.Logger) *mcp.Server {
	logger = orStderr(logger)
	s := mcp.NewServer(&mcp.Implementation{Name: "permit-mcp", Version: version},
		&mcp.ServerOptions{
			Logger:                    warnings(logger),
			SupportedProtocolVersions: protocolVersions(),
			// Without this the server would say that it has the logging capability. The SDK
			// still adds the tools capability once there is a tool.
			Capabilities: &mcp.ServerCapabilities{},
			// The default is "public", which lets a shared cache serve one user's list to
			// another.
			SetCacheable: func(_ context.Context, _ mcp.Request, c *mcp.Cacheable) {
				c.CacheScope = "private"
			},
		})
	s.AddReceivingMiddleware(guard(logger))
	tools.Register(s, deps)
	return s
}

// orStderr returns logger, or one that writes to stderr when logger is nil.
func orStderr(logger *slog.Logger) *slog.Logger {
	if logger != nil {
		return logger
	}
	return slog.New(slog.NewTextHandler(os.Stderr, nil))
}
