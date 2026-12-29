package oauth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/permitio/permit-mcp/v2/internal/limits"
	"github.com/permitio/permit-mcp/v2/internal/logging"
)

// errUnavailable is what a client is told when the token cannot be checked.
var errUnavailable = errors.New("the access token cannot be checked now, try again later")

// errTwoHeaders is why a request with more than one Authorization header is refused.
var errTwoHeaders = errors.New("oauth: the request has more than one Authorization header")

// refusalsLogged is how many of the tokens that are refused for one reason get into the log.
var refusalsLogged = limits.Limit{PerMinute: 60, Burst: 60}

// ResourceServer is an OAuth 2.1 resource server: it lets a request through only with an access
// token that a configured issuer signed for it.
type ResourceServer struct {
	resource     string
	issuers      map[string]*issuer
	logger       *slog.Logger
	refusals     *limits.Limiter
	metadataPath string
	metadata     *oauthex.ProtectedResourceMetadata
	challenge    *auth.RequireBearerTokenOptions
}

// New returns the resource server that config describes. It fetches the keys of the issuers with
// httpClient, when a token first needs them.
func New(config Config, httpClient *http.Client, logger *slog.Logger) (*ResourceServer, error) {
	if httpClient == nil || logger == nil {
		return nil, errors.New("oauth: an HTTP client and a logger are needed")
	}
	if err := config.validate(); err != nil {
		return nil, err
	}
	s := &ResourceServer{
		resource: config.Resource,
		issuers:  map[string]*issuer{},
		logger:   logger,
		refusals: limits.New(refusalsLogged),
		metadata: &oauthex.ProtectedResourceMetadata{
			Resource: config.Resource,
			// The MCP specification wants the smallest useful set here. A tool that needs more says
			// so when it is called.
			ScopesSupported:        []string{ScopeRead},
			BearerMethodsSupported: []string{"header"},
		},
	}
	for _, i := range config.Issuers {
		s.issuers[i.URL] = &issuer{
			url:            i.URL,
			keys:           newKeySet(i.JWKSURL, httpClient, logger.With("issuer", i.URL)),
			algorithms:     slices.Clone(i.Algorithms),
			permitAudience: i.PermitAudience,
		}
		s.metadata.AuthorizationServers = append(s.metadata.AuthorizationServers, i.URL)
	}

	resource, _ := url.Parse(config.Resource) // It parsed in validate.
	// RFC 9728 puts the well-known part between the host and the path.
	s.metadataPath = "/.well-known/oauth-protected-resource"
	if path := resource.EscapedPath(); path != "/" {
		s.metadataPath += path
	}
	s.challenge = &auth.RequireBearerTokenOptions{
		ResourceMetadataURL: resource.Scheme + "://" + resource.Host + s.metadataPath,
		Scopes:              []string{ScopeRead},
	}
	return s, nil
}

// MetadataPath is the path at which clients look for the metadata of the server.
func (s *ResourceServer) MetadataPath() string {
	return s.metadataPath
}

// MetadataHandler serves the metadata that tells clients where to sign in (RFC 9728). It is
// public, so it goes outside Protect.
func (s *ResourceServer) MetadataHandler() http.Handler {
	return auth.ProtectedResourceMetadataHandler(s.metadata)
}

// Protect lets a request through to next only with an access token for this server that grants
// ScopeRead. A tool gets the caller with CallerFrom. The other requests are answered with:
//
//   - 400 when there is more than one Authorization header;
//   - 401 without a valid token, which makes the client sign in;
//   - 403 when the token does not grant the scope;
//   - 503 when the token cannot be checked, because the keys of its issuer cannot be fetched.
func (s *ResourceServer) Protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.Header.Values("Authorization")) > 1 {
			// The SDK reads the first one. A proxy may have checked another one.
			s.logRefusal(r.Context(), errTwoHeaders)
			w.Header().Set("WWW-Authenticate", `Bearer error="invalid_request"`) // RFC 6750
			http.Error(w, "more than one Authorization header", http.StatusBadRequest)
			return
		}
		answer := &refusal{ResponseWriter: w}
		verify := func(
			ctx context.Context, token string, _ *http.Request,
		) (*auth.TokenInfo, error) {
			caller, err := s.verify(ctx, logging.NewSecret(token))
			if err == nil {
				if !caller.HasScope(ScopeRead) {
					s.logRefusal(ctx, ErrInsufficientScope) // The SDK answers 403.
				}
				return caller.tokenInfo(), nil
			}
			answer.unavailable = errors.Is(err, errKeysUnavailable)
			// The SDK sends the text of the error to the client, so the reason stays in the log. A
			// client that hung up while it waited for the keys says nothing about them.
			if !answer.unavailable || ctx.Err() == nil {
				s.logRefusal(ctx, err)
			}
			if answer.unavailable {
				return nil, errUnavailable
			}
			return nil, auth.ErrInvalidToken
		}
		accepted := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			// The SDK hands the headers to the tools, which must get the token as a Secret only.
			r = r.Clone(r.Context())
			r.Header.Del("Authorization")
			next.ServeHTTP(w, r)
		})
		auth.RequireBearerToken(verify, s.challenge)(accepted).ServeHTTP(answer, r)
	})
}

// logRefusal writes down why a token is refused. Anyone can send as many bad ones as they like, so
// there is a limit for each reason. There are few of those, and their texts are fixed.
func (s *ResourceServer) logRefusal(ctx context.Context, reason error) {
	if s.refusals.Take(reason.Error()) == 0 {
		s.logger.InfoContext(ctx, "refused an access token", "reason", reason.Error())
	}
}

// refusal writes the answer to a request that is not let through. The SDK answers 500 when a token
// could not be checked. That is a 503: the client is to try again, not to sign in again.
type refusal struct {
	http.ResponseWriter

	unavailable bool
}

// WriteHeader implements http.ResponseWriter.
func (w *refusal) WriteHeader(status int) {
	if w.unavailable {
		status = http.StatusServiceUnavailable
		w.Header().Set("Retry-After", strconv.Itoa(int(refreshEvery.Seconds())))
	}
	w.ResponseWriter.WriteHeader(status)
}
