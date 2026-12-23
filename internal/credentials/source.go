// Package credentials holds Source, which gives the credential for a call to the Permit API.
package credentials

import (
	"context"

	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// Source gives the credential for a call to the Permit API.
type Source interface {
	// Token returns the credential for a call on behalf of caller. In stdio mode no caller signs
	// in, and caller is nil.
	Token(ctx context.Context, caller *oauth.Caller) (logging.Secret, error)
}
