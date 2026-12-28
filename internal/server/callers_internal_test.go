package server

import (
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/limits"
)

// TestCallersAreForgotten checks that a caller takes no memory once their requests are over.
func TestCallersAreForgotten(t *testing.T) {
	c := newCallers(HTTPConfig{
		CallerRequests: limits.Limit{PerMinute: 1, Burst: 1}, CallerRequestsAtOnce: 1,
	}, nil)
	if wait := c.begin("dana"); wait != 0 {
		t.Fatalf("the first request has to wait %s", wait)
	}
	c.end("dana")
	if len(c.serving) != 0 {
		t.Errorf("the requests in progress are %v", c.serving)
	}
}
