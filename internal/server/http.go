package server

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/config"
	"github.com/permitio/permit-mcp/v2/internal/limits"
)

// The paths of the probes, which need no token and accept any Host, as a probe uses the address of
// the pod. They answer with a status and nothing else.
const (
	// LivenessPath answers 200 for as long as the process serves.
	LivenessPath = "/livez"
	// ReadinessPath answers 200, and 503 once the server is shutting down.
	ReadinessPath = "/readyz"
)

// HTTPServer serves an MCP server over stateless HTTP: it keeps no session, so that any replica
// answers any request.
type HTTPServer struct {
	cfg      HTTPConfig
	handler  http.Handler
	draining atomic.Bool
	calls    atomic.Int64 // requests to the endpoint that are being served
}

// NewHTTPServer returns the HTTP server of s, whose MCP endpoint only auth.Protect opens.
func NewHTTPServer(s *Server, cfg HTTPConfig, auth Auth) (*HTTPServer, error) {
	if s == nil {
		return nil, errors.New("server: an MCP server is needed")
	}
	if s.Server == nil || len(s.Tools) == 0 {
		return nil, errors.New("server: the MCP server must be one that New returned")
	}
	if auth.Protect == nil {
		return nil, errors.New("server: Auth.Protect is needed; MCP is not served without it")
	}
	if auth.Challenge == nil {
		return nil, errors.New("server: Auth.Challenge is needed; it answers a missing scope")
	}
	cfg, ep, err := complete(cfg)
	if err != nil {
		return nil, err
	}
	for path, handler := range auth.Metadata {
		if handler == nil || !strings.HasPrefix(path, "/") || path == ep.path ||
			path == LivenessPath || path == ReadinessPath {
			return nil, fmt.Errorf("server: the metadata handler at %q needs a path of its own"+
				" and a handler", path)
		}
	}

	h := &HTTPServer{cfg: cfg}
	// The body is read only after the caller is known and has a request left.
	refused := newRefusals(cfg.Audit)
	protected := auth.Protect(newCallers(cfg, refused).bound(gate(
		cfg.MaxRequestBodyBytes, refused, auth.Gateway,
		newScopes(s.Tools, cfg.Audit, auth.Challenge),
		h.transport(s.Server, true), h.transport(s.Server, false))))
	if protected == nil {
		return nil, errors.New("server: Auth.Protect returned no handler")
	}
	mcpEndpoint := allow(ep, cfg.Logger, protected)
	h.handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h.draining.Load() {
			// A client that kept the connection could send its next request just as the server
			// closes it, and lose it. The SDK keeps the connection of a streamed answer.
			w.Header().Set("Connection", "close")
		}
		switch r.URL.Path {
		case ep.path:
			h.calls.Add(1)
			defer h.calls.Add(-1)
			mcpEndpoint.ServeHTTP(w, r)
		case LivenessPath:
			w.WriteHeader(http.StatusOK)
		case ReadinessPath:
			if h.draining.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
			}
		default:
			if metadata, ok := auth.Metadata[r.URL.Path]; ok {
				metadata.ServeHTTP(w, r)
				return
			}
			http.NotFound(w, r)
		}
	})
	return h, nil
}

// Handler returns the handler of the MCP endpoint, the probes and the metadata. The timeouts of
// the configuration are those of the server that Serve starts, not of the handler.
func (h *HTTPServer) Handler() http.Handler {
	return h.handler
}

// transport returns a handler of the SDK that serves s, and answers with JSON or with a stream.
func (h *HTTPServer) transport(s *mcp.Server, jsonResponse bool) http.Handler {
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s },
		&mcp.StreamableHTTPOptions{
			Stateless:           true,
			JSONResponse:        jsonResponse,
			Logger:              warnings(h.cfg.Logger),
			MaxRequestBodyBytes: h.cfg.MaxRequestBodyBytes,
			// The SDK would refuse a public Host on a loopback address, which is what a proxy
			// beside the server sends. The allow-list of the endpoint, which holds on every
			// address, takes its place.
			DisableLocalhostProtection: true,
			// A client of 2026-07-28 cancels a call by closing its response, so such a call
			// ends with its request. Calls of 2025-11-25 go on.
			PropagateRequestCancellation: true,
		})
}

// maxHostBytes is how much of a refused Host is logged, as anybody can send one.
const maxHostBytes = 100

// allow passes on the requests for an allowed Host that come from no web page: it keeps a page from
// reaching the server under a name of its own, and from calling it from the browser of a user. It
// logs what it refuses once a minute, as a wrong setting makes it refuse every request, and the
// probes do not show that.
func allow(ep endpoint, logger *slog.Logger, next http.Handler) http.Handler {
	reported := limits.New(onceAMinute)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ep.hosts[strings.ToLower(r.Host)] {
			if reported.Take("Host") == 0 {
				logger.WarnContext(r.Context(), "refused a request", "reason",
					"the Host header is neither that of "+config.MCPURL+" nor one of "+
						config.AllowedHosts,
					"host", r.Host[:min(len(r.Host), maxHostBytes)])
			}
			http.Error(w, "forbidden: this Host is not allowed", http.StatusForbidden)
			return
		}
		// A browser adds Origin to what a page sends. The endpoint has no CORS headers, so a page
		// of another origin could not read its answers.
		if len(r.Header.Values("Origin")) > 0 {
			if reported.Take("Origin") == 0 {
				logger.WarnContext(r.Context(), "refused a request", "reason",
					"it has an Origin header, so it comes from a web page")
			}
			http.Error(w, "forbidden: this server does not serve web pages", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
