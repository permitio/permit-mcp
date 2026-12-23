// Package oauth holds Caller, the signed-in caller of a request, the scopes that a caller can be
// granted, and a parser that reads a token without verifying it.
package oauth

import (
	"slices"
	"time"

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

// HasScope reports whether the token of the caller grants scope. A nil Caller has no scope.
func (c *Caller) HasScope(scope string) bool {
	return c != nil && slices.Contains(c.Scopes, scope)
}
