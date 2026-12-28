package credentials

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// APIKey is the Source of a server that acts with one Permit API key and has no signed-in
// callers.
type APIKey struct {
	key logging.Secret
}

// NewAPIKey returns the Source that gives key.
func NewAPIKey(key logging.Secret) (*APIKey, error) {
	value := key.Reveal()
	if value == "" {
		return nil, errors.New("credentials: an API key is needed")
	}
	if strings.ContainsFunc(value, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return nil, errors.New("credentials: the API key holds a space or another character" +
			" that no key has")
	}
	return &APIKey{key: key}, nil
}

// Token implements Source. It refuses a signed-in caller, who must not act with the key.
func (a *APIKey) Token(_ context.Context, caller *oauth.Caller) (logging.Secret, error) {
	if caller != nil {
		return logging.Secret{}, fmt.Errorf("%w: the API key is not for signed-in callers",
			ErrRefused)
	}
	return a.key, nil
}

// Refused implements Source. There is no other key.
func (a *APIKey) Refused(*oauth.Caller, logging.Secret) bool {
	return false
}
