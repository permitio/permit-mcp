package permitapi

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"time"
	"uuid"
)

// errConnection says that there was no connection to the Permit API, or that it ended before the
// answer did, or that net/http does not say why there was no answer, as that can mean the same. The
// token exchange fails for the same reasons, and its errors are not of this kind.
var errConnection = fmt.Errorf("%w: the connection to the Permit API failed", ErrUnavailable)

// Read does what Get does, for the tools that read and for opening a session. After a failure that
// may be over soon it tries again, twice at most: when the connection failed, and when the answer
// was 429 or any 5xx. It waits as long as the Permit API asks, or else for about half a second and
// then a second. When that would last until the deadline of ctx, it returns the error at once
// instead.
func (s *Session) Read(ctx context.Context, out any, query url.Values, segments ...string) error {
	return s.readIn(ctx, s.organization.ID, out, query, segments...)
}

// readIn does for Read what send does for Get: without an organization when it is the nil UUID.
func (a *Account) readIn(
	ctx context.Context,
	organization uuid.UUID,
	out any,
	query url.Values,
	segments ...string,
) error {
	for _, about := range []time.Duration{500 * time.Millisecond, time.Second} {
		_, err := a.send(ctx, http.MethodGet, organization, nil, out, query, segments...)
		status, answered := errors.AsType[*StatusError](err)
		// The statuses that make the Permit API unavailable are the ones to try again after.
		if !errors.Is(err, errConnection) && (!answered || !errors.Is(status, ErrUnavailable)) {
			return err
		}
		// Up to a quarter less or more, so that callers who failed together come back apart.
		wait := about*3/4 + rand.N(about/2) //nolint:gosec // nothing depends on it being secret
		if answered {
			wait = max(wait, status.RetryAfter)
		}
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= wait {
			return err
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return fmt.Errorf("%w: waiting to try again: %w", ErrUnavailable, ctx.Err())
		}
	}
	_, err := a.send(ctx, http.MethodGet, organization, nil, out, query, segments...)
	return err
}
