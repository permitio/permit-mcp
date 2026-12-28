package server

import (
	"context"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/limits"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// onceAMinute is how often a refusal is logged that says the same as the one before.
var onceAMinute = limits.Limit{PerMinute: 1, Burst: 1}

// refusals logs the requests that are refused before anybody knows which tool they call, so that
// they have no audit record. It logs a reason once a minute for each caller, as the requests that
// follow would flood the log.
type refusals struct {
	log      *audit.Log
	reported *limits.Limiter
}

func newRefusals(log *audit.Log) *refusals {
	return &refusals{log: log, reported: limits.New(onceAMinute)}
}

// add logs that a request of caller is refused. The reason is a fixed text.
func (r *refusals) add(ctx context.Context, caller *oauth.Caller, reason string) {
	if r.reported.Take(caller.Key()+"\n"+reason) == 0 {
		r.log.RequestRefused(ctx, caller, reason)
	}
}
