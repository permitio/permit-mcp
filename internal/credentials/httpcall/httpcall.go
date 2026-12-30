// Package httpcall sends a request whose answer is bounded, keeps what can hold a secret out of
// errors, and gives the request a span in the trace that it is part of.
package httpcall

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// The errors that a rule for redirects returns, so that Do passes them on.
var (
	// ErrRedirect is for a redirect that leaves the host, or its scheme.
	ErrRedirect = errors.New("refusing a redirect to another host or scheme")
	// ErrRedirects is for one more redirect than are followed.
	ErrRedirects = errors.New("too many redirects")
)

// ErrTooLong says that an answer is longer than the limit that Do was given.
var ErrTooLong = errors.New("the answer is too long")

// ErrNoAnswer says that there was no valid HTTP answer, for a reason that Do does not know. Over
// HTTP/2 it can be that the server closed the connection.
var ErrNoAnswer = errors.New("no valid HTTP answer")

var errClosed = errors.New("the server closed the connection before the end of the answer")

// Answer is the answer to a request.
type Answer struct {
	// Status is the HTTP status.
	Status int
	// Body is the whole body.
	Body []byte
	// RetryAfter is how long the server asks to wait before the next request. It is zero when the
	// server does not say, or asks for more than a day.
	RetryAfter time.Duration
}

// Do sends req with client and returns the answer, whose body may have at most limit bytes. The
// context of req should have a deadline: it covers reading the body too.
//
// No error holds the path or the query of the request, or the headers or the body of the answer,
// because each can hold a secret. An error can name a host and what is in its certificate.
//
// The request gets a span called name in the trace of its context, if there is one. The span has
// the method and the status, and not the host, the path or an error, for the same reason.
func Do(client *http.Client, req *http.Request, name string, limit int64) (Answer, error) {
	// The span that is in the context knows where the spans go, so nobody has to pass that along.
	_, span := trace.SpanFromContext(req.Context()).TracerProvider().
		Tracer("github.com/permitio/permit-mcp/v2/internal/credentials/httpcall").
		Start(req.Context(), name, trace.WithSpanKind(trace.SpanKindClient),
			trace.WithAttributes(attribute.String("http.request.method", req.Method)))
	defer span.End()
	answer, err := do(client, req, limit)
	if err == nil {
		span.SetAttributes(attribute.Int("http.response.status_code", answer.Status))
	}
	if err != nil || answer.Status >= http.StatusBadRequest {
		span.SetStatus(codes.Error, "")
	}
	return answer, err
}

func do(client *http.Client, req *http.Request, limit int64) (Answer, error) {
	ctx := req.Context()
	resp, err := client.Do(req) //nolint:gosec // the callers build req for a configured host
	if err != nil {
		return Answer{}, reason(ctx, err)
	}
	// The body is only read, so a failure to close it loses nothing.
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	// What was read when ctx ended may not be all, even without an error.
	if err != nil || ctx.Err() != nil {
		return Answer{}, reason(ctx, err)
	}
	if int64(len(body)) > limit {
		return Answer{}, fmt.Errorf("%w: it is longer than %d bytes", ErrTooLong, limit)
	}
	return Answer{
		Status: resp.StatusCode, Body: body, RetryAfter: retryAfter(resp.Header),
	}, nil
}

// retryAfter returns how long header asks to wait, which it gives in seconds or as a time.
func retryAfter(header http.Header) time.Duration {
	const longest = 24 * time.Hour
	text := header.Get("Retry-After")
	var wait time.Duration
	if seconds, err := strconv.Atoi(text); err == nil {
		if seconds > int(longest/time.Second) {
			return 0
		}
		wait = time.Duration(seconds) * time.Second
	} else if at, err := http.ParseTime(text); err == nil {
		wait = time.Until(at)
	}
	if wait < 0 || wait > longest {
		return 0
	}
	return wait
}

// reason returns why net/http got no answer to a request with ctx. It passes on the errors that are
// known to say no more than Do allows, and the text of no other.
func reason(ctx context.Context, err error) error {
	// net/http can return the cause of the end of ctx, which can be any error, even io.EOF.
	if ended := ctx.Err(); ended != nil {
		return ended
	}
	for _, known := range []error{ErrRedirect, ErrRedirects} {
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
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return errClosed
	}
	return ErrNoAnswer
}

// ConnectionFailed reports whether err, which Do returned, says that there was no connection, or
// that it ended before the answer did.
func ConnectionFailed(err error) bool {
	network, ok := errors.AsType[*net.OpError](err)
	// An alert of TLS, for example about a certificate, has this type too, but names no network.
	return errors.Is(err, errClosed) || ok && network.Net != ""
}
