// Package server builds the MCP server and registers its tools.
package server

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/tools"
)

// New returns the MCP server of the build that version names, with the tools registered.
func New(version string, deps tools.Deps) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "permit-mcp", Version: version}, nil)
	tools.Register(s, deps)
	return s
}
