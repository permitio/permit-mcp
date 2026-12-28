package server

import (
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/permitio/permit-mcp/v2/internal/limits"
)

// callers bounds the requests of each caller, so that none of them can use up the memory and the
// time that this replica has for all. The limits of the tools do not do that: they count only calls
// of tools, and only once a call has been read and decoded.
type callers struct {
	requests *limits.Limiter
	atOnce   int
	refused  *refusals

	mu      sync.Mutex
	serving map[string]int // how many requests are being served, by the key of their caller
}

func newCallers(cfg HTTPConfig, refused *refusals) *callers {
	return &callers{
		requests: limits.New(cfg.CallerRequests), atOnce: cfg.CallerRequestsAtOnce,
		refused: refused, serving: map[string]int{},
	}
}

// bound passes on the requests that are within the limits of their caller, and answers 429 to the
// others. It reads no body, so it cannot tell which of those are calls of tools: they have no
// audit record.
func (c *callers) bound(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		caller := signedIn(r)
		key := caller.Key()
		if wait := c.begin(key); wait > 0 {
			c.refused.add(r.Context(), caller, "too many requests")
			// Rounded up, so that a request that waits this long is not too early.
			seconds := int((wait + time.Second - 1) / time.Second)
			w.Header().Set("Retry-After", strconv.Itoa(seconds))
			http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)
			return
		}
		defer c.end(key)
		// The handlers of the SDK return once the call is over, even when its client is gone.
		next.ServeHTTP(w, r)
	})
}

// begin counts one more request of a caller and returns zero, or returns how long the caller is to
// wait. Call end after a request that was counted.
func (c *callers) begin(key string) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.serving[key] >= c.atOnce {
		return time.Second // Nobody knows when one of them ends.
	}
	if wait := c.requests.Take(key); wait > 0 {
		return wait
	}
	c.serving[key]++
	return 0
}

func (c *callers) end(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.serving[key]--; c.serving[key] == 0 {
		delete(c.serving, key)
	}
}
