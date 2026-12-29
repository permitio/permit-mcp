// Package logging holds Secret, the type that keeps a credential out of logs and other output.
package logging

import (
	"fmt"
	"io"
	"log/slog"
)

const redacted = "[redacted]"

// Secret holds a credential, such as a token or an API key. Printing, logging and encoding it
// give [redacted]; only Reveal returns the credential. The zero Secret holds an empty one.
//
// Secrets cannot be compared with ==.
type Secret struct {
	_ [0]func()
	// value is a pointer so that the credential stays hidden where fmt prints by reflection and
	// calls no method: a Secret in an unexported field prints the address.
	value *string
}

// NewSecret returns a Secret that holds value.
func NewSecret(value string) Secret {
	return Secret{value: &value}
}

// Reveal returns the credential. Call it only where the credential itself is sent or checked.
func (s Secret) Reveal() string {
	if s.value == nil {
		return ""
	}
	return *s.value
}

// String implements fmt.Stringer.
func (Secret) String() string {
	return redacted
}

// GoString implements fmt.GoStringer.
func (Secret) GoString() string {
	return redacted
}

// Format implements fmt.Formatter, so that every verb gives the same text.
func (Secret) Format(f fmt.State, _ rune) {
	// A failed write leaves nothing to hide, and Format cannot return it.
	_, _ = io.WriteString(f, redacted)
}

// LogValue implements slog.LogValuer.
func (Secret) LogValue() slog.Value {
	return slog.StringValue(redacted)
}

// MarshalJSON implements json.Marshaler.
func (Secret) MarshalJSON() ([]byte, error) {
	return []byte(`"` + redacted + `"`), nil
}

// MarshalText implements encoding.TextMarshaler.
func (Secret) MarshalText() ([]byte, error) {
	return []byte(redacted), nil
}
