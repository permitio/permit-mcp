package server

import (
	"log/slog"
	"reflect"
	"testing"
	"time"

	"github.com/permitio/permit-mcp/v2/internal/audit"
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
	if got.Logger == nil || got.Audit == nil {
		t.Error("there is no logger or no audit log")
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

func TestADefaultReplacesNoOtherValue(t *testing.T) {
	want := HTTPConfig{
		PublicURL: "https://mcp.example.test/mcp", MaxRequestBodyBytes: 1,
		CallerRequests: limits.Limit{PerMinute: 2, Burst: 3}, CallerRequestsAtOnce: 4,
		ReadHeaderTimeout: 5, ReadTimeout: 6, WriteTimeout: 7, IdleTimeout: 8,
		ShutdownDelay: 9, DrainTimeout: 10,
		Logger: slog.New(slog.DiscardHandler), Audit: audit.New(nil, nil),
	}
	if got, _, err := complete(want); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v, want %+v", got, err, want)
	}
}
