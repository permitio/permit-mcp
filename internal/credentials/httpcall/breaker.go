package httpcall

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"
)

// ErrOpen says that a Breaker is open, so no request was sent.
var ErrOpen = errors.New("not sent, as too many requests in a row have failed")

const (
	// openAfter is how many requests in a row have to fail for a Breaker to open. A Read of the
	// Permit API sends up to three, so a lower number would let one or two calls that always end in
	// a 500 stop everybody.
	openAfter = 10
	// openFor is how long an open Breaker sends nothing.
	openFor = 5 * time.Second
)

// Breaker stops the requests to a service that keeps failing, so that the service is not flooded
// and callers do not each wait for it. After openAfter failures in a row it sends nothing for
// openFor. Then it lets one request through, which closes it or opens it again. Each service has a
// Breaker of its own, and the zero value is ready to use.
type Breaker struct {
	mu sync.Mutex
	// failures counts the failures in a row.
	failures int
	// openings counts how often the breaker has opened, which tells apart a request from before it
	// last did.
	openings int
	// openUntil is zero while the breaker is closed.
	openUntil time.Time
	// trying says that the one request that may go through after openUntil is under way.
	trying bool
}

// outcome is what a request says about its service.
type outcome int

const (
	// unknown is the outcome of a request that was canceled or that panicked.
	unknown outcome = iota
	failed
	answered
)

// Do is the function Do behind the breaker: while that is open, it returns ErrOpen at once and
// sends nothing.
//
// A failure is a connection that failed, a deadline that passed or an answer with a 5xx. A canceled
// request counts as nothing. Anything else shows that the service is there.
func (b *Breaker) Do(
	client *http.Client, req *http.Request, name string, limit int64,
) (Answer, error) {
	openings, ok := b.enter()
	if !ok {
		return Answer{}, ErrOpen
	}
	result := unknown
	// Deferred, so that the breaker does not wait for good for a request that panicked.
	defer func() { b.leave(openings, result) }()
	answer, err := Do(client, req, name, limit)
	result = outcomeOf(answer, err)
	return answer, err
}

func outcomeOf(answer Answer, err error) outcome {
	switch {
	case errors.Is(err, context.Canceled):
		return unknown
	case ConnectionFailed(err), errors.Is(err, context.DeadlineExceeded),
		answer.Status >= http.StatusInternalServerError:
		return failed
	}
	return answered
}

// enter reports whether a request may be sent now, and how often the breaker has opened.
func (b *Breaker) enter() (openings int, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.openUntil.IsZero() {
		if b.trying || time.Now().Before(b.openUntil) {
			return 0, false
		}
		b.trying = true
	}
	return b.openings, true
}

// leave counts a request that ended, which was let in when the breaker had opened openings times.
func (b *Breaker) leave(openings int, result outcome) {
	b.mu.Lock()
	defer b.mu.Unlock()
	// A request from before the breaker last opened says nothing of the service as it is now.
	if openings != b.openings {
		return
	}
	b.trying = false
	switch result {
	case failed:
		b.failures++
		if b.failures >= openAfter {
			b.openings++
			b.openUntil = time.Now().Add(openFor)
		}
	case answered:
		b.failures = 0
		b.openUntil = time.Time{}
	case unknown:
	}
}
