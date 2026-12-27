package oauth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"math/big"
	"net/http"
	"slices"
	"sync"
	"time"
)

const (
	// keysFreshFor is how long keys are used before they are fetched again.
	keysFreshFor = 10 * time.Minute
	// keysUsableFor is how long keys are still used when they cannot be fetched again. It bounds
	// how long a key that the issuer withdrew can be trusted.
	keysUsableFor = time.Hour
	// refreshEvery keeps tokens with made up key IDs from flooding the issuer with requests.
	refreshEvery = 10 * time.Second
	fetchTimeout = 5 * time.Second
	// maxKeySetBytes bounds the memory that an answer of the issuer can take.
	maxKeySetBytes = 1 << 20
	minRSABits     = 2048
	// maxRSABits bounds the work of checking a signature, which anyone can ask for.
	maxRSABits = 8192
)

var (
	errUnknownKey      = errors.New("oauth: the issuer has no such signing key")
	errKeysUnavailable = errors.New("oauth: the signing keys of the issuer are unavailable")
)

// algorithms maps every signature algorithm that is supported for access tokens to the kind of key
// that it takes.
var algorithms = map[string]string{
	"RS256": "RSA", "RS384": "RSA", "RS512": "RSA",
	"PS256": "RSA", "PS384": "RSA", "PS512": "RSA",
	"ES256": "P-256", "ES384": "P-384", "ES512": "P-521",
}

// gatewayAlgorithms are the same for the token of a gateway.
var gatewayAlgorithms = map[string]string{"EdDSA": "Ed25519"}

// curves are the curves of the EC keys that are read.
var curves = map[string]elliptic.Curve{
	"P-256": elliptic.P256(), "P-384": elliptic.P384(), "P-521": elliptic.P521(),
}

// signingKey is a public key of the issuer that can verify signatures.
type signingKey struct {
	kid    string
	alg    string // The only algorithm of the key, or empty when the issuer names none.
	kind   string // "RSA" or the name of the curve.
	public crypto.PublicKey
}

// keySet caches the signing keys that an issuer publishes. It is safe for concurrent use.
type keySet struct {
	url    string
	client *http.Client
	logger *slog.Logger
	// algorithms are the only ones that the set has keys for: algorithms or gatewayAlgorithms.
	algorithms map[string]string
	timeout    time.Duration // How long a fetch may take.

	// refreshing is a lock that a waiter can leave. It guards triedAt and triedErr.
	refreshing chan struct{}
	triedAt    time.Time // When the last fetch ended.
	triedErr   error     // What the last fetch returned.

	// mu guards keys and fetchedAt. It is never held during a fetch.
	mu        sync.RWMutex
	keys      []signingKey
	fetchedAt time.Time // When the last successful fetch ended.
}

// newKeySet returns the key set of an issuer of access tokens.
func newKeySet(url string, client *http.Client, logger *slog.Logger) *keySet {
	own := *client
	// The URL is configured, and the keys must come from exactly there.
	own.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &keySet{
		url: url, client: &own, logger: logger, algorithms: algorithms, timeout: fetchTimeout,
		refreshing: make(chan struct{}, 1),
	}
}

// find returns the public key that has the key ID kid and fits alg, of the type that package jwt
// takes for alg. The error wraps errKeysUnavailable when the keys could not be fetched, and is
// errUnknownKey when the issuer has no such key.
func (s *keySet) find(ctx context.Context, kid, alg string) (crypto.PublicKey, error) {
	// Fresh keys are returned without waiting for a refresh that another request makes.
	if key := s.cached(kid, alg, keysFreshFor); key != nil {
		return key, nil
	}
	// While one request refreshes the keys, no other one waits that has a key it can still use.
	if key := s.cached(kid, alg, keysUsableFor); key != nil && len(s.refreshing) > 0 {
		return key, nil
	}
	err := s.refresh(ctx)
	if key := s.cached(kid, alg, keysUsableFor); key != nil {
		return key, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errKeysUnavailable, err)
	}
	return nil, errUnknownKey
}

// cached returns the key that fits, unless the keys are older than maxAge. Every key that was
// read has a key ID, so an empty kid fits none.
func (s *keySet) cached(kid, alg string, maxAge time.Duration) crypto.PublicKey {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if time.Since(s.fetchedAt) > maxAge {
		return nil
	}
	for _, key := range s.keys {
		// An algorithm that is not supported has no kind, so no key fits it.
		if key.kid == kid && key.kind == s.algorithms[alg] && (key.alg == "" || key.alg == alg) {
			return key.public
		}
	}
	return nil
}

// refresh fetches the keys, unless that was tried within refreshEvery, in which case it returns
// what the last try returned. Callers who wait for a fetch therefore share its result.
func (s *keySet) refresh(ctx context.Context) error {
	select {
	case s.refreshing <- struct{}{}:
		defer func() { <-s.refreshing }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if time.Since(s.triedAt) < refreshEvery {
		return s.triedErr
	}

	// Other requests wait for this fetch, so it goes on when the client of this one hangs up.
	fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.timeout)
	defer cancel()
	keys, err := s.fetch(fetchCtx)
	s.triedAt, s.triedErr = time.Now(), err
	if err != nil {
		s.logger.WarnContext(fetchCtx, "could not fetch the signing keys", "error", err)
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys, s.fetchedAt = keys, s.triedAt
	return nil
}

func (s *keySet) fetch(ctx context.Context) ([]signingKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.url, nil)
	if err != nil {
		return nil, fmt.Errorf("request the key set: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request the key set: %w", err)
	}
	// Nothing is lost when closing a body that was read fails.
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("request the key set: status %d", resp.StatusCode)
	}
	// One byte more than the limit is read, to tell a longer answer from one of that size.
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxKeySetBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read the key set: %w", err)
	}
	if len(data) > maxKeySetBytes {
		return nil, fmt.Errorf("read the key set: longer than %d bytes", maxKeySetBytes)
	}
	return parseKeys(data, s.algorithms)
}

// jsonWebKey holds the members of a JWK (RFC 7517 and 7518) that are read.
type jsonWebKey struct {
	Kty string `json:"kty"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

// parseKeys reads a JWK set. A key that cannot be used with one of the supported algorithms is
// skipped, as an issuer may publish keys for other purposes. A set without a usable key is an
// error, so that it replaces no good keys.
func parseKeys(data []byte, supported map[string]string) ([]signingKey, error) {
	var set struct {
		Keys []json.RawMessage `json:"keys"`
	}
	if err := json.Unmarshal(data, &set); err != nil {
		return nil, fmt.Errorf("parse the key set: %w", err)
	}
	kinds := slices.Collect(maps.Values(supported))
	var keys []signingKey
	for _, raw := range set.Keys {
		// Each key is read by itself, so that a member of a wrong type spoils only its key.
		var k jsonWebKey
		if json.Unmarshal(raw, &k) != nil || k.Kid == "" || (k.Use != "" && k.Use != "sig") {
			continue
		}
		key := signingKey{kid: k.Kid, alg: k.Alg}
		var ok bool
		switch k.Kty {
		case "RSA":
			key.kind = k.Kty
			key.public, ok = k.rsaKey()
		case "EC":
			key.kind = k.Crv
			key.public, ok = k.ecKey()
		case "OKP":
			key.kind = k.Crv
			key.public, ok = k.ed25519Key()
		}
		if ok && slices.Contains(kinds, key.kind) {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil, errors.New("parse the key set: no usable signing key")
	}
	return keys, nil
}

func (k *jsonWebKey) rsaKey() (*rsa.PublicKey, bool) {
	n, errN := base64.RawURLEncoding.DecodeString(k.N)
	e, errE := base64.RawURLEncoding.DecodeString(k.E)
	if errN != nil || errE != nil || len(e) > 4 {
		return nil, false
	}
	modulus := new(big.Int).SetBytes(n)
	exponent := new(big.Int).SetBytes(e).Int64()
	if modulus.BitLen() < minRSABits || modulus.BitLen() > maxRSABits ||
		exponent < 3 || exponent%2 == 0 || exponent > math.MaxInt32 {
		return nil, false
	}
	return &rsa.PublicKey{N: modulus, E: int(exponent)}, true
}

func (k *jsonWebKey) ecKey() (*ecdsa.PublicKey, bool) {
	curve, known := curves[k.Crv]
	if !known {
		return nil, false
	}
	x, errX := base64.RawURLEncoding.DecodeString(k.X)
	y, errY := base64.RawURLEncoding.DecodeString(k.Y)
	// RFC 7518 wants each coordinate at the full length of the curve.
	size := (curve.Params().BitSize + 7) / 8
	if errX != nil || errY != nil || len(x) != size || len(y) != size {
		return nil, false
	}
	// 4 marks an uncompressed point. Parsing it checks that it is on the curve.
	key, err := ecdsa.ParseUncompressedPublicKey(curve, append(append([]byte{4}, x...), y...))
	return key, err == nil
}

func (k *jsonWebKey) ed25519Key() (ed25519.PublicKey, bool) {
	x, err := base64.RawURLEncoding.DecodeString(k.X)
	return x, k.Crv == "Ed25519" && err == nil && len(x) == ed25519.PublicKeySize
}
