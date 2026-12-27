package oauth

import (
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

// TestNewRefuses starts the server with one bad setting at a time. The error has to name the
// setting, and must not print its value, which can be a secret in the wrong place.
func TestNewRefuses(t *testing.T) {
	issuer := func(change func(*Issuer)) func(*Config) {
		return func(c *Config) { change(&c.Issuers[1]) }
	}
	algorithms := func(names ...string) func(*Config) {
		return issuer(func(i *Issuer) { i.Algorithms = names })
	}
	tests := []struct {
		name   string
		change func(*Config)
		want   string
	}{
		{"no resource", func(c *Config) { c.Resource = "" }, "Resource"},
		{"a relative resource", func(c *Config) { c.Resource = "/leak" }, "Resource"},
		{"another scheme", func(c *Config) { c.Resource = "ftp://leak.test/mcp" }, "Resource"},
		{"a resource without a host", func(c *Config) { c.Resource = "https:///leak" }, "Resource"},
		{"no URL", func(c *Config) { c.Resource = "https://leak.test/%zz" }, "Resource"},
		{"a user", func(c *Config) { c.Resource = "https://leak@mcp.test/mcp" }, "Resource"},
		{"a query", func(c *Config) { c.Resource = "https://mcp.test/mcp?leak=1" }, "Resource"},
		{
			"a bare question mark",
			func(c *Config) { c.Resource = "https://leak.test/?" },
			"Resource",
		},
		{"a fragment", func(c *Config) { c.Resource = "https://mcp.test/mcp#leak" }, "Resource"},
		{"no issuer", func(c *Config) { c.Issuers = nil }, "Issuers"},
		{"no issuer URL", issuer(func(i *Issuer) { i.URL = "" }), "Issuers[1].URL"},
		{"a bad issuer URL", issuer(func(i *Issuer) { i.URL = "leak" }), "Issuers[1].URL"},
		{
			"the same issuer twice",
			issuer(func(i *Issuer) { i.URL = testIssuer }), "Issuers[1].URL",
		},
		{"no JWKS URL", issuer(func(i *Issuer) { i.JWKSURL = "" }), "Issuers[1].JWKSURL"},
		{
			"a password in the JWKS URL",
			issuer(func(i *Issuer) { i.JWKSURL = "https://user:leak@idp.test/keys" }),
			"Issuers[1].JWKSURL",
		},
		{
			"no Permit audience",
			issuer(func(i *Issuer) { i.PermitAudience = "" }), "Issuers[1].PermitAudience",
		},
		{
			"the resource as the Permit audience",
			issuer(func(i *Issuer) { i.PermitAudience = testResource }),
			"Issuers[1].PermitAudience",
		},
		{"no algorithm", algorithms(), "Issuers[1].Algorithms"},
		{"an empty algorithm", algorithms(""), "Issuers[1].Algorithms"},
		{"an unknown algorithm", algorithms("ES256", "leak"), "Issuers[1].Algorithms"},
		{"an algorithm in lower case", algorithms("es256"), "Issuers[1].Algorithms"},
		{"none", algorithms("ES256", "none"), "Issuers[1].Algorithms"},
		{"EdDSA", algorithms("ES256", "EdDSA"), "Issuers[1].Algorithms"},
		{"HS256", algorithms("HS256"), "Issuers[1].Algorithms"},
		{"HS384", algorithms("ES256", "HS384"), "Issuers[1].Algorithms"},
		{"HS512", algorithms("HS512"), "Issuers[1].Algorithms"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			config := testConfig()
			tt.change(&config)
			server, err := New(config, &http.Client{}, slog.New(slog.DiscardHandler))
			if err == nil || server != nil {
				t.Fatalf("New returned %v and the error %v", server, err)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("the error does not name %s: %v", tt.want, err)
			}
			for _, value := range []string{leak, "example.test", "mcp.test", "HS", "none", "Ed"} {
				if strings.Contains(err.Error(), value) {
					t.Errorf("the error prints %q: %v", value, err)
				}
			}
		})
	}
}

func TestNewNeedsAClientAndALogger(t *testing.T) {
	if _, err := New(testConfig(), nil, slog.New(slog.DiscardHandler)); err == nil {
		t.Error("New took no HTTP client")
	}
	if _, err := New(testConfig(), &http.Client{}, nil); err == nil {
		t.Error("New took no logger")
	}
}
