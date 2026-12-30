package tools

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/limits"
)

// sharedCounts stands in for the store that the replicas share. It forgets which window a count is
// of, so that no test depends on the time of day.
type sharedCounts struct {
	mu      sync.Mutex
	counted map[string]int64
	// err fails every count.
	err error
}

func (c *sharedCounts) Count(_ context.Context, key string, _ time.Duration) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return 0, c.err
	}
	key = key[:strings.LastIndex(key, ":")]
	c.counted[key]++
	return c.counted[key], nil
}

// replica returns a bench whose limits are counted by counter, as one of the replicas of a server.
func replica(t *testing.T, counter limits.Counter, api http.HandlerFunc) *bench {
	t.Helper()
	b := newBench(t, false, api)
	deps := b.registry.deps
	deps.Counter = counter
	b.server = mcp.NewServer(&mcp.Implementation{Name: "test"}, nil)
	b.registry = newRegistry(b.server, deps)
	return b
}

// replicas returns two that share their counts, each with the tool that does what run does.
func replicas(t *testing.T, run func(context.Context, *call, input) (output, error)) [2]*bench {
	t.Helper()
	counter := &sharedCounts{counted: map[string]int64{}}
	both := [2]*bench{replica(t, counter, api), replica(t, counter, api)}
	for _, b := range both {
		add(b.registry, planted(run))
	}
	return both
}

// wantRefused checks that each replica refuses the next call of subject, and says whose limit it
// is.
func wantRefused(t *testing.T, both [2]*bench, subject, who string) {
	t.Helper()
	for i, b := range both {
		b.caller = member(subject)
		text, failed := b.call("planted", input{orgA})
		if !failed || !strings.Contains(text, who+" too many calls. Try again in ") {
			t.Errorf("replica %d answers a call over the limit with %q", i+1, text)
		}
	}
}

func TestReplicasShareTheLimitOfACaller(t *testing.T) {
	both := replicas(t, answers)
	for i := range callerLimit.Burst {
		if text, failed := both[i%2].call("planted", input{}); failed {
			t.Fatalf("call %d: %s", i+1, text)
		}
	}
	wantRefused(t, both, "dana", "You make")
}

func TestReplicasShareTheLimitOfAnOrganization(t *testing.T) {
	both := replicas(t, opens)
	// Each of them stays within their own limit.
	subjects := []string{"dana", "eve", "finn", "gale"}
	for i := range organizationLimit.Burst {
		b := both[i%2]
		b.caller = member(subjects[i%len(subjects)])
		if text, failed := b.call("planted", input{orgA}); failed {
			t.Fatalf("call %d: %s", i+1, text)
		}
	}
	wantRefused(t, both, "hana", "The members of this organization make")
}

func TestReadWorksWhileTheCounterFails(t *testing.T) {
	a := &things{answer: `{"id": 1, "name": "n"}`}
	b := replica(t, &sharedCounts{err: errors.New("down")}, a.ServeHTTP)
	b.registry.deps.Catalog = thingsCatalog(t)
	add(b.registry, read())
	b.read("get_thing", map[string]any{"thing_id": "t", "of_id": "o"})
	// Both limits asked the counter, and went on without it.
	for _, limit := range []string{`"limit":"caller"`, `"limit":"organization"`} {
		if got := strings.Count(b.logs.String(), limit); got != 1 {
			t.Errorf("%d warnings have %s:\n%s", got, limit, b.logs)
		}
	}
}
