package permitapi

import (
	"context"
	"errors"

	"github.com/permitio/permit-mcp/v2/internal/limits"
)

// weightOfValue and weightOfObject are how many bytes a value in a list or an object takes in
// memory beside its text, and an object beside its values.
const weightOfValue, weightOfObject = 40, 300

// weightOfEscape is how many bytes more a character takes that is written with 6 bytes when a value
// is made JSON again, as <, > and & are.
const weightOfEscape = 12

// copies is how often the text of an answer is in memory while it is decoded: as it came, as the
// caller gets it, in the buffer of the decoder, and in the texts of the decoded value.
const copies = 4

// Weight returns about how much memory a JSON text takes at most, while it is decoded and after
// that: its own size for each of the copies, and more for each value and each character that is
// escaped. One of 4 MiB with small objects takes 200 MiB. Less can stay: empty objects weigh four
// times what they take. More can be there for a moment: a fifth while a list of zeros or empty
// texts grows, and a sixth while a buffer has just doubled for a text of a little over 1 or 2 MiB.
func Weight(text []byte) int64 {
	total, quoted := copies*len(text), false
	for i := 0; i < len(text); i++ {
		switch b := text[i]; {
		case b == '\\':
			// Only a text has one, and what comes after it does not end the text.
			i++
		case b == '"':
			quoted = !quoted
		case quoted && (b == '<' || b == '>' || b == '&' || b == 0xe2):
			// The line separators, U+2028 and U+2029, begin with the last one.
			total += weightOfEscape
		case quoted:
		case b == '{':
			total += weightOfObject
		case b == '[', b == ',', b == ':':
			total += weightOfValue
		}
	}
	return int64(total)
}

// withRoom calls ask, which sends a request and returns its answer, within the memory for the
// answers of all requests. How long an answer is shows only when it is there. So this takes room
// for the longest one first, and trades that for the weight before anything decodes the answer.
// It returns the error of ask, limits.ErrNoRoom, or ErrTooLong for an answer that needs more than
// all of the memory. After an error it holds nothing.
func withRoom(ctx context.Context, ask func() ([]byte, error)) error {
	if err := limits.Take(ctx, maxAnswerBytes); err != nil {
		return notTaken(err)
	}
	answer, err := ask()
	if err != nil {
		limits.Give(ctx, maxAnswerBytes)
		return err
	}
	more := Weight(answer) - maxAnswerBytes
	if more <= 0 {
		limits.Give(ctx, -more)
		return nil
	}
	if err = limits.Take(ctx, more); err != nil {
		limits.Give(ctx, maxAnswerBytes)
		return notTaken(err)
	}
	return nil
}

// Reserve takes the room for the answer to a write, which Write itself does not do: once the write
// is sent, nothing may refuse it. Call it before anything that cannot be undone.
func (s *Session) Reserve(ctx context.Context) error {
	if err := limits.Take(ctx, maxAnswerBytes); err != nil {
		return notTaken(err)
	}
	return nil
}

// notTaken returns the error for an answer that got no room.
func notTaken(err error) error {
	if errors.Is(err, limits.ErrNeverFits) {
		return ErrTooLong
	}
	return err
}
