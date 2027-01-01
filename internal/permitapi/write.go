package permitapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// How a write ended that the Permit API did not refuse, and did not surely carry out in the
// organization of the session. The first two wrap the reason. In ErrOutcomeUnknown that can be a
// StatusError, so look for these first.
var (
	// ErrNotSent says that surely nothing of a write was sent, so nothing has changed.
	ErrNotSent = errors.New("the change was not sent to the Permit API")
	// ErrOutcomeUnknown says that nobody knows whether the Permit API carried a write out.
	ErrOutcomeUnknown = errors.New("it is unknown whether the Permit API made the change")
	// ErrChangedElsewhere says that the Permit API made the change in another organization of the
	// member, as they lost their grant in the one of the session after Confirm.
	ErrChangedElsewhere = errors.New("the Permit API made the change in another organization")
)

// Write sends one request that changes something, and sends it once: the Permit API has nothing
// that would tell a second one from the first. body is sent byte for byte, and may be nil.
//
// Call Reserve before it, as this takes no room for the answer.
//
// It returns the answer of the Permit API, which is empty when that has no body. The error is nil
// when the Permit API answered with a success. It is ErrNotSent when surely nothing was sent,
// ErrChangedElsewhere when the answer names another organization, and ErrOutcomeUnknown when nobody
// can tell. Any other is a StatusError: the Permit API answered, and changed nothing.
func (s *Session) Write(
	ctx context.Context,
	method string,
	body json.RawMessage,
	query url.Values,
	segments ...string,
) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotSent, err)
	}
	var answer json.RawMessage
	sent, err := s.send(ctx, method, s.organization.ID, body, &answer, query, segments...)
	if err == nil {
		return answer, nil
	}
	if !sent {
		return nil, fmt.Errorf("%w: %w", ErrNotSent, err)
	}
	if errors.Is(err, errOtherOrganization) {
		return nil, ErrChangedElsewhere
	}
	status, answered := errors.AsType[*StatusError](err)
	// A proxy may send a DELETE twice, and then the second one finds nothing.
	twice := answered && method == http.MethodDelete && status.Code == http.StatusNotFound
	if answered && status.changedNothing() && !twice {
		return nil, err
	}
	return nil, fmt.Errorf("%w: %w", ErrOutcomeUnknown, err)
}

// changedNothing reports whether the answer to a write says that it was not carried out. A 408 and
// a 499 only say that the request broke off. The Permit API rolls back what it answers with a 503,
// and such an answer has an error code. One without can be of a proxy, which may have passed the
// request on.
func (e *StatusError) changedNothing() bool {
	const clientClosedRequest = 499
	switch e.Code {
	case http.StatusRequestTimeout, clientClosedRequest:
		return false
	case http.StatusServiceUnavailable:
		return e.ErrorCode != ""
	}
	return e.Code >= http.StatusBadRequest && e.Code < http.StatusInternalServerError
}
