package oauth

import (
	"errors"
	"fmt"

	"github.com/golang-jwt/jwt/v5"

	"github.com/permitio/permit-mcp/v2/internal/logging"
)

// maxTokenBytes is the size of the longest token that is read. It bounds the work that a caller
// who is not yet known can ask for.
const maxTokenBytes = 16 << 10

var errMalformedToken = errors.New("oauth: malformed token")

// ParseUnverified returns the header and the claims of a compact JWT. It verifies nothing, neither
// the signature nor any claim, so nothing that it returns proves who the caller is: never authorize
// a request on it. An error holds no text of the token.
func ParseUnverified(token logging.Secret) (map[string]any, jwt.MapClaims, error) {
	raw := token.Reveal()
	if len(raw) > maxTokenBytes {
		return nil, nil, fmt.Errorf("%w: longer than %d bytes", errMalformedToken, maxTokenBytes)
	}
	claims := jwt.MapClaims{}
	parsed, _, err := jwt.NewParser().ParseUnverified(raw, claims)
	if err != nil {
		// The message of the library can hold text of the token, so it is not passed on.
		return nil, nil, errMalformedToken
	}
	// The library leaves the claims empty for the JSON null.
	if len(claims) == 0 {
		return nil, nil, fmt.Errorf("%w: no claims", errMalformedToken)
	}
	return parsed.Header, claims, nil
}
