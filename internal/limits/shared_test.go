package limits

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// quarters is a limit of 4 at once and two calls a second in the long run, so a window of it is 2
// seconds. The clock of a synctest bubble starts at the start of one.
var quarters = Limit{PerMinute: 120, Burst: 4}

const (
	window = 2 * time.Second
	// member is a key as the tools have it for a caller.
	member = "https://issuer.test\nsubject-of-dana"
)

// counts is a Counter in memory, in place of the store that the replicas share.
type counts struct {
	mu      sync.Mutex
	counted map[string]int64
	// asked has the key of each call of Count, and kept the last time that a count was to be kept.
	asked []string
	kept  time.Duration
	// err fails every call that comes while it is set, after delay.
	err   error
	delay time.Duration
}

func newCounts() *counts {
	return &counts{counted: map[string]int64{}}
}

func (c *counts) Count(_ context.Context, key string, keep time.Duration) (int64, error) {
	c.mu.Lock()
	c.asked = append(c.asked, key)
	c.kept = keep
	err, delay := c.err, c.delay
	c.mu.Unlock()
	time.Sleep(delay)
	if err != nil {
		return 0, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.counted[key]++
	return c.counted[key], nil
}

func (c *counts) fail(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.err = err
}

func (c *counts) calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.asked)
}

// newShared returns a Shared of quarters, and what it logs.
func newShared(name string, counter Counter) (*Shared, *strings.Builder) {
	logs := new(strings.Builder)
	return NewShared(name, quarters, counter, slog.New(slog.NewTextHandler(logs, nil))), logs
}

func takeShared(t *testing.T, s *Shared, key string, want time.Duration) {
	t.Helper()
	if got := s.Take(t.Context(), key); got != want {
		t.Errorf("Take(%q) = %s, want %s", key, got, want)
	}
}

func burst(t *testing.T, s *Shared, key string) {
	t.Helper()
	for range quarters.Burst {
		takeShared(t, s, key, 0)
	}
}

func TestSharedTake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCounts()
		s, logs := newShared("caller", c)
		burst(t, s, "a")
		takeShared(t, s, "a", window)
		// The wait is to the end of the window, and so is shorter later in it.
		time.Sleep(1500 * time.Millisecond)
		takeShared(t, s, "a", 500*time.Millisecond)
		time.Sleep(500 * time.Millisecond)
		burst(t, s, "a")
		takeShared(t, s, "a", window)
		// However long a key was idle, it has no more than the burst.
		time.Sleep(time.Hour)
		burst(t, s, "a")
		takeShared(t, s, "a", window)
		// A replica whose clock is behind still finds the count of a window that is over.
		if c.kept != 2*window {
			t.Errorf("a count is kept for %s, want %s", c.kept, 2*window)
		}
		if logs.Len() != 0 {
			t.Errorf("it logged %s", logs)
		}
	})
}

func TestReplicasShareALimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCounts()
		one, _ := newShared("caller", c)
		other, _ := newShared("caller", c)
		for _, s := range []*Shared{one, other, one, other} {
			takeShared(t, s, "a", 0)
		}
		takeShared(t, one, "a", window)
		takeShared(t, other, "a", window)
		burst(t, other, "b")
		// Another limit counts apart, even for the same key.
		organization, _ := newShared("organization", c)
		burst(t, organization, "a")
	})
}

func TestTheCounterGetsNothingOfTheKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCounts()
		s, _ := newShared("caller", c)
		time.Sleep(window)
		takeShared(t, s, member, 0)
		want := fmt.Sprintf("caller:%x:%d",
			sha256.Sum256([]byte(member)), time.Now().Unix()/int64(window/time.Second))
		if len(c.asked) != 1 || c.asked[0] != want {
			t.Errorf("the counter was asked for %q, want %q", c.asked, want)
		}
	})
}

func TestSharedCountsInMemoryWhileTheCounterFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCounts()
		c.fail(errors.New("down"))
		s, logs := newShared("caller", c)
		warnings := func(want int) {
			t.Helper()
			if got := strings.Count(logs.String(), "\n"); got != want {
				t.Errorf("%d lines are logged, want %d:\n%s", got, want, logs)
			}
		}
		burst(t, s, member)
		// The limit in memory gives a call back every half second.
		takeShared(t, s, member, 500*time.Millisecond)
		if got := c.calls(); got != 1 {
			t.Errorf("the counter was asked %d times, want once", got)
		}
		warnings(1)
		for _, part := range []string{
			"level=WARN", `msg="a shared limit cannot be counted, so it is counted in memory"`,
			"limit=caller", "error=down",
		} {
			if !strings.Contains(logs.String(), part) {
				t.Errorf("the warning %q lacks %q", logs, part)
			}
		}
		if strings.Contains(logs.String(), "subject-of-dana") {
			t.Errorf("the warning %q names the key", logs)
		}

		time.Sleep(10*time.Second - time.Nanosecond)
		takeShared(t, s, member, 0)
		if got := c.calls(); got != 1 {
			t.Errorf("the counter was asked %d times within 10 seconds, want once", got)
		}
		time.Sleep(time.Nanosecond)
		takeShared(t, s, member, 0)
		if got := c.calls(); got != 2 {
			t.Errorf("the counter was asked %d times after 10 seconds, want 2", got)
		}
		warnings(2)

		c.fail(nil)
		time.Sleep(10 * time.Second)
		burst(t, s, member)
		takeShared(t, s, member, window)
		warnings(2)
	})
}

// TestACanceledCallIsNoFailureOfTheCounter checks that the next call asks the counter again.
func TestACanceledCallIsNoFailureOfTheCounter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newCounts()
		s, logs := newShared("caller", c)
		for i := range quarters.Burst + 1 {
			ctx, cancel := context.WithCancel(t.Context())
			// The caller goes away while the call is being counted.
			c.fail(context.Canceled)
			time.AfterFunc(time.Millisecond, cancel)
			c.delay = 2 * time.Millisecond
			wait := s.Take(ctx, "a")
			// The limit in memory is what bounds these calls.
			if i < quarters.Burst && wait != 0 || i == quarters.Burst && wait == 0 {
				t.Errorf("call %d waits %s", i+1, wait)
			}
		}
		c.fail(nil)
		c.delay = 0
		takeShared(t, s, "a", 0)
		if got, want := c.calls(), quarters.Burst+2; got != want {
			t.Errorf("the counter was asked %d times, want %d", got, want)
		}
		if logs.Len() != 0 {
			t.Errorf("it logged %s", logs)
		}
	})
}

func TestSharedTakeIsSafeForConcurrentUse(t *testing.T) {
	for name, err := range map[string]error{"counted": nil, "in memory": errors.New("down")} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newCounts()
				// All calls are at the counter before the first one has its answer.
				c.err, c.delay = err, time.Millisecond
				s, logs := newShared("caller", c)
				var allowed atomic.Int64
				var wg sync.WaitGroup
				for range 50 {
					wg.Go(func() {
						if s.Take(t.Context(), "a") == 0 {
							allowed.Add(1)
						}
					})
				}
				wg.Wait()
				if got := allowed.Load(); got != 4 {
					t.Errorf("%d calls were allowed at once, want 4", got)
				}
				lines := 0
				if err != nil {
					lines = 1
				}
				if got := strings.Count(logs.String(), "\n"); got != lines {
					t.Errorf("%d lines are logged, want %d:\n%s", got, lines, logs)
				}
			})
		})
	}
}

func TestSharedWithoutACounter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, logs := newShared("caller", nil)
		burst(t, s, "a")
		takeShared(t, s, "a", 500*time.Millisecond)
		time.Sleep(500 * time.Millisecond)
		takeShared(t, s, "a", 0)
		if logs.Len() != 0 {
			t.Errorf("it logged %s", logs)
		}
	})
}
