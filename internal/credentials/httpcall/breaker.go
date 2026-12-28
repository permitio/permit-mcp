package httpcall

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// ErrOpen says that a Breaker is open, so no request was sent.
var ErrOpen = errors.New("not sent, as too many requests in a row have failed")

const (
	// openAfter is how many requests in a row have to fail for a Breaker to open. A Read of the
	// Permit API sends up to three, so a lower number would let one or two calls stop everybody.
	openAfter = 10
	// openFor is how long an open Breaker sends nothing.
	openFor = 5 * time.Second
)

// errSlow is why a context of WithTimeout ended, if that was for its own deadline.
var errSlow = fmt.Errorf("the service took too long: %w", context.DeadlineExceeded)

// WithTimeout returns the context for a request that may take that long. A Breaker counts only this
// deadline as a failure of the service, and not an earlier one of the call that the request is for.
func WithTimeout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeoutCause(ctx, timeout, errSlow)
}

// Breaker stops the requests to a service that keeps failing, so that the service is not flooded
// and callers do not each wait for it. After openAfter failures in a row it sends nothing for
// openFor. Then it lets one request through, which closes it or opens it again. Each service has a
// Breaker of its own, and the zero value is ready to use.
type Breaker struct {
	mu sync.Mutex
	// failures counts the failures in a row.
	failures int
	// openings counts how often the breaker has opened, which tells apart a request from before it
	// last did, and answers the requests that were answered.
	openings, answers int
	// openUntil is zero while the breaker is closed.
	openUntil time.Time
	// trying says that the one request that may go through after openUntil is under way.
	trying bool
}

// outcome is what a request says about its service.
type outcome int

const (
	// unknown is the outcome of a request that failed for a reason that can be its own.
	unknown outcome = iota
	failed
	answered
)

// Do is the function Do behind the breaker: while that is open, it returns ErrOpen at once and
// sends nothing.
//
// A failure is a connection that failed, no answer within the time of WithTimeout, or a status from
// 502 up. What one caller can cause for a service that is fine counts as nothing, since the breaker
// is for all callers: a request that is canceled or whose call has no time left, one that fails for
// a reason that Do does not know, a 500 or 501, and a failure while another request was answered.
// Anything else shows that the service is there.
func (b *Breaker) Do(
	client *http.Client, req *http.Request, name string, limit int64,
) (Answer, error) {
	openings, answers, ok := b.enter()
	if !ok {
		return Answer{}, ErrOpen
	}
	result := unknown
	// Deferred, so that the breaker does not wait for good for a request that panicked.
	defer func() { b.leave(openings, answers, result) }()
	answer, err := Do(client, req, name, limit)
	result = outcomeOf(req.Context(), answer, err)
	return answer, err
}

func outcomeOf(ctx context.Context, answer Answer, err error) outcome {
	switch {
	case ConnectionFailed(err), answer.Status >= http.StatusBadGateway,
		errors.Is(err, context.DeadlineExceeded) && errors.Is(context.Cause(ctx), errSlow):
		return failed
	case err != nil && !errors.Is(err, ErrRedirect) && !errors.Is(err, ErrRedirects) &&
		!errors.Is(err, ErrTooLong),
		answer.Status >= http.StatusInternalServerError:
		return unknown
	}
	return answered
}

// enter reports whether a request may be sent now, and what was counted until then.
func (b *Breaker) enter() (openings, answers int, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.openUntil.IsZero() {
		if b.trying || time.Now().Before(b.openUntil) {
			return 0, 0, false
		}
		b.trying = true
	}
	return b.openings, b.answers, true
}

// leave counts a request that ended. openings and answers are what enter returned for it.
func (b *Breaker) leave(openings, answers int, result outcome) {
	b.mu.Lock()
	defer b.mu.Unlock()
	// A request from before the breaker last opened says nothing of the service as it is now.
	if openings != b.openings {
		return
	}
	b.trying = false
	switch result {
	case failed:
		// One caller can send many slow requests at once, which then all fail in a row.
		if answers != b.answers {
			return
		}
		b.failures++
		if b.failures >= openAfter {
			b.openings++
			b.openUntil = time.Now().Add(openFor)
		}
	case answered:
		b.answers++
		b.failures = 0
		b.openUntil = time.Time{}
	case unknown:
	}
}
