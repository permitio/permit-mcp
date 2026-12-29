package credentials

import "errors"

// The reasons for which a Source gives no credential. An error of a Source wraps one of them, or
// the error of a context that ended, and holds no token, key or answer of a server.
var (
	// ErrRefused says that there is no credential for this caller, and that the same call fails
	// again.
	ErrRefused = errors.New("no credential for the Permit API")
	// ErrUnavailable says that a service cannot be reached or cannot do its work, so that the
	// same call may succeed later.
	ErrUnavailable = errors.New("service unavailable")
)
