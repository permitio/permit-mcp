package valkey

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
	"uuid"
)

func TestMemoryClaim(t *testing.T) {
	memory := NewMemory()
	id := uuid.New()
	wantClaim(t, memory, id, true)
	wantClaim(t, memory, id, false)
	wantClaim(t, memory, uuid.New(), true)
}

func TestMemoryClaimsAtOnce(t *testing.T) {
	wantOneWinner(t, NewMemory())
}

func TestMemoryClaimWithACanceledContext(t *testing.T) {
	memory := NewMemory()
	id := uuid.New()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if first, err := memory.Claim(ctx, id, time.Now()); first || !errors.Is(err, context.Canceled) {
		t.Errorf("Claim = %t, %v, want that the context was canceled", first, err)
	}
	wantClaim(t, memory, id, true)
}

func TestMemoryKeepsAClaimLongerThanItsPlan(t *testing.T) {
	for name, test := range map[string]struct{ ahead, kept time.Duration }{
		"ahead": {10 * time.Minute, 15 * time.Minute},
		"past":  {-time.Hour, 5 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				memory := NewMemory()
				id, until := uuid.New(), time.Now().Add(test.ahead)
				claim := func(want bool) {
					t.Helper()
					first, err := memory.Claim(t.Context(), id, until)
					if err != nil || first != want {
						t.Errorf("Claim = %t, %v, want %t", first, err, want)
					}
				}
				claim(true)
				claim(false)
				time.Sleep(test.kept - time.Nanosecond)
				claim(false)
				time.Sleep(time.Nanosecond)
				claim(true)
				claim(false)
			})
		})
	}
}

func TestMemoryKeepsAClaimOfAPlanThatIsFarAhead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		memory := NewMemory()
		id, until := uuid.New(), time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
		if first, err := memory.Claim(t.Context(), id, until); err != nil || !first {
			t.Errorf("Claim = %t, %v, want the first claim", first, err)
		}
		time.Sleep(24 * time.Hour)
		wantClaim(t, memory, id, false)
	})
}

// TestMemoryIsBounded checks that only expired claims make room for new ones.
func TestMemoryIsBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		memory := NewMemory()
		memory.maxClaims = 3
		short, long := uuid.New(), uuid.New()
		wantClaim(t, memory, short, true)
		for _, id := range []uuid.UUID{long, uuid.New()} {
			first, err := memory.Claim(t.Context(), id, time.Now().Add(time.Hour))
			if err != nil || !first {
				t.Errorf("Claim = %t, %v, want the first claim", first, err)
			}
		}
		refused := uuid.New()
		for range 2 {
			first, err := memory.Claim(t.Context(), refused, time.Now())
			if first || !errors.Is(err, errFull) {
				t.Errorf("Claim = %t, %v while full, want %v", first, err, errFull)
			}
		}
		wantClaim(t, memory, short, false)
		wantClaim(t, memory, long, false)

		time.Sleep(10 * time.Minute)
		wantClaim(t, memory, refused, true)
		wantClaim(t, memory, long, false)
		if len(memory.expires) != 3 {
			t.Errorf("%d claims are kept, want 3", len(memory.expires))
		}
	})
}
