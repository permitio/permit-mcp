package oauth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/permitio/permit-mcp/v2/internal/logging"
)

// GatewayHeader is where the Permit MCP Gateway sends its own token, as a bearer token. The token
// of the person stays in Authorization.
const GatewayHeader = "X-Gateway-Auth"

const (
	// gatewayIssuer is the iss claim of the tokens of every gateway.
	gatewayIssuer = "agent-security-gateway"
	// gatewayTimeout is how long a fetch of the keys may take. It is short, as the request that
	// fetches them goes on without them.
	gatewayTimeout = 2 * time.Second
)

// More reasons to refuse a token. Those of an access token serve too, where they fit.
var (
	errGatewayHeader = errors.New("oauth: the header of the gateway holds no single bearer token")
	errGatewayType   = errors.New("oauth: the token of the gateway is for something else")
	errGatewayClaims = errors.New("oauth: the token of the gateway names no person, host or id")
)

// GatewayState says what became of the token of a gateway.
type GatewayState string

// The states of the token of a gateway. The empty one is that of a request without a token.
const (
	// GatewayValid is a token that the gateway signed for this server.
	GatewayValid GatewayState = "valid"
	// GatewayInvalid is a token that is not to be believed.
	GatewayInvalid GatewayState = "invalid"
	// GatewayUnchecked is a token that could not be checked, as the keys were not to be had.
	GatewayUnchecked GatewayState = "unchecked"
)

// Gateway is what is known about the gateway that a request came through. It is for the audit
// record alone and grants nothing: it goes from the check to the record by hand, and never into a
// context or a Caller, where something that decides about a call could find it.
type Gateway struct {
	State GatewayState
	// Host, Person and TokenID are what a valid token says: the host of the gateway, the person who
	// signed in there and the id of the token. They are empty in every other state.
	Host, Person, TokenID string
}

// GatewayVerifier checks the tokens of a gateway.
type GatewayVerifier struct {
	audience string
	keys     *keySet
	logger   *slog.Logger
}

// NewGatewayVerifier returns a verifier of the tokens that a gateway signs for resource, the URL of
// the MCP endpoint, with a key that it publishes at jwksURL.
func NewGatewayVerifier(
	jwksURL, resource string, httpClient *http.Client, logger *slog.Logger,
) (*GatewayVerifier, error) {
	if httpClient == nil || logger == nil {
		return nil, errors.New("oauth: an HTTP client and a logger are needed")
	}
	if !isPlainURL(jwksURL) {
		return nil, errors.New("oauth: GatewayJWKSURL " + wantPlainURL)
	}
	if !isPlainURL(resource) {
		return nil, errors.New("oauth: Resource " + wantPlainURL)
	}
	keys := newKeySet(jwksURL, httpClient, logger.With("issuer", gatewayIssuer))
	keys.algorithms, keys.timeout = gatewayAlgorithms, gatewayTimeout
	return &GatewayVerifier{
		audience: gatewayAudience(resource), keys: keys, logger: logger,
	}, nil
}

// gatewayAudience returns the audience that a gateway makes from resource, which is a plain URL:
// the host is in lower case, and neither the default port nor slashes at the end are there.
func gatewayAudience(resource string) string {
	u, _ := url.Parse(resource) // It parsed in isPlainURL.
	host, port := strings.ToLower(u.Host), u.Port()
	if port == "" || (u.Scheme == "https" && port == "443") ||
		(u.Scheme == "http" && port == "80") {
		host = strings.TrimSuffix(host, ":"+port)
	}
	return u.Scheme + "://" + host + strings.TrimRight(u.EscapedPath(), "/")
}

// Verify checks values, which are all that a request has of GatewayHeader. Call it only once the
// token of the person was accepted, as it can fetch keys. It takes no longer than gatewayTimeout
// for that, and a token that comes in the meantime is not checked when it needs those keys.
func (v *GatewayVerifier) Verify(ctx context.Context, values []string) Gateway {
	if len(values) == 0 {
		return Gateway{}
	}
	gateway, err := v.verify(ctx, values)
	switch {
	case errors.Is(err, errKeysUnavailable):
		return Gateway{State: GatewayUnchecked} // The key set logs why a fetch failed.
	case err != nil:
		v.logger.InfoContext(ctx, "refused the token of a gateway", "reason", err.Error())
		return Gateway{State: GatewayInvalid}
	}
	return *gateway
}

// verify returns what the one token in values says. The error is one of a few with a fixed text.
func (v *GatewayVerifier) verify(ctx context.Context, values []string) (*Gateway, error) {
	scheme, raw, _ := strings.Cut(values[0], " ")
	raw = strings.TrimLeft(raw, " ")
	if len(values) > 1 || !strings.EqualFold(scheme, "Bearer") || raw == "" {
		return nil, errGatewayHeader
	}
	// No keys are fetched for a token that does not even claim to be of a gateway.
	_, unverified, err := ParseUnverified(logging.NewSecret(raw))
	if err != nil {
		return nil, err
	}
	if unverified["iss"] != gatewayIssuer {
		return nil, errIssuer
	}

	claims := jwt.MapClaims{}
	parser := jwt.NewParser(jwt.WithLeeway(clockSkew))
	parsed, err := parser.ParseWithClaims(raw, claims, func(t *jwt.Token) (any, error) {
		algorithm := t.Method.Alg()
		if _, ok := gatewayAlgorithms[algorithm]; !ok {
			return nil, errAlgorithm
		}
		id, _ := t.Header["kid"].(string)
		// Nobody waits for the fetch of another request. The caller of many calls would reach the
		// limit of those at once, and be refused for the sake of a record.
		if v.keys.cached(id, algorithm, keysUsableFor) == nil && len(v.keys.refreshing) > 0 {
			return nil, errKeysUnavailable
		}
		return v.keys.find(ctx, id, algorithm)
	})
	if err != nil {
		return nil, fixedError(err)
	}
	return v.gatewayOf(parsed.Header, claims)
}

// gatewayOf reads the gateway from the header and the claims of a token whose signature, issuer,
// exp and nbf are verified. It never asks whether jti was seen before, as a gateway sends one token
// with many requests.
func (v *GatewayVerifier) gatewayOf(
	header map[string]any, claims jwt.MapClaims,
) (*Gateway, error) {
	if _, ok := header["crit"]; ok {
		return nil, errCriticalHeader
	}
	if _, err := expiryOf(claims); err != nil {
		return nil, err
	}
	// The gateway signs other tokens with the same key, and marks them with this claim.
	if _, ok := claims["type"]; ok {
		return nil, errGatewayType
	}
	audience, err := claims.GetAudience()
	if err != nil || !slices.Contains(audience, v.audience) {
		return nil, errAudience
	}
	gateway := &Gateway{State: GatewayValid}
	gateway.Host, _ = claims["tenant"].(string)
	gateway.Person, _ = claims["sub"].(string)
	gateway.TokenID, _ = claims["jti"].(string)
	if gateway.Host == "" || gateway.Person == "" || gateway.TokenID == "" {
		return nil, errGatewayClaims
	}
	return gateway, nil
}
