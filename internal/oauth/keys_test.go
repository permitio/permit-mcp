package oauth

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

const keysURL = "https://idp.example.test/keys"

// rsaPrivateKey is shared by the tests of the binary, as an RSA key takes long to make.
var rsaPrivateKey = sync.OnceValue(func() *rsa.PrivateKey {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return key
})

func rsaKey() *rsa.PublicKey {
	return &rsaPrivateKey().PublicKey
}

func ecKey(t testing.TB, curve elliptic.Curve) *ecdsa.PublicKey {
	t.Helper()
	key, err := ecdsa.GenerateKey(curve, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &key.PublicKey
}

// jwk is a key as the issuer publishes it.
type jwk = map[string]any

func b64(data []byte) string {
	return base64.RawURLEncoding.EncodeToString(data)
}

func rsaJWK(kid string) jwk {
	key := rsaKey()
	e := big.NewInt(int64(key.E)).Bytes()
	return jwk{"kty": "RSA", "kid": kid, "n": b64(key.N.Bytes()), "e": b64(e)}
}

// coordinates returns x and y of an EC key, each of the full length of its curve.
func coordinates(t testing.TB, key *ecdsa.PublicKey) (x, y []byte) {
	t.Helper()
	point, err := key.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	size := len(point) / 2
	return point[1 : 1+size], point[1+size:]
}

func ecJWK(t testing.TB, kid string, key *ecdsa.PublicKey) jwk {
	t.Helper()
	x, y := coordinates(t, key)
	return jwk{"kty": "EC", "kid": kid, "crv": key.Curve.Params().Name, "x": b64(x), "y": b64(y)}
}

// with returns a copy of key with one field changed. A nil value removes the field.
func with(key jwk, field string, value any) jwk {
	changed := maps.Clone(key)
	changed[field] = value
	if value == nil {
		delete(changed, field)
	}
	return changed
}

func keySetJSON(t testing.TB, keys ...any) []byte {
	t.Helper()
	data, err := json.Marshal(map[string]any{"keys": keys})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// keyServer stands in for the server that publishes the keys. Its fields say how it answers.
type keyServer struct {
	mu     sync.Mutex
	body   []byte
	status int
	delay  time.Duration
	hang   bool
	hits   int
}

func (k *keyServer) set(change func()) {
	k.mu.Lock()
	defer k.mu.Unlock()
	change()
}

func (k *keyServer) requests() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.hits
}

func (k *keyServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	k.mu.Lock()
	k.hits++
	body, status, delay, hang := k.body, k.status, k.delay, k.hang
	k.mu.Unlock()
	if r.Method != http.MethodGet || r.Header.Get("Accept") != "application/json" {
		status = http.StatusBadRequest
	}
	if hang {
		<-r.Context().Done()
		// To return would send an empty answer, which can still reach a client that is leaving.
		panic(http.ErrAbortHandler)
	}
	time.Sleep(delay)
	if status != 0 {
		w.WriteHeader(status)
	}
	// A client that stops reading makes the write fail, which the test of the client sees.
	_, _ = w.Write(body)
}

// logs collects what a keySet logs.
type logs struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buffer.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buffer.String()
}

func (l *logs) warnings() int {
	return strings.Count(l.String(), `"level":"WARN"`)
}

// testKeys returns a keySet that fetches from handler. It has to be called in a synctest bubble.
func testKeys(t *testing.T, handler http.Handler) (*keySet, *logs) {
	t.Helper()
	log := &logs{}
	client := httptest.NewTestServer(t, handler).Client()
	return newKeySet(keysURL, client, slog.New(slog.NewJSONHandler(log, nil))), log
}

// find asks for a key that has to be there.
func find(t *testing.T, s *keySet, kid, alg string) crypto.PublicKey {
	t.Helper()
	key, err := s.find(t.Context(), kid, alg)
	if err != nil {
		t.Fatalf("find(%q, %q): %v", kid, alg, err)
	}
	return key
}

// refuse asks for a key that must not be returned. The error has to hold each of the texts.
func refuse(t *testing.T, s *keySet, kid, alg string, want error, texts ...string) {
	t.Helper()
	key, err := s.find(t.Context(), kid, alg)
	if !errors.Is(err, want) || key != nil {
		t.Fatalf("find(%q, %q) = %v, %v; want %v", kid, alg, key, err, want)
	}
	for _, text := range texts {
		if !strings.Contains(err.Error(), text) {
			t.Errorf("the error of find(%q, %q) does not say %q: %v", kid, alg, text, err)
		}
	}
}

func TestFindKeys(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p256, p384, p521 := ecKey(t, elliptic.P256()), ecKey(t, elliptic.P384()),
			ecKey(t, elliptic.P521())
		s, _ := testKeys(t, &keyServer{body: keySetJSON(t,
			rsaJWK("rsa"), ecJWK(t, "p256", p256), ecJWK(t, "p384", p384), ecJWK(t, "p521", p521),
		)})
		for _, alg := range []string{"RS256", "RS384", "RS512", "PS256", "PS384", "PS512"} {
			got, ok := find(t, s, "rsa", alg).(*rsa.PublicKey)
			if !ok || !got.Equal(rsaKey()) {
				t.Errorf("the key of %s is %v", alg, got)
			}
		}
		for _, tt := range []struct {
			kid, alg string
			want     *ecdsa.PublicKey
		}{{"p256", "ES256", p256}, {"p384", "ES384", p384}, {"p521", "ES512", p521}} {
			got, ok := find(t, s, tt.kid, tt.alg).(*ecdsa.PublicKey)
			if !ok || !got.Equal(tt.want) {
				t.Errorf("the key of %s is %v", tt.alg, got)
			}
		}
	})
}

func TestFindRefusesKeysThatDoNotFit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _ := testKeys(t, &keyServer{body: keySetJSON(t,
			rsaJWK("rsa"),
			with(rsaJWK("only-rs256"), "alg", "RS256"),
			with(rsaJWK("encrypt"), "use", "enc"),
			ecJWK(t, "p256", ecKey(t, elliptic.P256())),
			ecJWK(t, "p384", ecKey(t, elliptic.P384())),
		)})
		find(t, s, "only-rs256", "RS256")
		for _, tt := range []struct{ kid, alg string }{
			{"", "RS256"},
			{"other", "RS256"},
			{"only-rs256", "RS384"},
			{"encrypt", "RS256"},
			{"p384", "ES256"},
			{"p256", "RS256"},
			{"rsa", "ES256"},
			{"rsa", "HS256"},
			{"rsa", "none"},
			{"rsa", ""},
		} {
			refuse(t, s, tt.kid, tt.alg, errUnknownKey)
		}
	})
}

// TestFindPicksTheKeyThatFits has two keys with one kid, of which only the second can verify.
func TestFindPicksTheKeyThatFits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		signing := ecKey(t, elliptic.P256())
		s, _ := testKeys(t, &keyServer{body: keySetJSON(t,
			with(ecJWK(t, "one", ecKey(t, elliptic.P256())), "use", "enc"),
			with(ecJWK(t, "one", signing), "use", "sig"),
		)})
		if got := find(t, s, "one", "ES256"); !signing.Equal(got) {
			t.Errorf("the key is %v", got)
		}
	})
}

func TestFindCachesKeys(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &keyServer{body: keySetJSON(t, rsaJWK("one"))}
		s, _ := testKeys(t, p)
		find(t, s, "one", "RS256")
		time.Sleep(keysFreshFor)
		find(t, s, "one", "RS256")
		if got := p.requests(); got != 1 {
			t.Fatalf("fresh keys took %d requests, want 1", got)
		}
		time.Sleep(time.Nanosecond)
		find(t, s, "one", "RS256")
		if got := p.requests(); got != 2 {
			t.Fatalf("stale keys took %d requests, want 2", got)
		}
	})
}

func TestFindPicksUpARotatedKey(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &keyServer{body: keySetJSON(t, rsaJWK("old"))}
		s, _ := testKeys(t, p)
		find(t, s, "old", "RS256")
		p.set(func() { p.body = keySetJSON(t, rsaJWK("new")) })
		time.Sleep(refreshEvery)
		find(t, s, "new", "RS256")
		// The issuer no longer has the old key, so neither has the cache.
		refuse(t, s, "old", "RS256", errUnknownKey)
	})
}

func TestFindFetchesOnceForManyCallers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &keyServer{body: keySetJSON(t, rsaJWK("one")), delay: time.Second}
		s, _ := testKeys(t, p)
		var callers sync.WaitGroup
		for i := range 100 {
			callers.Go(func() {
				_, err := s.find(t.Context(), strings.Repeat("x", i+1), "RS256")
				if !errors.Is(err, errUnknownKey) {
					t.Errorf("the error is %v", err)
				}
			})
		}
		callers.Wait()
		if got := p.requests(); got != 1 {
			t.Fatalf("100 callers took %d requests, want 1", got)
		}
	})
}

// TestFindLimitsRefreshes counts the time between two fetches from the end of the first.
func TestFindLimitsRefreshes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &keyServer{body: keySetJSON(t, rsaJWK("one")), delay: 3 * time.Second}
		s, _ := testKeys(t, p)
		refuse(t, s, "a", "RS256", errUnknownKey)
		refuse(t, s, "b", "RS256", errUnknownKey)
		time.Sleep(refreshEvery - time.Nanosecond)
		refuse(t, s, "c", "RS256", errUnknownKey)
		if got := p.requests(); got != 1 {
			t.Fatalf("within the limit there were %d requests, want 1", got)
		}
		time.Sleep(time.Nanosecond)
		refuse(t, s, "d", "RS256", errUnknownKey)
		if got := p.requests(); got != 2 {
			t.Fatalf("after the limit there were %d requests, want 2", got)
		}
	})
}

func TestFindWhileTheIssuerIsDown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &keyServer{body: keySetJSON(t, rsaJWK("one"))}
		s, log := testKeys(t, p)
		find(t, s, "one", "RS256")
		p.set(func() { p.status = http.StatusInternalServerError })

		time.Sleep(keysUsableFor)
		find(t, s, "one", "RS256")
		if got := log.warnings(); got != 1 {
			t.Fatalf("one failed refresh made %d warnings: %s", got, log)
		}
		for _, part := range []string{
			`"msg":"could not fetch the signing keys"`, `"error":"`, "500",
		} {
			if !strings.Contains(log.String(), part) {
				t.Errorf("the warning lacks %q: %s", part, log)
			}
		}
		// Within the limit the stored result is reused, without a request or a warning.
		time.Sleep(time.Nanosecond)
		refuse(t, s, "one", "RS256", errKeysUnavailable, "500")
		// The kid comes from the token, so neither the error nor the log holds it.
		_, err := s.find(t.Context(), "secret-kid", "RS256")
		if !errors.Is(err, errKeysUnavailable) || strings.Contains(err.Error(), "secret-kid") ||
			strings.Contains(log.String(), "secret-kid") {
			t.Errorf("the error is %v and the log is %s", err, log)
		}
		if p.requests() != 2 || log.warnings() != 1 {
			t.Errorf("there were %d requests and %d warnings", p.requests(), log.warnings())
		}
		time.Sleep(refreshEvery)
		refuse(t, s, "one", "RS256", errKeysUnavailable)
		if p.requests() != 3 || log.warnings() != 2 {
			t.Errorf("there were %d requests and %d warnings", p.requests(), log.warnings())
		}

		// The issuer is back.
		p.set(func() { p.status = 0 })
		time.Sleep(refreshEvery)
		find(t, s, "one", "RS256")
	})
}

func TestFindWhileTheIssuerIsDownFromTheStart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &keyServer{status: http.StatusNotFound, body: keySetJSON(t, rsaJWK("one"))}
		s, _ := testKeys(t, p)
		refuse(t, s, "one", "RS256", errKeysUnavailable)
		refuse(t, s, "one", "RS256", errKeysUnavailable)
		if got := p.requests(); got != 1 {
			t.Errorf("there were %d requests, want 1", got)
		}
	})
}

func TestFindWhileTheIssuerNeverAnswers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &keyServer{body: keySetJSON(t, rsaJWK("one"))}
		s, _ := testKeys(t, p)
		find(t, s, "one", "RS256")
		time.Sleep(refreshEvery)
		p.set(func() { p.hang = true })
		start := time.Now()
		var caller sync.WaitGroup
		caller.Go(func() {
			_, err := s.find(t.Context(), "other", "RS256")
			if !errors.Is(err, errKeysUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("the error is %v", err)
			}
			if got := time.Since(start); got != fetchTimeout {
				t.Errorf("the fetch ended after %v, want %v", got, fetchTimeout)
			}
		})
		synctest.Wait()

		find(t, s, "one", "RS256")
		if got := time.Since(start); got != 0 {
			t.Errorf("a fresh key took %v", got)
		}
		// A caller can stop waiting for the fetch of another.
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		_, err := s.find(ctx, "other", "RS256")
		if !errors.Is(err, errKeysUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("the error of the waiter is %v", err)
		}
		if got := time.Since(start); got != time.Second {
			t.Errorf("the waiter left after %v", got)
		}
		caller.Wait()
	})
}

// TestFindWithAUsableKeyDoesNotWait has a stranger start a fetch that hangs, when the keys are no
// longer fresh.
func TestFindWithAUsableKeyDoesNotWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &keyServer{body: keySetJSON(t, rsaJWK("one"))}
		s, _ := testKeys(t, p)
		find(t, s, "one", "RS256")
		time.Sleep(keysFreshFor + time.Second)
		p.set(func() { p.hang = true })
		var stranger sync.WaitGroup
		stranger.Go(func() { _, _ = s.find(t.Context(), "made-up", "RS256") })
		synctest.Wait()

		start := time.Now()
		find(t, s, "one", "RS256")
		if got := time.Since(start); got != 0 {
			t.Errorf("a usable key took %v", got)
		}
		stranger.Wait()
	})
}

func TestFindFetchesForOthersWhenACallerLeaves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &keyServer{body: keySetJSON(t, rsaJWK("one")), delay: time.Second}
		s, log := testKeys(t, p)
		ctx, cancel := context.WithCancel(t.Context())
		var callers sync.WaitGroup
		callers.Go(func() { _, _ = s.find(ctx, "one", "RS256") })
		synctest.Wait()
		callers.Go(func() {
			if _, err := s.find(t.Context(), "one", "RS256"); err != nil {
				t.Errorf("the other caller got %v", err)
			}
		})
		synctest.Wait()
		cancel()
		callers.Wait()
		if p.requests() != 1 || log.warnings() != 0 {
			t.Errorf("there were %d requests and %d warnings", p.requests(), log.warnings())
		}
	})
}

func TestFindLimitsTheSizeOfTheAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		body := keySetJSON(t, rsaJWK("one"))
		body = append(body, bytes.Repeat([]byte(" "), maxKeySetBytes-len(body))...)
		s, _ := testKeys(t, &keyServer{body: body})
		find(t, s, "one", "RS256")

		s, _ = testKeys(t, &keyServer{body: append(body, ' ')})
		refuse(t, s, "one", "RS256", errKeysUnavailable, "longer than")
	})
}

// TestFindReadsNoMoreThanTheLimit counts what a server gets rid of that never stops writing.
func TestFindReadsNoMoreThanTheLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const most = 16
		var sent atomic.Int64
		s, _ := testKeys(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			for chunk := make([]byte, maxKeySetBytes); sent.Load() < most; sent.Add(1) {
				if _, err := w.Write(chunk); err != nil {
					return
				}
			}
		}))
		refuse(t, s, "one", "RS256", errKeysUnavailable, "longer than")
		synctest.Wait()
		if got := sent.Load(); got == most {
			t.Errorf("the server got rid of %d times the limit", got)
		}
	})
}

func TestFindFollowsNoRedirect(t *testing.T) {
	for _, target := range []string{"/moved", "https://other.example.test/moved"} {
		t.Run(target, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				moved := &keyServer{body: keySetJSON(t, rsaJWK("one"))}
				mux := http.NewServeMux()
				mux.Handle("/moved", moved)
				mux.Handle("/keys", http.RedirectHandler(target, http.StatusFound))
				server := httptest.NewTestServer(t, mux)
				client := server.Client()
				s := newKeySet(keysURL, client, slog.New(slog.DiscardHandler))

				refuse(t, s, "one", "RS256", errKeysUnavailable, "302")
				if got := moved.requests(); got != 0 {
					t.Errorf("%d requests followed the redirect", got)
				}
				if client.CheckRedirect != nil {
					t.Error("the client of the caller was changed")
				}
			})
		})
	}
}

func TestFindKeepsGoodKeysAfterABrokenAnswer(t *testing.T) {
	for _, body := range []string{"", "<html>", `{}`, `{"keys":[]}`, `{"keys":[{"kty":"oct"}]}`} {
		t.Run(body, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := &keyServer{body: keySetJSON(t, rsaJWK("one"))}
				s, log := testKeys(t, p)
				find(t, s, "one", "RS256")
				p.set(func() { p.body = []byte(body) })
				time.Sleep(keysFreshFor + time.Second)
				find(t, s, "one", "RS256")
				if p.requests() != 2 || log.warnings() != 1 {
					t.Errorf("there were %d requests and %d warnings", p.requests(), log.warnings())
				}
			})
		})
	}
}

// failing is a transport that gets no answer.
type failing struct{ err error }

func (f failing) RoundTrip(*http.Request) (*http.Response, error) { return nil, f.err }

// TestFindQuotesNothing checks that the log says why the keys could not be fetched, and nothing of
// what the other side sent. The text of an error of net/http or of encoding/json can have that,
// such as the status text of a proxy.
func TestFindQuotesNothing(t *testing.T) {
	garbage := httptest.NewTestServer(t, &keyServer{body: []byte("planted")})
	for says, transport := range map[string]http.RoundTripper{
		"request the key set: no valid HTTP answer":            failing{errors.New("planted")},
		"parse the key set: it is no JSON with a list of keys": garbage.Client().Transport,
	} {
		log := new(logs)
		s := newKeySet(keysURL, &http.Client{Transport: transport},
			slog.New(slog.NewJSONHandler(log, nil)))
		refuse(t, s, "one", "RS256", errKeysUnavailable, says)
		if got := log.String(); !strings.Contains(got, `"error":"`+says+`"`) {
			t.Errorf("the log is %s", got)
		}
	}
}

// Each case differs from a key that is read in one thing.
func TestParseKeysSkipsKeysThatCannotBeUsed(t *testing.T) {
	p256 := ecKey(t, elliptic.P256())
	x, y := coordinates(t, p256)
	offCurve := slices.Clone(y)
	offCurve[len(offCurve)-1] ^= 1
	modulus := func(bits int) string {
		return b64(new(big.Int).SetBit(big.NewInt(1), bits-1, 1).Bytes())
	}
	rsaGood, ecGood := rsaJWK("bad"), ecJWK(t, "bad", p256)
	// Its coordinates decode to the right length even with a character too many after them.
	p384 := ecKey(t, elliptic.P384())
	ec384 := ecJWK(t, "bad", p384)
	x384, y384 := coordinates(t, p384)
	exponent := func(e ...byte) jwk { return with(rsaGood, "e", b64(e)) }
	tests := []struct {
		name string
		key  any
	}{
		{"for encryption", with(rsaGood, "use", "enc")},
		{"a use that is a number", with(rsaGood, "use", 5)},
		{"no kid", with(rsaGood, "kid", nil)},
		{"a kid that is a number", with(rsaGood, "kid", 5)},
		{"an entry that is null", nil},
		{"an entry that is a string", "key"},
		{"no key type", with(rsaGood, "kty", nil)},
		{"a symmetric key", with(rsaGood, "kty", "oct")},
		{"an unknown key type", with(ecGood, "kty", "OKP")},
		{"an Ed25519 key", edJWK("bad", edKey(t))},
		{"an unknown curve", with(ecGood, "crv", "secp256k1")},
		{"n that is not base64url", with(rsaGood, "n", modulus(4096)+"=")},
		{"e that is not base64url", with(rsaGood, "e", "AQAB!")},
		{"no n", with(rsaGood, "n", nil)},
		{"a modulus of 2047 bits", with(rsaGood, "n", modulus(2047))},
		{"a modulus of 8193 bits", with(rsaGood, "n", modulus(8193))},
		{"no exponent", with(rsaGood, "e", nil)},
		{"the exponent 1", exponent(1)},
		{"an even exponent", exponent(1, 0, 0)},
		{"an exponent of five bytes", exponent(0, 0, 1, 0, 1)},
		{"an exponent over 2^31-1", exponent(0x80, 0, 0, 1)},
		{"x that is not base64url", with(ec384, "x", b64(x384)+"=")},
		{"y that is not base64url", with(ec384, "y", b64(y384)+"=")},
		{"a point off its curve", with(ecGood, "y", b64(offCurve))},
		{"a short x", with(ecGood, "x", b64(x[1:]))},
		{"a padded x", with(ecGood, "x", b64(append([]byte{0}, x...)))},
		{
			"x and y of the wrong lengths that add up",
			with(with(ecGood, "x", b64(x[:31])), "y", b64(append([]byte{x[31]}, y...))),
		},
		{"the wrong curve", with(ecGood, "crv", "P-384")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			keys, err := parseKeys(keySetJSON(t, tt.key, rsaJWK("good")), algorithms)
			if err != nil || len(keys) != 1 || keys[0].kid != "good" {
				t.Errorf("parseKeys returned %v, %v; want the good key only", keys, err)
			}
		})
	}
}

// TestParseKeysOfAGateway wants Ed25519 keys and no other.
func TestParseKeysOfAGateway(t *testing.T) {
	private := edKey(t)
	good := edJWK("bad", private)
	x := private[ed25519.SeedSize:]
	public := ed25519.PublicKey(x)
	for name, key := range map[string]jwk{
		"an RSA key":                rsaJWK("bad"),
		"an EC key":                 ecJWK(t, "bad", ecKey(t, elliptic.P256())),
		"no kid":                    with(good, "kid", nil),
		"for encryption":            with(good, "use", "enc"),
		"no curve":                  with(good, "crv", nil),
		"the curve X25519":          with(good, "crv", "X25519"),
		"another key type":          with(good, "kty", "EC"),
		"no x":                      with(good, "x", nil),
		"x that is padded":          with(good, "x", b64(x)+"="),
		"x that is not base64url":   with(good, "x", "!"),
		"x of 31 bytes":             with(good, "x", b64(x[1:])),
		"x of 33 bytes":             with(good, "x", b64(append([]byte{0}, x...))),
		"the length of a P-256 key": with(good, "x", b64(append(x, x...))),
	} {
		data := keySetJSON(t, key, edJWK("good", private))
		keys, err := parseKeys(data, gatewayAlgorithms)
		if err != nil || len(keys) != 1 || keys[0].kid != "good" ||
			!public.Equal(keys[0].public) {
			t.Errorf("%s: parseKeys returned %v, %v; want the good key only", name, keys, err)
		}
	}
}

func TestParseKeysReads(t *testing.T) {
	longest := new(big.Int).SetBit(big.NewInt(1), 8191, 1).Bytes()
	for name, key := range map[string]jwk{
		"a modulus of 8192 bits": with(rsaJWK("one"), "n", b64(longest)),
		"a key for signatures":   with(rsaJWK("one"), "use", "sig"),
		"the exponent 3":         with(rsaJWK("one"), "e", b64([]byte{3})),
		"the exponent 2^31-1":    with(rsaJWK("one"), "e", b64([]byte{0x7f, 0xff, 0xff, 0xff})),
	} {
		if keys, err := parseKeys(keySetJSON(t, key), algorithms); err != nil || len(keys) != 1 {
			t.Errorf("%s: parseKeys returned %v, %v", name, keys, err)
		}
	}
}

func TestParseKeysRefuses(t *testing.T) {
	for _, body := range []string{"", "keys", "[]", "null", `{}`, `{"keys":{}}`, `{"keys":[]}`} {
		if keys, err := parseKeys([]byte(body), algorithms); err == nil || keys != nil {
			t.Errorf("parseKeys(%q) = %v, %v; want an error", body, keys, err)
		}
	}
}
