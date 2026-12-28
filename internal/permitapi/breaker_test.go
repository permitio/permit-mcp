package permitapi

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/permitio/permit-mcp/v2/internal/credentials/httpcall"
	"github.com/permitio/permit-mcp/v2/internal/logging"
)

// failures is how many requests in a row have to fail for no more to be sent.
const failures = 10

func get(ctx context.Context, session *Session) error {
	return session.Get(ctx, &struct{}{}, nil, "v2", "users")
}

// deciderOver returns a Decider whose questions go to transport.
func deciderOver(t *testing.T, transport http.RoundTripper) *Decider {
	t.Helper()
	pdp, err := NewPDP("https://pdp.permit.test", &http.Client{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	return &Decider{pdp: pdp, key: logging.NewSecret(tokenOf("environment"))}
}

func check(ctx context.Context, decider *Decider) (bool, error) {
	return decider.Check(
		ctx,
		Question{User: "dana-ASKED", Action: "read-ASKED", Resource: document},
	)
}

// downs are the ways in which a service is down.
func downs() map[string]answer {
	return map[string]answer{
		"no connection": noConnection(),
		"no answer": func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		},
	}
}

func TestAPermitAPIThatIsDownIsNotAsked(t *testing.T) {
	for name, down := range downs() {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				api := &script{answers: []answer{down}}
				session := sessionOver(t, api, bySubject{})
				for range failures {
					_ = get(t.Context(), session)
				}
				err := get(t.Context(), session)
				if !errors.Is(err, ErrUnavailable) || !errors.Is(err, httpcall.ErrOpen) ||
					!strings.Contains(err.Error(), "the request to the Permit API failed: ") {
					t.Errorf("the error is %v", err)
				}
				checkText(t, err)
				if len(api.at) != failures {
					t.Errorf("%d requests were sent, want %d", len(api.at), failures)
				}
			})
		})
	}
}

// TestOneCallerDoesNotStopThePermitAPI has a name that always gets a 500, and a caller who reads it
// over and over.
func TestOneCallerDoesNotStopThePermitAPI(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := &script{answers: []answer{refusal(500, "")}}
		session := sessionOver(t, api, bySubject{})
		for range failures {
			_ = session.Read(t.Context(), &struct{}{}, nil, "v2", "users")
		}
		api.answers = []answer{body(200, nil, strings.NewReader(`{}`))}
		if err := get(t.Context(), session); err != nil {
			t.Errorf("the next request gave %v", err)
		}
	})
}

func TestReadDoesNotWaitForAPermitAPIThatIsDown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		api := &script{answers: []answer{refusal(503, "")}}
		session := sessionOver(t, api, bySubject{})
		for range failures {
			_ = get(t.Context(), session)
		}
		start := time.Now()
		err := session.Read(t.Context(), &struct{}{}, nil, "v2", "users")
		if !errors.Is(err, ErrUnavailable) || !errors.Is(err, httpcall.ErrOpen) {
			t.Errorf("the error is %v", err)
		}
		if waited := time.Since(start); waited != 0 || len(api.at) != failures {
			t.Errorf("Read waited for %s, and %d requests were sent", waited, len(api.at))
		}
	})
}

func TestAPDPThatIsDownIsNotAsked(t *testing.T) {
	for name, down := range downs() {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				pdp := &script{answers: []answer{down}}
				decider := deciderOver(t, pdp)
				for range failures {
					_, _ = check(t.Context(), decider)
				}
				got, err := check(t.Context(), decider)
				failed := checkUndecided(t, got, err)
				if failed.Status != 0 || !errors.Is(err, httpcall.ErrOpen) {
					t.Errorf("the error is %v with the status %d", err, failed.Status)
				}
				if len(pdp.at) != failures {
					t.Errorf("%d questions were sent, want %d", len(pdp.at), failures)
				}
			})
		})
	}
}

// TestAPDPThatIsDownDoesNotStopThePermitAPI has one transport for both, as the server does.
func TestAPDPThatIsDownDoesNotStopThePermitAPI(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		both := &script{answers: []answer{func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "pdp.permit.test" {
				return noConnection()(r)
			}
			return body(200, nil, strings.NewReader(`{}`))(r)
		}}}
		decider := deciderOver(t, both)
		for range failures {
			_, _ = check(t.Context(), decider)
		}
		if _, err := check(t.Context(), decider); !errors.Is(err, httpcall.ErrOpen) {
			t.Errorf("the PDP is still asked: %v", err)
		}
		if err := get(t.Context(), sessionOver(t, both, bySubject{})); err != nil {
			t.Errorf("the Permit API gave %v", err)
		}
	})
}
