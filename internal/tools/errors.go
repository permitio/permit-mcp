package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/credentials/httpcall"
	"github.com/permitio/permit-mcp/v2/internal/limits"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

// limitError says that a call is over a limit of this server.
type limitError struct {
	// who says whose limit it is, as the start of a sentence.
	who  string
	wait time.Duration
}

// Error implements error.
func (e *limitError) Error() string {
	return fmt.Sprintf("%s too many calls. %s", e.who, tryAgain(e.wait))
}

// inputError says what is wrong with the input of a call. The user sees its text, so it is written
// in this server and repeats nothing that the client or Permit sent.
type inputError string

// Error implements error.
func (e inputError) Error() string { return string(e) }

// applyError says how a plan or an apply ended for which the error of what it called does not say
// enough. The user sees text, which is written in this server, as that of an inputError is.
type applyError struct {
	outcome audit.Outcome
	text    string
	cause   error
}

// Error implements error. Its text is for the log.
func (e *applyError) Error() string { return e.cause.Error() }

// Unwrap returns the cause.
func (e *applyError) Unwrap() error { return e.cause }

// errLate is the cause of an applyError that comes from no other error.
var errLate = errors.New("there is not enough time left to apply a plan")

// tryAgain says when to try again. A wait of zero is one that is not known.
func tryAgain(wait time.Duration) string {
	if wait <= 0 {
		return "Try again in a minute."
	}
	// Rounded up, so that a call that waits this long is not too early.
	seconds := (wait + time.Second - 1) / time.Second
	if seconds == 1 {
		return "Try again in 1 second."
	}
	return fmt.Sprintf("Try again in %d seconds.", seconds)
}

// roomAfter is when to try again after there was no room for an answer. Most calls end sooner.
const roomAfter = 10 * time.Second

// The error codes of the Permit API for what it does not allow.
const (
	// policyGuard is for an environment that a policy guard protects.
	policyGuard = "POLICY_GUARD_PROTECTED"
	// forbidden is for most other reasons, and nothing but the text of the answer tells them apart.
	forbidden = "FORBIDDEN_ACCESS"
)

// readLess is what to do when read takes too long again.
const readLess = " If read still takes too long then, ask for fewer items with per_page, or" +
	" narrow the request by the filters of the operation."

// explain returns how a call that failed with err ended, and what to tell the user: what to do
// next, in a text that has nothing of what the error says about the server or the account.
func explain(err error, apiKey bool) (audit.Outcome, string) {
	if outcome, text, ok := explainDecision(err, apiKey); ok {
		return outcome, text
	}
	if apply, ok := errors.AsType[*applyError](err); ok {
		return apply.outcome, apply.text
	}
	limit, limited := errors.AsType[*limitError](err)
	input, invalid := errors.AsType[inputError](err)
	status, answered := errors.AsType[*permitapi.StatusError](err)
	_, choose := errors.AsType[*permitapi.ChooseOrganizationError](err)
	_, closed := errors.AsType[*notServedError](err)
	_, mcpIsOff := errors.AsType[*mcpOffError](err)
	switch {
	case limited:
		return audit.Limited, limit.Error()
	case errors.Is(err, limits.ErrNoRoom):
		return audit.Limited, "This server has no room left for more answers of Permit right" +
			" now. " + tryAgain(roomAfter)
	case invalid:
		return audit.InvalidInput, input.Error()
	case answered && status.Code == http.StatusTooManyRequests:
		return audit.Limited, "The Permit API allows no more requests now. " +
			tryAgain(status.RetryAfter)
	case choose:
		return audit.InvalidInput, "You have access to several organizations. Call whoami to see" +
			" them, and then give the organization_id of the one to use."
	case closed:
		return audit.Refused, textNotServed
	case mcpIsOff:
		return audit.Refused, textMCPOff
	case errors.Is(err, errBlocked):
		return audit.Refused, textBlocked
	case errors.Is(err, errChangesOff):
		return audit.Refused, textChangesOff
	case errors.Is(err, oauth.ErrInsufficientScope):
		// It names the scope and nothing else.
		return audit.MissingScope, err.Error()
	case errors.Is(err, oauth.ErrNoCaller):
		return audit.Refused, "Sign in to use this server."
	case errors.Is(err, permitapi.ErrSuperuser):
		return audit.Refused, "A Permit superuser can only read here, and only in the" +
			" organizations that they have a grant in. Call whoami to see them."
	case errors.Is(err, permitapi.ErrSignInFirst):
		return audit.Refused, "Permit does not accept you as a member. If you have never signed" +
			" in to the Permit dashboard, sign in there once, and then try again. If you have," +
			" sign in to this server again, because your sign-in may have ended. Members who" +
			" sign in to the dashboard with single sign-on (SSO) are not supported."
	case errors.Is(err, permitapi.ErrNoOrganization):
		return audit.Refused, "You have access to no organization at Permit. Create one in the" +
			" Permit dashboard, or ask an administrator of an organization to invite you."
	case errors.Is(err, permitapi.ErrOrganizationNotActive):
		return audit.Refused, "Permit lists a grant of yours in the organization, but does not" +
			" let you use it at the moment. That can be so for a while after your access has" +
			" changed, or because the organization was deleted. Try again in a minute, and ask an" +
			" administrator of the organization when it goes on."
	case errors.Is(err, permitapi.ErrOrganizationNotGranted) && apiKey:
		return audit.Refused, "The API key of this server is for one organization only, and" +
			" organization_id is not its id. Leave organization_id out to use it."
	case errors.Is(err, permitapi.ErrOrganizationNotGranted):
		return audit.Refused, "You have no access to this organization. Call whoami without" +
			" organization_id to see the ids of those that you can use, or ask an administrator" +
			" of the organization to invite you."
	case errors.Is(err, permitapi.ErrCredentialRefused) && apiKey:
		return audit.Refused, "Permit does not accept the API key of this server. Set" +
			" PERMIT_API_KEY to a valid one and start the server again."
	case errors.Is(err, permitapi.ErrCredentialRefused):
		return audit.Refused, "Permit does not accept your sign-in. Sign in again."
	case errors.Is(err, permitapi.ErrTooLong):
		return audit.InvalidInput, "The answer of Permit is too long to be read. Ask for fewer" +
			" items with per_page, or narrow the request by the filters of the operation."
	// A connection that takes too long is a DeadlineExceeded for net, and nobody was asked yet.
	case errors.Is(err, context.DeadlineExceeded) && !httpcall.ConnectionFailed(err):
		return audit.Unavailable, "Permit took too long to answer. Try again in a minute." +
			readLess
	case errors.Is(err, permitapi.ErrUnavailable):
		return audit.Unavailable, "Permit cannot be reached at the moment. Try again in a minute."
	case errors.Is(err, permitapi.ErrSegment):
		return audit.InvalidInput, `A value for the path cannot be empty, "." or "..", and cannot` +
			" have a slash. Use the id of the object instead of its key."
	case answered && (status.Code == http.StatusBadRequest ||
		status.Code == http.StatusUnprocessableEntity):
		return audit.InvalidInput, "Permit does not accept the arguments. Check them against the" +
			" input schema of the operation."
	case answered && status.Code == http.StatusNotFound:
		return audit.InvalidInput, "Permit has nothing there that you can see. Check the ids and" +
			" keys in the arguments."
	case answered && status.Code == http.StatusForbidden && status.ErrorCode == policyGuard:
		return audit.Refused, "A policy guard protects this environment at Permit. Ask an" +
			" administrator of the organization for help."
	case answered && status.Code == http.StatusForbidden && status.ErrorCode == forbidden:
		return audit.Refused, "Permit does not allow this. Some possible reasons are that you" +
			" have no access to it, that a policy guard protects the object, or that the object" +
			" is built into Permit. Check that it is the right one, and then ask an" +
			" administrator of the organization for help."
	case answered && status.Code == http.StatusForbidden:
		return audit.Refused, "You have no access to this at Permit. Ask an administrator of the" +
			" organization for it."
	}
	return audit.Failed, "Something went wrong in this server. Try again, and tell whoever runs" +
		" the server when it goes on."
}

// log writes down why a call failed, when the operator of the server may have to know.
func (c *call) log(ctx context.Context, outcome audit.Outcome, err error) {
	reason := err.Error()
	status, answered := errors.AsType[*permitapi.StatusError](err)
	failed, decided := errors.AsType[*permitapi.PDPError](err)
	switch {
	case outcome == audit.Limited && errors.Is(err, limits.ErrNoRoom):
		// It is this server that has no room, whoever the answer was to come from. A call that was
		// canceled while it waited for room has another outcome.
		reason = limits.ErrNoRoom.Error()
	case answered && (outcome == audit.Failed || outcome == audit.Limited):
		reason = status.Error() // It has the status and nothing else.
	case decided && outcome == audit.Limited:
		// All who use this server share this limit, so its operator has to know.
		reason = failed.Error()
	case outcome == audit.Failed:
		// Nothing is known of such an error, and its text could hold what the call was about.
		reason = fmt.Sprintf("%T", root(err))
	case outcome == audit.Unavailable, outcome == audit.Unknown,
		errors.Is(err, permitapi.ErrCredentialRefused), errors.Is(err, permitapi.ErrSignInFirst):
		// These errors promise to hold no secret and nothing of the account.
	default:
		return
	}
	c.registry.deps.Logger.WarnContext(ctx, "a tool call failed", "reason", reason,
		"trace_id", trace.SpanContextFromContext(ctx).TraceID().String())
}

// root returns the error at the start of err.
func root(err error) error {
	for {
		next := errors.Unwrap(err)
		if next == nil {
			return err
		}
		err = next
	}
}
