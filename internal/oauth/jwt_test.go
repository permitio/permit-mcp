package oauth

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/logging"
)

// segment encodes a part of a compact JWT.
func segment(text string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(text))
}

// compact puts together a compact JWT from the JSON of its header and claims. No check is made of
// its signature, which is not one.
func compact(header, claims string) string {
	return segment(header) + "." + segment(claims) + "." + segment("signature")
}

// Each case that is refused differs from a token that is read in one thing.
const (
	testHeader = `{"alg":"RS256","kid":"key-1","typ":"JWT"}`
	testClaims = `{"sub":"user-1"}`
)

func TestParseUnverified(t *testing.T) {
	token := compact(testHeader, `{"iss":"https://issuer.test","sub":"user-1","exp":1}`)

	header, claims, err := ParseUnverified(logging.NewSecret(token))
	if err != nil {
		t.Fatal(err)
	}
	if header["alg"] != "RS256" || header["kid"] != "key-1" {
		t.Errorf("the header is %v", header)
	}
	// An expired token is still read: nothing is verified here.
	if claims["iss"] != "https://issuer.test" || claims["sub"] != "user-1" {
		t.Errorf("the claims are %v", claims)
	}
}

// TestParseUnverifiedSize reads a token of exactly maxTokenBytes and refuses one that is a byte
// longer.
func TestParseUnverifiedSize(t *testing.T) {
	// The signature makes up the size. A base64 text is never one byte longer than a multiple of
	// four, so spaces are added to the claims until both signatures can be decoded.
	var head string
	for claims := testClaims; ; claims += " " {
		head = segment(testHeader) + "." + segment(claims) + "."
		if (maxTokenBytes-len(head))%4 > 1 {
			break
		}
	}
	longest := head + strings.Repeat("A", maxTokenBytes-len(head))
	if _, _, err := ParseUnverified(logging.NewSecret(longest)); err != nil {
		t.Errorf("a token of %d bytes: %v", len(longest), err)
	}
	_, _, err := ParseUnverified(logging.NewSecret(longest + "A"))
	if !errors.Is(err, errMalformedToken) || !strings.Contains(err.Error(), "longer than") {
		t.Errorf("a token of %d bytes: %v, want one that is too long", len(longest)+1, err)
	}
}

func TestParseUnverifiedRefuses(t *testing.T) {
	good := compact(testHeader, testClaims)
	header, claims := segment(testHeader), segment(testClaims)
	signature := segment("signature")
	tests := []struct {
		name, token string
	}{
		{"empty", ""},
		{"one part", header},
		{"two parts", header + "." + claims},
		{"four parts", good + ".x"},
		{"five parts, as an encrypted token has", good + ".x.y"},
		{"a header that is not base64", "!" + good},
		{"claims that are not base64", header + ".!" + claims + "." + signature},
		{"a signature that is not base64", header + "." + claims + ".!"},
		{"padded base64", header + "." + claims + "=." + signature},
		{"a line break", good[:4] + "\n" + good[4:]},
		{"a header that is not JSON", compact("header", testClaims)},
		{"a header that is an array", compact(`["RS256"]`, testClaims)},
		{"a header that is null", compact("null", testClaims)},
		{"a header without an algorithm", compact(`{"typ":"JWT"}`, testClaims)},
		{"an algorithm that is no string", compact(`{"alg":256}`, testClaims)},
		{"an algorithm that does not exist", compact(`{"alg":"XX999"}`, testClaims)},
		{"claims that are not JSON", compact(testHeader, "claims")},
		{"claims that are an array", compact(testHeader, `["user-1"]`)},
		{"claims that are null", compact(testHeader, "null")},
		{"no claim", compact(testHeader, "{}")},
		{"claims with text after the object", compact(testHeader, testClaims+" {}")},
		{"a number too large to read", compact(testHeader, `{"exp":1e999}`)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotHeader, gotClaims, err := ParseUnverified(logging.NewSecret(tt.token))
			if !errors.Is(err, errMalformedToken) {
				t.Fatalf("the error is %v, want %v", err, errMalformedToken)
			}
			// An error is logged, so it holds nothing of the token.
			if strings.Contains(err.Error(), "1e999") || strings.Contains(err.Error(), "user-1") {
				t.Errorf("the error holds text of the token: %v", err)
			}
			if gotHeader != nil || gotClaims != nil {
				t.Errorf("it returned the header %v and the claims %v", gotHeader, gotClaims)
			}
		})
	}
}
