package plan

import (
	"errors"
	"testing"
)

// FuzzVerify looks for a token that passes and that the signer did not make.
func FuzzVerify(f *testing.F) {
	signer, b, ticket := newSigner(f, newKey, oldKey), newBinding(f), newTicket(f)
	valid := signer.Sign(PurposePlan, b, ticket)
	// One that passes, one for something else, one of another signer, and one that is cut short.
	f.Add(valid)
	f.Add(signer.Sign(PurposeConfirm, b, ticket))
	f.Add(newSigner(f, oldKey).Sign(PurposePlan, b, ticket))
	f.Add(valid[:len(valid)-4])
	f.Add("")
	old := newSigner(f, oldKey).Sign(PurposePlan, b, ticket)
	f.Fuzz(func(t *testing.T, token string) {
		got, err := signer.Verify(PurposePlan, b, token, now)
		if made := token == valid || token == old; made != (err == nil) {
			t.Fatalf("%q: the error is %v, and the signer made it: %t", token, err, made)
		}
		if err != nil && (!errors.Is(err, ErrInvalid) || got != Ticket{}) {
			t.Fatalf("%q: %+v and %v, want no ticket and ErrInvalid", token, got, err)
		}
	})
}
