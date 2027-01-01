package limits

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// begin starts a request that takes size bytes of b, unless size is zero.
func begin(t *testing.T, b *Budget, size int64) (ctx context.Context, end func()) {
	t.Helper()
	ctx, end = b.Begin(t.Context())
	if size > 0 {
		if err := Take(ctx, size); err != nil {
			t.Fatal(err)
		}
	}
	return ctx, end
}

// beginFor starts a request that counts for an organization and takes size bytes of b.
func beginFor(
	t *testing.T, b *Budget, organization string, size int64,
) (ctx context.Context, end func()) {
	t.Helper()
	ctx, end = begin(t, b, size)
	CountFor(ctx, organization)
	return ctx, end
}

// wantHeld checks how much of b is taken, that this is what those who hold something hold together,
// and that nobody is left in the line.
func wantHeld(t *testing.T, b *Budget, want int64) {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.held != want || len(b.waiting) != 0 {
		t.Errorf("%d bytes are taken and %d wait, want %d and none",
			b.held, len(b.waiting), want)
	}
	for owner, held := range b.by {
		want -= held
		if held <= 0 {
			t.Errorf("%v has an entry and holds %d bytes", owner, held)
		}
	}
	if want != 0 {
		t.Errorf("%d bytes are taken by nobody", want)
	}
}

func TestBudgetIsGivenBackAtTheEnd(t *testing.T) {
	t.Parallel()
	b := NewBudget(10)
	ctx, end := begin(t, b, 6)
	if err := Take(ctx, 4); err != nil {
		t.Error(err)
	}
	Give(ctx, 3)
	wantHeld(t, b, 7)
	end()
	end()
	wantHeld(t, b, 0)
	if err := Take(ctx, 1); !errors.Is(err, ErrNoRoom) {
		t.Errorf("after the end of the request: %v", err)
	}
	Give(ctx, 1)
	wantHeld(t, b, 0)
}

func TestTakeWithoutABudgetTakesNothing(t *testing.T) {
	t.Parallel()
	if err := Take(t.Context(), 1); err != nil {
		t.Error(err)
	}
	Give(t.Context(), 1)
}

func TestTakeSaysWhatNeverFits(t *testing.T) {
	t.Parallel()
	b := NewBudget(10)
	ctx, end := begin(t, b, 6)
	defer end()
	if err := Take(ctx, 5); !errors.Is(err, ErrNeverFits) {
		t.Error(err)
	}
	wantHeld(t, b, 6)
}

func TestTakeWaitsForRoom(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := NewBudget(10)
		_, endFirst := begin(t, b, 8)
		ctx, end := begin(t, b, 0)
		time.AfterFunc(maxWait-1, endFirst)
		start := time.Now()
		if err := Take(ctx, 5); err != nil {
			t.Error(err)
		}
		if waited := time.Since(start); waited != maxWait-1 {
			t.Errorf("it waited %v", waited)
		}
		wantHeld(t, b, 5)
		end()
	})
}

func TestTakeWaitsInVainOnlyOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := NewBudget(10)
		_, endFirst := begin(t, b, 8)
		ctx, end := begin(t, b, 0)
		defer end()
		start := time.Now()
		for range 3 {
			if err := Take(ctx, 5); !errors.Is(err, ErrNoRoom) {
				t.Error(err)
			}
			if waited := time.Since(start); waited != maxWait {
				t.Errorf("it waited %v in all", waited)
			}
		}
		wantHeld(t, b, 8)
		// It still gets what is there.
		endFirst()
		if err := Take(ctx, 5); err != nil {
			t.Error(err)
		}
	})
}

// TestTheWaitsOfARequestAddUp has a request get what it waits for each time, until all its waits
// together have taken maxWait. The time in which two wait counts once.
func TestTheWaitsOfARequestAddUp(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := NewBudget(10)
		holder, endFirst := begin(t, b, 10)
		defer endFirst()
		ctx, end := begin(t, b, 0)
		defer end()
		for range 2 {
			var both sync.WaitGroup
			for i := range 2 {
				both.Go(func() {
					time.Sleep(time.Duration(i) * maxWait / 6)
					if err := Take(ctx, 1); err != nil {
						t.Error(err)
					}
				})
			}
			time.Sleep(maxWait / 3)
			Give(holder, 2)
			both.Wait()
			time.Sleep(maxWait) // Without a wait the time does not count.
		}
		start := time.Now()
		if err := Take(ctx, 1); !errors.Is(err, ErrNoRoom) {
			t.Error(err)
		}
		if waited := time.Since(start); waited != maxWait/3 {
			t.Errorf("then it waited %v", waited)
		}
		wantHeld(t, b, 10)
	})
}

func TestTakeEndsWithItsContext(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := NewBudget(10)
		_, endFirst := begin(t, b, 8)
		defer endFirst()
		ctx, end := begin(t, b, 0)
		defer end()
		ctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		start := time.Now()
		if err := Take(ctx, 5); !errors.Is(err, ErrNoRoom) ||
			!errors.Is(err, context.DeadlineExceeded) {
			t.Error(err)
		}
		if waited := time.Since(start); waited != time.Second {
			t.Errorf("it waited %v", waited)
		}
		wantHeld(t, b, 8)
	})
}

// TestTakeServesInOrder has three wait, of which the first is too large for what is given back.
func TestTakeServesInOrder(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := NewBudget(10)
		holder, endFirst := begin(t, b, 10)
		defer endFirst()
		var served []int64
		for _, size := range []int64{9, 3, 2} {
			ctx, end := begin(t, b, 0)
			go func() {
				defer end()
				if Take(ctx, size) == nil {
					served = append(served, size)
					// Whoever comes next is served after this one.
					time.Sleep(time.Millisecond)
				}
			}()
			synctest.Wait()
		}
		Give(holder, 3)
		time.Sleep(maxWait)
		synctest.Wait()
		if len(served) != 2 || served[0] != 3 || served[1] != 2 {
			t.Errorf("served were %v", served)
		}
		wantHeld(t, b, 7)
	})
}

// TestTwoThatWaitForEachOther has two requests that both hold something and need what the other
// one has.
func TestTwoThatWaitForEachOther(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := NewBudget(10)
		results := make(chan error, 2)
		for i := range 2 {
			ctx, end := begin(t, b, 5)
			go func() {
				defer end()
				time.Sleep(time.Duration(i) * time.Millisecond)
				results <- Take(ctx, 3)
			}()
		}
		if err := <-results; !errors.Is(err, ErrNoRoom) {
			t.Errorf("the first: %v", err)
		}
		if err := <-results; err != nil {
			t.Errorf("the second: %v", err)
		}
		synctest.Wait()
		wantHeld(t, b, 0)
	})
}

func TestARequestThatEndsWaitsNoMore(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := NewBudget(10)
		_, endFirst := begin(t, b, 8)
		ctx, end := begin(t, b, 1)
		start := time.Now()
		time.AfterFunc(time.Second, end)
		if err := Take(ctx, 5); !errors.Is(err, ErrNoRoom) {
			t.Error(err)
		}
		if waited := time.Since(start); waited != time.Second {
			t.Errorf("it waited %v", waited)
		}
		endFirst()
		wantHeld(t, b, 0)
	})
}

func TestAnOrganizationLeavesRoomForOthers(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := NewBudget(100)
		_, endFirst := beginFor(t, b, "x", 50)
		second, endSecond := beginFor(t, b, "x", 25)
		start := time.Now()
		if err := Take(second, 1); !errors.Is(err, ErrNoRoom) {
			t.Errorf("above three quarters: %v", err)
		}
		if waited := time.Since(start); waited != maxWait {
			t.Errorf("it waited %v", waited)
		}
		_, endOther := beginFor(t, b, "y", 25)
		wantHeld(t, b, 100)
		endFirst()
		endSecond()
		endOther()
		wantHeld(t, b, 0)
	})
}

// TestTheOnlyRequestOfAnOrganizationMayTakeAll has another one of the same organization run, which
// counts only while it holds something.
func TestTheOnlyRequestOfAnOrganizationMayTakeAll(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := NewBudget(100)
		large, endLarge := beginFor(t, b, "x", 70)
		defer endLarge()
		small, endSmall := beginFor(t, b, "x", 5)
		defer endSmall()
		time.AfterFunc(time.Second, func() { Give(small, 5) })
		start := time.Now()
		if err := Take(large, 30); err != nil {
			t.Error(err)
		}
		if waited := time.Since(start); waited != time.Second {
			t.Errorf("it waited %v", waited)
		}
		wantHeld(t, b, 100)
	})
}

// TestTheLessIsFreeTheLessAnOrganizationGets has others hold more than half.
func TestTheLessIsFreeTheLessAnOrganizationGets(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := NewBudget(100)
		other, endOther := beginFor(t, b, "y", 60)
		defer endOther()
		_, endFirst := beginFor(t, b, "x", 20)
		defer endFirst()
		second, endSecond := beginFor(t, b, "x", 1)
		defer endSecond()
		if err := Take(second, 9); err != nil {
			t.Errorf("three times what is free: %v", err)
		}
		if err := Take(second, 1); !errors.Is(err, ErrNoRoom) {
			t.Errorf("more than that: %v", err)
		}
		Give(other, 1)
		if err := Take(second, 1); !errors.Is(err, ErrNoRoom) {
			t.Errorf("31 with 10 free: %v", err)
		}
		Give(other, 1)
		if err := Take(second, 1); err != nil {
			t.Errorf("31 with 11 free: %v", err)
		}
	})
}

// TestCountForMovesWhatARequestHolds has two that count for themselves first, so that both together
// can hold more than an organization may.
func TestCountForMovesWhatARequestHolds(t *testing.T) {
	t.Parallel()
	b := NewBudget(100)
	first, endFirst := begin(t, b, 40)
	second, endSecond := begin(t, b, 40)
	wantHeld(t, b, 80)
	if len(b.by) != 2 {
		t.Errorf("there are %d entries for two requests", len(b.by))
	}
	for _, ctx := range []context.Context{first, second, first} {
		CountFor(ctx, "x")
	}
	if len(b.by) != 1 || b.by["x"] != 80 {
		t.Errorf("then there is %v", b.by)
	}
	wantHeld(t, b, 80)
	endFirst()
	wantHeld(t, b, 40)
	endSecond()
	CountFor(second, "x")
	CountFor(t.Context(), "x")
	wantHeld(t, b, 0)
}

// TestHeavyOrganizationsLeaveRoomForAPlan has organizations send more calls of 30 MiB than there is
// room for, while another one plans every two seconds: three times 8 reads at once.
func TestHeavyOrganizationsLeaveRoomForAPlan(t *testing.T) {
	t.Parallel()
	const mib = 1 << 20
	plan := func(b *Budget) (err error) {
		ctx, end := b.Begin(context.Background())
		defer end()
		CountFor(ctx, "other")
		for range 3 {
			var (
				reads sync.WaitGroup
				once  sync.Once
			)
			for range 8 {
				reads.Go(func() {
					if failed := Take(ctx, 4*mib); failed != nil {
						once.Do(func() { err = failed })
						return
					}
					time.Sleep(150 * time.Millisecond)
					Give(ctx, 7*mib/2)
				})
			}
			reads.Wait()
			if err != nil {
				return err
			}
		}
		return nil
	}
	for name, heavy := range map[string]struct {
		organizations int
		hold          time.Duration
	}{
		"one": {1, 6 * time.Second}, "two": {2, 6 * time.Second}, "two slow": {2, 30 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				b := NewBudget(460 * mib)
				var (
					running                  sync.WaitGroup
					plans, refused, unserved atomic.Int64
				)
				for i := range 1000 { // Five minutes.
					for organization := range heavy.organizations {
						running.Go(func() {
							ctx, end := b.Begin(t.Context())
							defer end()
							CountFor(ctx, strconv.Itoa(organization))
							if Take(ctx, 4*mib) != nil {
								unserved.Add(1)
								return
							}
							varies := time.Duration(i*37+organization*61) * time.Millisecond
							time.Sleep(100*time.Millisecond + varies%(200*time.Millisecond))
							if Take(ctx, 26*mib) != nil {
								unserved.Add(1)
								return
							}
							time.Sleep(heavy.hold)
						})
					}
					if i%7 == 0 {
						running.Go(func() {
							plans.Add(1)
							if plan(b) != nil {
								refused.Add(1)
							}
						})
					}
					time.Sleep(300 * time.Millisecond)
				}
				running.Wait()
				if unserved.Load() == 0 {
					t.Error("there was room for all")
				}
				if refused.Load() > 0 {
					t.Errorf("%d of %d plans were refused", refused.Load(), plans.Load())
				}
				wantHeld(t, b, 0)
			})
		})
	}
}

// TestBudgetIsNeverExceeded has many requests take and give back, of which some go away while they
// wait. All times are multiples of the same step, so that ends of waits meet grants all the time.
func TestBudgetIsNeverExceeded(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		const step = maxWait / 8
		b := NewBudget(100)
		var running sync.WaitGroup
		for request := range 200 {
			running.Go(func() {
				ctx, end := b.Begin(t.Context())
				defer end()
				CountFor(ctx, strconv.Itoa(request%3))
				ctx, cancel := context.WithTimeout(ctx, time.Duration(1+request%17)*step)
				defer cancel()
				for round := range 5 {
					size := int64(1 + (request*7+round*13)%40)
					if Take(ctx, size) != nil {
						return
					}
					b.mu.Lock()
					if b.held > b.size {
						t.Errorf("%d of %d bytes are taken", b.held, b.size)
					}
					b.mu.Unlock()
					time.Sleep(time.Duration((request+round)%3) * step)
					Give(ctx, size*int64(round%3)/2)
				}
			})
		}
		running.Wait()
		wantHeld(t, b, 0)
	})
}
