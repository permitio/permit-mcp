package plan

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/permitio/permit-mcp/v2/internal/logging"
)

// The keys of the tests. They sign nothing but plans of tests.
var (
	oldKey = logging.NewSecret("permit_key_FAKE_old_0123456789abcdef")
	newKey = logging.NewSecret("permit_key_FAKE_new_0123456789abcdef")
)

// purposes are all that there are.
var purposes = []Purpose{PurposePlan, PurposeUnasked, PurposeConfirm}

// now is the time in the tests.
var now = time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)

func newSigner(t testing.TB, current logging.Secret, previous ...logging.Secret) *Signer {
	t.Helper()
	signer, err := NewSigner(current, previous...)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func digest(t testing.TB, value any) Digest {
	t.Helper()
	d, err := DigestOf(value)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func newBinding(t testing.TB) Binding {
	t.Helper()
	return Binding{
		Caller:       "https://idp.example.test\nmember",
		Organization: uuid.MustParse("11111111-0000-4000-8000-000000000001"),
		Operation:    "update_role",
		Scope:        "permit:policy:write",
		Arguments:    digest(t, map[string]any{"env_id": "dev", "role_id": "editor"}),
	}
}

func newTicket(t testing.TB) Ticket {
	t.Helper()
	return Ticket{
		ID:      uuid.MustParse("22222222-0000-4000-8000-000000000002"),
		State:   digest(t, "state"),
		Expires: now.Add(Lifetime),
	}
}

func TestVerifyReturnsTheTicketThatWasSigned(t *testing.T) {
	t.Parallel()
	signer, b, want := newSigner(t, newKey), newBinding(t), newTicket(t)
	for _, purpose := range purposes {
		token := signer.Sign(purpose, b, want)
		got, err := signer.Verify(purpose, b, token, now)
		if err != nil {
			t.Fatalf("%s: %v", purpose, err)
		}
		if got.ID != want.ID || got.State != want.State || !got.Expires.Equal(want.Expires) {
			t.Errorf("%s: the ticket is %+v, want %+v", purpose, got, want)
		}
	}
}

// TestVerifyRefusesAnotherBinding changes each field that a token is bound to, one at a time.
func TestVerifyRefusesAnotherBinding(t *testing.T) {
	t.Parallel()
	signer, signed := newSigner(t, newKey), newBinding(t)
	token := signer.Sign(PurposePlan, signed, newTicket(t))
	for name, change := range map[string]func(*Binding){
		"the caller":       func(b *Binding) { b.Caller = "https://idp.example.test\nother" },
		"no caller":        func(b *Binding) { b.Caller = "" },
		"the organization": func(b *Binding) { b.Organization[15]++ },
		"the operation":    func(b *Binding) { b.Operation = "delete_role" },
		"the scope":        func(b *Binding) { b.Scope = "permit:delete" },
		"the arguments": func(b *Binding) {
			b.Arguments = digest(t, map[string]any{"env_id": "prod", "role_id": "editor"})
		},
		// The same bytes one after the other, but not the same fields.
		"the border between two fields": func(b *Binding) {
			b.Operation, b.Scope = b.Operation+b.Scope[:1], b.Scope[1:]
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := signed
			change(&b)
			if _, err := signer.Verify(PurposePlan, b, token, now); !errors.Is(err, ErrInvalid) {
				t.Errorf("the error is %v, want ErrInvalid", err)
			}
		})
	}
}

func TestVerifyRefusesAnotherPurpose(t *testing.T) {
	t.Parallel()
	signer, b := newSigner(t, newKey), newBinding(t)
	for _, signed := range purposes {
		token := signer.Sign(signed, b, newTicket(t))
		for _, asked := range purposes {
			if _, err := signer.Verify(asked, b, token, now); errors.Is(err, ErrInvalid) ==
				(asked == signed) {
				t.Errorf("a %s as a %s: the error is %v", signed, asked, err)
			}
		}
	}
}

// TestVerifyRefusesEveryChangedByte flips a bit in each byte that a token stands for, and puts
// every other character in the place of each of its own. The last one stands for two bits only.
func TestVerifyRefusesEveryChangedByte(t *testing.T) {
	t.Parallel()
	signer, b := newSigner(t, newKey), newBinding(t)
	token := signer.Sign(PurposePlan, b, newTicket(t))
	refused := func(changed, what string) {
		t.Helper()
		if _, err := signer.Verify(PurposePlan, b, changed, now); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: the error is %v, want ErrInvalid", what, err)
		}
	}
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		t.Fatal(err)
	}
	for i := range raw {
		raw[i] ^= 1
		refused(base64.RawURLEncoding.EncodeToString(raw), fmt.Sprintf("byte %d", i))
		raw[i] ^= 1
	}
	for i := range token {
		for _, other := range "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_" +
			"\n\r=+/ " {
			if changed := token[:i] + string(other) + token[i+1:]; changed != token {
				refused(changed, fmt.Sprintf("character %d as %q", i, other))
			}
		}
	}
	for what, changed := range map[string]string{
		"nothing": "", "a token cut short": token[:len(token)-1], "a longer token": token + "A",
		"a token and a line break": token + "\n", "two tokens": token + token,
	} {
		refused(changed, what)
	}
}

func TestVerifyRefusesAnExpiredToken(t *testing.T) {
	t.Parallel()
	signer, b, ticket := newSigner(t, newKey), newBinding(t), newTicket(t)
	token := signer.Sign(PurposePlan, b, ticket)
	if _, err := signer.Verify(
		PurposePlan,
		b,
		token,
		ticket.Expires.Add(-time.Second),
	); err != nil {
		t.Errorf("a second before the end: %v", err)
	}
	if _, err := signer.Verify(PurposePlan, b, token, ticket.Expires); !errors.Is(err, ErrExpired) {
		t.Errorf("at the end the error is %v, want ErrExpired", err)
	}
	// Whoever cannot make a valid token does not learn that it would have expired.
	b.Operation = "delete_role"
	if _, err := signer.Verify(PurposePlan, b, token, ticket.Expires); !errors.Is(err, ErrInvalid) {
		t.Errorf("an expired token for something else: the error is %v, want ErrInvalid", err)
	}
}

// TestRotation goes through the steps of a rotation of the key with several replicas.
func TestRotation(t *testing.T) {
	t.Parallel()
	b, ticket := newBinding(t), newTicket(t)
	before := newSigner(t, oldKey)
	// Every replica knows the new key before the first one signs with it.
	ready := newSigner(t, oldKey, newKey)
	during := newSigner(t, newKey, oldKey)
	after := newSigner(t, newKey)
	for name, tt := range map[string]struct {
		signs, verifies *Signer
		want            error
	}{
		"an open plan of the old key":           {before, during, nil},
		"a new plan at a replica to be changed": {during, ready, nil},
		"a new plan while both are known":       {during, during, nil},
		"a new plan once the old key is gone":   {during, after, nil},
		"a plan of the retired key":             {before, after, ErrInvalid},
		"a new plan where the key is not known": {during, before, ErrInvalid},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			token := tt.signs.Sign(PurposePlan, b, ticket)
			if _, err := tt.verifies.Verify(PurposePlan, b, token, now); !errors.Is(err, tt.want) {
				t.Errorf("the error is %v, want %v", err, tt.want)
			}
		})
	}
}

func TestNewSignerRefusesAShortKey(t *testing.T) {
	t.Parallel()
	const short = "permit_key_FAKE_short"
	for name, keys := range map[string][]logging.Secret{
		"no key":               {{}},
		"a short key":          {logging.NewSecret(short)},
		"a short previous key": {newKey, logging.NewSecret(short)},
		"an empty previous":    {newKey, logging.NewSecret("")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := NewSigner(keys[0], keys[1:]...)
			if err == nil || strings.Contains(err.Error(), short) {
				t.Errorf("the error is %v, want one that does not hold the key", err)
			}
		})
	}
}

func TestASignerPrintsNoKey(t *testing.T) {
	t.Parallel()
	signer := newSigner(t, newKey, oldKey)
	for _, text := range []string{
		fmt.Sprintf("%v %+v %#v", signer, signer, signer), fmt.Sprintf("%v %+v", *signer, *signer),
	} {
		if strings.Contains(text, "permit_key_FAKE") {
			t.Errorf("it prints as %s", text)
		}
	}
}

func decode(t *testing.T, text string) any {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestDigestOf(t *testing.T) {
	t.Parallel()
	const text = `{"a": {"x": 1, "y": [1, 2]}, "b": 9007199254740993}`
	want := digest(t, decode(t, text))
	for other, same := range map[string]bool{
		`{"b": 9007199254740993, "a": {"y": [1, 2], "x": 1}}`: true,
		// The same as the number above when both are read as a float64.
		`{"a": {"x": 1, "y": [1, 2]}, "b": 9007199254740992}`:            false,
		`{"a": {"x": 1, "y": [2, 1]}, "b": 9007199254740993}`:            false,
		`{"a": {"x": "1", "y": [1, 2]}, "b": 9007199254740993}`:          false,
		`{"a": {"x": 1, "y": [1, 2]}, "b": 9007199254740993, "c": null}`: false,
	} {
		if got := digest(t, decode(t, other)); (got == want) != same {
			t.Errorf("the digest of %s is the same: %t, want %t", other, got == want, same)
		}
	}
	if _, err := DigestOf(func() {}); err == nil {
		t.Error("there is a digest of what is no JSON")
	}
}
