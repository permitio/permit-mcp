package oauth

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"testing"
)

// FuzzParseKeys reads any text as a key set. Every key that is returned has to be safe to use.
func FuzzParseKeys(f *testing.F) {
	ec := ecJWK(f, "ec", ecKey(f, elliptic.P256()))
	f.Add(keySetJSON(f, rsaJWK("rsa"), ec))
	f.Add(keySetJSON(f, with(ec, "crv", "P-521"), with(ec, "x", ""), nil, 5))
	f.Add(keySetJSON(f, edJWK("ed", edKey(f))))
	for _, body := range []string{"", "null", `{"keys":null}`, `{"keys":[{"kty":"RSA"}]}`} {
		f.Add([]byte(body))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		keys, err := parseKeys(data, algorithms)
		if (err == nil) != (len(keys) > 0) {
			t.Fatalf("parseKeys returned %d keys and the error %v", len(keys), err)
		}
		ofGateway, _ := parseKeys(data, gatewayAlgorithms)
		for _, key := range ofGateway {
			public, ok := key.public.(ed25519.PublicKey)
			if !ok || len(public) != 32 || key.kid == "" {
				t.Errorf("the key %q of a gateway is a %T", key.kid, key.public)
			}
		}
		for _, key := range keys {
			if key.kid == "" {
				t.Error("a key has no kid")
			}
			switch public := key.public.(type) {
			case *rsa.PublicKey:
				if public.N.BitLen() < 2048 || public.E < 3 || public.E%2 == 0 {
					t.Errorf("an RSA key of %d bits and exponent %d", public.N.BitLen(), public.E)
				}
			case *ecdsa.PublicKey:
				// Bytes fails for a point that is not on the curve of the key.
				if _, err := public.Bytes(); err != nil {
					t.Errorf("an EC key: %v", err)
				}
			default:
				t.Errorf("a key of type %T", public)
			}
		}
	})
}
