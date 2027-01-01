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
	// ErrSignInFirst says that the Permit API did not accept a signed-in member. It answers this
	// for one who has no identity there yet, and also for a token that it does not accept, and
	// does not tell which it is.
	ErrSignInFirst = errors.New("the Permit API does not accept this member: they have never" +
		" signed in to the Permit dashboard, or sign in there with single sign-on (SSO), which" +
		" is not supported, or their token was revoked, or its audience or issuer is set up wrong")
	// ErrSuperuser says that a request is not one that a superuser may send from here. The Permit
	// API lets them do everything in every organization, so this package is what limits them.
	ErrSuperuser = errors.New("a Permit superuser can only read here, and only in the" +
		" organizations that they have a grant in")
	// ErrNoOrganization says that the member has access to no organization at all.
	ErrNoOrganization = errors.New("the member has access to no organization")
	// ErrOrganizationNotActive says that the Permit API does not let the member use an
	// organization, although it lists a grant in it. It can take a while to go by a new grant, and
	// the grant can be in an organization that was deleted.
	ErrOrganizationNotActive = errors.New("the Permit API does not let the member use the" +
		" organization that it lists a grant in")
	// ErrOrganizationNotGranted says that the caller cannot use the organization.
	ErrOrganizationNotGranted = errors.New("no access to the organization")
	// ErrNoKeyAccess says that the caller does not get the API key of the environment, which
	// decisions are made with. The Permit API gives it only to a member with write access to the
	// environment, and in some older environments only to one with admin access.
	ErrNoKeyAccess = errors.New("no access to the API key of the environment, which decisions are" +
		" made with: this needs write access to the environment, and in some older environments" +
		" admin access")
	// ErrEnvironmentNotFound says that the organization has no such project or environment.
	ErrEnvironmentNotFound = errors.New("the organization has no such project or environment")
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

// MemberError is why Open failed for a member once the Permit API had said who they are.
type MemberError struct {
	// ID is that of the member.
	ID  uuid.UUID
	err error
}

// Error implements error.
func (e *MemberError) Error() string { return e.err.Error() }

// Unwrap returns the reason.
func (e *MemberError) Unwrap() error { return e.err }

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

// PDPError says that the PDP gave no decision, which is neither an allow nor a denial. Its text is
// for the log: it holds no key, nothing of the question and nothing that the PDP answered but the
// status. It can name a host in the network of the server.
type PDPError struct {
	// Status is the HTTP status of an answer that is not 200. It is zero when no answer came, or
	// none that can be read.
	Status int
	// RetryAfter is how long the PDP asks to wait, or zero when it does not say.
	RetryAfter time.Duration
	// reason says why there is no decision when Status does not.
	reason error
}

// Error implements error.
func (e *PDPError) Error() string {
	if e.reason == nil {
		return fmt.Sprintf("the PDP gave no decision: it answered with the status %d", e.Status)
	}
	return "the PDP gave no decision: " + e.reason.Error()
}

// Unwrap returns the reason, such as context.DeadlineExceeded or httpcall.ErrTooLong. It is nil
// when Status says it.
func (e *PDPError) Unwrap() error {
	return e.reason
}
