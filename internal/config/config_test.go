package config_test

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/config"
	"github.com/permitio/permit-mcp/v2/internal/credentials"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// valid returns the variables that the HTTP mode needs, and no other.
func valid() map[string]string {
	return map[string]string{
		config.MCPURL:       "https://mcp.example.test/mcp",
		config.Issuer:       "https://issuer.example.test/",
		config.JWKSURL:      "https://issuer.example.test/keys",
		config.TokenURL:     "https://issuer.example.test/token",
		config.Algorithms:   "RS256",
		config.APIAudience:  "https://api.example.test/",
		config.ClientID:     "permit-mcp",
		config.ClientSecret: "permit_key_FAKEsecret",
	}
}

func getenv(vars map[string]string) func(string) string {
	return func(name string) string { return vars[name] }
}

func TestStdio(t *testing.T) {
	vars := map[string]string{config.APIKey: "permit_key_FAKE"}
	got, err := config.Stdio(getenv(vars))
	if err != nil {
		t.Fatal(err)
	}
	if got.APIURL != "https://api.permit.io" || got.APIKey.Reveal() != "permit_key_FAKE" {
		t.Errorf("the API URL is %q and the key %q", got.APIURL, got.APIKey.Reveal())
	}

	if got.PDPURL != "https://cloudpdp.api.permit.io" {
		t.Errorf("the URL of the PDP is %q", got.PDPURL)
	}

	vars[config.APIURL], vars[config.PDPURL] = "http://localhost:8000", "http://localhost:7766"
	if got, err = config.Stdio(getenv(vars)); err != nil || got.APIURL != vars[config.APIURL] {
		t.Errorf("the API URL is %q, %v", got.APIURL, err)
	}

	if _, err = config.Stdio(getenv(nil)); err == nil ||
		err.Error() != "PERMIT_API_KEY is not set" {
		t.Errorf("without a key: %v", err)
	}
}

func TestHTTP(t *testing.T) {
	got, err := config.HTTP(getenv(valid()))
	if err != nil {
		t.Fatal(err)
	}
	if got.APIURL != "https://api.permit.io" || got.Listen != "127.0.0.1:8080" ||
		got.PDPURL != "https://cloudpdp.api.permit.io" ||
		got.MCPURL != "https://mcp.example.test/mcp" || got.AllowedHosts != nil {
		t.Errorf("the settings are %+v", got)
	}
	// The packages accept what was read, so no variable went to a wrong field unnoticed.
	if _, err = credentials.NewExchange(got.Exchange, &http.Client{}); err != nil {
		t.Error(err)
	}
	if err = checkOAuth(got.OAuth); err != nil {
		t.Error(err)
	}
	exchange := got.Exchange.Issuers[0]
	if exchange.ClientSecret.Reveal() != "permit_key_FAKEsecret" ||
		exchange.ClientID != "permit-mcp" ||
		exchange.TokenEndpoint != "https://issuer.example.test/token" ||
		exchange.Audience != "https://api.example.test/" ||
		got.Exchange.MCPURL != got.MCPURL {
		t.Errorf("the exchange is %+v", got.Exchange)
	}

	vars := valid()
	vars[config.Listen] = ":9000"
	vars[config.AllowedHosts] = " mcp.internal:8080, ,other.test "
	vars[config.Algorithms] = " RS256, ES256\n"
	if got, err = config.HTTP(getenv(vars)); err != nil {
		t.Fatal(err)
	}
	if got.Listen != ":9000" ||
		!slices.Equal(got.AllowedHosts, []string{"mcp.internal:8080", "other.test"}) ||
		!slices.Equal(got.OAuth.Issuers[0].Algorithms, []string{"RS256", "ES256"}) {
		t.Errorf("the settings are %+v", got)
	}
}

func checkOAuth(got oauth.Config) error {
	issuer := got.Issuers[0]
	if got.Resource != "https://mcp.example.test/mcp" ||
		issuer.URL != "https://issuer.example.test/" ||
		issuer.JWKSURL != "https://issuer.example.test/keys" ||
		issuer.PermitAudience != "https://api.example.test/" ||
		!slices.Equal(issuer.Algorithms, []string{"RS256"}) {
		return fmt.Errorf("the OAuth configuration is %+v", got)
	}
	return nil
}

// TestHTTPTakesTheURLOfClients has URLs that clients send as they are.
func TestHTTPTakesTheURLOfClients(t *testing.T) {
	for _, text := range []string{
		"https://mcp.example.test/", "https://mcp.example.test/mcp/",
		"https://mcp.example.test:8443/a/mcp", "https://192.0.2.1/mcp",
		"https://[2001:db8::1]:8443/mcp", "http://127.0.0.1:8080/mcp", "http://localhost/mcp",
		"https://mcp.v2/mcp", "https://xn--tda.example.test/mcp",
	} {
		vars := valid()
		vars[config.MCPURL] = text
		if got, err := config.HTTP(getenv(vars)); err != nil || got.MCPURL != text {
			t.Errorf("%s gave %q, %v", text, got.MCPURL, err)
		}
	}
}

// TestHTTPNamesEveryMissingVariable starts with nothing set: one run says all that is needed.
func TestHTTPNamesEveryMissingVariable(t *testing.T) {
	_, err := config.HTTP(getenv(nil))
	if err == nil {
		t.Fatal("no error")
	}
	lines := strings.Split(err.Error(), "\n")
	slices.Sort(lines)
	var want []string
	for _, name := range slices.Sorted(maps.Keys(valid())) {
		want = append(want, name+" is not set")
	}
	if !slices.Equal(lines, want) {
		t.Errorf("the errors are %q, want %q", lines, want)
	}
}

func TestHTTPRefuses(t *testing.T) {
	const secret = "permit_key_FAKEsecret" //nolint:gosec // a fake key
	tests := []struct{ name, variable, value, want string }{
		{"an API key", config.APIKey, secret, "is for the stdio mode only"},
		{"plain http to the API", config.APIURL, "http://api.example.test", "must use https"},
		{"plain http from clients", config.MCPURL, "http://mcp.example.test", "must use https"},
		{"plain http to the keys", config.JWKSURL, "http://10.0.0.1/keys", "must use https"},
		{"plain http to the token URL", config.TokenURL, "http://idp.test/token", "must use https"},
		{"a host that looks local", config.TokenURL, "http://localhost.test/", "must use https"},
		{"a user", config.APIURL, "https://user:" + secret + "@api.example.test", "without a user"},
		{"a query", config.Issuer, "https://issuer.example.test/?" + secret, "without a user"},
		{"a fragment", config.Issuer, "https://issuer.example.test/#" + secret, "without a user"},
		{"no host", config.JWKSURL, "https:///" + secret, "with a host"},
		{"another scheme", config.JWKSURL, "ftp://localhost/" + secret, "http or https"},
		{"plain http to the gateway", config.GatewayJWKSURL, "http://gw.test", "must use https"},
		{"a user at it", config.GatewayJWKSURL, "https://" + secret + "@gw.test", "without a user"},
		{"no URL", config.TokenURL, "https://%zz" + secret, "http or https"},
		{"no port that there is", config.APIURL, "https://api.example.test:99999", "a port from 1"},
		{"port zero", config.JWKSURL, "https://issuer.example.test:0/keys", "a port from 1"},
		{"an empty port", config.TokenURL, "https://issuer.example.test:/token", "a port from 1"},
		{"a switch that is neither", config.AllowPlainHTTP, secret, "must be true or false"},
		{"MCP that is neither", config.RequireEnabled, secret, "must be true or false"},
		{"MCP with the end of a line", config.RequireEnabled, "true\n", "must be true or false"},
		{
			"a path that is written in two ways", config.MCPURL,
			"https://mcp.example.test/" + secret + "%20", "must have a path without characters",
		},
		{"no path", config.MCPURL, "https://mcp.example.test", "must have a path"},
		{"a host in capitals", config.MCPURL, "https://MCP.example.test/mcp", "in lower case"},
		{"a scheme in capitals", config.MCPURL, "HTTPS://mcp.example.test/mcp", "in lower case"},
		{"a default port", config.MCPURL, "https://mcp.example.test:443/mcp", "no default port"},
		{"the default port of http", config.MCPURL, "http://127.0.0.1:80/mcp", "no default port"},
		{"a zero before a port", config.MCPURL, "https://mcp.example.test:08443/mcp", "no zero"},
		{"two dots in the path", config.MCPURL, "https://mcp.example.test/a/../mcp", "or .. in"},
		{"a dot in the path", config.MCPURL, "https://mcp.example.test/mcp/.", "or .. in"},
		{"an empty part of the path", config.MCPURL, "https://mcp.example.test//mcp", "no empty"},
		{"a long IPv6 address", config.MCPURL, "https://[2001:db8:0::1]/mcp", "like 192.0.2.1"},
		{"an IPv6 zone", config.MCPURL, "https://[fe80::1%25en0]/mcp", "like 192.0.2.1"},
		{"a short IPv4 address", config.MCPURL, "https://192.1/mcp", "like 192.0.2.1"},
		{"an IPv4 address as a number", config.MCPURL, "https://3221225985/mcp", "like 192.0.2.1"},
		{"a dot after an IPv4 address", config.MCPURL, "https://192.0.2.1./mcp", "like 192.0.2.1"},
		{"a zero in an IPv4 address", config.MCPURL, "https://192.0.2.08/mcp", "like 192.0.2.1"},
		{"a hexadecimal IPv4 address", config.MCPURL, "https://192.0.2.0x1/mcp", "like 192.0.2.1"},
		{"an IPv4 address in IPv6", config.MCPURL, "https://[::ffff:192.0.2.1]/mcp", "like 192."},
		{"a host beyond ASCII", config.MCPURL, "https://\u00fc.example.test/mcp", "like xn--"},
		{"an escaped host", config.MCPURL, "https://%C3%BC.example.test/mcp", "like xn--"},
		{"the end of a line", config.ClientSecret, secret + "\n", "has white space around it"},
		{"nothing but white space", config.ClientID, " \t", "has white space around it"},
		{"white space before", config.APIAudience, " " + secret, "has white space around it"},
		{
			"white space around a URL", config.MCPURL, " https://mcp.example.test/" + secret,
			"has white space around it",
		},
		{
			"white space around what has a default", config.Listen, ":8080 ",
			"has white space around it",
		},
		{
			"white space around a path", config.SwitchesFile, "/etc/" + secret + "\n",
			"has white space around it",
		},
		{"a list without an entry", config.Algorithms, " , ", "is not set"},
		{"plan keys without a store", config.PlanKeys, planKey, "needs PERMIT_MCP_VALKEY_URL"},
		{"a shared secret", config.Algorithms, "RS256,HS256", "has an entry that is not one of"},
		{
			"the audience of this server", config.APIAudience, "https://mcp.example.test/mcp",
			"must differ from " + config.MCPURL,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vars := valid()
			vars[config.PDPURL] = "https://pdp.example.test"
			vars[tt.variable] = tt.value
			_, err := config.HTTP(getenv(vars))
			if err == nil || !strings.HasPrefix(err.Error(), tt.variable+" ") ||
				!strings.Contains(err.Error(), tt.want) {
				t.Fatalf("the error is %v, want one that %s %s", err, tt.variable, tt.want)
			}
			if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "\n") {
				t.Errorf("the error says a value, or more than one thing: %v", err)
			}
		})
	}
}

func TestValkeyURLIsRefused(t *testing.T) {
	const secret = "permit_key_FAKEsecret" //nolint:gosec // a fake key
	const noTLS, noURL = "must use valkeys or rediss", "must be a valkey, valkeys, redis or rediss"
	const noPort = "must have a port from 1 to 65535, or none"
	for text, want := range map[string]string{
		"valkey://:" + secret + "@valkey.test":       noTLS,
		"redis://:" + secret + "@10.0.0.1":           noTLS,
		"https://:" + secret + "@valkey.test":        noURL,
		"valkeys://:" + secret + "@":                 noURL,
		"valkeys://valkey.test?password=" + secret:   noURL,
		"valkeys://valkey.test/" + secret:            noURL,
		"valkeys://%zz" + secret:                     noURL,
		"valkeys://:" + secret + "@valkey.test\n":    "has white space around it",
		"valkeys://:" + secret + "@valkey.test:0":    noPort,
		"valkeys://:" + secret + "@valkey.test:":     noPort,
		"rediss://:" + secret + "@valkey.test:65536": noPort,
	} {
		vars := valid()
		vars[config.ValkeyURL] = text
		_, err := config.HTTP(getenv(vars))
		if err == nil || !strings.HasPrefix(err.Error(), "PERMIT_MCP_VALKEY_URL "+want) ||
			strings.Contains(err.Error(), secret) {
			t.Errorf("%s: the error is %v", text, err)
		}
	}
}

func TestPlanKeysAreRefused(t *testing.T) {
	for name, text := range map[string]string{
		"one that is too short": planKey[1:],
		"a second that is":      planKey + "," + olderPlanKey[1:],
		"three":                 planKey + "," + olderPlanKey + "," + planKey,
		"none":                  " , ",
	} {
		vars := valid()
		vars[config.ValkeyURL] = "valkeys://valkey.example.test"
		vars[config.PlanKeys] = text
		_, err := config.HTTP(getenv(vars))
		if err == nil || err.Error() != "PERMIT_MCP_PLAN_KEYS must be one or two keys,"+
			" separated by a comma, of at least 32 characters each" {
			t.Errorf("%s: the error is %v", name, err)
		}
	}
}

func TestPlainHTTP(t *testing.T) {
	for _, host := range []string{"localhost:8000", "LOCALHOST", "127.0.0.1:8000", "[::1]:8000"} {
		vars := valid()
		vars[config.APIURL], vars[config.PDPURL] = "http://"+host, "https://pdp.example.test"
		if _, err := config.HTTP(getenv(vars)); err != nil {
			t.Errorf("%s: %v", host, err)
		}
	}
	vars := valid()
	vars[config.TokenURL] = "http://keycloak:8080/token"
	vars[config.AllowPlainHTTP] = "false"
	if _, err := config.HTTP(getenv(vars)); err == nil {
		t.Error("plain http is accepted although it is not allowed")
	}
	vars[config.AllowPlainHTTP] = "true"
	if _, err := config.HTTP(getenv(vars)); err != nil {
		t.Errorf("plain http is refused although it is allowed: %v", err)
	}
}

// TestPDPURL reads the setting in both modes. The PDP gets an API key and decides who may do what,
// so nobody on the way may read or change what is said.
func TestPDPURL(t *testing.T) {
	fromStdio := func(vars map[string]string) (string, error) {
		vars[config.APIKey] = "permit_key_FAKE"
		settings, err := config.Stdio(getenv(vars))
		return settings.PDPURL, err
	}
	fromHTTP := func(vars map[string]string) (string, error) {
		maps.Copy(vars, valid())
		settings, err := config.HTTP(getenv(vars))
		return settings.PDPURL, err
	}
	for mode, read := range map[string]func(map[string]string) (string, error){
		"stdio": fromStdio, "http": fromHTTP,
	} {
		for _, url := range []string{
			"https://pdp.example.test:7766/base", "http://localhost:7766", "http://127.0.0.1:7766",
			"http://[::1]:7766",
		} {
			if got, err := read(map[string]string{config.PDPURL: url}); got != url || err != nil {
				t.Errorf("%s: %s gave %q, %v", mode, url, got, err)
			}
		}
		const plain = "http://pdp.example.test:7766"
		_, err := read(map[string]string{config.PDPURL: plain})
		if err == nil || !strings.HasPrefix(err.Error(), "PERMIT_PDP_URL must use https") {
			t.Errorf("%s: plain http to another machine gave %v", mode, err)
		}
		got, err := read(map[string]string{config.PDPURL: plain, config.AllowPlainHTTP: "true"})
		if got != plain || err != nil {
			t.Errorf("%s: plain http that is allowed gave %q, %v", mode, got, err)
		}

		// The API keys of another Permit API must not go to Permit's cloud unasked.
		_, err = read(map[string]string{config.APIURL: "https://permit.example.test"})
		if err == nil || err.Error() != "PERMIT_PDP_URL is not set, and has no default when"+
			" PERMIT_API_URL is not https://api.permit.io" {
			t.Errorf("%s: another Permit API without a PDP gave %v", mode, err)
		}
		got, err = read(map[string]string{config.APIURL: "https://api.permit.io/"})
		if got != "https://cloudpdp.api.permit.io" || err != nil {
			t.Errorf("%s: the default Permit API gave %q, %v", mode, got, err)
		}
	}
}

func TestGatewayJWKSURL(t *testing.T) {
	const plain = "http://gateway:8080/keys"
	for _, url := range []string{
		"", "https://gateway.example.test/keys", "http://localhost:8080/keys", plain,
	} {
		vars := valid()
		vars[config.GatewayJWKSURL] = url
		if url == plain {
			vars[config.AllowPlainHTTP] = "true"
		}
		if got, err := config.HTTP(getenv(vars)); err != nil || got.GatewayJWKSURL != url {
			t.Errorf("%q gave %q, %v", url, got.GatewayJWKSURL, err)
		}
	}
}

func TestRequireEnabled(t *testing.T) {
	for text, want := range map[string]bool{"": false, "false": false, "true": true} {
		vars := valid()
		vars[config.RequireEnabled] = text
		if got, err := config.HTTP(getenv(vars)); err != nil || got.RequireEnabled != want {
			t.Errorf("%q gave %t, %v", text, got.RequireEnabled, err)
		}
	}
	// It is a setting of the HTTP mode, so the other one does not mind a wrong one.
	vars := map[string]string{config.APIKey: "permit_key_FAKE", config.RequireEnabled: "planted"}
	if _, err := config.Stdio(getenv(vars)); err != nil {
		t.Errorf("stdio reads it: %v", err)
	}
}

func TestSwitchesFile(t *testing.T) {
	for _, path := range []string{"", "/etc/permit-mcp/switches.json", "switches.json"} {
		vars := valid()
		vars[config.SwitchesFile] = path
		if got, err := config.HTTP(getenv(vars)); err != nil || got.SwitchesFile != path {
			t.Errorf("%q gave %q, %v", path, got.SwitchesFile, err)
		}
	}
	// It is a setting of the HTTP mode, so the other one does not mind a wrong one.
	vars := map[string]string{config.APIKey: "permit_key_FAKE", config.SwitchesFile: " "}
	if _, err := config.Stdio(getenv(vars)); err != nil {
		t.Errorf("stdio reads it: %v", err)
	}
}

// The keys that plans are signed with in the tests, each as short as one may be.
const (
	planKey      = "permit_key_FAKE_plan_current_key"
	olderPlanKey = "permit_key_FAKE_plan_retired_key"
)

func TestValkeyURL(t *testing.T) {
	got, err := config.HTTP(getenv(valid()))
	if err != nil || got.ValkeyURL.Reveal() != "" {
		t.Errorf("without one it is %q, %v", got.ValkeyURL.Reveal(), err)
	}
	for _, url := range []string{
		"valkeys://valkey.example.test", "rediss://user:permit_key_FAKE@valkey.example.test:6380/2",
		"valkey://localhost:6379", "redis://127.0.0.1", "valkey://[::1]:6379/0",
	} {
		vars := valid()
		vars[config.ValkeyURL] = url
		if got, err = config.HTTP(getenv(vars)); err != nil || got.ValkeyURL.Reveal() != url {
			t.Errorf("%s gave %q, %v", url, got.ValkeyURL.Reveal(), err)
		}
	}

	vars := valid()
	vars[config.ValkeyURL] = "valkey://valkey.example.test"
	vars[config.AllowPlainHTTP] = "true"
	if _, err = config.HTTP(getenv(vars)); err != nil {
		t.Errorf("a network that is trusted gave %v", err)
	}
}

func TestPlanKeys(t *testing.T) {
	vars := valid()
	vars[config.ValkeyURL] = "valkeys://valkey.example.test"
	for text, want := range map[string][]string{
		"":                                  nil,
		planKey:                             {planKey},
		" " + planKey + ", " + olderPlanKey: {planKey, olderPlanKey},
	} {
		vars[config.PlanKeys] = text
		got, err := config.HTTP(getenv(vars))
		if err != nil {
			t.Errorf("%q: %v", text, err)
		}
		if keys := revealed(got.PlanKeys); !slices.Equal(keys, want) {
			t.Errorf("%q gave the keys %q, want %q", text, keys, want)
		}
	}
}

func revealed(secrets []logging.Secret) []string {
	var texts []string
	for _, secret := range secrets {
		texts = append(texts, secret.Reveal())
	}
	return texts
}

// TestSecrets checks that all that is secret in the settings can be hidden from the logs. A
// password can stand in an error without the rest of its URL.
func TestSecrets(t *testing.T) {
	vars := valid()
	vars[config.ValkeyURL] = "valkeys://user:permit_key_FAKE%2Fvalkey@valkey.example.test"
	vars[config.PlanKeys] = planKey + "," + olderPlanKey
	settings, err := config.HTTP(getenv(vars))
	if err != nil {
		t.Fatal(err)
	}
	got := revealed(settings.Secrets())
	want := []string{
		vars[config.ClientSecret], vars[config.ValkeyURL], "permit_key_FAKE/valkey",
		planKey, olderPlanKey,
	}
	if !slices.Equal(got, want) {
		t.Errorf("the secrets are %q, want %q", got, want)
	}
}

func TestAllowedClients(t *testing.T) {
	const address = "https://gateway.example.test/mcp/permit"
	for text, want := range map[string][]string{
		"app-one":            {"app-one"},
		"app-one, app-two\n": {"app-one", "app-two"},
		// Ids of apps look like this at Auth0 and Keycloak, or are a URL that describes the app.
		"aBcD0123efGh4567,my_app.v2,https://app.example.test/client.json?v=1": {
			"aBcD0123efGh4567", "my_app.v2", "https://app.example.test/client.json?v=1",
		},
	} {
		vars := valid()
		vars[config.AllowedClients], vars[config.ConnectURL] = text, address
		got, err := config.HTTP(getenv(vars))
		if err != nil {
			t.Errorf("%q: %v", text, err)
			continue
		}
		if clients := got.OAuth.Issuers[0].Clients; !slices.Equal(clients, want) ||
			got.OAuth.ConnectURL != address {
			t.Errorf("%q gave %q and %q", text, clients, got.OAuth.ConnectURL)
		}
	}
	got, err := config.HTTP(getenv(valid()))
	if err != nil || got.OAuth.Issuers[0].Clients != nil || got.OAuth.ConnectURL != "" {
		t.Errorf("without the settings: %q and %q, %v",
			got.OAuth.Issuers[0].Clients, got.OAuth.ConnectURL, err)
	}
	// They are settings of the HTTP mode, so the other one does not mind wrong ones.
	vars := map[string]string{
		config.APIKey: "permit_key_FAKE", config.AllowedClients: "*", config.ConnectURL: "*",
	}
	if _, err := config.Stdio(getenv(vars)); err != nil {
		t.Errorf("stdio reads them: %v", err)
	}
}

// TestAllowedClientsAreRefused has mistakes that would let in every app, or keep out one that is
// meant to get in.
func TestAllowedClientsAreRefused(t *testing.T) {
	const secret = "permit_key_FAKEsecret" //nolint:gosec // a fake key
	const list = "must be ids of apps, separated by commas"
	const address = "https://gateway.example.test/mcp/permit"
	for name, tt := range map[string]struct{ clients, address, variable, want string }{
		"white space":           {" ", address, config.AllowedClients, list},
		"a comma alone":         {",", address, config.AllowedClients, list},
		"an entry that is gone": {secret + ",", address, config.AllowedClients, list},
		"every app":             {"*", address, config.AllowedClients, list},
		"a pattern":             {secret + "-*", address, config.AllowedClients, list},
		"spaces between":        {secret + " app-two", address, config.AllowedClients, list},
		"semicolons between":    {secret + ";app-two", address, config.AllowedClients, list},
		"a JSON list":           {`["` + secret + `"]`, address, config.AllowedClients, list},
		"quotation marks":       {`"` + secret + `"`, address, config.AllowedClients, list},
		"beyond ASCII":          {secret + "\u00fc", address, config.AllowedClients, list},
		"no address":            {secret, "", config.ConnectURL, "is not set"},
		"plain http":            {secret, "http://gw.test", config.ConnectURL, "must use https"},
		"no URL":                {secret, secret, config.ConnectURL, "must be an http or https"},
		// The name of the list is probably misspelt, and every app would get in.
		"an address without a list": {
			"", address, config.ConnectURL, "needs " + config.AllowedClients,
		},
	} {
		vars := valid()
		vars[config.AllowedClients], vars[config.ConnectURL] = tt.clients, tt.address
		_, err := config.HTTP(getenv(vars))
		if err == nil || !strings.HasPrefix(err.Error(), tt.variable+" "+tt.want) {
			t.Errorf("%s: the error is %v, want one that %s %s", name, err, tt.variable, tt.want)
			continue
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "\n") {
			t.Errorf("%s: the error says a value, or more than one thing: %v", name, err)
		}
	}
}

// TestGetenv has settings that are set and empty, as a template leaves them whose value is missing.
// The server must not take the list of apps, the switch of MCP or the file of switches for one that
// is not set: every app, every organization or whoever is blocked would get in. An empty value of
// any other setting is none.
func TestGetenv(t *testing.T) {
	vars := valid()
	vars[config.AllowedClients], vars[config.ValkeyURL], vars[config.AllowPlainHTTP] = "", "", ""
	read := config.Getenv(func(name string) (string, bool) {
		value, set := vars[name]
		return value, set
	})
	if _, err := config.HTTP(read); err == nil ||
		!strings.HasPrefix(err.Error(), config.AllowedClients+" must be ids of apps") {
		t.Errorf("the error is %v", err)
	}
	delete(vars, config.AllowedClients)
	if got, err := config.HTTP(read); err != nil || got.OAuth.Issuers[0].Clients != nil ||
		got.MCPURL != vars[config.MCPURL] {
		t.Errorf("without the list: %+v, %v", got.OAuth, err)
	}
	vars[config.RequireEnabled] = ""
	if _, err := config.HTTP(read); err == nil ||
		err.Error() != config.RequireEnabled+" must be true or false" {
		t.Errorf("with an empty switch the error is %v", err)
	}
	delete(vars, config.RequireEnabled)
	if got, err := config.HTTP(read); err != nil || got.RequireEnabled {
		t.Errorf("without the switch: %t, %v", got.RequireEnabled, err)
	}
	vars[config.SwitchesFile] = ""
	if _, err := config.HTTP(read); err == nil ||
		err.Error() != config.SwitchesFile+" must be the path of a file" {
		t.Errorf("with an empty path the error is %v", err)
	}
	delete(vars, config.SwitchesFile)
	if got, err := config.HTTP(read); err != nil || got.SwitchesFile != "" {
		t.Errorf("without the file: %q, %v", got.SwitchesFile, err)
	}
}
