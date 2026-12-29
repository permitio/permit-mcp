package oauth

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/permitio/permit-mcp/v2/internal/logging"
)

// clockSkew is how far the clock of an issuer may be ahead of the one of the server, for a token
// that starts now. The token of a caller gets no time after its end, but that of a gateway does.
const clockSkew = 30 * time.Second

// The reasons to refuse a token. They go to the log, so their texts are fixed and hold nothing of
// the token.
var (
	errIssuer         = errors.New("oauth: the issuer of the token is not configured")
	errAlgorithm      = errors.New("oauth: the issuer may not sign with the token's algorithm")
	errCriticalHeader = errors.New("oauth: the token has a critical header, and none is supported")
	errNotAccessToken = errors.New("oauth: the token is of another type than an access token")
	errBoundToken     = errors.New("oauth: the token is bound to a key, which is not supported")
	errAudience       = errors.New("oauth: the token is not for this server")
	errPermitAudience = errors.New("oauth: the token is for the Permit API too")
	errSubject        = errors.New("oauth: the token names no subject")
	errClient         = errors.New("oauth: the token names no client")
	errNoExpiry       = errors.New("oauth: the token never expires")
)

// issuer verifies the tokens of one identity provider.
type issuer struct {
	url            string
	keys           *keySet
	algorithms     []string
	permitAudience string
	clients        []string // nil for every app
}

// unlistedError says that a good token was issued to an app that is not on the list. Its text is
// fixed, and the log names the app beside it.
type unlistedError struct{ client string }

// Error implements error.
func (*unlistedError) Error() string { return "oauth: the app of the token is not on the list" }

// verify returns the caller that token stands for. Every check of a token is made here, or in
// callerOf. The error is one of a few with a fixed text.
func (s *ResourceServer) verify(ctx context.Context, token logging.Secret) (*Caller, error) {
	// The issuer that the token names only picks the configured one that must have signed it.
	_, unverified, err := ParseUnverified(token)
	if err != nil {
		return nil, err
	}
	url, _ := unverified["iss"].(string)
	from, ok := s.issuers[url]
	if !ok {
		return nil, errIssuer
	}

	claims := jwt.MapClaims{}
	// Without the strict decoding, a token has 16 texts with the same signature.
	parser := jwt.NewParser(jwt.WithLeeway(clockSkew), jwt.WithStrictDecoding())
	parsed, err := parser.ParseWithClaims(token.Reveal(), claims, func(t *jwt.Token) (any, error) {
		algorithm := t.Method.Alg()
		if !slices.Contains(from.algorithms, algorithm) {
			return nil, errAlgorithm
		}
		id, _ := t.Header["kid"].(string)
		return from.keys.find(ctx, id, algorithm)
	})
	if err != nil {
		return nil, fixedError(err)
	}
	caller, err := s.callerOf(parsed.Header, claims, from)
	if err != nil {
		return nil, err
	}
	if from.clients != nil && !slices.Contains(from.clients, caller.ClientID) {
		return nil, &unlistedError{caller.ClientID}
	}
	caller.Token = token
	return caller, nil
}

// fixedError returns the known error that err wraps. The text of err itself can hold a part of the
// token.
func fixedError(err error) error {
	for _, known := range []error{
		errKeysUnavailable, errUnknownKey, errAlgorithm,
		jwt.ErrTokenSignatureInvalid, jwt.ErrTokenExpired, jwt.ErrTokenNotValidYet,
	} {
		if errors.Is(err, known) {
			return known
		}
	}
	return errMalformedToken
}

// callerOf reads the caller from the header and the claims of a token whose signature, exp and nbf
// are verified. It refuses a token without exp, and one that is no access token for this server.
func (s *ResourceServer) callerOf(
	header map[string]any, claims jwt.MapClaims, from *issuer,
) (*Caller, error) {
	if _, ok := header["crit"]; ok {
		return nil, errCriticalHeader
	}
	if !isAccessToken(header, claims) {
		return nil, errNotAccessToken
	}
	if _, ok := claims["cnf"]; ok {
		return nil, errBoundToken
	}

	// oauthex.MatchesResource of the SDK is not used, because it ignores a trailing slash.
	audience, err := claims.GetAudience()
	if err != nil || !slices.Contains(audience, s.resource) {
		return nil, errAudience
	}
	if slices.Contains(audience, from.permitAudience) {
		return nil, errPermitAudience
	}

	subject, _ := claims["sub"].(string)
	if subject == "" {
		return nil, errSubject
	}
	// An azp that is there decides, also when it names no app. Two claims that disagree are not for
	// the server to choose from.
	client, _ := claims["azp"].(string)
	if claims["azp"] == nil {
		client, _ = claims["client_id"].(string) // The name of RFC 9068.
	}
	if client == "" {
		return nil, errClient
	}
	expiry, err := expiryOf(claims)
	if err != nil {
		return nil, err
	}
	// The parser allows for the skew here too. No issuer exchanges a token that has ended, so a
	// tool could only tell the user to sign in again. Refused here, the client gets a new token
	// itself.
	if !expiry.After(time.Now()) {
		return nil, jwt.ErrTokenExpired
	}
	scope, _ := claims["scope"].(string)
	// Only a space separates scopes (RFC 6749), so strings.Fields would find too many.
	scopes := strings.FieldsFunc(scope, func(r rune) bool { return r == ' ' })
	return &Caller{
		Issuer:    from.url,
		Subject:   subject,
		ClientID:  client,
		Scopes:    scopes,
		ExpiresAt: expiry,
	}, nil
}

// expiryOf returns when a token expires whose exp and nbf the library verified. It refuses what
// the library lets through: a token that never expires, and one that starts only after its end.
func expiryOf(claims jwt.MapClaims) (time.Time, error) {
	expiry, err := claims.GetExpirationTime()
	if err != nil || expiry == nil {
		return time.Time{}, errNoExpiry
	}
	// The library takes a start that is too large for a time.Time for one that is long past.
	if start, ok := claims["nbf"].(float64); ok && start > float64(expiry.Unix()) {
		return time.Time{}, jwt.ErrTokenNotValidYet
	}
	return expiry.Time, nil
}

// isAccessToken tells an access token from the other tokens that an issuer signs with the same
// keys, such as an ID token. Its header says JWT or, by RFC 9068, at+jwt. Keycloak writes the same
// header on all of its tokens, and tells them apart by a claim.
func isAccessToken(header map[string]any, claims jwt.MapClaims) bool {
	mediaType, _ := header["typ"].(string)
	switch strings.TrimPrefix(strings.ToLower(mediaType), "application/") {
	case "jwt", "at+jwt":
	default:
		return false
	}
	kind, ok := claims["typ"]
	return !ok || kind == "Bearer"
}
