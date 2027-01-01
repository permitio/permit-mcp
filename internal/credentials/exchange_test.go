package credentials

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/permitio/permit-mcp/v2/internal/credentials/httpcall"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

const (
	mcpURL      = "https://mcp.test/mcp"
	apiAudience = "https://api.permit.test"
	fakeSecret  = "permit_key_FAKEclient_secret" //nolint:gosec // a fake
)

func goodIssuer() Issuer {
	return Issuer{ //nolint:gosec // fake values
		URL:           "https://idp.test/realms/a",
		TokenEndpoint: "https://idp.test/token",
		ClientID:      "mcp-server",
		ClientSecret:  logging.NewSecret(fakeSecret),
		Audience:      apiAudience,
	}
}

func TestNewExchangeRefuses(t *testing.T) {
	endpoint := func(value string) func(*ExchangeConfig) {
		return func(c *ExchangeConfig) { c.Issuers[0].TokenEndpoint = value }
	}
	tests := map[string]func(*ExchangeConfig){
		"no MCP URL": func(c *ExchangeConfig) { c.MCPURL = "" },
		"no issuer":  func(c *ExchangeConfig) { c.Issuers = nil },
		"an issuer twice": func(c *ExchangeConfig) {
			c.Issuers = append(c.Issuers, goodIssuer())
		},
		"no issuer URL": func(c *ExchangeConfig) { c.Issuers[0].URL = "" },
		"no endpoint":   endpoint(""),
		"no client id":  func(c *ExchangeConfig) { c.Issuers[0].ClientID = "" },
		"no secret": func(c *ExchangeConfig) {
			c.Issuers[0].ClientSecret = logging.Secret{}
		},
		"no audience":             func(c *ExchangeConfig) { c.Issuers[0].Audience = "" },
		"the MCP URL as audience": func(c *ExchangeConfig) { c.Issuers[0].Audience = mcpURL },
		"not a URL":               endpoint("http://[::1/permit_key_FAKEendpoint"),
		"no scheme":               endpoint("permit_key_FAKEendpoint.test/token"),
		"another scheme":          endpoint("ftp://permit_key_FAKEendpoint.test"),
		"no host":                 endpoint("https:///permit_key_FAKEendpoint"),
		"only a port":             endpoint("https://:443/permit_key_FAKEendpoint"),
		"opaque":                  endpoint("https:permit_key_FAKEendpoint"),
		"a user":                  endpoint("https://permit_key_FAKE@idp.test/token"),
		"a fragment":              endpoint("https://idp.test/token#permit_key_FAKE"),
		"an empty fragment":       endpoint("https://permit_key_FAKEendpoint.test/token#"),
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			config := ExchangeConfig{MCPURL: mcpURL, Issuers: []Issuer{goodIssuer()}}
			change(&config)
			_, err := NewExchange(config, &http.Client{})
			if err == nil {
				t.Fatal("the configuration was accepted")
			}
			if strings.Contains(err.Error(), "FAKE") {
				t.Errorf("the error shows a configured value: %v", err)
			}
		})
	}
	config := ExchangeConfig{MCPURL: mcpURL, Issuers: []Issuer{goodIssuer()}}
	if _, err := NewExchange(config, nil); err == nil {
		t.Error("no HTTP client was accepted")
	}
	if _, err := NewExchange(config, &http.Client{}); err != nil {
		t.Errorf("a good configuration was refused: %v", err)
	}
}

const (
	// signingKey signs the tokens with HS512, whose key an Exchange never has.
	signingKey = "permit_key_FAKEsigning_key_of_the_stand_in_identity_provider_0123456789"
	// marker is in the body of every error answer, and must be in no error.
	marker = "permit_key_FAKEmarker"
)

// provider is a stand-in for an identity provider that exchanges tokens.
type provider struct {
	t        *testing.T
	issuer   string
	clientID string
	secret   string
	server   *httptest.Server

	mu     sync.Mutex
	count  int
	minted []string
	form   url.Values
	// claims changes the claims of the token that is minted.
	claims func(jwt.MapClaims)
	// reply changes the fields of the answer.
	reply func(map[string]any)
	// respond answers in place of the provider.
	respond http.HandlerFunc
	// hold delays the answer until it is closed.
	hold chan struct{}
}

func newProvider(t *testing.T, name string) *provider {
	t.Helper()
	p := &provider{
		t:        t,
		issuer:   "https://idp.test/realms/" + name,
		clientID: "mcp-server-" + name,
		secret:   fakeSecret + "_" + name,
	}
	p.server = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.server.Close)
	return p
}

func (p *provider) config() Issuer {
	return Issuer{
		URL:           p.issuer,
		TokenEndpoint: p.server.URL + "/token",
		ClientID:      p.clientID,
		ClientSecret:  logging.NewSecret(p.secret),
		Audience:      apiAudience,
	}
}

func (p *provider) serve(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	p.count++
	respond, hold := p.respond, p.hold
	p.mu.Unlock()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return
	}
	if hold != nil {
		<-hold
	}
	if respond != nil {
		respond(w, r)
		return
	}
	form, err := url.ParseQuery(string(body))
	content, _, contentErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
	subject := jwt.MapClaims{}
	if err == nil {
		_, err = jwt.ParseWithClaims(form.Get("subject_token"), subject,
			func(*jwt.Token) (any, error) { return []byte(signingKey), nil })
	}
	const accessToken = "urn:ietf:params:oauth:token-type:access_token" //nolint:gosec // a name
	want := url.Values{
		"grant_type":           {"urn:ietf:params:oauth:grant-type:token-exchange"},
		"client_id":            {p.clientID},
		"client_secret":        {p.secret},
		"subject_token":        {form.Get("subject_token")},
		"subject_token_type":   {accessToken},
		"requested_token_type": {accessToken},
		"audience":             {apiAudience},
	}
	if err != nil || contentErr != nil || r.Method != http.MethodPost || r.URL.RawQuery != "" ||
		content != "application/x-www-form-urlencoded" ||
		r.Header.Get("Accept") != "application/json" || !reflect.DeepEqual(form, want) {
		p.t.Errorf("the provider got a bad request: %s %s %v", r.Method, r.URL, err)
		http.Error(w, marker, http.StatusBadRequest)
		return
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	p.form = form
	claims := jwt.MapClaims{
		"iss": p.issuer,
		"sub": subject["sub"],
		"aud": apiAudience,
		"azp": p.clientID,
		"exp": time.Now().Add(time.Hour).Unix(),
		"jti": len(p.minted),
	}
	if p.claims != nil {
		p.claims(claims)
	}
	token := sign(p.t, claims)
	p.minted = append(p.minted, token)
	answer := map[string]any{
		"access_token":      token,
		"issued_token_type": accessToken,
		"token_type":        "Bearer",
		"expires_in":        3600,
	}
	if p.reply != nil {
		p.reply(answer)
	}
	writeJSON(p.t, w, answer)
}

func (p *provider) requests() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.count
}

func (p *provider) tokens() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.minted...)
}

// last returns the token that was minted last.
func (p *provider) last() string {
	tokens := p.tokens()
	if len(tokens) == 0 {
		return ""
	}
	return tokens[len(tokens)-1]
}

// caller returns a caller who signed in at the provider, with a token that lasts for ttl.
func (p *provider) caller(subject string, ttl time.Duration) *oauth.Caller {
	expires := time.Now().Add(ttl)
	token := sign(p.t, jwt.MapClaims{
		"iss": p.issuer, "sub": subject, "aud": mcpURL, "exp": expires.Unix(),
	})
	return &oauth.Caller{
		Issuer: p.issuer, Subject: subject, ExpiresAt: expires, Token: logging.NewSecret(token),
	}
}

func sign(t *testing.T, claims jwt.MapClaims) string {
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS512, claims).SignedString([]byte(signingKey))
	if err != nil {
		t.Error(err)
	}
	return token
}

func writeJSON(t *testing.T, w http.ResponseWriter, value any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(value); err != nil {
		t.Log(err)
	}
}

func exchangeConfig(providers ...*provider) ExchangeConfig {
	config := ExchangeConfig{MCPURL: mcpURL}
	for _, p := range providers {
		config.Issuers = append(config.Issuers, p.config())
	}
	return config
}

func newExchange(t *testing.T, providers ...*provider) *Exchange {
	t.Helper()
	// The client of one server reaches the others too. It is closed with its server.
	exchange, err := NewExchange(exchangeConfig(providers...), providers[0].server.Client())
	if err != nil {
		t.Fatal(err)
	}
	return exchange
}

// exchanged asks for the token of caller, which must be given.
func exchanged(t *testing.T, e *Exchange, caller *oauth.Caller) string {
	t.Helper()
	token, err := e.Token(t.Context(), caller)
	if err != nil {
		t.Fatal(err)
	}
	return token.Reveal()
}

func TestExchangeSendsTheRequest(t *testing.T) {
	p := newProvider(t, "a")
	e := newExchange(t, p)
	caller := p.caller("user-1", time.Hour)

	got := exchanged(t, e, caller)
	if got != p.last() || got == caller.Token.Reveal() {
		t.Errorf("the credential is not the token of the provider")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	names := slices.Sorted(maps.Keys(p.form))
	want := []string{
		"audience", "client_id", "client_secret", "grant_type", "requested_token_type",
		"subject_token", "subject_token_type",
	}
	if !slices.Equal(names, want) || p.form.Get("subject_token") != caller.Token.Reveal() {
		t.Errorf("the form has the fields %v", names)
	}
}

// noLeak fails when the error or a print of the configuration shows a secret.
func noLeak(
	t *testing.T,
	e *Exchange,
	err error,
	caller *oauth.Caller,
	providers ...*provider,
) {
	t.Helper()
	secrets := []string{marker, signingKey, fakeSecret}
	if caller != nil && caller.Token.Reveal() != "" {
		secrets = append(secrets, caller.Token.Reveal())
	}
	config := exchangeConfig(providers...)
	for _, p := range providers {
		secrets = append(secrets, p.tokens()...)
	}
	texts := []string{err.Error()}
	// The lock, because an exchange may still be running.
	e.mu.Lock()
	for _, value := range []any{e, e.issuers, config, &config, config.Issuers, caller} {
		texts = append(texts,
			fmt.Sprintf("%v", value), fmt.Sprintf("%+v", value), fmt.Sprintf("%#v", value))
	}
	e.mu.Unlock()
	for _, text := range texts {
		for _, secret := range secrets {
			if strings.Contains(text, secret) {
				t.Errorf("a secret is shown in %q", text)
			}
		}
	}
}

// fails asks for the token of caller, which must fail with want and without a secret.
func fails(
	t *testing.T,
	e *Exchange,
	caller *oauth.Caller,
	want error,
	providers ...*provider,
) (message string) {
	t.Helper()
	token, err := e.Token(t.Context(), caller)
	if !errors.Is(err, want) || token.Reveal() != "" {
		t.Fatalf("got a credential %t, the error %v; want %v", token.Reveal() != "", err, want)
	}
	noLeak(t, e, err, caller, providers...)
	return err.Error()
}

func setClaim(name string, value any) func(jwt.MapClaims) {
	return func(claims jwt.MapClaims) {
		if value == nil {
			delete(claims, name)
			return
		}
		claims[name] = value
	}
}

func setField(name string, value any) func(map[string]any) {
	return func(answer map[string]any) {
		if value == nil {
			delete(answer, name)
			return
		}
		answer[name] = value
	}
}

func TestExchangeRefusesTheAnswer(t *testing.T) {
	past := time.Now().Add(-time.Minute).Unix()
	other := "permit_key_FAKEother"
	tests := []struct {
		name, word string
		claims     func(jwt.MapClaims)
		reply      func(map[string]any)
	}{
		{name: "another sub", word: "sub", claims: setClaim("sub", other)},
		{name: "no sub", word: "sub", claims: setClaim("sub", nil)},
		{name: "another iss", word: "iss", claims: setClaim("iss", other)},
		{name: "no iss", word: "iss", claims: setClaim("iss", nil)},
		{name: "another audience", word: "aud", claims: setClaim("aud", other)},
		{name: "no aud", word: "aud", claims: setClaim("aud", nil)},
		{name: "aud of a wrong type", word: "aud", claims: setClaim("aud", 7)},
		{
			name:   "the MCP URL too",
			word:   "aud",
			claims: setClaim("aud", []string{apiAudience, mcpURL}),
		},
		{name: "expired", word: "exp", claims: setClaim("exp", past)},
		{name: "no exp", word: "exp", claims: setClaim("exp", nil)},
		{name: "exp of a wrong type", word: "exp", claims: setClaim("exp", "later")},
		{name: "another azp", word: "azp", claims: setClaim("azp", other)},
		{name: "azp of a wrong type", word: "azp", claims: setClaim("azp", 7)},
		{
			name: "another client_id", word: "client_id",
			claims: func(c jwt.MapClaims) { delete(c, "azp"); c["client_id"] = other },
		},
		{
			name:   "a right azp, another client_id",
			word:   "client_id",
			claims: setClaim("client_id", other),
		},
		{name: "no azp and no client_id", word: "azp", claims: setClaim("azp", nil)},
		{
			name: "no issued_token_type", word: "issued_token_type",
			reply: setField("issued_token_type", nil),
		},
		{
			name: "another issued_token_type", word: "issued_token_type",
			reply: setField("issued_token_type", "urn:ietf:params:oauth:token-type:refresh_token"),
		},
		{name: "no token_type", word: "token_type", reply: setField("token_type", nil)},
		{name: "another token_type", word: "token_type", reply: setField("token_type", "N_A")},
		{name: "no access_token", word: "access_token", reply: setField("access_token", nil)},
		{name: "not a JWT", word: "access_token", reply: setField("access_token", other)},
		{
			name: "a long JWT", word: "access_token: oauth: malformed token: longer than",
			claims: setClaim("groups", strings.Repeat("g", 16<<10)),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProvider(t, "a")
			p.claims, p.reply = tt.claims, tt.reply
			err := fails(t, newExchange(t, p), p.caller("user-1", time.Hour), ErrRefused, p)
			if !strings.Contains(err, tt.word) || strings.Contains(err, other) {
				t.Errorf("the error must name %s and not its value: %s", tt.word, err)
			}
		})
	}
}

func TestExchangeAcceptsTheAnswer(t *testing.T) {
	tests := []struct {
		name   string
		claims func(jwt.MapClaims)
		reply  func(map[string]any)
	}{
		{name: "aud as a string", claims: setClaim("aud", apiAudience)},
		{name: "aud as a list", claims: setClaim("aud", []string{"account", apiAudience})},
		{
			name:   "only client_id",
			claims: func(c jwt.MapClaims) { delete(c, "azp"); c["client_id"] = "mcp-server-a" },
		},
		{name: "azp and client_id", claims: setClaim("client_id", "mcp-server-a")},
		{name: "bearer in lower case", reply: setField("token_type", "bearer")},
		{
			name: "a refresh and an ID token",
			reply: func(answer map[string]any) {
				answer["refresh_token"] = "permit_key_FAKErefresh"
				answer["id_token"] = "permit_key_FAKEid"
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newProvider(t, "a")
			p.claims, p.reply = tt.claims, tt.reply
			if got := exchanged(
				t,
				newExchange(t, p),
				p.caller("user-1", time.Hour),
			); got != p.last() {
				t.Error("the credential is not the token of the provider")
			}
		})
	}
}

// TestAnswerKeepsNoOtherToken shows that a refresh or ID token has nowhere to go.
func TestAnswerKeepsNoOtherToken(t *testing.T) {
	var fields []string
	for field := range reflect.TypeFor[answer]().Fields() {
		fields = append(fields, field.Tag.Get("json"))
	}
	want := []string{"access_token", "issued_token_type", "token_type"}
	if !slices.Equal(fields, want) {
		t.Errorf("the answer has the fields %v", fields)
	}
}

func TestExchangeRefusesAnAnswerThatIsNotJSON(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newProvider(t, "a")
		p.respond = func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, marker)
		}
		said := fails(t, newExchange(t, p), p.caller("user-1", time.Hour), ErrUnavailable, p)
		if !strings.HasSuffix(said, ": the answer to the token exchange is not JSON") {
			t.Errorf("the error is %s", said)
		}
	})
}

func TestExchangeStatuses(t *testing.T) {
	tests := []struct {
		status int
		want   error
		kept   bool // so that the next call does not ask again
	}{
		{http.StatusBadRequest, ErrRefused, true},
		{http.StatusForbidden, ErrRefused, true},
		{http.StatusUnauthorized, ErrUnavailable, true},
		{http.StatusTooManyRequests, ErrUnavailable, true},
		{http.StatusInternalServerError, ErrUnavailable, false},
		{http.StatusCreated, ErrUnavailable, false},
		{http.StatusFound, ErrUnavailable, false},
		{http.StatusTemporaryRedirect, ErrUnavailable, false},
	}
	for _, tt := range tests {
		t.Run(http.StatusText(tt.status), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// The target of the redirects must receive nothing: a 307 resends the secret.
				target := newProvider(t, "target")
				p := newProvider(t, "a")
				p.respond = func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Location", target.server.URL+"/token")
					w.WriteHeader(tt.status)
					_, _ = io.WriteString(w, `{"error":"`+marker+`"}`)
				}
				e, caller := newExchange(t, p), p.caller("user-1", time.Hour)
				err := fails(t, e, caller, tt.want, p)
				says := ": the token exchange was answered with status " + strconv.Itoa(tt.status)
				if tt.status == http.StatusUnauthorized {
					// It can be about either, and does not say about which.
					says = ": status 401: the client id or secret of this server, or the token of" +
						" the caller, was not accepted"
				}
				if !strings.HasSuffix(err, says) {
					t.Errorf("the error is %s, want one that ends in %q", err, says)
				}
				fails(t, e, caller, tt.want, p)
				if kept := p.requests() == 1; kept != tt.kept {
					t.Errorf("two calls made %d exchanges", p.requests())
				}
				if target.requests() != 0 {
					t.Error("the redirect was followed")
				}
			})
		})
	}
}

// TestExchangeNamesTheErrorCode checks that the log can say why an exchange was refused, and that a
// mistake in how this server is set up at the provider is not blamed on the callers, who would sign
// in again in vain.
func TestExchangeNamesTheErrorCode(t *testing.T) {
	const unknown = "planted_code"
	for code, want := range map[string]error{
		"invalid_client": ErrUnavailable, "unauthorized_client": ErrUnavailable,
		"unsupported_grant_type": ErrUnavailable, "invalid_target": ErrUnavailable,
		// These can be about the token of the caller.
		"invalid_request": ErrRefused, "invalid_grant": ErrRefused, "invalid_scope": ErrRefused,
		"access_denied": ErrRefused, unknown: ErrRefused,
	} {
		for _, status := range []int{
			http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden,
		} {
			want := want
			if status == http.StatusUnauthorized && code != "invalid_request" &&
				code != "invalid_grant" {
				want = ErrUnavailable // This server was not accepted, as far as anybody can tell.
			}
			t.Run(code+" with "+strconv.Itoa(status), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					p := newProvider(t, "a")
					p.respond = func(w http.ResponseWriter, _ *http.Request) {
						w.WriteHeader(status)
						_, _ = fmt.Fprintf(w, `{"error":%q,"error_description":%q}`, code, marker)
					}
					e, caller := newExchange(t, p), p.caller("user-1", time.Hour)
					err := fails(t, e, caller, want, p)
					setup := errors.Is(want, ErrUnavailable) && status != http.StatusUnauthorized
					hint := strings.Contains(
						err, "check the client and the audience of this server at the provider")
					if strings.Contains(err, code) != (code != unknown) || setup != hint {
						t.Errorf("the error is %s", err)
					}
					fails(t, e, caller, want, p)
					if p.requests() != 1 {
						t.Error("the provider was asked again, although it would answer the same")
					}
				})
			})
		}
	}
}

func TestExchangeCannotReachTheProvider(t *testing.T) {
	t.Run("down", func(t *testing.T) {
		p := newProvider(t, "a")
		e := newExchange(t, p)
		p.server.Close()
		fails(t, e, p.caller("user-1", time.Hour), ErrUnavailable, p)
	})
	t.Run("too slow", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			hanging := httptest.NewTestServer(t, http.HandlerFunc(
				func(_ http.ResponseWriter, r *http.Request) {
					// A server learns that its client has left only once it has read the body.
					_, _ = io.Copy(io.Discard, r.Body)
					<-r.Context().Done()
				}))
			client := hanging.Client() // It gives the server its URL too.
			p := &provider{
				t: t, issuer: "https://idp.test", clientID: "mcp-server", secret: fakeSecret,
				server: hanging,
			}
			e, err := NewExchange(exchangeConfig(p), client)
			if err != nil {
				t.Fatal(err)
			}
			begun := time.Now()
			said := fails(t, e, p.caller("user-1", time.Hour), ErrUnavailable, p)
			if took := time.Since(begun); took != 10*time.Second ||
				!strings.HasSuffix(said, ": token exchange: context deadline exceeded") {
				t.Errorf("after %s: %s", took, said)
			}
		})
	})
	t.Run("an answer that is too long", func(t *testing.T) {
		p := newProvider(t, "a")
		// The answer is right in everything but its length.
		p.reply = setField("padding", strings.Repeat("a", maxAnswerBytes))
		fails(t, newExchange(t, p), p.caller("user-1", time.Hour), ErrUnavailable, p)
	})
}

// TestExchangeKeepsNoCookie keeps the cookies of one caller away from the next one, and leaves
// the client that was passed in as it was.
func TestExchangeKeepsNoCookie(t *testing.T) {
	p := newProvider(t, "a")
	var cookies []string
	p.respond = func(w http.ResponseWriter, r *http.Request) {
		cookies = append(cookies, r.Header.Get("Cookie"))
		cookie := &http.Cookie{Name: "session", Value: "1"} //nolint:gosec // sent over http
		http.SetCookie(w, cookie)
		w.WriteHeader(http.StatusBadRequest)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}
	e, err := NewExchange(exchangeConfig(p), client)
	if err != nil {
		t.Fatal(err)
	}
	fails(t, e, p.caller("user-1", time.Hour), ErrRefused, p)
	fails(t, e, p.caller("user-2", time.Hour), ErrRefused, p)
	if !slices.Equal(cookies, []string{"", ""}) {
		t.Errorf("the provider got the cookies %q", cookies)
	}
	if client.Jar != jar || client.CheckRedirect != nil {
		t.Error("the client of the caller was changed")
	}
}

func TestExchangeRefusesTheCaller(t *testing.T) {
	tests := map[string]func(*oauth.Caller){
		"an empty subject":   func(c *oauth.Caller) { c.Subject = "" },
		"an empty token":     func(c *oauth.Caller) { c.Token = logging.Secret{} },
		"an unknown issuer":  func(c *oauth.Caller) { c.Issuer += "/" },
		"an expired sign-in": func(c *oauth.Caller) { c.ExpiresAt = time.Now().Add(-time.Second) },
		"no expiry":          func(c *oauth.Caller) { c.ExpiresAt = time.Time{} },
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			p := newProvider(t, "a")
			// A token without sub would equal an empty subject.
			p.claims = setClaim("sub", nil)
			caller := p.caller("user-1", time.Hour)
			change(caller)
			fails(t, newExchange(t, p), caller, ErrRefused, p)
			if p.requests() != 0 {
				t.Error("a request was sent")
			}
		})
	}
	t.Run("no caller", func(t *testing.T) {
		p := newProvider(t, "a")
		fails(t, newExchange(t, p), nil, ErrRefused, p)
		if p.requests() != 0 {
			t.Error("a request was sent")
		}
	})
}

func TestExchangeAsksTheIssuerOfTheCaller(t *testing.T) {
	a, b := newProvider(t, "a"), newProvider(t, "b")
	e := newExchange(t, a, b)
	// Each provider checks that the request holds its own client.
	if got := exchanged(t, e, a.caller("user-1", time.Hour)); got != a.last() {
		t.Error("the credential is not from the first provider")
	}
	if got := exchanged(t, e, b.caller("user-1", time.Hour)); got != b.last() {
		t.Error("the credential is not from the second provider")
	}
	if a.requests() != 1 || b.requests() != 1 {
		t.Errorf("the providers got %d and %d requests", a.requests(), b.requests())
	}
}

// clock stops the time that an Exchange sees, and returns what moves it.
func clock(e *Exchange) func(time.Time) {
	var mu sync.Mutex
	now := time.Now()
	e.now = func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	return func(to time.Time) {
		mu.Lock()
		defer mu.Unlock()
		now = to
	}
}

// requested asks for the token of caller and reports whether that took a request.
func requested(t *testing.T, e *Exchange, p *provider, caller *oauth.Caller) bool {
	t.Helper()
	before := p.requests()
	exchanged(t, e, caller)
	return p.requests() != before
}

func TestExchangeCachesPerCaller(t *testing.T) {
	a, b := newProvider(t, "a"), newProvider(t, "b")
	e := newExchange(t, a, b)
	caller := a.caller("user-1", time.Hour)
	first := exchanged(t, e, caller)
	if second := exchanged(t, e, caller); second != first || a.requests() != 1 {
		t.Errorf("the second call made %d requests", a.requests()-1)
	}
	if !requested(t, e, a, a.caller("user-1", 2*time.Hour)) {
		t.Error("another token of the same subject was given the cached one")
	}

	other := a.caller("user-3", time.Hour)
	exchanged(t, e, other)
	if requested(t, e, a, caller) || requested(t, e, a, other) {
		t.Error("two callers cannot be in the cache at once")
	}

	// The same token and subject under another issuer.
	moved := *caller
	moved.Issuer = b.issuer
	if !requested(t, e, b, &moved) {
		t.Error("another issuer was given the cached token")
	}

	// The same token under another subject. A provider gives it the subject of the token, so
	// there is no credential.
	renamed := *caller
	renamed.Subject = "user-2"
	fails(t, e, &renamed, ErrRefused, a, b)
}

func TestExchangeForgetsAnExpiredToken(t *testing.T) {
	p := newProvider(t, "a")
	e := newExchange(t, p)
	move := clock(e)
	caller := p.caller("user-1", time.Hour)
	expires := time.Unix(time.Now().Add(10*time.Minute).Unix(), 0)
	p.claims = setClaim("exp", expires.Unix())
	exchanged(t, e, caller)

	move(expires.Add(-expiryMargin - time.Second))
	if requested(t, e, p, caller) {
		t.Error("the token was not used again before the margin")
	}
	p.claims = nil
	move(expires.Add(-expiryMargin + time.Second))
	if !requested(t, e, p, caller) {
		t.Error("the token was used again within the margin")
	}
}

// TestExchangeOnceUntilTheSignInEnds has tokens that last as long as the sign-in or longer. Another
// exchange gives no more time than they have, and one call of a tool can ask for a token more than
// 20 times.
func TestExchangeOnceUntilTheSignInEnds(t *testing.T) {
	for name, longer := range map[string]time.Duration{"as long": 0, "longer": time.Hour} {
		t.Run(name, func(t *testing.T) {
			p := newProvider(t, "a")
			e := newExchange(t, p)
			move := clock(e)
			caller := p.caller("user-1", 10*time.Minute)
			p.claims = setClaim("exp", caller.ExpiresAt.Add(longer).Unix())
			exchanged(t, e, caller)

			move(caller.ExpiresAt.Add(-time.Second))
			if requested(t, e, p, caller) {
				t.Error("the token was not used until the sign-in ended")
			}
			move(caller.ExpiresAt)
			fails(t, e, caller, ErrRefused, p)
		})
	}
}

func TestExchangeGivesAShortTokenOnce(t *testing.T) {
	p := newProvider(t, "a")
	e := newExchange(t, p)
	clock(e)
	p.claims = setClaim("exp", e.now().Add(expiryMargin/2).Unix())
	caller := p.caller("user-1", time.Hour)
	if exchanged(t, e, caller) != p.last() || !requested(t, e, p, caller) {
		t.Error("a token that lives shorter than the margin was not given once")
	}
}

func TestExchangeTriesAgainWhenTheProviderWasUnavailable(t *testing.T) {
	p := newProvider(t, "a")
	p.respond = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}
	e := newExchange(t, p)
	caller := p.caller("user-1", time.Hour)
	fails(t, e, caller, ErrUnavailable, p)
	p.respond = nil
	if !requested(t, e, p, caller) {
		t.Error("the failure was not tried again")
	}
}

// TestExchangeKeepsARefusalForAWhile keeps one caller, whose token the provider refuses, from
// using up the exchanges that the provider allows for all, and leaves a provider that wants fewer
// requests alone.
func TestExchangeKeepsARefusalForAWhile(t *testing.T) {
	for status, want := range map[int]error{
		http.StatusBadRequest: ErrRefused, http.StatusTooManyRequests: ErrUnavailable,
	} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			p := newProvider(t, "a")
			p.respond = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }
			e := newExchange(t, p)
			move := clock(e)
			caller, start := p.caller("user-1", time.Hour), time.Now()
			for range 5 {
				fails(t, e, caller, want, p)
			}
			if p.requests() != 1 {
				t.Errorf("a refused caller made %d exchanges", p.requests())
			}
			p.respond = nil
			if !requested(t, e, p, p.caller("user-2", time.Hour)) {
				t.Error("another caller was refused too")
			}
			move(start.Add(refusalKept + time.Minute))
			if !requested(t, e, p, caller) {
				t.Error("the refusal was kept for good")
			}
		})
	}
}

// TestARefusedTokenIsExchangedAgain has the Permit API refuse a token that has not expired, as it
// does with one that was revoked.
func TestARefusedTokenIsExchangedAgain(t *testing.T) {
	p := newProvider(t, "a")
	e := newExchange(t, p)
	move := clock(e)
	caller, start := p.caller("user-1", time.Hour), time.Now()
	old := exchanged(t, e, caller)
	if e.Refused(caller, logging.NewSecret(old)) || requested(t, e, p, caller) {
		t.Error("a token that is new was exchanged again, although the next one is no better")
	}
	move(start.Add(refusalKept + time.Minute))
	// Two calls sent it, and both hear that it was refused before one asks for the next.
	for range 2 {
		if !e.Refused(caller, logging.NewSecret(old)) {
			t.Error("there is no other token to get")
		}
	}
	if !requested(t, e, p, caller) {
		t.Error("the refused token was given again")
	}
	// Another call sent the old token, and hears only now that it was refused.
	move(start.Add(2 * (refusalKept + time.Minute)))
	if !e.Refused(caller, logging.NewSecret(old)) || requested(t, e, p, caller) {
		t.Error("the refusal of the old token removed the new one")
	}
}

// TestARefusalLeavesAnExchangeUnderWay has two calls that sent the same token. The second one hears
// that it was refused when the first one already waits for the next token.
func TestARefusalLeavesAnExchangeUnderWay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newProvider(t, "a")
		e := newExchange(t, p)
		move := clock(e)
		caller, start := p.caller("user-1", time.Hour), time.Now()
		old := exchanged(t, e, caller)
		move(start.Add(refusalKept + time.Minute))
		p.hold = make(chan struct{})
		release := sync.OnceFunc(func() { close(p.hold) })
		t.Cleanup(release)

		if !e.Refused(caller, logging.NewSecret(old)) {
			t.Error("the first call is not to try again")
		}
		first := askMany(t, e, caller, 1)[0]
		if !e.Refused(caller, logging.NewSecret(old)) {
			t.Error("the second call is not to try again")
		}
		release()
		if got := <-first; got.err != nil || got.token == old {
			t.Errorf("the first call got the old token %t, the error %v", got.token == old, got.err)
		}
		if requested(t, e, p, caller) {
			t.Error("the refusal of the old token removed the exchange that was under way")
		}
	})
}

// TestExchangeFailureLeavesANewerEntry has an exchange fail after its entry made room for others
// and the same caller was given a token.
func TestExchangeFailureLeavesANewerEntry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newProvider(t, "a")
		arrived, hold := make(chan struct{}), make(chan struct{})
		release := sync.OnceFunc(func() { close(hold) })
		t.Cleanup(release)
		p.respond = func(w http.ResponseWriter, _ *http.Request) {
			close(arrived)
			<-hold
			w.WriteHeader(http.StatusBadGateway)
		}
		e := newExchange(t, p)
		e.maxEntries = 1
		caller := p.caller("user-1", time.Hour)
		first := ask(t.Context(), e, caller, func() {})
		<-arrived
		p.mu.Lock()
		p.respond = nil
		p.mu.Unlock()
		exchanged(t, e, p.caller("user-2", time.Hour))
		exchanged(t, e, caller)

		release()
		if got := <-first; !errors.Is(got.err, ErrUnavailable) {
			t.Errorf("the first call got %v", got.err)
		}
		if requested(t, e, p, caller) {
			t.Error("the failure removed the token of a later exchange")
		}
	})
}

// TestExchangeRefusesASignInThatEndsMeanwhile has a sign-in that expires during the exchange.
func TestExchangeRefusesASignInThatEndsMeanwhile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, release := held(t)
		e := newExchange(t, p)
		move := clock(e)
		caller := p.caller("user-1", 10*time.Minute)
		done := askMany(t, e, caller, 1)[0]
		move(caller.ExpiresAt)
		release()
		if got := <-done; !errors.Is(got.err, ErrRefused) || got.token != "" {
			t.Errorf("got a credential %t, the error %v", got.token != "", got.err)
		}
	})
}

func TestExchangeBoundsTheCache(t *testing.T) {
	p := newProvider(t, "a")
	e := newExchange(t, p)
	move := clock(e)
	// So many that nobody finds the one that expires first by chance. It is not the oldest.
	e.maxEntries = 20
	var late []*oauth.Caller
	for i := range e.maxEntries {
		late = append(late, p.caller(fmt.Sprint("late", i), 30*time.Minute))
	}
	soon := p.caller("soon", 10*time.Minute)
	for _, caller := range slices.Insert(slices.Clone(late), 7, soon) {
		exchanged(t, e, caller)
	}
	if len(e.cache) != e.maxEntries {
		t.Fatalf("the cache holds %d entries", len(e.cache))
	}
	for _, caller := range late {
		if requested(t, e, p, caller) {
			t.Errorf("%s was removed, which does not expire first", caller.Subject)
		}
	}
	if !requested(t, e, p, soon) {
		t.Error("the entry that expires first was kept")
	}

	// A new entry removes every expired one, even when there is room.
	e.maxEntries++
	move(late[len(late)-1].ExpiresAt)
	exchanged(t, e, p.caller("new", time.Hour))
	if len(e.cache) != 1 {
		t.Errorf("the cache holds %d entries", len(e.cache))
	}
}

// waiter is a context that reports when somebody starts to wait for it to end.
type waiter struct {
	context.Context
	once    sync.Once
	waiting func()
}

func (w *waiter) Done() <-chan struct{} {
	w.once.Do(w.waiting)
	return w.Context.Done()
}

type result struct {
	token string
	err   error
}

// ask asks for the token of caller in the background. waiting is called when the call waits.
func ask(
	ctx context.Context,
	e *Exchange,
	caller *oauth.Caller,
	waiting func(),
) <-chan result {
	done := make(chan result, 1)
	go func() {
		waits := &waiter{Context: ctx, waiting: waiting}
		token, err := e.Token(waits, caller) //nolint:contextcheck // waits wraps ctx
		done <- result{token.Reveal(), err}
	}()
	return done
}

// askMany makes n calls of one caller and returns when every one waits.
func askMany(t *testing.T, e *Exchange, caller *oauth.Caller, n int) []<-chan result {
	t.Helper()
	var waiting sync.WaitGroup
	waiting.Add(n)
	results := make([]<-chan result, n)
	for i := range results {
		results[i] = ask(t.Context(), e, caller, waiting.Done)
	}
	waiting.Wait()
	return results
}

// held returns a provider whose answers wait for release. A test that holds an answer runs in a
// synctest bubble, or the 10 seconds of the exchange could end before the next step of the test.
// The clock of the bubble stands still meanwhile, because the provider listens on the network.
func held(t *testing.T) (p *provider, release func()) {
	t.Helper()
	p = newProvider(t, "a")
	p.hold = make(chan struct{})
	release = sync.OnceFunc(func() { close(p.hold) })
	// It runs before the server is closed, which waits for the answers.
	t.Cleanup(release)
	return p, release
}

func TestExchangeOnceForConcurrentCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, release := held(t)
		e := newExchange(t, p)
		results := askMany(t, e, p.caller("user-1", time.Hour), 50)
		release()
		for _, done := range results {
			if got := <-done; got.err != nil || got.token != p.last() {
				t.Errorf("got %t, %v", got.token == p.last(), got.err)
			}
		}
		if p.requests() != 1 {
			t.Errorf("there were %d exchanges", p.requests())
		}
	})
}

func TestExchangeGoesOnWhenACallerGivesUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, release := held(t)
		e := newExchange(t, p)
		caller := p.caller("user-1", time.Hour)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		waiting := make(chan struct{})
		first := ask(ctx, e, caller, func() { close(waiting) })
		<-waiting
		others := askMany(t, e, caller, 5)

		cancel()
		got := <-first
		if !errors.Is(got.err, context.Canceled) || !errors.Is(got.err, ErrUnavailable) ||
			got.token != "" ||
			!strings.Contains(got.err.Error(), ": waiting for the token exchange: ") {
			t.Errorf("the caller who gave up got %v", got.err)
		}
		noLeak(t, e, got.err, caller, p)
		release()
		for _, done := range others {
			if got := <-done; got.err != nil || got.token != p.last() {
				t.Errorf("another caller got %v", got.err)
			}
		}
		if p.requests() != 1 {
			t.Errorf("there were %d exchanges", p.requests())
		}
	})
}

// TestExchangeGivesEveryWaiterTheError shares a failure with the calls that waited for it.
func TestExchangeGivesEveryWaiterTheError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, release := held(t)
		p.claims = setClaim("iss", "another")
		e := newExchange(t, p)
		caller := p.caller("user-1", time.Hour)
		results := askMany(t, e, caller, 5)
		release()
		for _, done := range results {
			got := <-done
			if !errors.Is(got.err, ErrRefused) || got.token != "" {
				t.Fatalf("got %v", got.err)
			}
			noLeak(t, e, got.err, caller, p)
		}
		if p.requests() != 1 {
			t.Errorf("there were %d exchanges", p.requests())
		}
	})
}

// TestExchangeServesAWaiterWhoseEntryIsRemoved fills a cache of one entry twice.
func TestExchangeServesAWaiterWhoseEntryIsRemoved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, release := held(t)
		e := newExchange(t, p)
		e.maxEntries = 1
		first := askMany(t, e, p.caller("user-1", time.Hour), 1)[0]
		second := askMany(t, e, p.caller("user-2", time.Hour), 1)[0]
		release()
		for _, done := range []<-chan result{first, second} {
			if got := <-done; got.err != nil || got.token == "" {
				t.Errorf("got %v", got.err)
			}
		}
	})
}

func TestExchangeKeepsMembersApart(t *testing.T) {
	p := newProvider(t, "a")
	e := newExchange(t, p)
	clock(e)
	// A token that lives shorter than the margin is not used again, so many of the calls
	// exchange while others read.
	p.claims = setClaim("exp", e.now().Add(expiryMargin/2).Unix())
	callers := []*oauth.Caller{p.caller("user-1", time.Hour), p.caller("user-2", time.Hour)}
	var calls sync.WaitGroup
	for i := range 100 {
		caller := callers[i%len(callers)]
		calls.Go(func() {
			token, err := e.Token(t.Context(), caller)
			if err != nil {
				t.Error(err)
				return
			}
			_, claims, err := oauth.ParseUnverified(token)
			if err != nil || claims["sub"] != caller.Subject {
				t.Errorf("%s was given a token of %v", caller.Subject, claims["sub"])
			}
		})
	}
	calls.Wait()
}

// roundTrip is a transport without a network.
type roundTrip func(*http.Request) (*http.Response, error)

// RoundTrip implements http.RoundTripper.
func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestExchangeStopsAskingAProviderThatNeverAnswers has a provider that takes every request.
func TestExchangeStopsAskingAProviderThatNeverAnswers(t *testing.T) {
	silent := newProvider(t, "a")
	synctest.Test(t, func(t *testing.T) {
		e := newExchange(t, silent)
		asked := 0
		e.http = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
			asked++
			<-r.Context().Done()
			return nil, r.Context().Err()
		})}
		caller := silent.caller("user-1", time.Hour)
		for range 10 {
			fails(t, e, caller, ErrUnavailable, silent)
		}
		_, err := e.Token(t.Context(), caller)
		if !errors.Is(err, httpcall.ErrOpen) || asked != 10 {
			t.Errorf("after %d requests the error is %v", asked, err)
		}
	})
}

// TestExchangeStopsAskingAProviderThatIsDown has one provider that keeps failing, and another that
// is well.
func TestExchangeStopsAskingAProviderThatIsDown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		down, well := newProvider(t, "a"), newProvider(t, "b")
		down.respond = func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
		}
		e := newExchange(t, down, well)
		caller := down.caller("user-1", time.Hour)
		for range 10 {
			fails(t, e, caller, ErrUnavailable, down, well)
		}
		fails(t, e, caller, ErrUnavailable, down, well)
		if _, err := e.Token(t.Context(), caller); !errors.Is(err, httpcall.ErrOpen) {
			t.Errorf("the error is %v", err)
		}
		if down.requests() != 10 {
			t.Errorf("the provider that is down got %d requests, want 10", down.requests())
		}
		exchanged(t, e, well.caller("user-1", time.Hour))
	})
}
