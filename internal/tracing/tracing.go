// Package tracing gives the server its OpenTelemetry traces. Every call has a trace id; the spans
// leave the process only when the standard variables of OpenTelemetry name a collector.
package tracing

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/go-logr/logr"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/permitio/permit-mcp/v2/internal/config"
	"github.com/permitio/permit-mcp/v2/internal/logging"
)

// StopTimeout is how long Stop takes at most to send the spans that are left.
const StopTimeout = 5 * time.Second

// prefix starts the variables of the exporter, which reads them itself.
const prefix = "OTEL_EXPORTER_OTLP_"

// forKey matches the names of the headers that are for a key.
var forKey = regexp.MustCompile(`(?i)key|token|secret|auth`)

// keyLength is the length from which a text can be a key where nothing says so: some collectors
// take theirs in their URL, or in a header such as x-honeycomb-team. A shorter text there is a name
// or an ID, which other records can have too.
const keyLength = 16

// Settings are what the server has to know of the variables of the exporter.
type Settings struct {
	// Export says whether a collector is named.
	Export bool
	// Secrets are what can be a key for the collector: in its headers, and in the path of its URL.
	Secrets []logging.Secret
}

// hide adds what can be a key in text, which has at least shortest bytes: all of it, and each of
// its parts, as "Bearer key" has one. It adds them as they are written, which is how an error of
// the exporter has them, and without the escapes, which is how the collector gets them.
func (s *Settings) hide(text string, shortest int) {
	forms := []string{text}
	if decoded, err := url.PathUnescape(text); err == nil {
		forms = append(forms, decoded)
	}
	for _, form := range forms {
		form = strings.TrimSpace(form)
		parts := strings.FieldsFunc(form, func(r rune) bool { return r == ' ' || r == '/' })
		for _, part := range append(parts, form) {
			if len(part) >= shortest {
				s.Secrets = append(s.Secrets, logging.NewSecret(part))
			}
		}
	}
}

// Read reads the settings with getenv. An error names the variable and never says its value.
func Read(getenv func(string) string) (Settings, error) {
	var settings Settings
	headers := getenv(prefix+"HEADERS") + getenv(prefix+"TRACES_HEADERS")
	// A variable for the traces takes the place of the one for all signals.
	for _, name := range []string{"TRACES_ENDPOINT", "ENDPOINT"} {
		text := strings.TrimSpace(getenv(prefix + name))
		if text == "" {
			continue
		}
		u, err := config.ParseURL(text)
		if err != nil {
			return Settings{}, fmt.Errorf("%s %w", prefix+name, err)
		}
		for segment := range strings.SplitSeq(u.EscapedPath(), "/") {
			settings.hide(segment, keyLength)
		}
		// The headers can hold a key, and so can the path, which is why some of it was just hidden.
		// Without either, nothing that is sent is a secret. The exporter uses the first URL only.
		if !settings.Export && (headers != "" || len(settings.Secrets) > 0) {
			if err := config.RequireHTTPS(u, getenv); err != nil {
				reason := "its headers can hold a key"
				if headers == "" {
					reason = "a part of its path is long enough to be a key"
				}
				return Settings{}, fmt.Errorf("%s %w: %s", prefix+name, err, reason)
			}
		}
		settings.Export = true
	}
	if !settings.Export {
		return settings, nil
	}
	protocol := prefix + "TRACES_PROTOCOL"
	if getenv(protocol) == "" {
		protocol = prefix + "PROTOCOL"
	}
	if strings.TrimSpace(getenv(protocol)) == "grpc" {
		return Settings{}, fmt.Errorf("%s must be http/protobuf or http/json", protocol)
	}
	for _, name := range []string{"HEADERS", "TRACES_HEADERS"} {
		for header := range strings.SplitSeq(getenv(prefix+name), ",") {
			key, value, _ := strings.Cut(header, "=")
			shortest := keyLength
			if forKey.MatchString(key) {
				shortest = 0
			}
			settings.hide(value, shortest)
		}
	}
	return settings, nil
}

// Provider makes the tracers of the server.
type Provider struct {
	*sdktrace.TracerProvider
	logger *slog.Logger
}

// Start starts the traces of the build that version names. What goes wrong with them is logged to
// logger, and fails no call.
func Start(
	ctx context.Context, settings Settings, version string, logger *slog.Logger,
) (*Provider, error) {
	// Without these OpenTelemetry writes to stderr itself, past the redaction.
	otel.SetLogger(logr.FromSlogHandler(logger.Handler()))
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) { warn(logger, err) }))
	// OTEL_SERVICE_NAME and OTEL_RESOURCE_ATTRIBUTES come last, so they win.
	described, err := resource.New(ctx,
		resource.WithTelemetrySDK(),
		resource.WithAttributes(
			attribute.String("service.name", "permit-mcp"),
			attribute.String("service.version", version),
		),
		resource.WithFromEnv(),
	)
	if err != nil {
		// The error quotes the value.
		return nil, errors.New("tracing: OTEL_RESOURCE_ATTRIBUTES cannot be read")
	}
	options := []sdktrace.TracerProviderOption{sdktrace.WithResource(described)}
	if settings.Export {
		exporter, err := otlptracehttp.New(ctx, otlptracehttp.WithProxy(proxy))
		if err != nil {
			return nil, fmt.Errorf("tracing: the exporter: %w", err)
		}
		options = append(options, sdktrace.WithBatcher(exporter))
	}
	return &Provider{sdktrace.NewTracerProvider(options...), logger}, nil
}

// proxy is asked for the proxy of every request to the collector, and refuses those that follow a
// redirect. Go would send a header such as X-Api-Key along to another host.
func proxy(r *http.Request) (*url.URL, error) {
	if r.Response != nil { // the answer that r follows
		return nil, errors.New("the collector answered with a redirect")
	}
	return http.ProxyFromEnvironment(r)
}

// Stop sends the spans that are left, for StopTimeout at most, and ends the traces.
func (p *Provider) Stop(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), StopTimeout)
	defer cancel()
	if err := p.Shutdown(ctx); err != nil {
		warn(p.logger, err)
	}
}

func warn(logger *slog.Logger, err error) {
	logger.Warn("exporting traces", "error", err)
}
