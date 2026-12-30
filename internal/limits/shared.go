package limits

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"strconv"
	"sync"
	"time"
)

// retryAfter is how long a Shared goes on without its Counter after that failed, so that not every
// call waits for one that is down.
const retryAfter = 10 * time.Second

// Counter counts for all replicas of the server together.
type Counter interface {
	// Count adds one to the count under key and returns the count, which is forgotten keep after
	// the first one.
	Count(ctx context.Context, key string, keep time.Duration) (int64, error)
}

// Shared applies one Limit to each of many keys, by counts that all replicas share.
//
// It counts in windows of a fixed length, which is what the burst takes in the long run, and allows
// the burst in each. That keeps both numbers of the limit. Only where two windows meet can two
// bursts come at once.
//
// Without a Counter, and while that fails, it counts in memory, so each replica allows the whole
// limit.
type Shared struct {
	// name keeps the counts of this limit apart from those of others.
	name    string
	counter Counter
	logger  *slog.Logger
	// window is how long a window lasts, and burst how many calls it allows.
	window time.Duration
	burst  int64
	local  *Limiter

	mu sync.Mutex
	// downUntil is the time until which the counter is not asked.
	downUntil time.Time
}

// NewShared returns a Shared that allows limit to each key. The counter may be nil.
func NewShared(name string, limit Limit, counter Counter, logger *slog.Logger) *Shared {
	local := New(limit)
	return &Shared{
		name: name, counter: counter, logger: logger,
		window: local.burst, burst: int64(limit.Burst), local: local,
	}
}

// Take does what that of Limiter does. A call over the limit is to wait for the next window.
func (s *Shared) Take(ctx context.Context, key string) time.Duration {
	if s.counter == nil || s.down() {
		return s.local.Take(key)
	}
	now, length := time.Now().UnixNano(), int64(s.window)
	// The clocks of the replicas differ, so a count is kept for longer than its window.
	count, err := s.counter.Count(ctx, s.countKey(key, now/length), 2*s.window)
	if err != nil {
		// A call whose own context ended says nothing about the counter.
		if ctx.Err() == nil {
			s.fail(ctx, err)
		}
		return s.local.Take(key)
	}
	if count > s.burst {
		return s.window - time.Duration(now%length)
	}
	return 0
}

// countKey returns the key of the count of one window. Of key, which can name a member, it holds
// only the hash.
func (s *Shared) countKey(key string, window int64) string {
	hash := sha256.Sum256([]byte(key))
	return s.name + ":" + hex.EncodeToString(hash[:]) + ":" + strconv.FormatInt(window, 10)
}

// down reports whether the counter failed a short time ago.
func (s *Shared) down() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return time.Now().Before(s.downUntil)
}

// fail stops asking the counter for a while, and logs that once, however many calls it failed.
func (s *Shared) fail(ctx context.Context, err error) {
	s.mu.Lock()
	now := time.Now()
	first := !now.Before(s.downUntil)
	if first {
		s.downUntil = now.Add(retryAfter)
	}
	s.mu.Unlock()
	if first {
		s.logger.WarnContext(ctx, "a shared limit cannot be counted, so it is counted in memory",
			"limit", s.name, "error", err)
	}
}
