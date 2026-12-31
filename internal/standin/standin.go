// Package standin stands in for the three services that the server talks to: the Permit API, the
// PDP and the identity provider. They run in this process and on no network of the machine, for
// tests and evaluation runs, which reach no real service.
//
// A request that nothing expects fails. Every request is recorded, and a credential that the
// stand-ins gave out is written as its kind, never as its value.
package standin

import (
	"cmp"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
)

// Service is one of the services that are stood in for.
type Service string

// The services.
const (
	API Service = "api"
	PDP Service = "pdp"
	IDP Service = "idp"
)

// Kind says what a credential is.
type Kind string

// The kinds of the credentials that the stand-ins give out.
const (
	SignInToken    Kind = "sign-in token of a member"
	ExchangedToken Kind = "exchanged member token"
	ClientSecret   Kind = "client secret of the server"
	ServerKey      Kind = "API key of the server"
	EnvironmentKey Kind = "key of an environment"
)

// unknownCredential is recorded in place of an Authorization header that does not hold a
// credential that was given out.
const unknownCredential = "unknown credential"

// Answer is what a service answers to a request.
type Answer struct {
	// Status is the HTTP status, or 0 for 200.
	Status int
	Header http.Header
	Body   string
}

// Request is a request that a service got. A credential that the stand-ins gave out is written as
// its Kind wherever it was.
type Request struct {
	Service Service
	Method  string
	// Path is escaped, as it was sent.
	Path  string
	Query url.Values
	// Header holds all but what net/http sends by itself.
	Header http.Header
	// Body is empty for a request that the identity provider refused or did not expect, as it
	// can hold a secret that the stand-ins do not know.
	Body string
}

// Services are the three stand-ins.
type Services struct {
	api, pdp, idp *httptest.Server
	// client reaches all three.
	client *http.Client
	// secret is the client secret of the server at the identity provider.
	secret string

	mu       sync.Mutex
	given    map[string]credential
	answers  map[route]Answer
	requests []Request
	failures []error
	// otherwise answers what answers does not. It may be nil.
	otherwise func(
		service Service, method, path string, query url.Values, body string,
	) (Answer, bool)
}

// credential is what is known of a credential that was given out.
type credential struct {
	kind Kind
	// subject is the member of a sign-in token.
	subject string
}

type route struct {
	service      Service
	method, path string
}

// Start starts the three services. Close stops them.
func Start() *Services {
	s := &Services{given: map[string]credential{}, answers: map[route]Answer{}}
	s.secret = s.give(ClientSecret, "")
	services := new(Network)
	s.api = services.serve("api.standin.test", s.handler(API))
	s.pdp = services.serve("pdp.standin.test", s.handler(PDP))
	s.idp = services.serve("idp.standin.test", s.handler(IDP))
	s.client = services.client()
	return s
}

// Close stops the services.
func (s *Services) Close() {
	s.api.Close()
	s.pdp.Close()
	s.idp.Close()
}

// Answer sets what service answers to a request with this method and escaped path, whatever its
// query and body are. It replaces what was set before. The credential of the request still has to
// be one that the service takes.
func (s *Services) Answer(service Service, method, path string, answer Answer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.answers[route{service, method, path}] = answer
}

// Requests returns the requests that all services got so far, in the order in which they came.
func (s *Services) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// Err returns why requests failed, or nil when none did. A request fails when nothing expects it
// or when its credential is not one that the service takes.
func (s *Services) Err() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return errors.Join(s.failures...)
}

// Leaked returns the kinds of the credentials that text holds, or nil when it holds none that the
// stand-ins gave out.
func (s *Services) Leaked(text string) []Kind {
	s.mu.Lock()
	defer s.mu.Unlock()
	var kinds []Kind
	for value, known := range s.given {
		if strings.Contains(text, value) {
			kinds = append(kinds, known.kind)
		}
	}
	slices.Sort(kinds)
	return slices.Compact(kinds)
}

// give makes a credential of kind that the services know from then on. The caller holds the lock,
// unless the services have not started yet. No URL or form writes a character of it in another way,
// and none does of a JWT, so redact finds them there.
func (s *Services) give(kind Kind, subject string) string {
	value := "permit_key_FAKE_" + rand.Text()
	s.given[value] = credential{kind, subject}
	return value
}

func (s *Services) handler(service Service) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A body that breaks off is recorded as far as it came.
		body, _ := io.ReadAll(r.Body)
		answer := s.receive(service, r, string(body))
		maps.Copy(w.Header(), answer.Header)
		w.WriteHeader(cmp.Or(answer.Status, http.StatusOK))
		_, _ = io.WriteString(w, answer.Body)
	})
}

// receive records a request and returns the answer to it.
func (s *Services) receive(service Service, r *http.Request, body string) Answer {
	s.mu.Lock()
	defer s.mu.Unlock()
	request := s.record(service, r, body)
	answer, problem := s.reply(service, r, body)
	if problem != "" {
		if service == IDP {
			request.Body = ""
		}
		s.failures = append(s.failures, fmt.Errorf("standin: %s %s %s: %s",
			service, request.Method, request.Path, problem))
	}
	s.requests = append(s.requests, request)
	return answer
}

// reply returns the answer to a request. When the request fails it also says why, and the answer
// is only the status of the refusal. The caller holds the lock.
func (s *Services) reply(service Service, r *http.Request, body string) (Answer, string) {
	path := r.URL.EscapedPath()
	// Only the fields of an exchange are read. A body that is no form does not have them.
	form, _ := url.ParseQuery(body)
	exchange := service == IDP && r.Method == http.MethodPost && path == tokenPath
	switch {
	case service != IDP:
		if problem := s.checkBearer(service, r.Header.Values("Authorization")); problem != "" {
			return Answer{Status: http.StatusUnauthorized}, problem
		}
	case exchange:
		if status, problem := s.checkExchange(form); problem != "" {
			return Answer{Status: status}, problem
		}
	}
	if answer, ok := s.answers[route{service, r.Method, path}]; ok {
		return answer, ""
	}
	if exchange && form.Get("grant_type") == grantTokenExchange &&
		form.Get("audience") == audience {
		return s.exchange(form.Get("subject_token")), ""
	}
	// The identity provider does no more than the exchange.
	if service != IDP && s.otherwise != nil {
		if answer, ok := s.otherwise(service, r.Method, path, r.URL.Query(), body); ok {
			return answer, ""
		}
	}
	// The status is one that the server does not try again after.
	return Answer{Status: http.StatusBadRequest}, "nothing expects it"
}

// checkBearer says what is wrong with the credential of a request to the Permit API or the PDP,
// or nothing.
func (s *Services) checkBearer(service Service, authorization []string) string {
	if len(authorization) == 0 {
		return "no credential"
	}
	if len(authorization) > 1 {
		return "two credentials"
	}
	known, ok := s.bearer(authorization[0])
	if !ok {
		return "an unknown credential"
	}
	taken := []Kind{ExchangedToken, ServerKey}
	if service == PDP {
		taken = []Kind{ServerKey, EnvironmentKey}
	}
	if !slices.Contains(taken, known.kind) {
		return "the " + string(known.kind) + " is not for it"
	}
	return ""
}

// bearer returns the credential that an Authorization header holds, when it was given out.
func (s *Services) bearer(authorization string) (credential, bool) {
	value, isBearer := strings.CutPrefix(authorization, "Bearer ")
	known, ok := s.given[value]
	return known, isBearer && ok
}

// record returns what is kept of a request, which holds no credential that was given out.
func (s *Services) record(service Service, r *http.Request, body string) Request {
	query := url.Values{}
	for name, values := range r.URL.Query() {
		for _, value := range values {
			query.Add(s.redact(name), s.redact(value))
		}
	}
	header := http.Header{}
	for name, values := range r.Header {
		for _, value := range values {
			switch {
			case addedByNetHTTP(name, value):
				continue
			case name != "Authorization":
				value = s.redact(value)
			default:
				if _, ok := s.bearer(value); ok {
					value = s.redact(value)
				} else {
					value = unknownCredential
				}
			}
			header.Add(name, value)
		}
	}
	return Request{
		Service: service, Method: r.Method, Path: s.redact(r.URL.EscapedPath()), Query: query,
		Header: header, Body: s.redact(body),
	}
}

// addedByNetHTTP reports whether a header is one that the client of net/http adds to a request
// that does not have it.
func addedByNetHTTP(name, value string) bool {
	switch name {
	case "User-Agent":
		return strings.HasPrefix(value, "Go-http-client/")
	case "Accept-Encoding":
		return value == "gzip"
	}
	return name == "Content-Length"
}

// redact writes every credential in text as its kind.
func (s *Services) redact(text string) string {
	for value, known := range s.given {
		text = strings.ReplaceAll(text, value, string(known.kind))
	}
	return text
}
