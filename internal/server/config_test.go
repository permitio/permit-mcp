package server

import (
	"reflect"
	"testing"
	"time"

	"github.com/permitio/permit-mcp/v2/internal/limits"
)

// TestDefaults keeps the limits and timeouts that the README and HTTPConfig state. The command sets
// none of them, so without its default a client could hold a connection for as long as it likes.
func TestDefaults(t *testing.T) {
	const publicURL = "https://mcp.example.test/mcp"
	got, _, err := complete(HTTPConfig{PublicURL: publicURL})
	if err != nil {
		t.Fatal(err)
	}
	got.Logger, got.Audit = nil, nil
	want := HTTPConfig{
		PublicURL:            publicURL,
		MaxRequestBodyBytes:  64 << 10,
		CallerRequests:       limits.Limit{PerMinute: 600, Burst: 200},
		CallerRequestsAtOnce: 20,
		ReadHeaderTimeout:    10 * time.Second,
		ReadTimeout:          30 * time.Second,
		WriteTimeout:         2 * time.Minute,
		IdleTimeout:          620 * time.Second,
		ShutdownDelay:        5 * time.Second,
		DrainTimeout:         2 * time.Minute,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the defaults are %+v, want %+v", got, want)
	}
}
