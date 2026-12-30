package tracing_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/permitio/permit-mcp/v2/internal/config"
	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/tracing"
)

const (
	endpoint = "OTEL_EXPORTER_OTLP_ENDPOINT"
	headers  = "OTEL_EXPORTER_OTLP_HEADERS"
	protocol = "OTEL_EXPORTER_OTLP_PROTOCOL"
)

// unset unsets the variables that the machine of a developer may have.
func unset(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		endpoint, headers, protocol, "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
		"OTEL_EXPORTER_OTLP_TRACES_HEADERS", "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL",
		"OTEL_TRACES_SAMPLER", "OTEL_SERVICE_NAME", "OTEL_RESOURCE_ATTRIBUTES",
	} {
		t.Setenv(name, "")
	}
}

// collector is a stand-in for one that receives OTLP over HTTP.
func collector(t *testing.T, status int) (string, <-chan string) {
	t.Helper()
	received := make(chan string, 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received <- r.URL.Path + " " + r.Header.Get("Api-Key") + " " + string(body)
		// A collector can answer with what it was sent.
		http.Error(w, "refused: "+r.Header.Get("Api-Key"), status)
	}))
	t.Cleanup(server.Close)
	return server.URL, received
}

// hiding returns an output that hides the secrets of settings, and what it writes to.
func hiding(settings tracing.Settings) (*logging.Output, *bytes.Buffer) {
	logs := new(bytes.Buffer)
	out := logging.NewOutput(logs)
	for _, secret := range settings.Secrets {
		out.Hide(secret)
	}
	return out, logs
}

// start starts the traces with the variables of the process, and logs to the returned buffer.
func start(t *testing.T) (*tracing.Provider, *bytes.Buffer, error) {
	t.Helper()
	settings, err := tracing.Read(os.Getenv)
	out, logs := hiding(settings)
	if err != nil {
		return nil, logs, err
	}
	provider, err := tracing.Start(t.Context(), settings, "v9.9.9", out.JSON())
	return provider, logs, err
}

func TestTracesHaveIDsWithoutAnExporter(t *testing.T) {
	unset(t)
	provider, _, err := start(t)
	if err != nil {
		t.Fatal(err)
	}
	_, span := provider.Tracer("test").Start(t.Context(), "a span")
	if !span.SpanContext().IsValid() {
		t.Error("the span has no trace id")
	}
	span.End()
	provider.Stop(t.Context())
}

// TestNothingIsExportedUnasked starts the traces with settings that name no collector. The
// exporter would take the one of its variable, or one on this machine.
func TestNothingIsExportedUnasked(t *testing.T) {
	unset(t)
	url, received := collector(t, http.StatusOK)
	t.Setenv(endpoint, url)
	provider, err := tracing.Start(t.Context(), tracing.Settings{}, "v9.9.9",
		slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	_, span := provider.Tracer("test").Start(t.Context(), "a span")
	span.End()
	provider.Stop(t.Context())
	if len(received) > 0 {
		t.Error("the collector received something")
	}
}

func TestTracesAreExported(t *testing.T) {
	unset(t)
	url, received := collector(t, http.StatusOK)
	t.Setenv(endpoint, url)
	t.Setenv(headers, "api-key=planted%2Dsecret")
	t.Setenv(protocol, "http/json")
	provider, logs, err := start(t)
	if err != nil {
		t.Fatal(err)
	}
	_, span := provider.Tracer("test").Start(t.Context(), "a span")
	span.End()
	// The span is sent now, and not when the next batch is.
	provider.Stop(t.Context())
	select {
	case got := <-received:
		for _, want := range []string{
			"/v1/traces planted-secret ", `"a span"`, `"permit-mcp"`, `"v9.9.9"`,
		} {
			if !strings.Contains(got, want) {
				t.Errorf("the collector received %s, want %s in it", got, want)
			}
		}
	default:
		t.Error("the collector received nothing")
	}
	if logs.Len() > 0 {
		t.Errorf("logged %s", logs)
	}
}

// TestAFailedExportIsLogged has a collector that repeats the secret of a header.
func TestAFailedExportIsLogged(t *testing.T) {
	unset(t)
	url, _ := collector(t, http.StatusUnauthorized)
	t.Setenv(endpoint, url)
	t.Setenv(headers, "api-key=planted%2Dsecret, broken-planted-secret")
	provider, logs, err := start(t)
	if err != nil {
		t.Fatal(err)
	}
	_, span := provider.Tracer("test").Start(t.Context(), "a span")
	span.End()
	provider.Stop(t.Context())
	got := logs.String()
	if !strings.Contains(got, "exporting traces") || !strings.Contains(got, headers) {
		t.Errorf("the log does not say what is wrong: %s", got)
	}
	if strings.Contains(got, "planted") {
		t.Errorf("the log has a secret: %s", got)
	}
}

// stuck is an exporter whose collector does not answer until the test closes the channel.
type stuck chan struct{}

func (s stuck) ExportSpans(context.Context, []sdktrace.ReadOnlySpan) error {
	<-s
	return nil
}

func (stuck) Shutdown(context.Context) error { return nil }

// TestStopGivesUp has a collector that never answers, and one that nothing listens for. The
// exporter tries that one again for longer than Stop waits, and then logs why it gave up.
func TestStopGivesUp(t *testing.T) {
	unset(t)
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	for name, tt := range map[string]struct{ url, says string }{
		"no answer":            {"", context.DeadlineExceeded.Error()},
		"a refused connection": {closed.URL, "connection refused"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(endpoint, tt.url)
			synctest.Test(t, func(t *testing.T) {
				provider, logs, err := start(t)
				if err != nil {
					t.Fatal(err)
				}
				answers := make(stuck)
				if tt.url == "" {
					provider.RegisterSpanProcessor(sdktrace.NewBatchSpanProcessor(answers))
				}
				_, span := provider.Tracer("test").Start(t.Context(), "a span")
				span.End()

				begun := time.Now()
				provider.Stop(t.Context())
				if took := time.Since(begun); took != 5*time.Second {
					t.Errorf("stopping took %s", took)
				}
				close(answers)
				time.Sleep(time.Minute) // The exporter has given up too.
				synctest.Wait()
				got := logs.String()
				if !strings.Contains(got, "exporting traces") || !strings.Contains(got, tt.says) {
					t.Errorf("the log does not say what is wrong: %s", got)
				}
			})
		})
	}
}

// TestTheKeyOfTheCollectorIsHidden has a collector that repeats the key without its scheme, and one
// whose key is in its address.
func TestTheKeyOfTheCollectorIsHidden(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, key, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		http.Error(w, "invalid API key: "+key, http.StatusUnauthorized)
	}))
	defer server.Close()
	for name, vars := range map[string][2]string{
		"a scheme":       {server.URL, "authorization=Bearer%20planted-key"},
		"in the address": {server.URL + "/ingest/a-long-planted-key", ""},
	} {
		t.Run(name, func(t *testing.T) {
			unset(t)
			t.Setenv(endpoint, vars[0])
			t.Setenv(headers, vars[1])
			provider, logs, err := start(t)
			if err != nil {
				t.Fatal(err)
			}
			_, span := provider.Tracer("test").Start(t.Context(), "a span")
			span.End()
			provider.Stop(t.Context())
			got := logs.String()
			if !strings.Contains(got, "401") || strings.Contains(got, "planted") {
				t.Errorf("the log is %s", got)
			}
		})
	}
}

// TestTheKeyOfTheCollectorStaysWithIt has a collector that answers with a redirect to another host.
func TestTheKeyOfTheCollectorStaysWithIt(t *testing.T) {
	var asked atomic.Int64
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		asked.Add(1)
	}))
	defer other.Close()
	elsewhere := strings.Replace(other.URL, "127.0.0.1", "localhost", 1)
	server := httptest.NewServer(http.RedirectHandler(elsewhere, http.StatusTemporaryRedirect))
	defer server.Close()
	unset(t)
	t.Setenv(endpoint, server.URL)
	t.Setenv(headers, "x-api-key=planted-key")
	provider, logs, err := start(t)
	if err != nil {
		t.Fatal(err)
	}
	_, span := provider.Tracer("test").Start(t.Context(), "a span")
	span.End()
	provider.Stop(t.Context())
	if asked.Load() != 0 {
		t.Error("the other host was asked, with the key")
	}
	if got := logs.String(); !strings.Contains(got, "answered with a redirect") {
		t.Errorf("the log is %s", got)
	}
}

// TestOnlyKeysOfTheCollectorAreHidden has settings that hold a key, and ones that tell the data of
// a collector apart, whose text can be a word of any record.
func TestOnlyKeysOfTheCollectorAreHidden(t *testing.T) {
	const short, long, shortest = "planted-key", "a-long-planted-key", "a-planted-key-16"
	for name, tt := range map[string]struct {
		path, headers, text string
		hidden              bool
	}{
		"a key":          {headers: "x-empty=,Api-Key=" + short, text: short, hidden: true},
		"a token":        {headers: "x-access-token=" + short, text: short, hidden: true},
		"a secret":       {headers: "client_secret=" + short, text: short, hidden: true},
		"after a scheme": {headers: "authorization=Basic%20" + short, text: short, hidden: true},
		// The name of this one does not say that it is for a key, which it is.
		"a long value":     {headers: "x-honeycomb-team=" + long, text: long, hidden: true},
		"the shortest one": {headers: "x-honeycomb-team=" + shortest, text: shortest, hidden: true},
		"a long segment":   {path: "/ingest/" + long + "/otlp", text: long, hidden: true},
		// None of its parts is long, and the collector gets it without the white space.
		"a value of parts": {
			headers: "x-team= key/of/some/parts ", text: "key/of/some/parts", hidden: true,
		},
		"an escaped slash": {path: "/planted%2F" + short, text: "planted%2F" + short, hidden: true},
		"after that slash": {path: "/planted%2F" + long, text: long, hidden: true},
		"as it is written": {path: "/a%2D" + long, text: "a%2D" + long, hidden: true},
		"as it is meant":   {path: "/a%2D" + long, text: "a-" + long, hidden: true},
		"an ID":            {headers: "x-scope-orgid=1", text: "1"},
		"a name":           {headers: "x-dataset=permit-mcp", text: "permit-mcp"},
		"a name in a path": {path: "/ingest/production", text: "production"},
	} {
		t.Run(name, func(t *testing.T) {
			settings, err := tracing.Read(func(variable string) string {
				return map[string]string{
					endpoint: "https://collector.test" + tt.path, headers: tt.headers,
				}[variable]
			})
			if err != nil {
				t.Fatal(err)
			}
			out, logs := hiding(settings)
			out.JSON().Info("m", "text", tt.text)
			var record struct {
				Time time.Time
				Text string
			}
			if err := json.Unmarshal(logs.Bytes(), &record); err != nil {
				t.Fatalf("%v: %s", err, logs)
			}
			want := tt.text
			if tt.hidden {
				want = "[redacted]"
			}
			if record.Text != want {
				t.Errorf("the log has %q, want %q", record.Text, want)
			}
		})
	}
}

// TestReadAcceptsPlainHTTP has collectors that no key travels to in the clear, or only over a
// network that the operator trusts.
func TestReadAcceptsPlainHTTP(t *testing.T) {
	const plain, key = "http://collector.test:4318", "api-key=planted-secret"
	for name, vars := range map[string]map[string]string{
		"no key":       {endpoint: plain},
		"a path":       {endpoint: plain + "/insert/otlp"},
		"this machine": {endpoint: "http://localhost:4318", headers: key},
		"allowed":      {endpoint: plain, headers: key, config.AllowPlainHTTP: "true"},
		"not that of the traces": {
			endpoint: plain + "/planted-secret-key", headers: key,
			"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "https://collector.test",
		},
	} {
		t.Run(name, func(t *testing.T) {
			settings, err := tracing.Read(func(variable string) string { return vars[variable] })
			if err != nil || !settings.Export {
				t.Errorf("got %v, %v", settings.Export, err)
			}
		})
	}
}

// TestReadSaysWhyItWantsHTTPS has collectors that would be fine over plain http if it were not for
// what may be a key.
func TestReadSaysWhyItWantsHTTPS(t *testing.T) {
	const plain = "http://collector.test:4318"
	for want, vars := range map[string]map[string]string{
		": its headers can hold a key": {endpoint: plain, headers: "team=blue"},
		": a part of its path is long enough to be a key": {
			endpoint: plain + "/planted-secret-key",
		},
	} {
		_, err := tracing.Read(func(variable string) string { return vars[variable] })
		if err == nil || !strings.HasSuffix(err.Error(), want) {
			t.Errorf("the error is %v, want %q at its end", err, want)
		}
	}
}

func TestReadRefuses(t *testing.T) {
	for name, vars := range map[string]map[string]string{
		"gRPC":           {endpoint: "http://collector.test:4317", protocol: "grpc"},
		"no scheme":      {endpoint: "planted-secret:4318"},
		"another scheme": {endpoint: "grpc://planted-secret.test:4317"},
		"not a URL":      {endpoint: "http://planted-secret:port"},
		//nolint:gosec // G101: it is made up.
		"a password":      {endpoint: "https://user:planted-secret@collector.test"},
		"a query":         {endpoint: "https://collector.test/?key=planted-secret"},
		"a fragment":      {endpoint: "https://collector.test/#planted-secret"},
		"port zero":       {endpoint: "https://planted-secret.test:0"},
		"no host":         {endpoint: "https:///planted-secret"},
		"the traces' own": {"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT": "planted-secret"},
		"a key over plain http": {
			endpoint: "http://planted-secret.test", headers: "api-key=planted-secret",
		},
		"a key in the path over plain http": {
			endpoint: "http://collector.test/planted-secret-key",
		},
		"a key of the traces over plain http": {
			endpoint: "http://planted-secret.test", config.AllowPlainHTTP: "false",
			"OTEL_EXPORTER_OTLP_TRACES_HEADERS": "api-key=planted-secret",
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := tracing.Read(func(variable string) string { return vars[variable] })
			if err == nil || !strings.Contains(err.Error(), "OTEL_EXPORTER_OTLP_") ||
				strings.Contains(err.Error(), "planted") {
				t.Errorf("the error is %v", err)
			}
		})
	}
	const ofTraces = "OTEL_EXPORTER_OTLP_TRACES_PROTOCOL"
	if _, err := tracing.Read(func(variable string) string {
		return map[string]string{
			endpoint: "http://collector.test", protocol: "http/json", ofTraces: "grpc",
		}[variable]
	}); err == nil || !strings.Contains(err.Error(), ofTraces) {
		t.Errorf("the error does not name the variable that is wrong: %v", err)
	}
	unset(t)
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "planted-secret")
	if _, _, err := start(t); err == nil || strings.Contains(err.Error(), "planted") {
		t.Errorf("the error of a broken variable is %v", err)
	}
	// Without an endpoint nothing is exported, whatever else is set.
	settings, err := tracing.Read(func(variable string) string {
		return map[string]string{protocol: "grpc"}[variable]
	})
	if err != nil || settings.Export {
		t.Errorf("got %+v, %v", settings, err)
	}
}
