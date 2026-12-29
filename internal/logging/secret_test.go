package logging_test

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/logging"
)

// fakeKey has the start that every fake key of this repository has.
const fakeKey = "permit_key_FAKE0123456789"

// leaks fails the test when text holds the fake key, or the random part of it.
func leaks(t *testing.T, how, text string) {
	t.Helper()
	if strings.Contains(text, "0123456789") {
		t.Errorf("%s shows the secret: %s", how, text)
	}
}

func TestSecretReveal(t *testing.T) {
	if got := logging.NewSecret(fakeKey).Reveal(); got != fakeKey {
		t.Errorf("Reveal() = %q, want %q", got, fakeKey)
	}
	var zero logging.Secret
	if got := zero.Reveal(); got != "" {
		t.Errorf("the zero Secret reveals %q, want nothing", got)
	}
}

func TestSecretIsRedactedByEveryVerb(t *testing.T) {
	secret := logging.NewSecret(fakeKey)
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%10.2s"} {
		for how, value := range map[string]any{"a value": secret, "a pointer": &secret} {
			if got := fmt.Sprintf(verb, value); got != "[redacted]" {
				t.Errorf("%s of %s is %q, want [redacted]", verb, how, got)
			}
		}
	}
	if got := secret.String(); got != "[redacted]" {
		t.Errorf("String() = %q", got)
	}
	if got := secret.GoString(); got != "[redacted]" {
		t.Errorf("GoString() = %q", got)
	}
}

// TestSecretInsideOtherValues covers the values that fmt prints by reflection, where it calls no
// method of a Secret.
func TestSecretInsideOtherValues(t *testing.T) {
	type exported struct{ Key logging.Secret }
	type unexported struct{ key logging.Secret }
	secret := logging.NewSecret(fakeKey)
	values := map[string]any{
		"an exported field":          exported{Key: secret},
		"an unexported field":        unexported{key: secret},
		"a pointer to such a struct": &unexported{key: secret},
		"a slice":                    []logging.Secret{secret},
		"a map":                      map[string]unexported{"a": {key: secret}},
	}
	for how, value := range values {
		for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%d"} {
			leaks(t, verb+" of "+how, fmt.Sprintf(verb, value))
		}
	}
	// fmt handles %p itself and then prints the fields of a value that is no pointer.
	leaks(t, "%p of a Secret", fmt.Sprintf("%p", secret))
	holder := unexported{key: secret}
	leaks(t, "%p of a struct", fmt.Sprintf("%p", holder)) //nolint:staticcheck // It is tested.
}

func TestSecretIsRedactedByTheEncoders(t *testing.T) {
	secret := logging.NewSecret(fakeKey)

	text, err := secret.MarshalText()
	if err != nil || string(text) != "[redacted]" {
		t.Errorf("MarshalText() = %q, %v", text, err)
	}
	data, err := json.Marshal(map[string]any{"token": secret, "pointer": &secret})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"pointer":"[redacted]","token":"[redacted]"}`; string(data) != want {
		t.Errorf("JSON is %s, want %s", data, want)
	}
	type document struct{ Token logging.Secret }
	data, err = xml.Marshal(document{Token: secret})
	if err != nil {
		t.Fatal(err)
	}
	if want := "<document><Token>[redacted]</Token></document>"; string(data) != want {
		t.Errorf("XML is %s, want %s", data, want)
	}
}

func TestSecretIsRedactedByLoggers(t *testing.T) {
	secret := logging.NewSecret(fakeKey)
	if got := secret.LogValue(); got.Kind() != slog.KindString || got.String() != "[redacted]" {
		t.Errorf("LogValue() = %v", got)
	}
	type request struct {
		Token  logging.Secret
		hidden logging.Secret
	}
	for name, handler := range map[string]func(*bytes.Buffer) slog.Handler{
		"text": func(b *bytes.Buffer) slog.Handler { return slog.NewTextHandler(b, nil) },
		"JSON": func(b *bytes.Buffer) slog.Handler { return slog.NewJSONHandler(b, nil) },
	} {
		var out bytes.Buffer
		slog.New(handler(&out)).Info("request",
			"token", secret, "pointer", &secret,
			"request", request{Token: secret, hidden: secret},
			slog.Group("group", slog.Any("token", secret)))
		leaks(t, "the "+name+" handler", out.String())
		if !strings.Contains(out.String(), "[redacted]") {
			t.Errorf("the %s handler wrote no [redacted]: %s", name, out.String())
		}
	}
}
