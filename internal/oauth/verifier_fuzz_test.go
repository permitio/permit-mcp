package oauth

import (
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/permitio/permit-mcp/v2/internal/logging"
)

// FuzzVerify signs any header and any claims with a key of the second issuer. What the server
// accepts has to be an access token for it by the reading of this test too, which does not use the
// code of the server.
func FuzzVerify(f *testing.F) {
	env := newEnvironment(f, testConfig())
	const (
		header = `{"alg":"ES256","typ":"at+jwt","kid":"ec-1"}`
		rest   = `"iss":"https://two.example.test/","sub":"u","azp":"c","exp":9999999999`
		claims = `{"aud":"https://mcp.example.test/mcp",` + rest + `}`
	)
	for _, seed := range [][2]string{
		{header, claims},
		{header, `{"aud":["a","https://mcp.example.test/mcp"],` + rest + `}`},
		{header, `{"aud":["https://permit-api.example.test","https://mcp.example.test/mcp"],` +
			rest + `}`},
		{header, `{"aud":"https://mcp.example.test/mcp/",` + rest + `}`},
		{header, strings.Replace(claims, `"azp"`, `"cnf":{},"typ":"ID","azp"`, 1)},
		{header, strings.Replace(claims, `"exp"`, `"nbf":9999999999,"exp"`, 1)},
		{header, strings.Replace(claims, `"exp"`, `"nbf":1e300,"exp"`, 1)},
		{header, strings.Replace(claims, `"exp":`, `"exp":1,"exp":-`, 1)},
		{`{"alg":"none","typ":"JWT","kid":"ec-1"}`, claims},
		{`{"alg":"ES256","typ":"JWT","kid":"ec-1","crit":["b64"],"b64":false}`, claims},
		{"null", "null"},
	} {
		f.Add(seed[0], seed[1])
	}
	refusals := []error{
		errMalformedToken, errIssuer, errAlgorithm, errUnknownKey, errCriticalHeader,
		errNotAccessToken, errBoundToken, errAudience, errPermitAudience, errSubject, errClient,
		jwt.ErrTokenSignatureInvalid, jwt.ErrTokenExpired, jwt.ErrTokenNotValidYet,
		errNoExpiry,
	}
	f.Fuzz(func(t *testing.T, header, claims string) {
		signed := segment(header) + "." + segment(claims)
		signature, err := jwt.SigningMethodES256.Sign(signed, env.ec)
		if err != nil {
			t.Fatal(err)
		}
		token := signed + "." + base64.RawURLEncoding.EncodeToString(signature)
		caller, err := env.server.verify(t.Context(), logging.NewSecret(token))
		if err != nil {
			if caller != nil || !slices.ContainsFunc(refusals, func(refusal error) bool {
				return errors.Is(err, refusal)
			}) {
				t.Errorf("the caller is %v and the error is %v", caller, err)
			}
			return
		}

		parts := strings.Split(token, ".")
		gotHeader, got := decode(t, parts[0]), decode(t, parts[1])
		if gotHeader["alg"] != "ES256" || gotHeader["kid"] != ecKeyID || gotHeader["crit"] != nil {
			t.Errorf("a token with the header %v was accepted", gotHeader)
		}
		audience, ok := got["aud"].([]any)
		if !ok {
			audience = []any{got["aud"]}
		}
		if !slices.Contains(audience, any(testResource)) ||
			slices.Contains(audience, any(testPermitAudience)) {
			t.Errorf("a token for %v was accepted", audience)
		}
		now := float64(time.Now().Unix())
		skew := clockSkew.Seconds() + 1
		if expiry, ok := got["exp"].(float64); !ok || expiry < now-skew {
			t.Errorf("a token that expired at %v was accepted", got["exp"])
		}
		if start, ok := got["nbf"].(float64); ok && start > now+skew {
			t.Errorf("a token that starts at %v was accepted", got["nbf"])
		}
		if got["iss"] != otherIssuer || got["sub"] != caller.Subject || caller.Subject == "" ||
			got["cnf"] != nil || (got["typ"] != nil && got["typ"] != "Bearer") {
			t.Errorf("a token with the claims %v was accepted", got)
		}
	})
}
