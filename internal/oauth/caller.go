// Package oauth makes the server an OAuth 2.1 resource server. ResourceServer verifies the access
// token of a request, and Caller is the signed-in caller that the token stands for.
package oauth

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"

	"github.com/permitio/permit-mcp/v2/internal/logging"
)

// The scopes that a token can grant.
const (
	ScopeRead        = "permit:read"
	ScopeDataWrite   = "permit:data:write"
	ScopePolicyWrite = "permit:policy:write"
	ScopeDelete      = "permit:delete"
	ScopeAdmin       = "permit:admin"
)

// callerKey is where the TokenInfo of a request holds its Caller.
const callerKey = "permit.caller"

var (
	// ErrNoCaller means that nobody signed in for the request.
	ErrNoCaller = errors.New("the request has no signed-in caller")
	// ErrInsufficientScope means that the token of the caller does not grant a scope.
	ErrInsufficientScope = errors.New("insufficient scope")
)

// Caller is who a request comes from, as its access token says.
type Caller struct {
	// Issuer is the identity provider that signed the token.
	Issuer string
	// Subject is the user that the token was issued for, as the issuer names them.
	Subject string
	// ClientID is the application that the token was issued to.
	ClientID string
	// Scopes are the scopes that the token grants.
	Scopes []string
	// ExpiresAt is when the token stops being valid.
	ExpiresAt time.Time
	// Token is the access token itself.
	Token logging.Secret
}

// Key is what the caller is counted by, whatever token it has. A subject is unique at its issuer
// only. The key of a nil Caller is empty.
func (c *Caller) Key() string {
	if c == nil {
		return ""
	}
	return c.Issuer + "\n" + c.Subject
}

// HasScope reports whether the token of the caller grants scope. A nil Caller has no scope.
func (c *Caller) HasScope(scope string) bool {
	return c != nil && slices.Contains(c.Scopes, scope)
}

// RequireScope returns an error unless the token of the caller grants scope. The error says what to
// do about it, so a tool returns it as it is. A nil Caller has no scope.
func (c *Caller) RequireScope(scope string) error {
	if c.HasScope(scope) {
		return nil
	}
	return insufficientScope(scope)
}

// insufficientScope returns the error for a token that does not grant scope.
func insufficientScope(scope string) error {
	return fmt.Errorf("%w: this needs %s, which the access token does not grant;"+
		" sign in again and allow it", ErrInsufficientScope, scope)
}

// CallerFrom returns the caller that Protect put into info, which the SDK hands to a tool in the
// extra data of the request. It returns ErrNoCaller, and never an anonymous caller, when there is
// none.
//
// Do not pass what auth.TokenInfoFromContext finds in the context of a tool. That is the token
// that opened the session, which can grant more than the token of this request.
func CallerFrom(info *auth.TokenInfo) (*Caller, error) {
	if info == nil {
		return nil, ErrNoCaller
	}
	caller, ok := info.Extra[callerKey].(*Caller)
	if !ok || caller == nil {
		return nil, ErrNoCaller
	}
	return caller, nil
}

// tokenInfo returns what the SDK passes along with a request of the caller.
func (c *Caller) tokenInfo() *auth.TokenInfo {
	return &auth.TokenInfo{
		Scopes:     c.Scopes,
		Expiration: c.ExpiresAt,
		// The SDK refuses a session to every other UserID. A subject is unique at its issuer only,
		// and a URL holds no line break, so no two users share this text.
		UserID: c.Issuer + "\n" + c.Subject,
		Extra:  map[string]any{callerKey: c},
	}
}
