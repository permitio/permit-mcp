package limits

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// perMinute is a limit of one call a second, with 3 at once.
var perMinute = Limit{PerMinute: 60, Burst: 3}

func take(t *testing.T, l *Limiter, key string, want time.Duration) {
	t.Helper()
	if got := l.Take(key); got != want {
		t.Errorf("Take(%q) = %s, want %s", key, got, want)
	}
}

func TestTake(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := New(perMinute)
		for range 3 {
			take(t, l, "a", 0)
		}
		take(t, l, "a", time.Second)
		// A refused call costs nothing, so the wait does not grow.
		time.Sleep(400 * time.Millisecond)
		take(t, l, "a", 600*time.Millisecond)
		time.Sleep(600 * time.Millisecond)
		take(t, l, "a", 0)
		take(t, l, "a", time.Second)
		// However long a key was idle, it has no more than the burst.
		time.Sleep(time.Hour)
		for range 3 {
			take(t, l, "a", 0)
		}
		take(t, l, "a", time.Second)
	})
}

func TestKeysDoNotShareALimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := New(perMinute)
		for range 10 {
			l.Take("a")
		}
		take(t, l, "a", time.Second)
		for range 3 {
			take(t, l, "b", 0)
		}
	})
}

// TestKeysAreBounded checks that the limiter forgets the keys that have their whole burst first,
// and then the one that has the most of it left, so that nobody gets rid of a limit that they
// reached by making others.
func TestKeysAreBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := New(perMinute)
		l.maxKeys = 3
		for range 3 {
			l.Take("busy")
		}
		for i := range 100 {
			take(t, l, fmt.Sprint("other", i), 0)
			if len(l.next) > 3 {
				t.Fatalf("%d keys are kept, want 3 at most", len(l.next))
			}
		}
		take(t, l, "busy", time.Second)

		time.Sleep(time.Minute)
		take(t, l, "new", 0)
		if len(l.next) != 1 {
			t.Errorf("%d keys are kept after all but one were idle", len(l.next))
		}
	})
}

// TestNoKeyIsForgottenWithoutNeed checks that the calls of a key that is there already, and a new
// key that takes the place of an idle one, cost no other key its count.
func TestNoKeyIsForgottenWithoutNeed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := New(perMinute)
		l.maxKeys = 2
		take(t, l, "first", 0)
		for range 3 {
			take(t, l, "busy", 0)
		}
		take(t, l, "first", 0)
		take(t, l, "first", 0)
		take(t, l, "first", time.Second)
	})
	synctest.Test(t, func(t *testing.T) {
		l := New(perMinute)
		l.maxKeys = 2
		take(t, l, "idle", 0)
		time.Sleep(time.Second)
		for range 3 {
			take(t, l, "busy", 0)
		}
		take(t, l, "new", 0)
		take(t, l, "busy", time.Second)
	})
}

func TestTakeIsSafeForConcurrentUse(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := New(perMinute)
		var allowed atomic.Int64
		var wg sync.WaitGroup
		for range 50 {
			wg.Go(func() {
				if l.Take("a") == 0 {
					allowed.Add(1)
				}
			})
		}
		wg.Wait()
		if got := allowed.Load(); got != 3 {
			t.Errorf("%d calls were allowed at once, want 3", got)
		}
	})
}
