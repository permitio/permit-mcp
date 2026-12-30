package server

import (
	"context"
	"log/slog"
	"runtime/debug"
	"strings"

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
				if with := recover(); with != nil {
					stack := debug.Stack()
					if from, ok := with.(interface{ Stack() []byte }); ok {
						stack = from.Stack() // It panicked on another goroutine.
					}
					// What the panic says may hold what the call did, so only the stack is logged.
					// tools/cmd/conformancepeers looks for this message.
					logger.ErrorContext(ctx, "server: a method panicked", "method", method,
						"stack", string(stack))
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
// each request. A warning of the SDK can still name the method and the id of a request, which the
// client chooses, so a long value is cut.
func warnings(logger *slog.Logger) *slog.Logger {
	return slog.New(fromWarn{logger.Handler()})
}

// maxValueBytes is how much of a value the SDK logs.
const maxValueBytes = 256

// fromWarn is a handler that takes warnings and errors only, and cuts long values.
type fromWarn struct{ slog.Handler }

func (h fromWarn) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= slog.LevelWarn && h.Handler.Enabled(ctx, level)
}

func (h fromWarn) Handle(ctx context.Context, record slog.Record) error {
	level := record.Level
	switch record.Message {
	case "method removed in the new protocol":
		return nil // It is about a request and not about the server, and its answer says so.
	case "failed to write response":
		level = slog.LevelInfo // The client is gone, as when a person stops a call.
	}
	short := slog.NewRecord(record.Time, level, record.Message, record.PC)
	record.Attrs(func(attr slog.Attr) bool {
		if text := attr.Value.String(); len(text) > maxValueBytes {
			attr.Value = slog.StringValue(strings.ToValidUTF8(text[:maxValueBytes], "") + "...")
		}
		short.AddAttrs(attr)
		return true
	})
	return h.Handler.Handle(ctx, short)
}

func (h fromWarn) WithAttrs(attrs []slog.Attr) slog.Handler {
	return fromWarn{h.Handler.WithAttrs(attrs)}
}

func (h fromWarn) WithGroup(name string) slog.Handler {
	return fromWarn{h.Handler.WithGroup(name)}
}
