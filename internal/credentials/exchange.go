package credentials

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/permitio/permit-mcp/v2/internal/credentials/httpcall"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

const (
	grantTokenExchange = "urn:ietf:params:oauth:grant-type:token-exchange" //nolint:gosec // a URN
	typeAccessToken    = "urn:ietf:params:oauth:token-type:access_token"   //nolint:gosec // a URN
	// exchangeTimeout is how long one exchange may take.
	exchangeTimeout = 10 * time.Second
	// maxAnswerBytes is the size of the longest answer that is read.
	maxAnswerBytes = 64 << 10
	// expiryMargin is how long before its end a token is not used again, so that it does not end on
	// its way to the Permit API. A token that lasts about as long as the sign-in is used to its
	// end, as another one would not last longer.
	expiryMargin = 10 * time.Second
	// refusalKept is how long a token that the provider or the Permit API refused is not exchanged
	// again, so that one caller cannot use up the exchanges that the provider allows for all. It
	// is that long for an errPaused too.
	refusalKept = 30 * time.Second
	// maxEntries bounds the tokens that are kept.
	maxEntries = 10_000
)

var (
	errSignInExpired = fmt.Errorf("%w: the sign-in of the caller has expired", ErrRefused)
	// errPaused is an ErrUnavailable that asking again at once would not change.
	errPaused = fmt.Errorf("%w", ErrUnavailable)
)

// Issuer is how the tokens of one identity provider are exchanged. Every field is needed.
type Issuer struct {
	// URL is the iss claim of its tokens, exactly: a slash at the end makes another issuer.
	URL string
	// TokenEndpoint is where the provider exchanges tokens.
	TokenEndpoint string
	// ClientID and ClientSecret are those of this server at the provider.
	ClientID     string
	ClientSecret logging.Secret
	// Audience is the Permit API, as the aud claim of the provider's tokens names it.
	Audience string
}

// ExchangeConfig is the configuration of an Exchange.
type ExchangeConfig struct {
	// MCPURL is the URL of this server, which is the audience of the tokens that callers sign in
	// with. No exchanged token may have it.
	MCPURL string
	// Issuers are the providers that callers sign in at.
	Issuers []Issuer
}

// Exchange is the Source of a server that callers sign in to. It has the identity provider of a
// caller exchange the caller's token for one for the Permit API, which never gets the first one.
// The new tokens are kept in memory and used again until about when they expire, or until the
// sign-in does. An expired one is removed when the next exchange starts, and one that the Permit
// API refused when the client says so.
type Exchange struct {
	mcpURL  string
	issuers map[string]Issuer
	// breakers has one for each issuer, so that a provider that is down stops no other.
	breakers   map[string]*httpcall.Breaker
	http       *http.Client
	now        func() time.Time
	maxEntries int

	mu    sync.Mutex
	cache map[key]*entry
}

// key names the token of one caller, so that nothing is shared between callers. It holds a hash
// of the token of the caller, which is not kept.
type key struct {
	issuer, subject string
	token           [sha256.Size]byte
}

// entry is one exchange and what it gave. token and err are set before done is closed, and may
// be read after that without the lock. given, when the exchange ended, and expires are guarded by
// the lock of the Exchange.
type entry struct {
	done    chan struct{}
	token   logging.Secret
	err     error
	given   time.Time
	expires time.Time
}

// NewExchange returns an Exchange. It does not ask for https: the loader of the configuration
// does that. No error holds a configured value other than the URL of an issuer, which is public.
func NewExchange(config ExchangeConfig, httpClient *http.Client) (*Exchange, error) {
	if httpClient == nil || config.MCPURL == "" || len(config.Issuers) == 0 {
		return nil, errors.New("credentials: an HTTP client, the MCP URL and an issuer are needed")
	}
	issuers := make(map[string]Issuer, len(config.Issuers))
	breakers := make(map[string]*httpcall.Breaker, len(config.Issuers))
	for _, issuer := range config.Issuers {
		if err := checkIssuer(issuer, config.MCPURL); err != nil {
			return nil, fmt.Errorf("credentials: issuer %q: %w", issuer.URL, err)
		}
		if _, ok := issuers[issuer.URL]; ok {
			return nil, fmt.Errorf("credentials: issuer %q is configured twice", issuer.URL)
		}
		issuers[issuer.URL] = issuer
		breakers[issuer.URL] = &httpcall.Breaker{}
	}
	own := *httpClient
	// No redirect is followed: it could take the secret and the token to another server.
	own.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	// Cookies would be shared between callers.
	own.Jar = nil
	return &Exchange{
		mcpURL: config.MCPURL, issuers: issuers, breakers: breakers, http: &own, now: time.Now,
		maxEntries: maxEntries, cache: map[key]*entry{},
	}, nil
}

func checkIssuer(issuer Issuer, mcpURL string) error {
	if issuer.URL == "" || issuer.TokenEndpoint == "" || issuer.ClientID == "" ||
		issuer.ClientSecret.Reveal() == "" || issuer.Audience == "" {
		return errors.New("every field is needed")
	}
	if issuer.Audience == mcpURL {
		return errors.New("the audience must differ from the MCP URL")
	}
	endpoint, err := url.Parse(issuer.TokenEndpoint)
	// The error of url.Parse holds the URL, so it is not passed on.
	if err != nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") ||
		endpoint.Hostname() == "" || endpoint.User != nil ||
		strings.Contains(issuer.TokenEndpoint, "#") {
		return errors.New("the token endpoint must be an http or https URL with a host, and" +
			" without a user or a fragment")
	}
	return nil
}

// Token implements Source. It gives the token that the provider of the caller exchanged the
// token of the caller for, and keeps it for the next calls with the same token.
func (e *Exchange) Token(ctx context.Context, caller *oauth.Caller) (logging.Secret, error) {
	issuer, err := e.checkCaller(caller)
	if err != nil {
		return logging.Secret{}, err
	}
	found := e.lookup(ctx, issuer, *caller)
	select {
	case <-found.done:
		if !caller.ExpiresAt.After(e.now()) {
			return logging.Secret{}, errSignInExpired
		}
		return found.token, found.err
	case <-ctx.Done():
		return logging.Secret{}, fmt.Errorf("%w: waiting for the token exchange: %w",
			ErrUnavailable, ctx.Err())
	}
}

// Refused implements Source. It removes token, so that the next call exchanges the sign-in again.
// A token that is new stays: the Permit API would refuse the next one too, and each one takes an
// exchange from the other callers.
func (e *Exchange) Refused(caller *oauth.Caller, token logging.Secret) bool {
	k := keyOf(*caller)
	e.mu.Lock()
	defer e.mu.Unlock()
	found := e.cache[k]
	if found == nil || found.token.Reveal() != token.Reveal() {
		// Another call has removed it already.
		return true
	}
	if e.now().Before(found.given.Add(refusalKept)) {
		return false
	}
	delete(e.cache, k)
	return true
}

// keyOf returns the key of a caller.
func keyOf(caller oauth.Caller) key {
	return key{caller.Issuer, caller.Subject, sha256.Sum256([]byte(caller.Token.Reveal()))}
}

// lookup returns the entry of the caller, and starts the exchange when there is none that can
// still be used.
func (e *Exchange) lookup(ctx context.Context, issuer Issuer, caller oauth.Caller) *entry {
	k := keyOf(caller)
	e.mu.Lock()
	defer e.mu.Unlock()
	if found := e.cache[k]; found != nil && e.now().Before(found.expires) {
		return found
	}
	delete(e.cache, k)
	e.makeRoom()
	// Until the exchange has ended, the entry lasts as long as the sign-in.
	added := &entry{done: make(chan struct{}), expires: caller.ExpiresAt}
	e.cache[k] = added
	// The exchange is for every call that waits for it, so it does not end when this call does.
	ctx, cancel := httpcall.WithTimeout(context.WithoutCancel(ctx), exchangeTimeout)
	go func() {
		defer cancel()
		token, expires, err := e.exchange(ctx, issuer, caller)
		e.mu.Lock()
		defer e.mu.Unlock()
		added.token, added.err, added.given = token, err, e.now()
		switch {
		case err == nil:
			if caller.ExpiresAt.Before(expires) {
				expires = caller.ExpiresAt
			}
			if caller.ExpiresAt.Sub(expires) > expiryMargin {
				expires = expires.Add(-expiryMargin)
			}
			added.expires = expires
		case errors.Is(err, ErrRefused), errors.Is(err, errPaused):
			added.expires = added.given.Add(refusalKept)
		case e.cache[k] == added:
			// Any other failure is not kept, so that the next call tries again.
			delete(e.cache, k)
		}
		close(added.done)
	}()
	return added
}

// makeRoom removes the expired entries and then, when the cache is still full, the one that
// expires first. The caller holds the lock.
func (e *Exchange) makeRoom() {
	now := e.now()
	var first key
	var firstExpires time.Time
	for k, kept := range e.cache {
		switch {
		case !now.Before(kept.expires):
			delete(e.cache, k)
		case firstExpires.IsZero() || kept.expires.Before(firstExpires):
			first, firstExpires = k, kept.expires
		}
	}
	if len(e.cache) >= e.maxEntries {
		delete(e.cache, first)
	}
}

// checkCaller returns the issuer of a caller whose token can be exchanged.
func (e *Exchange) checkCaller(caller *oauth.Caller) (Issuer, error) {
	if caller == nil {
		return Issuer{}, fmt.Errorf("%w: only signed-in callers have one", ErrRefused)
	}
	issuer, known := e.issuers[caller.Issuer]
	// An empty subject would equal a token that has no sub.
	if !known || caller.Subject == "" || caller.Token.Reveal() == "" {
		return Issuer{}, fmt.Errorf("%w: the caller has no subject, token or known issuer",
			ErrRefused)
	}
	if !caller.ExpiresAt.After(e.now()) {
		return Issuer{}, errSignInExpired
	}
	return issuer, nil
}

// answer holds the fields of an answer that are read. A refresh or ID token is dropped with the
// rest, because it has no field.
type answer struct {
	AccessToken     string `json:"access_token"`
	IssuedTokenType string `json:"issued_token_type"`
	TokenType       string `json:"token_type"`
}

// exchange returns a token of the caller for the Permit API, and when it expires.
func (e *Exchange) exchange(
	ctx context.Context,
	issuer Issuer,
	caller oauth.Caller,
) (logging.Secret, time.Time, error) {
	got, err := e.request(ctx, issuer, caller.Token)
	if err != nil {
		return logging.Secret{}, time.Time{}, err
	}
	expires, err := e.check(got, issuer, caller.Subject)
	if err != nil {
		return logging.Secret{}, time.Time{}, err
	}
	return logging.NewSecret(got.AccessToken), expires, nil
}

// request asks the provider for a token for the Permit API, by RFC 8693. The
// oauthex.ExchangeToken of the MCP SDK is not used, because it requires a resource, which is not
// part of this request.
func (e *Exchange) request(
	ctx context.Context,
	issuer Issuer,
	subjectToken logging.Secret,
) (answer, error) {
	form := url.Values{
		"grant_type":           {grantTokenExchange},
		"client_id":            {issuer.ClientID},
		"client_secret":        {issuer.ClientSecret.Reveal()},
		"subject_token":        {subjectToken.Reveal()},
		"subject_token_type":   {typeAccessToken},
		"requested_token_type": {typeAccessToken},
		"audience":             {issuer.Audience},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, issuer.TokenEndpoint,
		strings.NewReader(form.Encode()))
	if err != nil {
		// The message holds the endpoint.
		return answer{}, fmt.Errorf("%w: no request for the token exchange", ErrUnavailable)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	response, err := e.breakers[issuer.URL].Do(e.http, req, "token exchange", maxAnswerBytes)
	if err != nil {
		return answer{}, fmt.Errorf("%w: token exchange: %w", ErrUnavailable, err)
	}
	if response.Status != http.StatusOK {
		return answer{}, statusError(response.Status, response.Body)
	}
	var got answer
	if err := json.Unmarshal(response.Body, &got); err != nil {
		return answer{}, fmt.Errorf("%w: the answer to the token exchange is not JSON",
			ErrUnavailable)
	}
	return got, nil
}

// aboutSetup has the error codes of RFC 6749 and RFC 8693, and whether they are always about how
// this server is set up at the provider. The others can be about the token of the caller, but need
// not be: Keycloak answers invalid_request for an audience that this server may not ask for.
var aboutSetup = map[string]bool{
	"invalid_client": true, "unauthorized_client": true, "unsupported_grant_type": true,
	"invalid_target": true, "invalid_request": false, "invalid_grant": false,
	"invalid_scope": false, "access_denied": false,
}

// statusError is the error for an answer other than 200. Of its body it names only a code that is
// in aboutSetup.
func statusError(status int, body []byte) error {
	var refusal struct {
		Code string `json:"error"`
	}
	// An answer that is not JSON has no code, and then only its status counts.
	_ = json.Unmarshal(body, &refusal)
	setup, known := aboutSetup[refusal.Code]
	answered := "status " + strconv.Itoa(status)
	if known {
		answered += ": " + refusal.Code
	}
	aboutToken := refusal.Code == "invalid_grant" || refusal.Code == "invalid_request"
	switch {
	case status == http.StatusUnauthorized && !aboutToken:
		return fmt.Errorf("%w: %s: the client id or secret of this server, or the token of the"+
			" caller, was not accepted", errPaused, answered)
	case setup:
		return fmt.Errorf("%w: %s: check the client and the audience of this server"+
			" at the provider", errPaused, answered)
	case status == http.StatusBadRequest, status == http.StatusUnauthorized,
		status == http.StatusForbidden:
		return fmt.Errorf("%w: the token exchange was answered with %s", ErrRefused, answered)
	case status == http.StatusTooManyRequests:
		return fmt.Errorf("%w: the token exchange was answered with %s", errPaused, answered)
	default:
		return fmt.Errorf("%w: the token exchange was answered with %s", ErrUnavailable, answered)
	}
}

// check refuses an answer that is not a token of this caller for the Permit API, and returns when
// the token expires.
//
// The signature is not verified. The token may be signed with HS256 or HS512, whose secret this
// server must never have, because whoever has it can forge tokens. What proves where the token
// comes from is the TLS connection to the provider. The same holds for RS256, so that another
// algorithm at the provider changes nothing here. The Permit API verifies the signature.
func (e *Exchange) check(got answer, issuer Issuer, subject string) (time.Time, error) {
	if got.IssuedTokenType != typeAccessToken {
		return time.Time{}, refused("issued_token_type is not the type of an access token")
	}
	if !strings.EqualFold(got.TokenType, "Bearer") {
		return time.Time{}, refused("token_type is not Bearer")
	}
	_, claims, err := oauth.ParseUnverified(logging.NewSecret(got.AccessToken))
	if err != nil {
		return time.Time{}, refused("access_token is not a JWT")
	}
	if claims["sub"] != subject {
		return time.Time{}, refused("sub is not the subject of the caller")
	}
	if claims["iss"] != issuer.URL {
		return time.Time{}, refused("iss is not the issuer")
	}
	audience, err := claims.GetAudience()
	if err != nil || !slices.Contains(audience, issuer.Audience) ||
		slices.Contains(audience, e.mcpURL) {
		return time.Time{}, refused("aud is not for the Permit API alone")
	}
	expires, err := claims.GetExpirationTime()
	if err != nil || expires == nil || !expires.After(e.now()) {
		return time.Time{}, refused("exp is missing or not in the future")
	}
	if err := checkClient(claims, issuer.ClientID); err != nil {
		return time.Time{}, err
	}
	return expires.Time, nil
}

// checkClient refuses a token that does not say that it was issued to this server.
func checkClient(claims jwt.MapClaims, clientID string) error {
	named := false
	for _, name := range []string{"azp", "client_id"} {
		value, ok := claims[name]
		if !ok {
			continue
		}
		if value != clientID {
			return refused(name + " is not the client id of this server")
		}
		named = true
	}
	if !named {
		return refused("neither azp nor client_id is present")
	}
	return nil
}

func refused(why string) error {
	return fmt.Errorf("%w: the exchanged token: %s", ErrRefused, why)
}
