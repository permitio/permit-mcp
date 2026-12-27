package tools

import (
	"context"
	"slices"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// list is a middleware that shows a caller only the tools whose scope the token of the request
// grants. With an API key, which has no scopes, every tool is listed. This is about what a client
// sees: each call of a tool checks the scope itself.
func (r *registry) list(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		result, err := next(ctx, method, req)
		listed, ok := result.(*mcp.ListToolsResult)
		if err != nil || !ok || r.deps.APIKey {
			return result, err
		}
		// Without a signed-in caller this is nil, which has no scope.
		caller, _ := callerOf(req)
		// The SDK makes this slice for each request. The tools in it are shared by all requests.
		listed.Tools = slices.DeleteFunc(listed.Tools, func(tool *mcp.Tool) bool {
			info, known := r.byName[tool.Name]
			return !known || !caller.HasScope(info.Scope)
		})
		return listed, nil
	}
}
