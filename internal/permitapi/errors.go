package permitapi

import (
	"errors"
	"fmt"
	"net/http"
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
	// ErrCredentialRefused says that the identity provider or the Permit API refused the
	// credential of the caller.
	ErrCredentialRefused = credentials.ErrRefused
	// ErrUnavailable says that the identity provider or the Permit API cannot be reached or gave
	// an answer that cannot be used.
	ErrUnavailable = credentials.ErrUnavailable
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
	// RetryAfter is how long the Permit API asks to wait, or zero when it does not say.
	RetryAfter time.Duration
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
