package oauth

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
)

// Config says which access tokens the server accepts. The errors about it name the setting, and
// never print its value.
type Config struct {
	// Resource is the URL of the MCP endpoint, exactly as clients use it. The audience of a token
	// must contain it, to the letter.
	Resource string
	// Issuers are the identity providers that sign the tokens.
	Issuers []Issuer
	// ConnectURL is where people connect their apps instead, when the server accepts only the
	// Clients of an issuer. Whoever comes another way is told so. It is set with Clients only.
	ConnectURL string
}

// Issuer is an identity provider whose tokens the server accepts.
type Issuer struct {
	// URL identifies the issuer, exactly as the iss claim of its tokens has it.
	URL string
	// JWKSURL is where the server fetches the signing keys. It is a setting of its own, because the
	// server may reach the issuer by another host name than clients do.
	JWKSURL string
	// Algorithms are the signature algorithms that the issuer signs with, such as RS256. There is
	// no default.
	Algorithms []string
	// PermitAudience is the audience of the Permit API at this issuer. A token for the Permit API
	// is refused, even when it is for this server too.
	PermitAudience string
	// Clients are the ids of the apps whose tokens are accepted. They are ids at this issuer, and
	// match to the letter. When it is nil the tokens of every app are.
	Clients []string
}

// validate returns an error that names the first bad setting.
func (c Config) validate() error {
	if !isPlainURL(c.Resource) {
		return errors.New("oauth: Resource " + wantPlainURL)
	}
	if len(c.Issuers) == 0 {
		return errors.New("oauth: Issuers is empty")
	}
	urls := map[string]bool{}
	for i, issuer := range c.Issuers {
		name := fmt.Sprintf("oauth: Issuers[%d].", i)
		if err := issuer.validate(name, c.Resource); err != nil {
			return err
		}
		if urls[issuer.URL] {
			return errors.New(name + "URL is the URL of an earlier issuer")
		}
		urls[issuer.URL] = true
	}
	listed := slices.ContainsFunc(c.Issuers, func(i Issuer) bool { return i.Clients != nil })
	if listed != (c.ConnectURL != "") {
		return errors.New("oauth: ConnectURL and the Clients of an issuer need each other")
	}
	if listed && !isPlainURL(c.ConnectURL) {
		return errors.New("oauth: ConnectURL " + wantPlainURL)
	}
	return nil
}

// validate returns an error that names the first bad setting, with name in front.
func (i Issuer) validate(name, resource string) error {
	if !isPlainURL(i.URL) {
		return errors.New(name + "URL " + wantPlainURL)
	}
	if !isPlainURL(i.JWKSURL) {
		return errors.New(name + "JWKSURL " + wantPlainURL)
	}
	if i.PermitAudience == "" || i.PermitAudience == resource {
		return errors.New(name + "PermitAudience must be set, and must differ from Resource")
	}
	if len(i.Algorithms) == 0 {
		return errors.New(name + "Algorithms is empty")
	}
	if err := CheckAlgorithms(i.Algorithms); err != nil {
		return errors.New(name + "Algorithms " + err.Error())
	}
	if i.Clients != nil && (len(i.Clients) == 0 || slices.Contains(i.Clients, "")) {
		return errors.New(name + "Clients is empty or has an empty entry")
	}
	return nil
}

// CheckAlgorithms returns an error when one of names is not a signature algorithm that the server
// supports. The error does not print it, and is meant to follow the name of the setting.
func CheckAlgorithms(names []string) error {
	for _, name := range names {
		// The shared secret of an HMAC algorithm could sign tokens too, so only algorithms with a
		// public key are supported.
		if _, ok := algorithms[name]; !ok {
			return errors.New("has an entry that is not one of RS256, RS384, RS512, PS256, PS384," +
				" PS512, ES256, ES384 and ES512")
		}
	}
	return nil
}

const wantPlainURL = "must be an http or https URL with a host, and without a user, a query or" +
	" a fragment"

func isPlainURL(text string) bool {
	u, err := url.Parse(text)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" &&
		u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}
