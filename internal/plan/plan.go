// Package plan makes and checks the ids of planned changes. The id of a plan is a signed token: the
// server keeps no plan, and whoever applies one has to send the same change again. Any replica that
// knows the key can check it.
package plan

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"time"
	"uuid"

	"github.com/permitio/permit-mcp/v2/internal/logging"
)

// Lifetime is how long a plan can be applied. The description of plan_change and the README have it
// in words.
const Lifetime = 5 * time.Minute

// minKeyLength is the length of the shortest key, which is that of the hash.
const minKeyLength = sha256.Size

// The errors of Verify.
var (
	// ErrInvalid says that the signer did not make the token, or made it for something else.
	ErrInvalid = errors.New("plan: the token is not valid for this")
	// ErrExpired says that the token was valid and is too old.
	ErrExpired = errors.New("plan: the token has expired")
)

// Purpose is what a token is for. One for another purpose is not valid.
type Purpose string

// The purposes.
const (
	// PurposePlan is for the id of a plan.
	PurposePlan Purpose = "plan"
	// PurposeUnasked is for the id of a plan that a person should confirm, made for a client that
	// cannot ask them. As it is not that of any other plan, a client cannot get around the question
	// by saying after the plan that it has no way to ask.
	PurposeUnasked Purpose = "unasked"
	// PurposeConfirm is for what a client sends back when the person confirmed a plan. The ID in
	// its Ticket is that of the plan.
	PurposeConfirm Purpose = "confirm"
)

// Binding is what a token is valid for. The token does not hold it: whoever checks one says what
// it has to be for.
type Binding struct {
	// Caller is the key of the caller, and empty for an API key.
	Caller       string
	Organization uuid.UUID
	Operation    string
	Scope        string
	// Arguments is the digest of all arguments, which also name the project and the environment.
	Arguments Digest
}

// Ticket is what a token holds.
type Ticket struct {
	// ID is what makes a plan usable once: whoever applies it claims this.
	ID uuid.UUID
	// State is the digest of the state that the plan was made from.
	State Digest
	// Expires is in whole seconds.
	Expires time.Time
}

// Digest stands for a JSON value. It is a whole hash: a client chooses the arguments of a plan and
// those of its apply, so a short one would let it look for two with the same digest.
type Digest [sha256.Size]byte

// DigestOf returns the digest of a JSON value. The order of the keys of an object does not matter.
// Decode the value with UseNumber: a number counts as it is written, and one that went through a
// float64 can be another one.
func DigestOf(value any) (Digest, error) {
	// It writes the keys of a map in their order.
	text, err := json.Marshal(value)
	if err != nil {
		return Digest{}, fmt.Errorf("plan: a value without a digest: %w", err)
	}
	return sha256.Sum256(text), nil
}

// The parts of a token, one after the other.
const (
	expiryAt  = len(uuid.UUID{})
	stateAt   = expiryAt + 8
	macAt     = stateAt + len(Digest{})
	tokenSize = macAt + sha256.Size
)

// encoding is how a token is text. It is strict, because the last character has bits to spare, and
// there must be only one text for a token.
var encoding = base64.RawURLEncoding.Strict()

// tokenLength is the length of a token as text.
var tokenLength = encoding.EncodedLen(tokenSize)

// Signer signs tokens and checks them.
type Signer struct {
	current  logging.Secret
	previous []logging.Secret
}

// NewSigner returns a Signer that signs with current, and also takes what one of previous signed.
// To rotate the key, start every replica with the new key among previous, then with the new key as
// current and the old one as previous, and leave the old one out once Lifetime has passed.
func NewSigner(current logging.Secret, previous ...logging.Secret) (*Signer, error) {
	for _, key := range append([]logging.Secret{current}, previous...) {
		if len(key.Reveal()) < minKeyLength {
			return nil, fmt.Errorf("plan: a key needs at least %d characters", minKeyLength)
		}
	}
	return &Signer{current: current, previous: previous}, nil
}

// Sign returns a token that holds t and is valid for p and b only.
func (s *Signer) Sign(p Purpose, b Binding, t Ticket) string {
	token := make([]byte, 0, tokenSize)
	token = append(token, t.ID[:]...)
	//nolint:gosec // The bits of a time before 1970 come back as that time.
	token = binary.BigEndian.AppendUint64(token, uint64(t.Expires.Unix()))
	token = append(token, t.State[:]...)
	return encoding.EncodeToString(append(token, mac(s.current, p, b, token)...))
}

// Verify returns what a token holds. It returns ErrInvalid unless this signer, or one with a key
// that it knows, signed the token for p and b, and ErrExpired when that was too long ago.
func (s *Signer) Verify(p Purpose, b Binding, token string, now time.Time) (Ticket, error) {
	raw, err := encoding.DecodeString(token)
	// The length of the text counts too, because the decoder skips line breaks.
	if err != nil || len(raw) != tokenSize || len(token) != tokenLength {
		return Ticket{}, ErrInvalid
	}
	valid := hmac.Equal(raw[macAt:], mac(s.current, p, b, raw[:macAt]))
	for _, key := range s.previous {
		valid = hmac.Equal(raw[macAt:], mac(key, p, b, raw[:macAt])) || valid
	}
	if !valid {
		return Ticket{}, ErrInvalid
	}
	//nolint:gosec // Sign wrote it from an int64.
	expires := time.Unix(int64(binary.BigEndian.Uint64(raw[expiryAt:stateAt])), 0)
	if !now.Before(expires) {
		return Ticket{}, ErrExpired
	}
	return Ticket{
		ID: uuid.UUID(raw[:expiryAt]), State: Digest(raw[stateAt:macAt]), Expires: expires,
	}, nil
}

// mac returns the code that proves that key signed content for p and b.
func mac(key logging.Secret, p Purpose, b Binding, content []byte) []byte {
	code := hmac.New(sha256.New, []byte(key.Reveal()))
	for _, field := range [][]byte{
		[]byte(p), []byte(b.Caller), b.Organization[:], []byte(b.Operation), []byte(b.Scope),
		b.Arguments[:], content,
	} {
		writeField(code, field)
	}
	return code.Sum(nil)
}

// writeField writes a field with its length, so that no two lists of fields are the same bytes. A
// hash returns no error.
func writeField(to hash.Hash, field []byte) {
	_, _ = to.Write(binary.BigEndian.AppendUint64(nil, uint64(len(field))))
	_, _ = to.Write(field)
}
