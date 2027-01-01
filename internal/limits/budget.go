package limits

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
)

// Why a Budget gives nothing.
var (
	// ErrNoRoom says that others hold too much of the budget. The same request can find room later.
	ErrNoRoom = errors.New("there is no room in the memory for answers")
	// ErrNeverFits says that a request needs more than the whole budget, so waiting is of no use.
	ErrNeverFits = errors.New("this is more than all of the memory for answers")
)

// maxWait is how long a request waits for room in all. Most hold theirs for less than this.
const maxWait = 3 * time.Second

// Budget bounds how much memory all requests of the process take together for what they are
// answered. The less is free, the less one organization can have, so that some stays free for the
// others.
type Budget struct {
	size int64

	mu sync.Mutex
	// held is what all shares hold together, and by what each owner holds of that. Who holds
	// nothing has no entry.
	held int64
	by   map[any]int64
	// waiting are those that found no room, in the order they came.
	waiting []*waiter
}

// share is what one request holds of a Budget, whose lock guards it.
type share struct {
	budget *Budget
	// owner is who the request counts for: an organization, or the share itself before CountFor.
	owner any
	held  int64
	// waiting is how many calls of Take wait, since is when the first of those began, and waited is
	// how long the request had waited before that.
	waiting int
	since   time.Time
	waited  time.Duration
	// ended says that the request is over.
	ended bool
}

// waiter is a call of Take that waits.
type waiter struct {
	share *share
	size  int64
	// left is how long it may wait. When nothing is left, the wait ends at once.
	left time.Duration
	// granted is set before done is closed. Without it the request has ended.
	granted bool
	done    chan struct{}
}

// shareKey is where the context of a request holds its share.
type shareKey struct{}

// NewBudget returns a Budget of size bytes.
func NewBudget(size int64) *Budget { return &Budget{size: size, by: map[any]int64{}} }

// Held returns how much is taken now, by all requests together.
func (b *Budget) Held() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.held
}

// Begin returns a context in which Take takes from the budget, and a function that gives back all
// that was taken in it. That function has to run when the request ends, in whatever way.
func (b *Budget) Begin(ctx context.Context) (context.Context, func()) {
	s := &share{budget: b}
	s.owner = s
	return context.WithValue(ctx, shareKey{}, s), s.end
}

// CountFor has the request of ctx count for an organization, with what it holds already. Until then
// it counts for itself. Without a budget in ctx it does nothing. It is for once in a request: that
// makes room for nobody, so it serves nobody.
func CountFor(ctx context.Context, organization string) {
	s, ok := ctx.Value(shareKey{}).(*share)
	if !ok {
		return
	}
	s.budget.mu.Lock()
	defer s.budget.mu.Unlock()
	held := s.held
	s.add(-held)
	s.owner = organization
	s.add(held)
}

// Take takes size bytes for the request of ctx, which holds them until it gives them back or ends.
// Without a budget in ctx it takes nothing.
//
// When there is no room it waits, and returns ErrNoRoom when ctx ends, with the reason for that, or
// when the request has waited for maxWait in all. After that, the request gets what is there, or
// ErrNoRoom at once. Those that wait are served in the order they came. One that does not fit does
// not hold up another after it.
//
// Two requests that both hold something can wait for each other, but not for ever, as each wait
// ends by itself. What the one that is refused gives back is there for the other.
func Take(ctx context.Context, size int64) error {
	s, ok := ctx.Value(shareKey{}).(*share)
	if !ok {
		return nil
	}
	w, err := s.take(size)
	if w == nil {
		return err
	}
	timer := time.NewTimer(w.left)
	defer timer.Stop()
	select {
	case <-w.done:
	case <-timer.C:
	case <-ctx.Done():
	}
	if err = s.budget.leave(w); err != nil && ctx.Err() != nil {
		return fmt.Errorf("%w: %w", err, ctx.Err())
	}
	return err
}

// Give gives back size bytes of what the request of ctx took, before it ends.
func Give(ctx context.Context, size int64) {
	s, ok := ctx.Value(shareKey{}).(*share)
	if !ok {
		return
	}
	s.budget.mu.Lock()
	defer s.budget.mu.Unlock()
	if s.ended {
		return // All of it was given back.
	}
	s.add(-size)
	s.budget.serve()
}

// add changes how much the request holds. The caller holds the lock.
func (s *share) add(size int64) {
	b := s.budget
	s.held += size
	b.held += size
	b.by[s.owner] += size
	if b.by[s.owner] == 0 {
		delete(b.by, s.owner)
	}
}

// fits says whether there is room for size more bytes. An organization may hold three times what
// is free after that. So one alone gets three quarters of the budget, and several together leave
// some free for the next. Only a request that holds all that its organization holds may take more,
// so that one plan fits into the smallest budget. The caller holds the lock.
func (s *share) fits(size int64) bool {
	b := s.budget
	free, its := b.size-b.held-size, b.by[s.owner]
	return free >= 0 && (its+size <= 3*free || its == s.held)
}

// take takes size bytes when there is room. It returns a waiter when the request has to wait.
func (s *share) take(size int64) (*waiter, error) {
	b := s.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case s.ended:
		return nil, ErrNoRoom
	case s.held+size > b.size:
		return nil, ErrNeverFits
	case s.fits(size):
		s.add(size)
		return nil, nil
	}
	if s.waiting == 0 {
		s.since = time.Now()
	}
	s.waiting++
	left := maxWait - s.waited - time.Since(s.since)
	w := &waiter{share: s, size: size, left: left, done: make(chan struct{})}
	b.waiting = append(b.waiting, w)
	return w, nil
}

// leave ends the wait of w and says whether it got what it waited for. It can have got that after
// its time was over, and then the request holds it like any other.
func (b *Budget) leave(w *waiter) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := w.share
	if s.waiting--; s.waiting == 0 {
		s.waited += time.Since(s.since)
	}
	if w.granted {
		return nil
	}
	b.dismiss(func(other *waiter) bool { return other == w })
	return ErrNoRoom
}

// serve gives those that wait what they wait for, as far as there is room. Nobody fits because
// another one got something, so each is asked once. The caller holds the lock.
func (b *Budget) serve() {
	b.dismiss(func(w *waiter) bool {
		w.granted = w.share.fits(w.size)
		if w.granted {
			w.share.add(w.size)
		}
		return w.granted
	})
}

// dismiss ends the wait of those that which chooses, and asks it in the order they came. The caller
// holds the lock.
func (b *Budget) dismiss(which func(*waiter) bool) {
	b.waiting = slices.DeleteFunc(b.waiting, func(w *waiter) bool {
		if !which(w) {
			return false
		}
		close(w.done)
		return true
	})
}

// end gives back what the request holds. Nothing that still runs for it can take any more.
func (s *share) end() {
	b := s.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	s.ended = true
	b.dismiss(func(w *waiter) bool { return w.share == s })
	s.add(-s.held)
	b.serve()
}
