// Package limits bounds how often something is done. A Limiter keeps its counts in memory, so each
// replica of the server has limits of its own. A Shared counts where all replicas see it.
package limits

import (
	"sync"
	"time"
)

// maxKeys bounds the keys of a Limiter, and so its memory.
const maxKeys = 10_000

// Limit is how many calls are allowed.
type Limit struct {
	// PerMinute is how many calls are allowed in a minute in the long run.
	PerMinute int
	// Burst is how many calls are allowed at once after a pause.
	Burst int
}

// Limiter applies one Limit to each of many keys, such as organizations. What one key uses is not
// taken from another.
type Limiter struct {
	// each is the time after which a used call is given back, and burst what all of them take.
	each, burst time.Duration
	maxKeys     int

	mu sync.Mutex
	// next has, for each key, when all its calls are given back. A key that is not in it, or
	// whose time has passed, has its whole burst.
	next map[string]time.Time
}

// New returns a Limiter that allows limit to each key.
func New(limit Limit) *Limiter {
	each := time.Minute / time.Duration(limit.PerMinute)
	return &Limiter{
		each: each, burst: each * time.Duration(limit.Burst),
		maxKeys: maxKeys, next: map[string]time.Time{},
	}
}

// Take uses one call of key and returns zero. When key has none left it uses nothing and returns
// how long it takes until there is one.
func (l *Limiter) Take(key string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	next, known := l.next[key]
	if next.Before(now) {
		next = now
	}
	next = next.Add(l.each)
	if wait := next.Sub(now) - l.burst; wait > 0 {
		return wait
	}
	if !known {
		l.makeRoom(now)
	}
	l.next[key] = next
	return 0
}

// makeRoom makes room for one more key when there is none. It forgets the keys that have their
// whole burst, which changes nothing for them. When every key is in use it forgets the one that
// has the most calls left. The caller holds the lock.
func (l *Limiter) makeRoom(now time.Time) {
	if len(l.next) < l.maxKeys {
		return
	}
	var first string
	var firstNext time.Time
	for key, next := range l.next {
		switch {
		case !next.After(now):
			delete(l.next, key)
		case firstNext.IsZero() || next.Before(firstNext):
			first, firstNext = key, next
		}
	}
	if len(l.next) >= l.maxKeys {
		delete(l.next, first)
	}
}
