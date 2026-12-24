package permitapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
	"uuid"

	"github.com/permitio/permit-mcp/v2/internal/credentials"
)

// The reasons for which no session opens or a request fails. A tool tells them apart with
// errors.Is, and finds a ChooseOrganizationError or a StatusError with errors.AsType. The text of
// an error holds no credential and nothing that the Permit API answered but ids of organizations.
// It is for the log: that of ErrUnavailable can name a host in the network of the server.
var (
	// ErrSignInFirst says that the Permit API did not accept a signed-in member. It does not tell
	// why, but this is what it answers for one who has no identity there yet.
	ErrSignInFirst = errors.New("the Permit API does not accept this member: a member who has" +
		" never signed in to the Permit dashboard has to sign in there once first, and members" +
		" who sign in there with single sign-on (SSO) are not supported")
	// ErrSuperuser says that the member is a superuser, whom the Permit API lets do everything in
	// every organization, or that it is not known whether they are one.
	ErrSuperuser = errors.New("a Permit superuser cannot use this server")
	// ErrOrganizationNotGranted says that the caller cannot use the organization.
	ErrOrganizationNotGranted = errors.New("no access to the organization")
	// ErrCredentialRefused says that the identity provider or the Permit API refused the
	// credential of the caller.
	ErrCredentialRefused = credentials.ErrRefused
	// ErrUnavailable says that the identity provider or the Permit API cannot be reached or gave
	// an answer that cannot be used.
	ErrUnavailable = credentials.ErrUnavailable
	// ErrSegment says that a value cannot be a segment of the path of a request. It does not hold
	// the value, which can come from a user.
	ErrSegment = errors.New(`a segment of a path cannot be empty, "." or "..", or have a slash`)
)

// ChooseOrganizationError says that the member can use several organizations and that none was
// asked for.
type ChooseOrganizationError struct {
	// Organizations are the ones to choose from.
	Organizations []uuid.UUID
	// Account says what is known of the member without one.
	Account *Account
}

// Error implements error.
func (e *ChooseOrganizationError) Error() string {
	ids := make([]string, len(e.Organizations))
	for i, id := range e.Organizations {
		ids[i] = id.String()
	}
	return "the member has several organizations, so say which one to use by its id: " +
		strings.Join(ids, ", ")
}

// StatusError is an answer of the Permit API that is not a success.
type StatusError struct {
	// Code is the HTTP status.
	Code int
	// ErrorCode is what the Permit API calls the error, such as "POLICY_GUARD_PROTECTED", or empty
	// when it does not say. It is all that is kept of the answer.
	ErrorCode string
	// RetryAfter is how long the Permit API asks to wait, or zero when it does not say.
	RetryAfter time.Duration
}

// errorCodes is what an error code of the Permit API looks like. Any other text is dropped, since
// it could say something of the account.
var errorCodes = regexp.MustCompile(`^[A-Z][A-Z0-9_]{0,63}$`)

// errorCode returns the error code in the body of an answer, or nothing when it has none.
func errorCode(body []byte) string {
	var answer struct {
		ErrorCode string `json:"error_code"`
	}
	if json.Unmarshal(body, &answer) != nil || !errorCodes.MatchString(answer.ErrorCode) {
		return ""
	}
	return answer.ErrorCode
}

// Error implements error.
func (e *StatusError) Error() string {
	return fmt.Sprintf("the Permit API answered with the status %d", e.Code)
}

// Unwrap returns the kind of the error, for a status that has one.
func (e *StatusError) Unwrap() error {
	switch {
	case e.Code == http.StatusUnauthorized:
		return ErrCredentialRefused
	case e.Code == http.StatusTooManyRequests, e.Code >= http.StatusInternalServerError:
		return ErrUnavailable
	}
	return nil
}
