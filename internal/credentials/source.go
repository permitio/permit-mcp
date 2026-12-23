// Package credentials gives the credential for a call to the Permit API. Exchange is the Source of
// a server that callers sign in to, and APIKey the one of a server that acts with one key.
package credentials

import (
	"context"

	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// Source gives the credential for a call to the Permit API.
type Source interface {
	// Token returns the credential for a call on behalf of caller. In stdio mode no caller signs
	// in, and caller is nil. An error wraps ErrRefused, ErrUnavailable or the error of ctx.
	Token(ctx context.Context, caller *oauth.Caller) (logging.Secret, error)
}
