package permitapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/permitio/permit-mcp/v2/internal/credentials/httpcall"
	"github.com/permitio/permit-mcp/v2/internal/limits"
)

func TestWeight(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]int64{
		`0`:          1 * copies,
		`[0,0]`:      5*copies + 2*weightOfValue,
		`{"a":0}`:    7*copies + weightOfObject + weightOfValue,
		`",:[{"`:     6 * copies,
		`"\",[{"`:    7 * copies,
		`["\\",0]`:   8*copies + 2*weightOfValue,
		`"a<>&"`:     6*copies + 3*weightOfEscape,
		"\"\u2028\"": 5*copies + weightOfEscape,
	} {
		if got := Weight([]byte(text)); got != want {
			t.Errorf("%s weighs %d, want %d", text, got, want)
		}
	}
}

// heavy is an answer that weighs more than the longest one is long.
var heavy = "[" + strings.Repeat("{},", 20_000) + "{}]"

// TestReadHoldsWhatItsAnswerWeighs looks at what is taken while the request is under way, and
// after it.
func TestReadHoldsWhatItsAnswerWeighs(t *testing.T) {
	const size = 10 * maxAnswerBytes
	for name, tt := range map[string]struct {
		// last is the last answer. The ones before it are failures that Read tries again after.
		last answer
		held int64
	}{
		"a light answer": {body(200, nil, strings.NewReader(`{"a":0}`)), Weight([]byte(`{"a":0}`))},
		"a heavy answer": {body(200, nil, strings.NewReader(heavy)), Weight([]byte(heavy))},
		"a refusal":      {refusal(404, ""), 0},
		"a failure":      {refusal(503, ""), 0},
		"no connection":  {noConnection(), 0},
		"an answer that is too long": {
			body(200, nil, strings.NewReader(strings.Repeat(" ", maxAnswerBytes+1))), 0,
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := limits.NewBudget(size)
				under := func(next answer) answer {
					return func(r *http.Request) (*http.Response, error) {
						if held := b.Held(); held != maxAnswerBytes {
							t.Errorf("%d bytes are taken while a request is under way", held)
						}
						return next(r)
					}
				}
				api := &script{answers: []answer{
					under(refusal(429, "")), under(noConnection()), under(tt.last),
				}}
				ctx, end := b.Begin(t.Context())
				var out json.RawMessage
				err := sessionOver(t, api, bySubject{}).Read(ctx, &out, nil, "v2", "things")
				if failed := tt.held == 0; (err != nil) != failed {
					t.Errorf("got %v", err)
				}
				if held := b.Held(); held != tt.held {
					t.Errorf("%d bytes are taken after it, want %d", held, tt.held)
				}
				end()
				if held := b.Held(); held != 0 {
					t.Errorf("%d bytes are taken after the call", held)
				}
			})
		})
	}
}

// TestAReadWithoutRoom has others hold all but a part of the budget.
func TestAReadWithoutRoom(t *testing.T) {
	const size = 10 * maxAnswerBytes
	for name, tt := range map[string]struct {
		size, free int64
		requests   int
		want       error
	}{
		"for a request":        {size, maxAnswerBytes - 1, 0, limits.ErrNoRoom},
		"for the answer":       {size, maxAnswerBytes, 1, limits.ErrNoRoom},
		"ever for the answer":  {maxAnswerBytes, maxAnswerBytes, 1, ErrTooLong},
		"ever for any request": {1, 1, 0, ErrTooLong},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := limits.NewBudget(tt.size)
				others, endOthers := b.Begin(t.Context())
				defer endOthers()
				if err := limits.Take(others, tt.size-tt.free); err != nil {
					t.Fatal(err)
				}
				ctx, end := b.Begin(t.Context())
				defer end()
				api := &script{answers: []answer{body(200, nil, strings.NewReader(heavy))}}
				var out json.RawMessage
				err := sessionOver(t, api, bySubject{}).Read(ctx, &out, nil, "v2", "things")
				if !errors.Is(err, tt.want) || out != nil {
					t.Errorf("got %v and an answer of %d bytes, want %v", err, len(out), tt.want)
				}
				if errors.Is(tt.want, ErrTooLong) &&
					!strings.Contains(err.Error(), "the request to the Permit API failed") {
					t.Errorf("the error is %v", err)
				}
				if len(api.at) != tt.requests {
					t.Errorf("%d requests were sent, want %d", len(api.at), tt.requests)
				}
				if held := b.Held(); held != tt.size-tt.free {
					t.Errorf("it left %d bytes taken", held-(tt.size-tt.free))
				}
			})
		})
	}
}

func TestAWriteTakesNoRoom(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		b := limits.NewBudget(1)
		ctx, end := b.Begin(t.Context())
		defer end()
		api, session := recordingInMemory(t, replying(200, heavy))
		if err := write(ctx, session); err != nil {
			t.Error(err)
		}
		api.checkArrived(t, 1)
		if held := b.Held(); held != 0 {
			t.Errorf("it took %d bytes", held)
		}
	})
}

// TestADecisionWithoutRoom has a budget in which no answer fits, for one reason or the other.
func TestADecisionWithoutRoom(t *testing.T) {
	const size = 10 * maxAnswerBytes
	for name, tt := range map[string]struct {
		size, held int64
		want       error
	}{
		"now":  {size, size, limits.ErrNoRoom},
		"ever": {1, 0, httpcall.ErrTooLong},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := limits.NewBudget(tt.size)
				others, endOthers := b.Begin(t.Context())
				defer endOthers()
				if err := limits.Take(others, tt.held); err != nil {
					t.Fatal(err)
				}
				ctx, end := b.Begin(t.Context())
				defer end()
				pdp := httptest.NewTestServer(t, http.HandlerFunc(
					func(http.ResponseWriter, *http.Request) { t.Error("the PDP was asked") }))
				allowed, err := newDecider(t, pdp).Check(ctx, Question{})
				if checkUndecided(t, allowed, err); !errors.Is(err, tt.want) {
					t.Errorf("got %v, want %v", err, tt.want)
				}
			})
		})
	}
}

func TestADecisionHoldsWhatItsAnswerWeighs(t *testing.T) {
	t.Parallel()
	const text = `{"allow": true}`
	for status, want := range map[int]int64{200: Weight([]byte(text)), 500: 0} {
		synctest.Test(t, func(t *testing.T) {
			b := limits.NewBudget(maxAnswerBytes)
			answer := func(w http.ResponseWriter, _ *http.Request) {
				if held := b.Held(); held != maxAnswerBytes {
					t.Errorf("%d bytes are taken while a question is under way", held)
				}
				w.WriteHeader(status)
				_, _ = io.WriteString(w, text)
			}
			pdp := httptest.NewTestServer(t, http.HandlerFunc(answer))
			ctx, end := b.Begin(t.Context())
			_, err := newDecider(t, pdp).Check(ctx, Question{})
			if (err == nil) != (status == 200) {
				t.Error(err)
			}
			if held := b.Held(); held != want {
				t.Errorf("%d bytes are taken after a %d, want %d", held, status, want)
			}
			end()
		})
	}
}
