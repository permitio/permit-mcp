package credentials

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/logging"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

const fakeKey = "permit_key_FAKEsecret"

func TestAPIKeyGivesTheKey(t *testing.T) {
	const key = fakeKey + "!~" // The first and the last character that a key can have.
	source, err := NewAPIKey(logging.NewSecret(key))
	if err != nil {
		t.Fatal(err)
	}
	got, err := source.Token(t.Context(), nil)
	if err != nil || got.Reveal() != key {
		t.Errorf("the credential is %q, %v", got.Reveal(), err)
	}
	if source.Refused(nil, got) {
		t.Error("there is another key")
	}
	if text := fmt.Sprintf("%v %+v %#v", source, source, source); strings.Contains(text, "FAKE") {
		t.Errorf("printing the source shows the key: %s", text)
	}
}

// TestAPIKeyRefusesACaller keeps a server for signed-in callers from acting with one shared key.
func TestAPIKeyRefusesACaller(t *testing.T) {
	source, err := NewAPIKey(logging.NewSecret(fakeKey))
	if err != nil {
		t.Fatal(err)
	}
	got, err := source.Token(t.Context(), &oauth.Caller{Issuer: "https://idp.test", Subject: "a"})
	if !errors.Is(err, ErrRefused) || got.Reveal() != "" {
		t.Errorf("the credential is %q, %v", got.Reveal(), err)
	}
}

func TestNewAPIKeyRefuses(t *testing.T) {
	for name, key := range map[string]string{
		"no key":             "",
		"a space around it":  " " + fakeKey,
		"a line break":       fakeKey + "\n",
		"a second header":    fakeKey + "\r\nX-Other: 1",
		"not in ASCII":       fakeKey + "é",
		"a control sequence": fakeKey + "\x7f",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := NewAPIKey(logging.NewSecret(key))
			if err == nil {
				t.Fatal("the key was accepted")
			}
			if strings.Contains(err.Error(), "FAKE") {
				t.Errorf("the error shows the key: %v", err)
			}
		})
	}
}
