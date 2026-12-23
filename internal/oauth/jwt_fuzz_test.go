package oauth

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/logging"
)

// FuzzParseUnverified reads any text as a token. What is read has to be what the token holds, and
// an error has to be one of the fixed ones, which hold nothing of the token.
func FuzzParseUnverified(f *testing.F) {
	good := compact(testHeader, testClaims)
	for _, token := range []string{
		"", ".", "..", "...", "a.b.c", good, good + ".x",
		compact("null", "null"), compact(`{"alg":"none"}`, `{"exp":1e999}`),
		compact(testHeader, testClaims+" {}"), compact(testHeader, `{"sub":"a","sub":"b"}`),
		strings.Repeat("A", maxTokenBytes+1),
	} {
		f.Add(token)
	}
	fixed := []string{
		errMalformedToken.Error(),
		errMalformedToken.Error() + ": no claims",
		fmt.Sprintf("%v: longer than %d bytes", errMalformedToken, maxTokenBytes),
	}
	f.Fuzz(func(t *testing.T, token string) {
		header, claims, err := ParseUnverified(logging.NewSecret(token))
		if err != nil {
			if !errors.Is(err, errMalformedToken) || !slices.Contains(fixed, err.Error()) {
				t.Errorf("the error of %q is %v", token, err)
			}
			if header != nil || claims != nil {
				t.Errorf("an error came with the header %v and the claims %v", header, claims)
			}
			return
		}
		parts := strings.Split(token, ".")
		if len(token) > maxTokenBytes || len(parts) != 3 {
			t.Fatalf("a token of %d bytes and %d parts was read", len(token), len(parts))
		}
		if _, ok := header["alg"].(string); !ok || len(claims) == 0 {
			t.Errorf("the header is %v and the claims are %v", header, claims)
		}
		if want := decode(t, parts[0]); !reflect.DeepEqual(header, want) {
			t.Errorf("the header is %v, but the token holds %v", header, want)
		}
		if want := decode(t, parts[1]); !reflect.DeepEqual(map[string]any(claims), want) {
			t.Errorf("the claims are %v, but the token holds %v", claims, want)
		}
	})
}

// decode reads a part of a token without the library that ParseUnverified uses.
func decode(t *testing.T, part string) map[string]any {
	t.Helper()
	data, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		t.Fatalf("a part that is not base64 was read: %v", err)
	}
	var object map[string]any
	if err := json.Unmarshal(data, &object); err != nil {
		t.Fatalf("a part that is no JSON object was read: %v", err)
	}
	return object
}
