package logging

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// credentials matches what has the shape of a credential, registered or not: a Permit API key, and
// a JWT or its first parts. The first part of a JWT is a JSON object in Base64, which starts with
// "{" and then a quote or white space, and has 19 characters at the least, for {"alg":"none"}. The
// name of a host can start in the same way, but none of its parts is likely to be that long. An
// escape such as \u000e, whose last letter can be the first one of a match, is a group, to be kept.
var credentials = regexp.MustCompile(
	`permit_key_[0-9A-Za-z_-]+|` +
		`(?:(\\u00[01]e|\\x[01]e)|e)(?:y[AJ]|w[0ko])[0-9A-Za-z_-]{16,}(?:\.[0-9A-Za-z_-]*){1,4}`)

// minSecretBytes is the length of the shortest secret that is hidden. A shorter one, such as a 1,
// is part of times, ids and names, and hiding it would make every record useless.
const minSecretBytes = 8

// Output is where a process writes its logs and everything else that a person reads. It redacts
// the registered secrets, and what has the shape of a Permit API key or a JWT, in all that is
// written to it. It does so in the finished line, so it does not matter which part of a record
// holds a secret, or of which type.
//
// A secret has to be within one Write, as it is for a logger, which writes each record at once.
type Output struct {
	mu     sync.Mutex
	out    io.Writer
	hidden [][]byte // the longest first
}

// NewOutput returns an Output that writes to out.
func NewOutput(out io.Writer) *Output {
	return &Output{out: out}
}

// Hide registers a secret of the configuration, unless it is shorter than 8 bytes. The Output keeps
// it for good, so do not register what comes with a request.
func (o *Output) Hide(secret Secret) {
	if len(secret.Reveal()) < minSecretBytes {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, form := range forms(secret.Reveal()) {
		if !slices.ContainsFunc(o.hidden, func(known []byte) bool {
			return bytes.Equal(known, form)
		}) {
			o.hidden = append(o.hidden, form)
		}
	}
	slices.SortStableFunc(o.hidden, func(a, b []byte) int { return len(b) - len(a) })
}

// Write implements io.Writer. It returns the length of p, not of what is left of it.
func (o *Output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	line := p
	for _, secret := range o.hidden {
		line = bytes.ReplaceAll(line, secret, []byte(redacted))
	}
	if _, err := o.out.Write(credentials.ReplaceAll(line, []byte("${1}"+redacted))); err != nil {
		return 0, err
	}
	return len(p), nil
}

// JSON returns a logger for programs to read.
func (o *Output) JSON() *slog.Logger {
	return slog.New(slog.NewJSONHandler(o, nil))
}

// Text returns a logger for a person to read.
func (o *Output) Text() *slog.Logger {
	return slog.New(slog.NewTextHandler(o, nil))
}

// OrStderr returns logger, or one that writes text to stderr when logger is nil.
func OrStderr(logger *slog.Logger) *slog.Logger {
	if logger != nil {
		return logger
	}
	return NewOutput(os.Stderr).Text()
}

// forms returns text as it can stand in a line: as it is, and as JSON, Go and URLs write it. A
// logger writes a value that way, and an error may have done so before, so it is up to twice.
func forms(text string) [][]byte {
	written := []string{text}
	for range 2 {
		for _, form := range written {
			quoted := strconv.Quote(form)
			written = append(written, inJSON(form, true), inJSON(form, false),
				quoted[1:len(quoted)-1], url.QueryEscape(form), url.PathEscape(form))
		}
		slices.Sort(written)
		written = slices.Compact(written)
	}
	all := make([][]byte, len(written))
	for i, form := range written {
		all[i] = []byte(form)
	}
	return all
}

// inJSON returns text as it stands in a JSON string, between the quotes.
func inJSON(text string, escapeHTML bool) string {
	var encoded strings.Builder
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(escapeHTML)
	// A string always encodes, and a strings.Builder takes everything.
	_ = encoder.Encode(text)
	return strings.TrimSuffix(strings.TrimPrefix(encoded.String(), `"`), "\"\n")
}
