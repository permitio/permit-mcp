package server

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/modelcontextprotocol/go-sdk/mcp"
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
	protected := auth.Protect(newCallers(cfg).bound(gate(
		cfg.MaxRequestBodyBytes, cfg.Audit, auth.Gateway,
		newScopes(s.Tools, cfg.Audit, auth.Challenge),
		h.transport(s.Server, true), h.transport(s.Server, false))))
	if protected == nil {
		return nil, errors.New("server: Auth.Protect returned no handler")
	}
	mcpEndpoint := allow(ep, protected)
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

// allow passes on the requests for an allowed Host that come from no web page, or from a page of an
// allowed origin. It keeps a web page from reaching the server under a name of its own, and from
// calling it from the browser of a user.
func allow(ep endpoint, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !ep.hosts[strings.ToLower(r.Host)] {
			http.Error(w, "forbidden: this Host is not allowed", http.StatusForbidden)
			return
		}
		origins := r.Header.Values("Origin")
		if len(origins) > 1 || (len(origins) == 1 && !ep.origins[strings.ToLower(origins[0])]) {
			http.Error(w, "forbidden: this Origin is not allowed", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
