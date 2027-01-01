package main

import "regexp"

// samples are the values that only show where a key or a login goes, but that the default rules of
// gitleaks report. The text has something else in their place, so that no scan needs an exception.
// Each is replaced on every page, as the code on one page uses the login of the app on another.
// When a scan reports a new sample, add it here and convert the docs again.
var samples = []struct {
	value *regexp.Regexp
	text  string
}{
	// The name of a key that the reader fills in, in braces as in {proj_id}. With <> and a quote,
	// the rules take it for an assignment, and miss a real secret right behind it.
	{
		regexp.MustCompile(`\bBearer (API_SECRET_KEY|YOUR(?:_[A-Z]+)+|permit_env_api_key)(["'])`),
		"Bearer {$1}$2",
	},
	// The text that says what to replace, for the names that its pages have in headers only.
	{regexp.MustCompile("`(API_SECRET_KEY|YOUR_API_KEY|permit_env_api_key)`"), "`{$1}`"},
	// The logins of the example apps. The rules skip a token with less than 8 characters.
	{regexp.MustCompile(`\b(john|jane)(?:s-session|-token)\b`), "$1"},
	{regexp.MustCompile(`\b(?:demo|session-of)-(john|jane)\b`), "$1"},
	// Their password. The rules need three characters. They also skip a word such as test, but then
	// they can miss a real login right before it.
	{regexp.MustCompile(`\bonly-for-this-test\b`), "pw"},
	// A function of the SDK for Erlang.
	{regexp.MustCompile("`(permitio_authzen):(evaluations/2)`"), "`$2` of `$1`"},
	// The place of a private key, with a name in brackets or with the first characters, which are
	// the same in each OpenSSH key without a passphrase.
	{
		regexp.MustCompile(`-----BEGIN ([A-Z ]*PRIVATE KEY)-----\s+` +
			`(?:\[Your [A-Za-z ]+\]|b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAA\.\.\.)\s+` +
			`-----END [A-Z ]*PRIVATE KEY-----`),
		"[Your $1, with its BEGIN and END lines]",
	},
}

func withoutSamples(text string) string {
	for _, sample := range samples {
		text = sample.value.ReplaceAllString(text, sample.text)
	}
	return text
}
