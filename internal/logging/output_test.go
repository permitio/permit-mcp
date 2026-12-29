package logging_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/permitio/permit-mcp/v2/internal/logging"
)

// clientSecret has the characters that JSON, Go and URLs each write in a way of their own.
//
//nolint:gosec // G101: it is made up.
const clientSecret = "s3\"cr\\et <&> é/+ =\x7fMARKER"

// jwtLike returns a token with the shape of a JWT whose header starts with start.
func jwtLike(start string) string {
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"MARKER"}`))
	return start + "hbGciOiJIUzI1NiJ9." + claims + ".MARKER-signature_0"
}

// jwtOf returns a token with the shape of a JWT that has header.
func jwtOf(header string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(header)) + ".MARKER.MARKER"
}

// loggers returns the loggers of the package by their format, each with what it wrote.
func loggers(secrets ...string) map[string]func(func(*slog.Logger)) string {
	with := func(pick func(*logging.Output) *slog.Logger) func(func(*slog.Logger)) string {
		return func(log func(*slog.Logger)) string {
			var written bytes.Buffer
			out := logging.NewOutput(&written)
			for _, secret := range secrets {
				out.Hide(logging.NewSecret(secret))
			}
			log(pick(out))
			return written.String()
		}
	}
	return map[string]func(func(*slog.Logger)) string{
		"JSON": with((*logging.Output).JSON), "text": with((*logging.Output).Text),
	}
}

// TestLoggersRedact plants secrets in every place of a record that can hold text.
func TestLoggersRedact(t *testing.T) {
	type raw = json.RawMessage
	type nested struct {
		Value any
		Bytes []byte
	}
	for what, secret := range map[string]string{
		"a registered secret":       clientSecret,
		"a Permit key":              "permit_key_FAKE" + strings.Repeat("MARKER9", 5),
		"a short Permit key":        "permit_key_FAKEMARKER",
		"a JWT":                     jwtLike("eyJ"),
		"a JWT that starts apart":   jwtLike("eyA"),
		"a JWT on several lines":    jwtLike("ewo"),
		"a JWT without a signature": strings.TrimSuffix(jwtLike("eyJ"), "MARKER-signature_0"),
		"the shortest JWT":          jwtOf(`{"alg":"none"}`),
	} {
		for place, log := range map[string]func(*slog.Logger){
			"the message":  func(l *slog.Logger) { l.Info("a " + secret + " z") },
			"a value":      func(l *slog.Logger) { l.Info("m", "k", secret) },
			"a key":        func(l *slog.Logger) { l.Info("m", secret, "v") },
			"an error":     func(l *slog.Logger) { l.Info("m", "k", errors.New("of "+secret)) },
			"quoted":       func(l *slog.Logger) { l.Info("m", "k", strconv.Quote(secret)) },
			"in JSON":      func(l *slog.Logger) { l.Info("m", "k", asJSON(secret)) },
			"in a query":   func(l *slog.Logger) { l.Info("m", "k", "x?"+url.QueryEscape(secret)) },
			"in a path":    func(l *slog.Logger) { l.Info("m", "k", "/"+url.PathEscape(secret)) },
			"a group":      func(l *slog.Logger) { l.WithGroup(secret).Info("m", "k", secret) },
			"With":         func(l *slog.Logger) { l.With("k", secret).Info("m") },
			"a struct":     func(l *slog.Logger) { l.Info("m", "k", nested{Value: secret}) },
			"a map":        func(l *slog.Logger) { l.Info("m", "k", map[string]any{secret: 1}) },
			"bytes":        func(l *slog.Logger) { l.Info("m", "k", raw(asJSON(secret))) },
			"glued before": func(l *slog.Logger) { l.Info("m", "k", "token"+secret) },
			"a URL error": func(l *slog.Logger) {
				l.Info("m", "k", &url.Error{Op: "Get", URL: "https://x/" + secret, Err: io.EOF})
			},
		} {
			for format, written := range loggers(clientSecret) {
				t.Run(what+" in "+place+" as "+format, func(t *testing.T) {
					got := written(log)
					if strings.Contains(got, "MARKER") || strings.Contains(got, "NQVJLRVI") {
						t.Errorf("the log has the secret: %s", got)
					}
					if !strings.Contains(got, "[redacted]") {
						t.Errorf("the log does not say that it is redacted: %s", got)
					}
					if format == "JSON" && !json.Valid([]byte(got)) {
						t.Errorf("the line is not JSON: %s", got)
					}
				})
			}
		}
	}
}

func asJSON(text string) string {
	encoded, err := json.Marshal(text)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

// TestASecretThatStartsAnother checks that nothing is left of the longer one.
func TestASecretThatStartsAnother(t *testing.T) {
	for format, written := range loggers("planted-key", "planted-key-MARKER") {
		got := written(func(l *slog.Logger) { l.Info("m", "k", "planted-key-MARKER") })
		if strings.Contains(got, "MARKER") {
			t.Errorf("%s logged %s", format, got)
		}
	}
}

// TestARedactedRecordIsStillJSON has control characters whose escapes end in the letter that a JWT
// starts with, such as \u000e.
func TestARedactedRecordIsStillJSON(t *testing.T) {
	for _, text := range []string{jwtLike("\x0eyJ"), jwtLike("\x1ewo"), jwtLike("\neyJ")} {
		var out bytes.Buffer
		logging.NewOutput(&out).JSON().Info("m", "k", text)
		if !json.Valid(out.Bytes()) || strings.Contains(out.String(), "MARKER") {
			t.Errorf("%q is logged as %s", text, out.String())
		}
	}
}

// TestLoggersKeepTheRest checks that what is no secret is logged as it is. Some of the names have
// the letters in them that a JWT starts with.
func TestLoggersKeepTheRest(t *testing.T) {
	const text = "api.permit.io v2.0.1-rc.1 eyelet.example.com newokhost.example.com " +
		"viewkeeper.internal.example 11111111-0000-4000-8000-000000000001"
	// An empty secret must not match between all letters.
	for format, written := range loggers("") {
		got := written(func(l *slog.Logger) { l.Info(text, "k", text) })
		if strings.Count(got, text) != 2 || strings.Contains(got, "redacted") {
			t.Errorf("%s logged %s", format, got)
		}
	}
}

// TestOutputRedactsWhatIsPrinted checks the lines that a command prints without a logger, and that
// a secret is hidden from the moment it is registered.
func TestOutputRedactsWhatIsPrinted(t *testing.T) {
	var written bytes.Buffer
	out := logging.NewOutput(&written)
	out.Hide(logging.NewSecret(clientSecret))
	line := "failed with " + clientSecret + "\n"
	if n, err := fmt.Fprint(out, line); n != len(line) || err != nil {
		t.Errorf("wrote %d of %d bytes: %v", n, len(line), err)
	}
	if got := written.String(); got != "failed with [redacted]\n" {
		t.Errorf("printed %q", got)
	}
}

type brokenWriter struct{}

var errBroken = errors.New("broken")

func (brokenWriter) Write([]byte) (int, error) { return 0, errBroken }

func TestOutputPassesOnAFailure(t *testing.T) {
	if n, err := logging.NewOutput(brokenWriter{}).Write([]byte("x")); n != 0 ||
		!errors.Is(err, errBroken) {
		t.Errorf("got %d, %v", n, err)
	}
}

// TestOutputIsSafeForConcurrentUse runs under the race detector.
func TestOutputIsSafeForConcurrentUse(t *testing.T) {
	var written bytes.Buffer
	out := logging.NewOutput(&written)
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { out.JSON().Info("m") })
		wg.Go(func() { out.Text().Info("m") })
		wg.Go(func() { out.Hide(logging.NewSecret(clientSecret)) })
	}
	wg.Wait()
	if got := strings.Count(written.String(), "\n"); got != 20 {
		t.Errorf("%d lines, want 20", got)
	}
}

func TestOrStderr(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	if logging.OrStderr(logger) != logger {
		t.Error("the logger was replaced")
	}
	if logging.OrStderr(nil) == nil {
		t.Error("there is no logger")
	}
}

// TestShortSecretsDoNotDamageARecord registers values such as headers for a collector have besides
// keys. They are part of times, ids and names everywhere.
func TestShortSecretsDoNotDamageARecord(t *testing.T) {
	var text strings.Builder
	out := logging.NewOutput(&text)
	for _, value := range []string{"1", "tool", "planted-key"} {
		out.Hide(logging.NewSecret(value))
	}
	begun := time.Now().Truncate(0)
	out.JSON().
		Info("tool call", "tool", "whoami", "trace_id", "0123456789abcdef", "k", "planted-key")
	var record struct {
		Time               time.Time
		Msg, Tool, TraceID string
		K                  string
	}
	if err := json.Unmarshal([]byte(strings.Replace(text.String(), "trace_id", "TraceID", 1)),
		&record); err != nil {
		t.Fatalf("%v: %s", err, text.String())
	}
	if record.Time.Before(begun) || record.Time.After(time.Now()) || record.Msg != "tool call" ||
		record.Tool != "whoami" || record.TraceID != "0123456789abcdef" {
		t.Errorf("the record is %s", text.String())
	}
	if record.K != "[redacted]" {
		t.Errorf("the key is %q", record.K)
	}
}
