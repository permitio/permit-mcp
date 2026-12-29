// Package config reads the settings of the server from environment variables. An error about them
// names the variable and never says its value, which can be a secret.
package config

import (
	"cmp"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/permitio/permit-mcp/v2/internal/credentials"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// The environment variables of the server.
const (
	APIURL         = "PERMIT_API_URL"
	PDPURL         = "PERMIT_PDP_URL"
	APIKey         = "PERMIT_API_KEY" //nolint:gosec // the name of a variable, not a key
	APIAudience    = "PERMIT_API_AUDIENCE"
	MCPURL         = "PERMIT_MCP_URL"
	Listen         = "PERMIT_MCP_LISTEN"
	AllowedHosts   = "PERMIT_MCP_ALLOWED_HOSTS"
	Issuer         = "PERMIT_MCP_ISSUER"
	JWKSURL        = "PERMIT_MCP_JWKS_URL"
	Algorithms     = "PERMIT_MCP_ALGORITHMS"
	TokenURL       = "PERMIT_MCP_TOKEN_URL" //nolint:gosec // the name of a variable, not a token
	ClientID       = "PERMIT_MCP_CLIENT_ID"
	ClientSecret   = "PERMIT_MCP_CLIENT_SECRET" //nolint:gosec // the name of a variable
	AllowPlainHTTP = "PERMIT_MCP_ALLOW_PLAIN_HTTP"
)

const (
	defaultAPIURL = "https://api.permit.io"
	defaultPDPURL = "https://cloudpdp.api.permit.io"
	defaultListen = "127.0.0.1:8080"
)

// StdioSettings are the settings of a server that one local client starts.
type StdioSettings struct {
	// APIURL is the base URL of the Permit API.
	APIURL string
	// PDPURL is the base URL of the policy decision point (PDP).
	PDPURL string
	// APIKey is the Permit API key that the server acts with.
	APIKey logging.Secret
}

// HTTPSettings are the settings of a server that callers sign in to.
type HTTPSettings struct {
	// APIURL is the base URL of the Permit API.
	APIURL string
	// PDPURL is the base URL of the policy decision point (PDP).
	PDPURL string
	// MCPURL is the URL of the MCP endpoint, as clients use it.
	MCPURL string
	// Listen is the address that the server listens on.
	Listen string
	// AllowedHosts are the hosts that requests may name besides the one of MCPURL.
	AllowedHosts []string
	// OAuth says which access tokens the server accepts.
	OAuth oauth.Config
	// Exchange says how an accepted token is exchanged for one for the Permit API.
	Exchange credentials.ExchangeConfig
}

// Stdio reads the settings of the stdio mode with getenv.
func Stdio(getenv func(string) string) (StdioSettings, error) {
	e := newEnv(getenv)
	settings := StdioSettings{
		APIURL: e.url(APIURL, defaultAPIURL),
		PDPURL: e.pdpURL(),
		APIKey: logging.NewSecret(e.required(APIKey)),
	}
	return settings, errors.Join(e.problems...)
}

// HTTP reads the settings of the HTTP mode with getenv.
func HTTP(getenv func(string) string) (HTTPSettings, error) {
	e := newEnv(getenv)
	if getenv(APIKey) != "" {
		// Every caller would act with the key, whoever they are.
		e.problem(APIKey, "is for the stdio mode only, so it must not be set")
	}
	mcpURL := e.url(MCPURL, "")
	if u, err := url.Parse(mcpURL); err == nil {
		// Clients, proxies and this server have to write it in the same way. A client that writes
		// it in another one gets a token for that, which is not one for this server.
		written := u.JoinPath()
		written.Host = hostOfClients(u)
		switch {
		case u.EscapedPath() != u.Path:
			e.problem(MCPURL, "must have a path without characters that a URL escapes")
		case mcpURL != written.String():
			e.problem(MCPURL, "must have a path, and be written as clients do: the scheme and the"+
				" host in lower case, a host beyond ASCII like xn--tda.example.com, an IP address"+
				" like 192.0.2.1 or [2001:db8::1], no default port, no zero before a port, and no"+
				" empty part, . or .. in the path")
		}
	}
	issuer := e.url(Issuer, "")
	audience := e.required(APIAudience)
	if audience == mcpURL {
		// A token for this server would be one for the Permit API too.
		e.problem(APIAudience, "must differ from "+MCPURL)
	}
	algorithms := list(getenv(Algorithms))
	if len(algorithms) == 0 {
		e.problem(Algorithms, "is not set")
	}
	if err := oauth.CheckAlgorithms(algorithms); err != nil {
		e.problem(Algorithms, err.Error())
	}
	settings := HTTPSettings{
		APIURL:       e.url(APIURL, defaultAPIURL),
		PDPURL:       e.pdpURL(),
		MCPURL:       mcpURL,
		Listen:       e.optional(Listen, defaultListen),
		AllowedHosts: list(getenv(AllowedHosts)),
		OAuth: oauth.Config{
			Resource: mcpURL,
			Issuers: []oauth.Issuer{{
				URL:            issuer,
				JWKSURL:        e.url(JWKSURL, ""),
				Algorithms:     algorithms,
				PermitAudience: audience,
			}},
		},
		Exchange: credentials.ExchangeConfig{
			MCPURL: mcpURL,
			Issuers: []credentials.Issuer{{
				URL:           issuer,
				TokenEndpoint: e.url(TokenURL, ""),
				ClientID:      e.required(ClientID),
				ClientSecret:  logging.NewSecret(e.required(ClientSecret)),
				Audience:      audience,
			}},
		},
	}
	return settings, errors.Join(e.problems...)
}

// env reads variables and collects what is wrong with them, so that all of it is said at once. It
// names a variable once, for the first thing that is wrong with it.
type env struct {
	get      func(string) string
	problems []error
	named    map[string]bool
}

func newEnv(getenv func(string) string) *env {
	e := &env{get: getenv, named: map[string]bool{}}
	if text := getenv(AllowPlainHTTP); text != "" {
		if _, err := strconv.ParseBool(text); err != nil {
			e.problem(AllowPlainHTTP, "must be true or false")
		}
	}
	return e
}

func (e *env) problem(name, what string) {
	if !e.named[name] {
		e.named[name] = true
		e.problems = append(e.problems, fmt.Errorf("%s %s", name, what))
	}
}

// value reads a variable that is used as it is. White space around it, such as the end of a line
// that comes along from a file, would make it another value than the one that is meant.
func (e *env) value(name string) string {
	value := e.get(name)
	if value != strings.TrimSpace(value) {
		e.problem(name, "has white space around it")
	}
	return value
}

func (e *env) optional(name, fallback string) string {
	return cmp.Or(e.value(name), fallback)
}

func (e *env) required(name string) string {
	value := e.value(name)
	if value == "" {
		e.problem(name, "is not set")
	}
	return value
}

// pdpURL reads the URL of the PDP. The API keys of the environments go there, so the cloud PDP of
// Permit is the default for the Permit API of that cloud only.
func (e *env) pdpURL() string {
	if e.get(PDPURL) == "" &&
		strings.TrimSuffix(e.optional(APIURL, defaultAPIURL), "/") != defaultAPIURL {
		e.problem(PDPURL, "is not set, and has no default when "+APIURL+" is not "+defaultAPIURL)
		return ""
	}
	return e.url(PDPURL, defaultPDPURL)
}

// url reads a URL, which is required when there is no fallback. Tokens, keys and what they are
// checked with travel to every one of them, so each must use https, unless it stays on this
// machine or plain http is allowed.
func (e *env) url(name, fallback string) string {
	text := e.optional(name, fallback)
	if text == "" {
		e.problem(name, "is not set")
		return ""
	}
	u, err := ParseURL(text)
	if err == nil {
		err = RequireHTTPS(u, e.get)
	}
	if err != nil {
		e.problem(name, err.Error())
	}
	return text
}

// ParseURL parses the URL of a service. An error says what is wrong with it, and not its text.
func ParseURL(text string) (*url.URL, error) {
	u, err := url.Parse(text)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || strings.ContainsAny(text, "?#") {
		return nil, errors.New("must be an http or https URL with a host, and without a user, a" +
			" query or a fragment")
	}
	if !ValidPort(u) {
		return nil, errors.New("must have a port from 1 to 65535, or none")
	}
	return u, nil
}

// numeric matches a host that ends in a number, which clients read as an IPv4 address.
var numeric = regexp.MustCompile(`(^|\.)([0-9]+|0x[0-9a-f]*)\.?$`)

// hostOfClients returns the host and the port of u as clients send them. It returns nothing for a
// host that they write in another way or refuse: one with characters that a URL escapes, or one
// that ends in a number without being an IPv4 address, such as 127.1 or ::ffff:127.0.0.1.
func hostOfClients(u *url.URL) string {
	host, port := strings.ToLower(u.Hostname()), strings.TrimLeft(u.Port(), "0")
	address, err := netip.ParseAddr(host)
	if err == nil {
		host = address.String()
	}
	if url.PathEscape(host) != host || (numeric.MatchString(host) && !address.Is4()) {
		return ""
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" && port != map[string]string{"http": "80", "https": "443"}[u.Scheme] {
		host += ":" + port
	}
	return host
}

// ValidPort reports whether u names a port that there is, or none.
func ValidPort(u *url.URL) bool {
	port, err := strconv.ParseUint(cmp.Or(u.Port(), "1"), 10, 16)
	return err == nil && port > 0 && !strings.HasSuffix(u.Host, ":")
}

// RequireHTTPS returns an error when a secret that is sent to u could be read on its way: u does
// not use https, its host is not this machine, and AllowPlainHTTP does not say that the network is
// trusted. The error does not name u.
func RequireHTTPS(u *url.URL, getenv func(string) string) error {
	allowed, err := strconv.ParseBool(getenv(AllowPlainHTTP))
	if u.Scheme == "https" || isLoopback(u.Hostname()) || (err == nil && allowed) {
		return nil
	}
	return errors.New("must use https, unless its host is this machine or " + AllowPlainHTTP +
		" is true")
}

func isLoopback(host string) bool {
	address, err := netip.ParseAddr(host)
	return strings.EqualFold(host, "localhost") || (err == nil && address.IsLoopback())
}

// list returns the entries of a list that commas separate.
func list(text string) []string {
	var entries []string
	for entry := range strings.SplitSeq(text, ",") {
		if entry = strings.TrimSpace(entry); entry != "" {
			entries = append(entries, entry)
		}
	}
	return entries
}
