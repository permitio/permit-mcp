// Package keycloak_test holds the realm in this directory to what the server needs of it, and keeps
// out of it what would open Permit to others.
package keycloak_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/config"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

const (
	realmFile = "permit-realm.json"

	mcpURL        = "https://mcp.example.com/mcp" // Also the client that the server is.
	mcpClient     = "mcp-client"
	permitAPI     = "permit-api"
	audienceScope = "permit-mcp-audience"

	audienceMapper = "oidc-audience-mapper"
)

// The types have the fields that the export may use, and no other: users, secrets, keys, roles and
// the policies for registering clients have none, so reading an export with one of them fails.
type (
	realm struct {
		Realm                       string   `json:"realm"`
		DisplayName                 string   `json:"displayName"`
		Enabled                     bool     `json:"enabled"`
		SSLRequired                 string   `json:"sslRequired"`
		RegistrationAllowed         *bool    `json:"registrationAllowed"`
		DefaultSignatureAlgorithm   string   `json:"defaultSignatureAlgorithm"`
		AccessTokenLifespan         int      `json:"accessTokenLifespan"`
		RevokeRefreshToken          bool     `json:"revokeRefreshToken"`
		RefreshTokenMaxReuse        int      `json:"refreshTokenMaxReuse"`
		ClientScopes                []scope  `json:"clientScopes"`
		DefaultDefaultClientScopes  []string `json:"defaultDefaultClientScopes"`
		DefaultOptionalClientScopes []string `json:"defaultOptionalClientScopes"`
		Clients                     []client `json:"clients"`
	}
	scope struct {
		Name            string            `json:"name"`
		Description     string            `json:"description"`
		Protocol        string            `json:"protocol"`
		Attributes      map[string]string `json:"attributes"`
		ProtocolMappers []mapper          `json:"protocolMappers"`
	}
	client struct {
		ClientID    string `json:"clientId"`
		Name        string `json:"name"`
		Description string `json:"description"`
		Protocol    string `json:"protocol"`
		// The flags are pointers, because Keycloak has defaults of its own for a missing one.
		PublicClient              *bool             `json:"publicClient"`
		ConsentRequired           *bool             `json:"consentRequired"`
		StandardFlowEnabled       *bool             `json:"standardFlowEnabled"`
		ImplicitFlowEnabled       *bool             `json:"implicitFlowEnabled"`
		DirectAccessGrantsEnabled *bool             `json:"directAccessGrantsEnabled"`
		ServiceAccountsEnabled    *bool             `json:"serviceAccountsEnabled"`
		FullScopeAllowed          *bool             `json:"fullScopeAllowed"`
		RedirectURIs              []string          `json:"redirectUris"`
		DefaultClientScopes       []string          `json:"defaultClientScopes"`
		OptionalClientScopes      []string          `json:"optionalClientScopes"`
		Attributes                map[string]string `json:"attributes"`
		ProtocolMappers           []mapper          `json:"protocolMappers"`
	}
	mapper struct {
		Name           string            `json:"name"`
		Protocol       string            `json:"protocol"`
		ProtocolMapper string            `json:"protocolMapper"`
		Config         map[string]string `json:"config"`
	}
)

// findings collects what is wrong with an export.
type findings []string

func (f *findings) unless(ok bool, format string, args ...any) {
	if !ok {
		*f = append(*f, fmt.Sprintf(format, args...))
	}
}

// check returns what is wrong with the export in data. scopes are those that the server knows.
func check(data []byte, scopes []string) findings {
	var r realm
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&r); err != nil {
		return findings{err.Error()}
	}
	var f findings
	checkRealm(&f, r)
	checkScopes(&f, r, scopes)
	checkMappers(&f, r)
	checkClients(&f, r, scopes)
	checkHosts(&f, data)
	return f
}

func checkRealm(f *findings, r realm) {
	// An import can replace a realm of the same name, and permit-platform is that of Permit.
	f.unless(r.Realm == "permit" && realmFile == r.Realm+"-realm.json", "realm: name %q", r.Realm)
	f.unless(r.Enabled, "realm: not enabled")
	f.unless(r.SSLRequired == "external", "realm: sslRequired %q", r.SSLRequired)
	f.unless(is(r.RegistrationAllowed, false), "realm: anyone can create an account")
	f.unless(r.DefaultSignatureAlgorithm == "RS256", "realm: signs with %q",
		r.DefaultSignatureAlgorithm)
	f.unless(r.AccessTokenLifespan > 0 && r.AccessTokenLifespan <= 300,
		"realm: access tokens last %d seconds", r.AccessTokenLifespan)
	// MCP requires it for public clients. Keycloak leaves it off when the file does not say so.
	f.unless(r.RevokeRefreshToken && r.RefreshTokenMaxReuse == 0,
		"realm: a refresh token works more than once")
}

// checkScopes checks that the realm has each scope of the server, and that a client gets none of
// them just because it is in the realm.
func checkScopes(f *findings, r realm, scopes []string) {
	var ours []string
	for _, s := range r.ClientScopes {
		if !strings.HasPrefix(s.Name, "permit:") {
			continue
		}
		ours = append(ours, s.Name)
		f.unless(s.Attributes["include.in.token.scope"] == "true", "%s: not in the token", s.Name)
		f.unless(s.Attributes["display.on.consent.screen"] == "true" &&
			s.Attributes["consent.screen.text"] != "", "%s: the user does not see it", s.Name)
	}
	f.unless(sameSet(ours, scopes), "the scopes are %q, and the server has %q", ours, scopes)

	// Keycloak gives these to each client that is added, also to one that is not for MCP, and asks
	// the user nothing. The server accepts the tokens of any client.
	f.unless(sameSet(r.DefaultDefaultClientScopes, []string{"basic"}),
		"realm: the default scopes are %q", r.DefaultDefaultClientScopes)
	f.unless(sameSet(r.DefaultOptionalClientScopes, []string{"profile", "email"}),
		"realm: the optional scopes are %q", r.DefaultOptionalClientScopes)
}

// checkMappers checks who puts which audience into a token. A client scope must not carry that of
// the Permit API: any client that can get the scope would get such a token without this server.
func checkMappers(f *findings, r realm) {
	audiences := map[string]string{}
	add := func(where string, mappers []mapper) {
		for _, m := range mappers {
			switch m.ProtocolMapper {
			case audienceMapper:
				audiences[where] += m.Config["included.client.audience"] +
					m.Config["included.custom.audience"]
				f.unless(
					m.Config["access.token.claim"] == "true",
					"%s: not in access tokens",
					where,
				)
			case "oidc-sub-mapper", "oidc-full-name-mapper",
				"oidc-usermodel-attribute-mapper", "oidc-usermodel-property-mapper":
				f.unless(!slices.Contains(
					[]string{"aud", "azp", "iss", "scope", "sub"},
					m.Config["claim.name"],
				), "%s: %s sets a claim that must be Keycloak's", where, m.Name)
			default:
				f.unless(false, "%s: a mapper of the type %q", where, m.ProtocolMapper)
			}
		}
	}
	for _, s := range r.ClientScopes {
		add("scope "+s.Name, s.ProtocolMappers)
		f.unless(s.Name != "basic" || slices.ContainsFunc(s.ProtocolMappers, func(m mapper) bool {
			return m.ProtocolMapper == "oidc-sub-mapper" && m.Config["access.token.claim"] == "true"
		}), "scope basic: no sub in access tokens")
	}
	for _, c := range r.Clients {
		add("client "+c.ClientID, c.ProtocolMappers)
	}
	f.unless(maps.Equal(audiences, map[string]string{
		"scope " + audienceScope: mcpURL,
		"client " + permitAPI:    permitAPI,
		"client " + mcpURL:       permitAPI,
	}), "the audiences are %q", audiences)
}

// want is what a client has to be.
type want struct {
	public, signIn, consent bool
	defaults, optional      []string
	attributes              map[string]string
	redirect                func(*url.URL) bool
}

func checkClients(f *findings, r realm, scopes []string) {
	wants := map[string]want{
		mcpClient: {
			public: true, signIn: true, consent: true,
			defaults: []string{"basic", audienceScope, oauth.ScopeRead},
			// Keycloak makes offline_access itself, and MCP clients ask for it.
			optional: append(without(scopes, oauth.ScopeRead), "offline_access"),
			attributes: map[string]string{
				"access.token.lifespan":            "300",
				"access.token.signed.response.alg": "RS256",
				"pkce.code.challenge.method":       "S256",
			},
			// Without a port, Keycloak accepts every port of the loopback interface.
			redirect: func(u *url.URL) bool {
				return u.Scheme == "http" && isLoopback(u.Hostname()) && u.Port() == ""
			},
		},
		mcpURL: {
			defaults: []string{"basic", "profile", "email"},
			attributes: map[string]string{
				"access.token.lifespan":            "300",
				"access.token.signed.response.alg": "RS256",
				"standard.token.exchange.enabled":  "true",
			},
		},
		permitAPI: {
			public: true, signIn: true,
			defaults: []string{"basic", "profile", "email"},
			attributes: map[string]string{
				"access.token.lifespan":            "3600",
				"access.token.signed.response.alg": "RS256",
				"pkce.code.challenge.method":       "S256",
			},
			// A program on the computer of a user could receive a token at any other kind.
			redirect: func(u *url.URL) bool {
				return u.Scheme == "https" && !isLoopback(u.Hostname())
			},
		},
	}
	known := []string{"offline_access"}
	for _, s := range r.ClientScopes {
		known = append(known, s.Name)
	}
	var ids []string
	for _, c := range r.Clients {
		ids = append(ids, c.ClientID)
		checkClient(f, c, wants[c.ClientID])
		// Keycloak only logs a warning about a scope that does not exist.
		for _, name := range slices.Concat(c.DefaultClientScopes, c.OptionalClientScopes) {
			f.unless(slices.Contains(known, name), "%s: no scope %s", c.ClientID, name)
		}
	}
	f.unless(sameSet(ids, slices.Collect(maps.Keys(wants))), "the clients are %q", ids)
}

func checkClient(f *findings, c client, w want) {
	id := c.ClientID
	f.unless(is(c.PublicClient, w.public), "%s: publicClient", id)
	f.unless(is(c.ConsentRequired, w.consent), "%s: consentRequired", id)
	f.unless(is(c.StandardFlowEnabled, w.signIn), "%s: standardFlowEnabled", id)
	f.unless(is(c.ImplicitFlowEnabled, false), "%s: implicitFlowEnabled", id)
	f.unless(is(c.DirectAccessGrantsEnabled, false), "%s: directAccessGrantsEnabled", id)
	f.unless(is(c.ServiceAccountsEnabled, false), "%s: serviceAccountsEnabled", id)
	f.unless(is(c.FullScopeAllowed, false), "%s: fullScopeAllowed", id)
	f.unless(maps.Equal(c.Attributes, w.attributes), "%s: attributes %q", id, c.Attributes)
	f.unless(sameSet(c.DefaultClientScopes, w.defaults), "%s: default scopes %q", id,
		c.DefaultClientScopes)
	f.unless(c.OptionalClientScopes != nil && sameSet(c.OptionalClientScopes, w.optional),
		"%s: optional scopes %q", id, c.OptionalClientScopes)
	f.unless((len(c.RedirectURIs) > 0) == w.signIn, "%s: redirect URIs %q", id, c.RedirectURIs)
	for _, text := range c.RedirectURIs {
		u, err := url.Parse(text)
		f.unless(err == nil && w.redirect != nil && w.redirect(u) && len(u.Path) > 1 &&
			!strings.Contains(text, "*"), "%s: redirect URI %s", id, text)
	}
}

var urls = regexp.MustCompile(`[a-z]+://[^"\s]*`)

// checkHosts checks that every URL in data is of an example or of the loopback interface.
func checkHosts(f *findings, data []byte) {
	for _, text := range urls.FindAllString(string(data), -1) {
		u, err := url.Parse(text)
		f.unless(err == nil && (isLoopback(u.Hostname()) ||
			strings.HasSuffix(u.Hostname(), ".example.com")), "a URL that is no example: %s", text)
	}
}

func is(flag *bool, value bool) bool { return flag != nil && *flag == value }

func isLoopback(host string) bool {
	return slices.Contains([]string{"127.0.0.1", "localhost", "::1"}, host)
}

func sameSet(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

func without(list []string, entry string) []string {
	return slices.DeleteFunc(slices.Clone(list), func(s string) bool { return s == entry })
}

func read(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// serverScopes returns every Scope constant of internal/oauth. They are read from its source, so
// that a new one fails the test until the realm has it.
func serverScopes(t *testing.T) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "../../internal/oauth/caller.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var scopes []string
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok || !strings.HasPrefix(spec.Names[0].Name, "Scope") {
			return true
		}
		if value, ok := spec.Values[0].(*ast.BasicLit); ok {
			name, err := strconv.Unquote(value.Value)
			if err != nil {
				t.Fatal(err)
			}
			scopes = append(scopes, name)
		}
		return false
	})
	if !slices.Contains(scopes, oauth.ScopeRead) || !slices.Contains(scopes, oauth.ScopeAdmin) {
		t.Fatalf("found only the scopes %q", scopes)
	}
	return scopes
}

func TestRealm(t *testing.T) {
	for _, finding := range check(read(t, realmFile), serverScopes(t)) {
		t.Error(finding)
	}
}

// TestCheckFindsMistakes makes the mistakes that would open Permit to others, one at a time.
func TestCheckFindsMistakes(t *testing.T) {
	export, scopes := string(read(t, realmFile)), serverScopes(t)
	after := func(start, old, replacement string) string {
		head, tail, found := strings.Cut(export, start)
		if !found || !strings.Contains(tail, old) {
			t.Fatalf("the export has no %q after %q", old, start)
		}
		return head + start + strings.Replace(tail, old, replacement, 1)
	}
	const (
		top     = `{`
		read    = `"name": "permit:read"`
		server  = `"clientId": "` + mcpURL + `"`
		mcp     = `"clientId": "` + mcpClient + `"`
		api     = `"clientId": "` + permitAPI + `"`
		mappers = `"protocolMappers": [`
		forged  = mappers + `{"name": "x", "protocolMapper": "oidc-usermodel-attribute-mapper",` +
			` "config": {"claim.name": "sub"}},`
		apiAudience = mappers + `{"name": "x", "protocolMapper": "oidc-audience-mapper",` +
			` "config": {"access.token.claim": "true", "included.client.audience": "permit-api"}}`
	)
	for name, broken := range map[string]struct{ export, want string }{
		"users":  {after(top, "", `"users": [],`), `unknown field "users"`},
		"keys":   {after(top, "", `"components": {},`), `unknown field "components"`},
		"secret": {after(server, ",", `, "secret": "x",`), `unknown field "secret"`},
		"a scope for every client": {
			after(`"defaultDefaultClientScopes": [`, "", `"permit:read",`),
			"realm: the default scopes",
		},
		"admin for every client that asks": {
			after(`"defaultOptionalClientScopes": [`, "", `"permit:admin",`),
			"realm: the optional scopes",
		},
		"shared API audience":      {after(read, mappers, apiAudience), "the audiences are"},
		"MCP client with audience": {after(mcp, mappers, apiAudience), "the audiences are"},
		"forged subject":           {after(top, mappers, forged), "must be Keycloak's"},
		"no PKCE":                  {after(mcp, `"S256"`, `""`), "mcp-client: attributes"},
		"dashboard without PKCE":   {after(api, `"S256"`, `""`), "permit-api: attributes"},
		"full scope": {
			after(mcp, `"fullScopeAllowed": false,`, ""), "fullScopeAllowed",
		},
		"any path":         {after(mcp, "/callback", "/*"), "redirect URI"},
		"another computer": {after(mcp, "127.0.0.1/", "app.example.com/"), "redirect URI"},
		"dashboard on any computer": {
			after(api, "permit.example.com/", "localhost/"), "permit-api: redirect URI",
		},
	} {
		t.Run(name, func(t *testing.T) {
			found := check([]byte(broken.export), scopes)
			if !strings.Contains(strings.Join(found, "\n"), broken.want) {
				t.Errorf("want a finding with %q, got %q", broken.want, found)
			}
		})
	}
}

// TestSettings checks that the server takes the settings in the README, and that they fit the
// realm.
func TestSettings(t *testing.T) {
	_, block, _ := strings.Cut(string(read(t, "README.md")), "```sh\nPERMIT_API_URL=")
	block, _, found := strings.Cut("PERMIT_API_URL="+block, "```")
	if !found {
		t.Fatal("the README has no block that starts with PERMIT_API_URL")
	}
	vars := map[string]string{}
	for line := range strings.Lines(block) {
		if name, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			vars[name] = value
		}
	}
	settings, err := config.HTTP(func(name string) string { return vars[name] })
	if err != nil {
		t.Fatal(err)
	}
	accepts, exchange := settings.OAuth.Issuers[0], settings.Exchange.Issuers[0]
	if settings.MCPURL != mcpURL || exchange.ClientID != mcpURL {
		t.Errorf("the URL is %q and the client %q", settings.MCPURL, exchange.ClientID)
	}
	if exchange.Audience != permitAPI || !slices.Equal(accepts.Algorithms, []string{"RS256"}) {
		t.Errorf("the audience is %q and the algorithms %q", exchange.Audience, accepts.Algorithms)
	}
	const keycloak = "/protocol/openid-connect/"
	if !strings.HasSuffix(accepts.JWKSURL, keycloak+"certs") ||
		!strings.HasSuffix(exchange.TokenEndpoint, keycloak+"token") {
		t.Errorf("the keys are at %q and the token endpoint is %q", accepts.JWKSURL,
			exchange.TokenEndpoint)
	}
}
