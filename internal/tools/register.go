// Package tools registers the tools of the server. It has none yet.
package tools

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

// Deps is what the tools work with.
type Deps struct {
	// API sends the requests of the tools to the Permit API.
	API *permitapi.Client
}

// Register registers the tools on s. A tool is added with mcp.AddTool, which validates its input
// and its output; the Server.AddTool method validates neither, and the linter forbids it.
func Register(_ *mcp.Server, _ Deps) {}
