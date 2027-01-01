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
	"slices"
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
	ValkeyURL      = "PERMIT_MCP_VALKEY_URL"
	PlanKeys       = "PERMIT_MCP_PLAN_KEYS"
	GatewayJWKSURL = "PERMIT_MCP_GATEWAY_JWKS_URL"
	SwitchesFile   = "PERMIT_MCP_SWITCHES_FILE"
	AllowedClients = "PERMIT_MCP_ALLOWED_CLIENTS"
	ConnectURL     = "PERMIT_MCP_CONNECT_URL"
	RequireEnabled = "PERMIT_MCP_REQUIRE_ENABLED"
)

const (
	defaultAPIURL = "https://api.permit.io"
	defaultPDPURL = "https://cloudpdp.api.permit.io"
	defaultListen = "127.0.0.1:8080"
)

// minPlanKeyLength is the length of the shortest key that plans are signed with.
const minPlanKeyLength = 32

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
	// GatewayJWKSURL is where the Permit MCP Gateway publishes its signing keys. It is empty when
	// the tokens of a gateway are not checked.
	GatewayJWKSURL string
	// Exchange says how an accepted token is exchanged for one for the Permit API.
	Exchange credentials.ExchangeConfig
	// ValkeyURL is the URL of the Valkey that the replicas share. It is empty when there is none.
	ValkeyURL logging.Secret
	// PlanKeys are the keys that plans are signed with, the current one first. There are none
	// when the server only reads.
	PlanKeys []logging.Secret
	// SwitchesFile is the path of the file with the switches. It is empty when there are none.
	SwitchesFile string
	// RequireEnabled says that only organizations that have MCP turned on at Permit are served.
	RequireEnabled bool
}

// Secrets returns all that must not get into the logs.
func (s HTTPSettings) Secrets() []logging.Secret {
	var secrets []logging.Secret
	for _, issuer := range s.Exchange.Issuers {
		secrets = append(secrets, issuer.ClientSecret)
	}
	if u, err := url.Parse(s.ValkeyURL.Reveal()); err == nil && u.User != nil {
		// The password can stand in a text without the rest of the URL.
		password, _ := u.User.Password()
		secrets = append(secrets, s.ValkeyURL, logging.NewSecret(password))
	}
	return append(secrets, s.PlanKeys...)
}

// setEmpty is what Getenv returns for a setting that limits who gets in and is set and empty. HTTP
// refuses it: it is a list without an app, neither true nor false, and not taken for a path.
const setEmpty = ","

// Getenv returns a function like os.Getenv that reads with lookup, which is like os.LookupEnv. With
// os.Getenv, AllowedClients, RequireEnabled or SwitchesFile that is set and empty would look as if
// it were not set, and the server would accept every app, serve every organization, or start with
// nothing switched off and nobody blocked.
func Getenv(lookup func(string) (string, bool)) func(string) string {
	return func(name string) string {
		value, set := lookup(name)
		if set && value == "" {
			switch name {
			case AllowedClients, RequireEnabled, SwitchesFile:
				return setEmpty
			}
		}
		return value
	}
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
	clients, connectURL := e.allowedClients()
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
				Clients:        clients,
			}},
			ConnectURL: connectURL,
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
		ValkeyURL:    e.valkeyURL(),
		PlanKeys:     e.planKeys(),
		SwitchesFile: e.path(SwitchesFile),

		RequireEnabled: e.isTrue(RequireEnabled),
	}
	if getenv(GatewayJWKSURL) != "" {
		settings.GatewayJWKSURL = e.url(GatewayJWKSURL, "")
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
	e.isTrue(AllowPlainHTTP)
	return e
}

// isTrue reads a variable that is true or false, and false when it is not set.
func (e *env) isTrue(name string) bool {
	text := e.get(name)
	value, err := strconv.ParseBool(text)
	if text != "" && err != nil {
		e.problem(name, "must be true or false")
	}
	return value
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

func (e *env) path(name string) string {
	value := e.value(name)
	if value == setEmpty {
		e.problem(name, "must be the path of a file")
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

// valkeyURL reads the URL of the Valkey, which may be left out. A query is refused, because the
// client would take options from it, such as one that accepts any certificate.
func (e *env) valkeyURL() logging.Secret {
	text := e.value(ValkeyURL)
	if text == "" {
		return logging.Secret{}
	}
	schemes := []string{"valkey", "valkeys", "redis", "rediss"}
	u, err := url.Parse(text)
	switch {
	case err != nil || !slices.Contains(schemes, u.Scheme) || u.Hostname() == "" ||
		!databases.MatchString(u.Path) || strings.ContainsAny(text, "?#"):
		e.problem(ValkeyURL, "must be a valkey, valkeys, redis or rediss URL with a host, and"+
			" without a query, a fragment or a path other than the number of a database")
	case !ValidPort(u):
		e.problem(ValkeyURL, badPort)
	case u.Scheme != "valkeys" && u.Scheme != "rediss" && !trusted(u, e.get):
		e.problem(ValkeyURL, "must use valkeys or rediss, unless its host is this machine or "+
			AllowPlainHTTP+" is true")
	}
	return logging.NewSecret(text)
}

// databases matches the path of the URL of a Valkey.
var databases = regexp.MustCompile(`^(/[0-9]*)?$`)

// planKeys reads the keys that plans are signed with. They need a Valkey, because without one a
// plan could be used once at each replica.
func (e *env) planKeys() []logging.Secret {
	text := e.get(PlanKeys)
	if text == "" {
		return nil
	}
	if e.get(ValkeyURL) == "" {
		e.problem(PlanKeys, "needs "+ValkeyURL)
	}
	keys := list(text)
	tooShort := func(key string) bool { return len(key) < minPlanKeyLength }
	if len(keys) < 1 || len(keys) > 2 || slices.ContainsFunc(keys, tooShort) {
		e.problem(PlanKeys, fmt.Sprintf("must be one or two keys, separated by a comma, of at"+
			" least %d characters each", minPlanKeyLength))
	}
	secrets := make([]logging.Secret, len(keys))
	for i, key := range keys {
		secrets[i] = logging.NewSecret(key)
	}
	return secrets
}

// allowedClients reads the ids of the apps whose tokens are accepted, and where everybody else is
// sent. Without the list every app is accepted, so a mistake in it is not passed over: not even an
// empty entry, as the app that is missing there could not get in.
func (e *env) allowedClients() (clients []string, connectURL string) {
	text := e.get(AllowedClients)
	if text == "" {
		if e.get(ConnectURL) != "" {
			e.problem(ConnectURL, "needs "+AllowedClients)
		}
		return nil, ""
	}
	for client := range strings.SplitSeq(text, ",") {
		client = strings.TrimSpace(client)
		if !clientIDs.MatchString(client) {
			e.problem(AllowedClients, "must be ids of apps, separated by commas, each of letters,"+
				" digits and . _ ~ : / ? = & % + @ - only, without a pattern or an empty entry")
		}
		clients = append(clients, client)
	}
	return clients, e.url(ConnectURL, "")
}

// clientIDs matches the id of an app, which can be a URL.
var clientIDs = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._~:/?=&%+@-]*$`)

const badPort = "must have a port from 1 to 65535, or none"

// ParseURL parses the URL of a service. An error says what is wrong with it, and not its text.
func ParseURL(text string) (*url.URL, error) {
	u, err := url.Parse(text)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" ||
		u.User != nil || strings.ContainsAny(text, "?#") {
		return nil, errors.New("must be an http or https URL with a host, and without a user, a" +
			" query or a fragment")
	}
	if !ValidPort(u) {
		return nil, errors.New(badPort)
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
	if u.Scheme == "https" || trusted(u, getenv) {
		return nil
	}
	return errors.New("must use https, unless its host is this machine or " + AllowPlainHTTP +
		" is true")
}

// trusted reports whether what is sent to u without TLS is safe: it stays on this machine, or
// AllowPlainHTTP says that the network is trusted.
func trusted(u *url.URL, getenv func(string) string) bool {
	allowed, err := strconv.ParseBool(getenv(AllowPlainHTTP))
	return isLoopback(u.Hostname()) || (err == nil && allowed)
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
