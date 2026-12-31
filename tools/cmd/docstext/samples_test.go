package main

import (
	"html"
	"strings"
	"testing"
)

// TestSamples keeps that the text has no sample that scans for secrets report, and that every other
// value stays as it is, so that a scan still finds a real secret. The values are put together here,
// so that no scan finds one in this file.
func TestSamples(t *testing.T) {
	header := func(token string) string {
		return `curl -H "Authorization: ` + "Bearer " + token + `" https://example.com/`
	}
	key := func(kind, content string) string {
		lines := []string{
			"key: |",
			"-----BEGIN " + kind + "-----",
			content,
			"-----END " + kind + "-----",
		}
		return strings.Join(lines, "\n  ")
	}
	const (
		ssh = "OPENSSH " + "PRIVATE KEY"
		cut = "b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAA"
	)
	tests := []struct {
		name string
		docs string
		want string // or nothing when it stays
	}{
		{"the name of a key", header("API_SECRET_KEY"), header("{API_SECRET_KEY}")},
		{"another name of a key", header("YOUR_API_KEY"), header("{YOUR_API_KEY}")},
		{"the name of a variable", header("permit_env_api_key"), header("{permit_env_api_key}")},
		{
			"a name in single quotes",
			"-H 'authorization: Bearer " + "API_SECRET_KEY' \\",
			"-H 'authorization: Bearer {API_SECRET_KEY}' \\",
		},
		{
			"a name in the text",
			"replace `API_SECRET_KEY`, `YOUR_API_KEY` and `permit_env_api_key`",
			"replace `{API_SECRET_KEY}`, `{YOUR_API_KEY}` and `{permit_env_api_key}`",
		},
		{"a name in brackets", header("<YOUR_API_KEY>"), ""},
		{"a name that is a variable of the shell", header("$PDP_API_KEY"), ""},
		{"a key that begins like a name", header("API_SECRET_KEY7q"), ""},
		{"a key that begins with a name", header("YOUR_API_KEY-" + "7q2xLm9Tb4VnRw8s"), ""},
		{"a key that begins in capitals", header("QZ_XK-" + "7q2xLm9Tb4VnRw8s"), ""},
		{"another name in capitals", header("QZXWV_UTSRQPONMLK"), ""},
		{"a key", header("permit_key_" + "FAKE7q2xLm9"), ""},

		{"the logins in C++", `{"johns-session", "janes-session"}`, `{"john", "jane"}`},
		{"the logins in Erlang", "`john-token` and `jane-token`", "`john` and `jane`"},
		{
			"the logins in Go",
			header("demo-john") + header("demo-jane"),
			header("john") + header("jane"),
		},
		{"the logins in Node.js", `["session-of-john", "session-of-jane"]`, `["john", "jane"]`},
		{"the password in Python", "-u 'john:only-for-this-test'", "-u 'john:pw'"},
		{
			"names that hold a login",
			"demo-johnson, john-tokens, bigjohn-token, only-for-this-tests, readonly-for-this-test",
			"",
		},

		{
			"a function that looks like a key",
			"`permitio_authzen:" + "evaluations/2` sends",
			"`evaluations/2` of `permitio_authzen` sends",
		},

		{
			"the place of a key", key("PRIVATE KEY", "[Your private key content]"),
			"key: |\n  [Your PRIVATE KEY, with its BEGIN and END lines]",
		},
		{
			"the first characters of a key", key(ssh, cut+"..."),
			"key: |\n  [Your " + ssh + ", with its BEGIN and END lines]",
		},
		{"more characters of a key", key(ssh, cut+"AAAABAAAAMwAAAAtzc2g..."), ""},
		{"a whole key", key(ssh, cut+"\n  AAAABAAAAMwAAAAtzc2g="), ""},
		{"a key behind its place", key(ssh, "[Your key]\n  "+cut), ""},
		{"a key in brackets", key("PRIVATE KEY", "[MIIEvQIBADANBgkqhkiG9w0BAQEFAASC]"), ""},
		{"the place of a certificate", key("CERTIFICATE", "[Your certificate content]"), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.want == "" {
				tt.want = tt.docs
			}
			exit, got, stderr := converted(t, page("Title",
				"<pre><code>"+html.EscapeString(tt.docs)+"</code></pre><p>"+filler))
			if exit != exitWritten || !strings.Contains(got, "\n```\n"+tt.want+"\n```\n") {
				t.Errorf("exit %d, %s\ngot:\n%s\nwant:\n%s", exit, stderr, got, tt.want)
			}
		})
	}
}
