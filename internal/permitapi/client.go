// Package permitapi is the only package that sends requests to the Permit API and the PDP. Its
// Client is for one of the two, and builds each request from the segments of its path.
package permitapi

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/permitio/permit-mcp/v2/internal/credentials"
	"github.com/permitio/permit-mcp/v2/internal/credentials/httpcall"
)

// maxRedirects is the number of redirects that are followed, which is what net/http follows when
// no rule is set.
const maxRedirects = 10

// callTimeout is the deadline of each request, from connecting to the end of the answer.
const callTimeout = 10 * time.Second

var errBaseURL = errors.New("permitapi: the base URL must be an http or https URL with a host," +
	" and without a user, a query or a fragment")

// Client sends requests to one server.
type Client struct {
	// root is the base URL without a slash at its end.
	root string
	// credentials is nil in the client of a PDP, which gets a key with each question.
	credentials credentials.Source
	http        *http.Client
	// writes sends the requests that change something. It is nil in the client of a PDP.
	writes  *http.Client
	timeout time.Duration
	// breaker stops the requests while the server keeps failing.
	breaker httpcall.Breaker
}

// New returns a Client for the server at baseURL, whose credentials come from source. Requests are
// sent with a copy of httpClient that follows no redirect to another host or scheme and keeps no
// cookies: the Permit API sets some that would take the session of one member into the next. Those
// that change something follow no redirect at all.
func New(baseURL string, source credentials.Source, httpClient *http.Client) (*Client, error) {
	if source == nil {
		return nil, errors.New("permitapi: a source of credentials is needed")
	}
	client, err := newBareClient(baseURL, httpClient)
	if err != nil {
		return nil, err
	}
	client.credentials = source
	client.writes = sendingOnce(client.http)
	return client, nil
}

// sendingOnce returns a copy of httpClient that sends each request once: it follows no redirect,
// since a 307 or 308 asks for the same request again, and gives net/http no reason to repeat one.
//
// Over HTTP/1.1, net/http sends a request again only after a connection failed that was used
// before, so each request gets a new one. That also keeps it off an idle connection that the server
// is just closing, where nobody could tell what became of the request. Over HTTP/2, net/http
// repeats a request without a body that the server refused, even though it was written.
func sendingOnce(httpClient *http.Client) *http.Client {
	own := *httpClient
	own.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	// Only the stand-ins of tests are of another type.
	if shared, ok := cmp.Or(own.Transport, http.DefaultTransport).(*http.Transport); ok {
		transport := shared.Clone()
		transport.DisableKeepAlives = true
		transport.Protocols = new(http.Protocols)
		transport.Protocols.SetHTTP1(true)
		if transport.TLSClientConfig != nil {
			// The clone would still offer HTTP/2 to the server, and not understand its answer.
			transport.TLSClientConfig.NextProtos = []string{"http/1.1"}
		}
		own.Transport = transport
	}
	return &own
}

// newBareClient returns a Client without credentials.
func newBareClient(baseURL string, httpClient *http.Client) (*Client, error) {
	if httpClient == nil {
		return nil, errors.New("permitapi: an HTTP client is needed")
	}
	base, err := url.Parse(baseURL)
	// The URL may hold a secret, so no error says what it is.
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Hostname() == "" ||
		base.User != nil || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" {
		return nil, errBaseURL
	}
	own := *httpClient
	own.CheckRedirect = sameHost(base, httpClient.CheckRedirect)
	own.Jar = nil
	return &Client{
		root:    strings.TrimRight(base.String(), "/"),
		http:    &own,
		timeout: callTimeout,
	}, nil
}

// sameHost returns a rule for redirects that keeps the requests, and with them the credential, at
// the host and the scheme of base. It applies next too, when there is one.
func sameHost(
	base *url.URL,
	next func(*http.Request, []*http.Request) error,
) func(*http.Request, []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != base.Scheme || !strings.EqualFold(req.URL.Host, base.Host) {
			return httpcall.ErrRedirect
		}
		if len(via) >= maxRedirects {
			return fmt.Errorf("permitapi: stopped after %d redirects", maxRedirects)
		}
		if next != nil {
			return next(req, via)
		}
		return nil
	}
}

// newRequest builds a request to the server of the client. Each segment is one level of the path
// and is escaped, so that no text in it names another host, adds a level or starts a query. A
// segment that is empty, "." or ".." is refused with ErrSegment. So is one with a slash, even
// though it would be escaped: servers may unescape the path before they split it, and would then
// see one more level. Only the last of several may be empty, for a path that ends in a slash, so a
// caller who puts a value there has to refuse an empty one.
// The request has no body when body is nil.
func (c *Client) newRequest(
	ctx context.Context,
	method string,
	segments []string,
	query url.Values,
	body []byte,
) (*http.Request, error) {
	var target strings.Builder
	target.WriteString(c.root)
	for i, segment := range segments {
		endsInSlash := segment == "" && i > 0 && i == len(segments)-1
		if segment == "" && !endsInSlash || segment == "." || segment == ".." ||
			strings.Contains(segment, "/") {
			return nil, ErrSegment
		}
		target.WriteString("/" + url.PathEscape(segment))
	}
	if encoded := query.Encode(); encoded != "" {
		target.WriteString("?" + encoded)
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	return http.NewRequestWithContext(ctx, method, target.String(), reader)
}
