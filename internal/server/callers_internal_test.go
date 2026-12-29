package server

import (
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/limits"
)

// TestCallersAreForgotten checks that each request of a caller counts until it is over, and that a
// caller takes no memory after the last one.
func TestCallersAreForgotten(t *testing.T) {
	c := newCallers(HTTPConfig{
		CallerRequests: limits.Limit{PerMinute: 1, Burst: 10}, CallerRequestsAtOnce: 2,
	}, nil)
	c.begin("dana")
	c.begin("dana")
	c.end("dana")
	if second, third := c.begin("dana"), c.begin("dana"); second != 0 || third == 0 {
		t.Errorf("beside one request, the next two have to wait %s and %s", second, third)
	}
	c.end("dana")
	c.end("dana")
	if len(c.serving) != 0 {
		t.Errorf("the requests in progress are %v", c.serving)
	}
}
