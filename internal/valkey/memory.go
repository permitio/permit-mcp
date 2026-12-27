package valkey

import (
	"context"
	"errors"
	"sync"
	"time"
	"uuid"
)

// maxClaims bounds the claims of a Memory, and so its size.
const maxClaims = 10_000

var errFull = errors.New("there are too many claimed plans in memory; try again in some minutes")

// Memory keeps claims in memory, for a server that runs as one process and shares nothing.
type Memory struct {
	maxClaims int

	mu sync.Mutex
	// expires has the claimed ids, each with the time from which it can be forgotten.
	expires map[uuid.UUID]time.Time
}

// NewMemory returns a Memory without claims.
func NewMemory() *Memory {
	return &Memory{maxClaims: maxClaims, expires: map[uuid.UUID]time.Time{}}
}

// Claim does what that of Store does. It returns an error when there is no room for the claim,
// because it never forgets one too early to make some.
func (m *Memory) Claim(ctx context.Context, id uuid.UUID, until time.Time) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	expires, known := m.expires[id]
	if known && now.Before(expires) {
		return false, nil
	}
	if !known && !m.makeRoom(now) {
		return false, errFull
	}
	m.expires[id] = now.Add(keepFor(until))
	return true, nil
}

// makeRoom reports whether there is room for one more claim. When there is none it first forgets
// the claims that expired. The caller holds the lock.
func (m *Memory) makeRoom(now time.Time) bool {
	if len(m.expires) < m.maxClaims {
		return true
	}
	for id, expires := range m.expires {
		if !now.Before(expires) {
			delete(m.expires, id)
		}
	}
	return len(m.expires) < m.maxClaims
}
