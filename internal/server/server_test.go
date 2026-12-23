package server_test

import (
	"context"
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/server"
	"github.com/permitio/permit-mcp/v2/internal/tools"
)

// TestNew connects a client in this process to the server, once with each way that a client of
// MCP opens a connection.
func TestNew(t *testing.T) {
	tests := []struct {
		method, ask, want string
	}{
		{method: "server/discover", want: "2026-07-28"},
		{method: "initialize", ask: "2025-11-25", want: "2025-11-25"},
	}
	for _, tt := range tests {
		t.Run(tt.method, func(t *testing.T) {
			s := server.New("v9.9.9", tools.Deps{})
			received := make(chan string, 20)
			s.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
				return func(
					ctx context.Context,
					method string,
					req mcp.Request,
				) (mcp.Result, error) {
					result, err := next(ctx, method, req)
					if err == nil {
						received <- method
					}
					return result, err
				}
			})
			serverTransport, clientTransport := mcp.NewInMemoryTransports()
			serverSession, err := s.Connect(t.Context(), serverTransport, nil)
			if err != nil {
				t.Fatal(err)
			}
			client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
			session, err := client.Connect(t.Context(), clientTransport,
				&mcp.ClientSessionOptions{ProtocolVersion: tt.ask})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := session.Close(); err != nil {
					t.Error(err)
				}
				if err := serverSession.Wait(); err != nil {
					t.Error(err)
				}
			})

			result := session.InitializeResult()
			if result.ProtocolVersion != tt.want {
				t.Errorf("the protocol version is %s, want %s", result.ProtocolVersion, tt.want)
			}
			if info := result.ServerInfo; info == nil || info.Name != "permit-mcp" ||
				info.Version != "v9.9.9" {
				t.Errorf("the server says that it is %+v", info)
			}
			// The server answered the method without an error; the client did not fall back.
			var methods []string
			for len(received) > 0 {
				methods = append(methods, <-received)
			}
			if !slices.Contains(methods, tt.method) {
				t.Errorf("the server answered %q, not %s", methods, tt.method)
			}
		})
	}
}
