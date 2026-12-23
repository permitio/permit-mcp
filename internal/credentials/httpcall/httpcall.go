// Package httpcall sends a request whose answer is bounded, and keeps what can hold a secret out of
// errors.
package httpcall

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
)

// ErrRedirect is what a rule for redirects returns for one that leaves the host. Do passes it on.
var ErrRedirect = errors.New("refusing a redirect to another host")

// Do sends req with client and returns the status and the body of the answer, which may have at
// most limit bytes. The context of req should have a deadline: it covers reading the body too.
//
// No error holds the path or the query of the request, or the headers or the body of the answer,
// because each can hold a secret. An error can name a host and what is in its certificate.
func Do(client *http.Client, req *http.Request, limit int64) (int, []byte, error) {
	resp, err := client.Do(req) //nolint:gosec // the callers build req for a configured host
	if err != nil {
		return 0, nil, reason(err)
	}
	// The body is only read, so a failure to close it loses nothing.
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return 0, nil, reason(err)
	}
	if int64(len(body)) > limit {
		return 0, nil, fmt.Errorf("the answer is longer than %d bytes", limit)
	}
	return resp.StatusCode, body, nil
}

// reason returns why net/http got no answer. It passes on the errors that are known to say no more
// than Do allows, and the text of no other.
func reason(err error) error {
	for _, known := range []error{context.DeadlineExceeded, context.Canceled, ErrRedirect} {
		if errors.Is(err, known) {
			return known
		}
	}
	if network, ok := errors.AsType[*net.OpError](err); ok {
		return network
	}
	if certificate, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return certificate
	}
	return errors.New("no valid HTTP answer")
}
