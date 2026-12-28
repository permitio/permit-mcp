package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/config"
	"github.com/permitio/permit-mcp/v2/internal/limits"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// The defaults of HTTPConfig.
const (
	defaultMaxRequestBodyBytes     = 64 << 10
	defaultCallerRequestsPerMinute = 600
	defaultCallerRequestsBurst     = 200
	defaultCallerRequestsAtOnce    = 20
	defaultReadHeaderTimeout       = 10 * time.Second
	defaultReadTimeout             = 30 * time.Second
	defaultWriteTimeout            = 2 * time.Minute
	defaultIdleTimeout             = 620 * time.Second
	defaultShutdownDelay           = 5 * time.Second
)

// HTTPConfig configures the HTTP transport. A limit or a timeout that is zero takes its default.
type HTTPConfig struct {
	// PublicURL is the URL that clients connect to. Its path is the MCP endpoint, and requests
	// for its host are accepted.
	PublicURL string
	// AllowedHosts are further values of the Host header that the MCP endpoint accepts, such as
	// "mcp.example:8080". A value matches as a whole: list a port when clients send it.
	AllowedHosts []string
	// MaxRequestBodyBytes is the largest body that a request may have. The default is 64 KiB. A
	// body that is decoded can take more than 50 times its size in memory.
	MaxRequestBodyBytes int64
	// CallerRequests is how many requests one caller may send, whatever they ask for: 600 a minute
	// and 200 at once by default. What is over it is refused before its body is read.
	CallerRequests limits.Limit
	// CallerRequestsAtOnce is how many requests of one caller are served at the same time: 20 by
	// default. Each keeps its body, and what was decoded from it, in memory until it is answered.
	CallerRequestsAtOnce int
	// ReadHeaderTimeout is how long a client has to send the header of a request: 10s by default.
	ReadHeaderTimeout time.Duration
	// ReadTimeout is how long a client has to send a whole request: 30s by default.
	ReadTimeout time.Duration
	// WriteTimeout is how long the server has to answer a request, from the end of its header to
	// the last byte of the response: 2m by default. A write does not extend it, so it bounds a
	// streamed response as a whole, progress and keep-alive comments included, and is the longest
	// that a call may take and still be answered. After it nothing more reaches the client, and
	// the connection closes at the next write; the timeout does not cancel the call itself.
	WriteTimeout time.Duration
	// IdleTimeout is how long a connection may wait for its next request: 620s by default. That has
	// to be longer than the proxy in front of the server keeps it, as a request that meets the end
	// of its connection is lost. Google's load balancer keeps it for 600s, which is no setting.
	IdleTimeout time.Duration
	// ShutdownDelay is how long the server goes on accepting requests after its readiness failed,
	// so that load balancers stop sending them: 5s by default.
	ShutdownDelay time.Duration
	// DrainTimeout is how long the calls in flight have to end once the listener is closed. The
	// default is WriteTimeout, so that no call that would be answered is cut off.
	DrainTimeout time.Duration
	// Logger receives the logs of the transport. They go to stderr when it is nil.
	Logger *slog.Logger
	// Audit writes the records of the calls that are refused before they get to the tools. It is
	// the one of the tools. When it is nil the records go to Logger.
	Audit *audit.Log
}

// Auth is how the MCP endpoint knows its caller.
type Auth struct {
	// Protect guards the MCP endpoint: it passes on only the requests of a caller that it has
	// authenticated, and answers the others itself. It must be set.
	Protect func(http.Handler) http.Handler
	// Challenge answers a call whose caller did not grant scope, and says to the client how to get
	// it. It must be set.
	Challenge func(w http.ResponseWriter, caller *oauth.Caller, scope string)
	// Metadata are the handlers that answer without authentication, by their path, such as the
	// metadata of the protected resource.
	Metadata map[string]http.Handler
	// Gateway checks what a request has of oauth.GatewayHeader, for the audit record alone. When it
	// is nil nothing is checked or recorded.
	Gateway func(ctx context.Context, values []string) oauth.Gateway
}

// endpoint is what a valid HTTPConfig says about the MCP endpoint.
type endpoint struct {
	path  string // the same whether it is escaped or not
	hosts map[string]bool
}

// complete returns cfg with its defaults, and the endpoint that it describes. An error about
// PublicURL or AllowedHosts names the variable that it comes from. None says a value of cfg, as a
// URL may hold a password.
func complete(cfg HTTPConfig) (HTTPConfig, endpoint, error) {
	ep := endpoint{hosts: map[string]bool{}}
	public, err := url.Parse(cfg.PublicURL)
	if err != nil || (public.Scheme != "http" && public.Scheme != "https") || !named(public) ||
		public.User != nil || public.RawQuery != "" || public.ForceQuery || public.Fragment != "" {
		return cfg, ep, errors.New(config.MCPURL + " must be an http or https URL with one host," +
			" a valid port if it names one, and no user, query or fragment")
	}
	if public.EscapedPath() != public.Path {
		return cfg, ep, errors.New(config.MCPURL + " must have a path without characters that a" +
			" URL escapes")
	}
	ep.path = cmp.Or(public.Path, "/")
	if ep.path == LivenessPath || ep.path == ReadinessPath {
		return cfg, ep, errors.New(config.MCPURL + " must not have the path of a probe, " + ep.path)
	}
	// A client may send the default port of the scheme or leave it out.
	bare := withoutDefaultPort(public)
	ep.hosts[strings.ToLower(public.Host)] = true
	ep.hosts[strings.ToLower(bare)] = true
	if public.Port() == "" {
		ep.hosts[strings.ToLower(bare+":"+defaultPorts[public.Scheme])] = true
	}
	for i, host := range cfg.AllowedHosts {
		if u, err := url.Parse("//" + host); err != nil || u.Host != host || !named(u) {
			return cfg, ep, fmt.Errorf("%s: entry %d is not a host or host:port",
				config.AllowedHosts, i+1)
		}
		ep.hosts[strings.ToLower(host)] = true
	}

	if min(cfg.MaxRequestBodyBytes, int64(cfg.CallerRequests.PerMinute),
		int64(cfg.CallerRequests.Burst), int64(cfg.CallerRequestsAtOnce),
		int64(cfg.ReadHeaderTimeout), int64(cfg.ReadTimeout), int64(cfg.WriteTimeout),
		int64(cfg.IdleTimeout), int64(cfg.ShutdownDelay), int64(cfg.DrainTimeout)) < 0 {
		return cfg, ep, errors.New("server: a limit or a timeout of HTTPConfig is below zero")
	}
	cfg.MaxRequestBodyBytes = cmp.Or(cfg.MaxRequestBodyBytes, defaultMaxRequestBodyBytes)
	cfg.CallerRequests = limits.Limit{
		PerMinute: cmp.Or(cfg.CallerRequests.PerMinute, defaultCallerRequestsPerMinute),
		Burst:     cmp.Or(cfg.CallerRequests.Burst, defaultCallerRequestsBurst),
	}
	cfg.CallerRequestsAtOnce = cmp.Or(cfg.CallerRequestsAtOnce, defaultCallerRequestsAtOnce)
	cfg.ReadHeaderTimeout = cmp.Or(cfg.ReadHeaderTimeout, defaultReadHeaderTimeout)
	cfg.ReadTimeout = cmp.Or(cfg.ReadTimeout, defaultReadTimeout)
	cfg.WriteTimeout = cmp.Or(cfg.WriteTimeout, defaultWriteTimeout)
	cfg.IdleTimeout = cmp.Or(cfg.IdleTimeout, defaultIdleTimeout)
	cfg.ShutdownDelay = cmp.Or(cfg.ShutdownDelay, defaultShutdownDelay)
	cfg.DrainTimeout = cmp.Or(cfg.DrainTimeout, cfg.WriteTimeout)
	cfg.Logger = logging.OrStderr(cfg.Logger)
	if cfg.Audit == nil {
		cfg.Audit = audit.New(cfg.Logger, nil)
	}
	return cfg, ep, nil
}

// defaultPorts are the ports that a URL of a scheme need not name.
var defaultPorts = map[string]string{"http": "80", "https": "443"}

// named reports whether u names one host, as a request can: not a pattern, and with a port that
// is one if it has any.
func named(u *url.URL) bool {
	if u.Hostname() == "" || strings.Contains(u.Host, "*") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	port, err := strconv.ParseUint(cmp.Or(u.Port(), "1"), 10, 16)
	return err == nil && port > 0
}

// withoutDefaultPort returns the host of u, and its port unless that is the default one of the
// scheme, which clients leave out of Host.
func withoutDefaultPort(u *url.URL) string {
	if port := u.Port(); port == defaultPorts[u.Scheme] {
		return strings.TrimSuffix(u.Host, ":"+port)
	}
	return u.Host
}
