package httpcall

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"
)

// service is a stand-in for a service: it says what comes back for a request. It needs no network,
// so that a test can run it with the clock of synctest.
type service func(*http.Request) (*http.Response, error)

// RoundTrip implements http.RoundTripper.
func (s service) RoundTrip(r *http.Request) (*http.Response, error) { return s(r) }

func replies(status int) service {
	return func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: http.NoBody}, nil
	}
}

func breaksWith(err error) service {
	return func(*http.Request) (*http.Response, error) { return nil, err }
}

// silent answers nothing, until the request is given up.
func silent(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// try sends a request through b to s, and reports whether s got it.
func try(ctx context.Context, t *testing.T, b *Breaker, s service) (sent bool, err error) {
	t.Helper()
	client := &http.Client{Transport: service(func(r *http.Request) (*http.Response, error) {
		sent = true
		return s(r)
	})}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://service.test", nil)
	if err != nil {
		t.Error(err)
	}
	_, err = b.Do(client, req, "test", 10)
	return sent, err
}

// send is try with a deadline, which every caller of a Breaker sets.
func send(t *testing.T, b *Breaker, s service) (bool, error) {
	t.Helper()
	ctx, cancel := WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	return try(ctx, t, b, s)
}

// sends checks that b lets a request through to s.
func sends(t *testing.T, b *Breaker, s service) {
	t.Helper()
	if sent, err := send(t, b, s); !sent || errors.Is(err, ErrOpen) {
		t.Fatalf("the request was not sent: %v", err)
	}
}

// refuses checks that b is open.
func refuses(t *testing.T, b *Breaker) {
	t.Helper()
	sent, err := send(t, b, replies(http.StatusOK))
	// A failed connection is what Read of the Permit API tries again after.
	if sent || !errors.Is(err, ErrOpen) || ConnectionFailed(err) {
		t.Fatalf("a request was sent: %t, the error is %v", sent, err)
	}
}

// fail sends count requests that fail.
func fail(t *testing.T, b *Breaker, count int) {
	t.Helper()
	for range count {
		sends(t, b, replies(http.StatusServiceUnavailable))
	}
}

// giveUp sends a request whose caller does not wait for the answer.
func giveUp(t *testing.T, b *Breaker) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if sent, err := try(ctx, t, b, silent); !sent || !errors.Is(err, context.Canceled) {
		t.Fatalf("a canceled request was sent: %t, the error is %v", sent, err)
	}
}

// hold sends a request through b, which s answers when release is called.
func hold(t *testing.T, b *Breaker, s service) (release func()) {
	t.Helper()
	wait, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		_, _ = send(t, b, func(r *http.Request) (*http.Response, error) {
			<-wait
			return s(r)
		})
	}()
	synctest.Wait()
	release = sync.OnceFunc(func() {
		close(wait)
		<-done
	})
	// A test that fails lets go too, as synctest waits for the request to end.
	t.Cleanup(release)
	return release
}

// opened returns a Breaker that has just opened.
func opened(t *testing.T) *Breaker {
	t.Helper()
	b := new(Breaker)
	fail(t, b, 10)
	refuses(t, b)
	return b
}

// TestBreakerOpensAfterFailuresInARow has each kind of failure. The tenth request is still sent,
// so nine failures do not open the breaker.
func TestBreakerOpensAfterFailuresInARow(t *testing.T) {
	for name, fails := range map[string]service{
		"no connection": breaksWith(
			&net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}),
		"a connection that is closed before the answer": breaksWith(io.EOF),
		"a connection that is closed in the answer": func(*http.Request) (*http.Response, error) {
			body := io.NopCloser(iotest.ErrReader(io.ErrUnexpectedEOF))
			return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
		},
		"no answer within the deadline": silent,
		"502":                           replies(502),
		"503":                           replies(503),
		"599":                           replies(599),
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var b Breaker
				for range 10 {
					sends(t, &b, fails)
				}
				refuses(t, &b)
			})
		})
	}
}

// TestRefusedAnswersStartTheCountAgain has answers that Do refuses. The service is there.
func TestRefusedAnswersStartTheCountAgain(t *testing.T) {
	for name, other := range map[string]service{
		"too long": func(*http.Request) (*http.Response, error) {
			body := io.NopCloser(strings.NewReader("more than ten bytes"))
			return &http.Response{StatusCode: http.StatusOK, Body: body}, nil
		},
		"a redirect to another host": breaksWith(ErrRedirect),
		"too many redirects":         breaksWith(ErrRedirects),
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var b Breaker
				fail(t, &b, 9)
				sends(t, &b, other)
				fail(t, &b, 9)
				sends(t, &b, replies(200))
			})
		})
	}
}

// TestBreakerStaysClosed has answers that show that the service is there.
func TestBreakerStaysClosed(t *testing.T) {
	for _, status := range []int{200, 302, 400, 401, 403, 404, 409, 422, 429, 499} {
		var b Breaker
		for range 30 {
			sends(t, &b, replies(status))
		}
	}
}

func TestOtherAnswersStartTheCountAgain(t *testing.T) {
	for name, other := range map[string]service{
		"200": replies(200), "302": replies(302), "404": replies(404), "429": replies(429),
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var b Breaker
				fail(t, &b, 9)
				sends(t, &b, other)
				fail(t, &b, 10)
				refuses(t, &b)
			})
		})
	}
}

// TestWhatOneCallerCanCauseCountsAsNothing has failures that say nothing of the service: a caller
// who gives up or has no time left, and an answer that can be about the one request. Else one
// caller could stop the requests of all others.
func TestWhatOneCallerCanCauseCountsAsNothing(t *testing.T) {
	outOfTime := func(t *testing.T, b *Breaker) {
		t.Helper()
		// The deadline of the call comes before the one of the request.
		call, stop := context.WithTimeout(t.Context(), time.Second)
		defer stop()
		ctx, cancel := WithTimeout(call, 10*time.Second)
		defer cancel()
		if sent, err := try(ctx, t, b, silent); !sent || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("a late request was sent: %t, the error is %v", sent, err)
		}
	}
	for name, cause := range map[string]func(*testing.T, *Breaker){
		"a canceled request": giveUp,
		"no time left":       outOfTime,
		// Such as a stream of HTTP/2 that the server resets.
		"no valid answer": func(t *testing.T, b *Breaker) {
			sends(t, b, breaksWith(errors.New("fake")))
		},
		"500": func(t *testing.T, b *Breaker) { sends(t, b, replies(500)) },
		"501": func(t *testing.T, b *Breaker) { sends(t, b, replies(501)) },
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var b Breaker
				for range 30 {
					cause(t, &b)
				}
				fail(t, &b, 9)
				cause(t, &b)
				// This is the tenth failure in a row.
				fail(t, &b, 1)
				refuses(t, &b)
			})
		})
	}
}

// TestSlowRequestsOfOneCallerStopNobody has requests that take too long, all at the same time,
// while others are answered.
func TestSlowRequestsOfOneCallerStopNobody(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var b Breaker
		var slow sync.WaitGroup
		for range 30 {
			slow.Go(func() { _, _ = send(t, &b, silent) })
		}
		synctest.Wait()
		time.Sleep(5 * time.Second)
		sends(t, &b, replies(200))
		slow.Wait()
		sends(t, &b, replies(200))
		// Without any answer in between, they say that the service is down.
		for range 10 {
			slow.Go(func() { _, _ = send(t, &b, silent) })
		}
		slow.Wait()
		refuses(t, &b)
	})
}

func TestOpenBreakerSendsNothingForFiveSeconds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := opened(t)
		time.Sleep(5*time.Second - time.Nanosecond)
		refuses(t, b)
		time.Sleep(time.Nanosecond)
		sends(t, b, replies(200))
	})
}

// TestOneRequestGoesThroughWhenManyCome has many callers after the wait, and an answer that takes
// longer than the wait.
func TestOneRequestGoesThroughWhenManyCome(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := opened(t)
		time.Sleep(5 * time.Second)
		var sent, refused atomic.Int64
		held := make(chan struct{})
		release := sync.OnceFunc(func() { close(held) })
		t.Cleanup(release)
		var callers sync.WaitGroup
		for range 50 {
			callers.Go(func() {
				_, err := send(t, b, func(r *http.Request) (*http.Response, error) {
					sent.Add(1)
					<-held
					return replies(200)(r)
				})
				if errors.Is(err, ErrOpen) {
					refused.Add(1)
				}
			})
		}
		synctest.Wait()
		if sent.Load() != 1 || refused.Load() != 49 {
			t.Errorf("%d requests were sent and %d refused", sent.Load(), refused.Load())
		}
		time.Sleep(6 * time.Second) // The request has 10.
		refuses(t, b)
		release()
		callers.Wait()
		sends(t, b, replies(200))
	})
}

func TestBreakerClosesWhenTheNextRequestSucceeds(t *testing.T) {
	for name, succeeds := range map[string]service{
		"200": replies(200), "404": replies(404), "429": replies(429),
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := opened(t)
				time.Sleep(5 * time.Second)
				sends(t, b, succeeds)
				// Closed, it lets requests through while others are under way.
				release := hold(t, b, replies(200))
				sends(t, b, replies(200))
				release()
				// The count starts anew, so it takes ten failures to open it again.
				fail(t, b, 10)
				refuses(t, b)
			})
		})
	}
}

func TestBreakerOpensAgainWhenTheNextRequestFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := opened(t)
		for range 3 {
			time.Sleep(5 * time.Second)
			fail(t, b, 1)
			refuses(t, b)
			time.Sleep(5*time.Second - time.Nanosecond)
			refuses(t, b)
			time.Sleep(time.Nanosecond)
		}
	})
}

func TestTheNextRequestGoesThroughAfterACanceledOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := opened(t)
		time.Sleep(5 * time.Second)
		giveUp(t, b)
		fail(t, b, 1)
		refuses(t, b)
	})
}

// TestBreakerSurvivesAPanic has the one request that goes through panic.
func TestBreakerSurvivesAPanic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := opened(t)
		time.Sleep(5 * time.Second)
		func() {
			defer func() {
				if recover() == nil {
					t.Error("no panic")
				}
			}()
			_, _ = send(t, b, func(*http.Request) (*http.Response, error) { panic("fake") })
		}()
		sends(t, b, replies(200))
	})
}

// TestLateAnswersDoNoHarm has requests that were sent before the breaker opened, and are answered
// after.
func TestLateAnswersDoNoHarm(t *testing.T) {
	t.Run("a failure does not make the wait longer", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var b Breaker
			late := hold(t, &b, replies(503))
			fail(t, &b, 10)
			time.Sleep(3 * time.Second)
			late()
			time.Sleep(2 * time.Second)
			sends(t, &b, replies(200))
		})
	})
	t.Run("a success does not close it", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var b Breaker
			late := hold(t, &b, replies(200))
			fail(t, &b, 10)
			late()
			refuses(t, &b)
		})
	})
	t.Run("a canceled one does not let a second one through", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var b Breaker
			late := hold(t, &b, breaksWith(context.Canceled))
			fail(t, &b, 10)
			time.Sleep(5 * time.Second)
			next := hold(t, &b, replies(200))
			late()
			refuses(t, &b)
			next()
		})
	})
	t.Run("failures do not open it again", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var b Breaker
			var late []func()
			for range 10 {
				late = append(late, hold(t, &b, replies(503)))
			}
			fail(t, &b, 10)
			time.Sleep(5 * time.Second)
			sends(t, &b, replies(200))
			for _, release := range late {
				release()
			}
			sends(t, &b, replies(200))
		})
	})
}
