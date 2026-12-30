package audit

import (
	"log/slog"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// TestPendingForgetsAnsweredCalls: a connection over stdio can last for days.
func TestPendingForgetsAnsweredCalls(t *testing.T) {
	id, err := jsonrpc.MakeID("1")
	if err != nil {
		t.Fatal(err)
	}
	ctx, pending := New(slog.New(slog.DiscardHandler), nil).
		Follow(t.Context(), nil, oauth.Gateway{})
	pending.Read(ctx, &jsonrpc.Request{ID: id, Method: "tools/call"})
	pending.begun(id)
	pending.Answered(ctx, &jsonrpc.Response{ID: id})
	if len(pending.calls) != 0 {
		t.Error("a call is remembered after its answer")
	}
}
