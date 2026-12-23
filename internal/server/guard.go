package server

import (
	"context"
	"log/slog"
	"runtime/debug"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// guard keeps the server to what it serves, on both transports, and keeps it running.
func guard(logger *slog.Logger) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(
			ctx context.Context, method string, req mcp.Request,
		) (res mcp.Result, err error) {
			// The SDK runs a method on a goroutine of its own, where a panic would end the
			// process, and with it the calls of every client.
			defer func() {
				if recover() != nil {
					// What the panic says may hold what the call did, so only the stack is logged.
					logger.ErrorContext(ctx, "server: a method panicked", "method", method,
						"stack", string(debug.Stack()))
					res, err = nil, &jsonrpc.Error{
						Code: jsonrpc.CodeInternalError, Message: "internal error",
					}
				}
			}()
			if method == "subscriptions/listen" {
				// It holds a stream open for as long as the client likes, to tell it of changes
				// to lists that do not change while the server runs.
				return nil, &jsonrpc.Error{
					Code: jsonrpc.CodeMethodNotFound, Message: "method not found",
				}
			}
			res, err = next(ctx, method, req)
			if err == nil {
				switch result := res.(type) {
				case *mcp.InitializeResult:
					fixedTools(result.Capabilities)
				case *mcp.DiscoverResult:
					fixedTools(result.Capabilities)
				}
			}
			return res, err
		}
	}
}

// fixedTools takes back what the SDK says of every server with tools: that their list may change.
func fixedTools(capabilities *mcp.ServerCapabilities) {
	if capabilities != nil && capabilities.Tools != nil {
		capabilities.Tools.ListChanged = false
	}
}

// warnings returns logger without what is below a warning. The SDK gets such a logger: below a
// warning it logs values of the params of a client, such as why it cancels a call, and lines for
// each request. A warning of the SDK can still name the method and the id of a request.
func warnings(logger *slog.Logger) *slog.Logger {
	return slog.New(fromWarn{logger.Handler()})
}

// fromWarn is a handler that takes warnings and errors only.
type fromWarn struct{ slog.Handler }

func (h fromWarn) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= slog.LevelWarn && h.Handler.Enabled(ctx, level)
}

func (h fromWarn) WithAttrs(attrs []slog.Attr) slog.Handler {
	return fromWarn{h.Handler.WithAttrs(attrs)}
}

func (h fromWarn) WithGroup(name string) slog.Handler {
	return fromWarn{h.Handler.WithGroup(name)}
}
