package tools

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/audit"
	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/limits"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
	"github.com/permitio/permit-mcp/v2/internal/permitapi"
)

// callKey is where the context of a call holds it.
type callKey struct{}

// call is what a tool gets to do its work with. It has no way to the Permit API but open, which
// keeps to the limit of the organization and names it in the audit record.
type call struct {
	registry *registry
	record   *audit.Call
	// tier is the one of the tool, and empty when there is no such tool.
	tier catalog.Tier
	// caller is nil when the server acts with an API key.
	caller *oauth.Caller
	reply  reply
}

// authorize finds out who makes the call, and refuses it when they are blocked, or did not grant
// scope. While changes are turned off, it does not tell a caller to grant a scope that no call can
// use. The configuration alone says whether there has to be a caller. An API key has no scopes:
// what it may do is up to the Permit API.
func (c *call) authorize(req *mcp.CallToolRequest, scope string) error {
	if c.registry.deps.APIKey {
		return nil
	}
	caller, err := callerOf(req)
	if err != nil {
		return err
	}
	c.caller = caller
	// Permit has not said yet who they are, so this finds only who is blocked by their login. open
	// finds the others.
	if c.blocked() {
		return errBlocked
	}
	err = caller.RequireScope(scope)
	if err != nil && scope != oauth.ScopeRead && c.registry.changesAreOff() {
		return errChangesOff
	}
	return err
}

// open opens a session in the organization with that id, which may be empty for a member of only
// one and for an API key. A tool opens one session for each call. A call that ends without a
// session counts for its caller only, and so does one that serves refuses.
func (c *call) open(ctx context.Context, organization string) (*permitapi.Session, error) {
	//nolint:forbidigo // This is the one place that opens sessions.
	session, err := c.registry.deps.API.Open(ctx, c.caller, organization)
	// Permit can say who the caller is and open no session all the same.
	if known, ok := errors.AsType[*permitapi.MemberError](err); ok {
		c.record.MemberID = known.ID
	}
	if err == nil {
		// The Permit API has confirmed that the caller has access, so the call counts for it.
		c.record.Organization = session.Organization().ID
		if member := session.Member(); member != nil {
			c.record.MemberID = member.ID
		}
	}
	// This comes before err, as whoami answers a member who has to choose an organization.
	if c.blocked() {
		return nil, errBlocked
	}
	if err != nil {
		return nil, err
	}
	if err = c.serves(session); err != nil {
		return nil, err
	}
	limits.CountFor(ctx, c.record.Organization.String())
	if wait := c.registry.organization.Take(ctx, c.record.Organization.String()); wait > 0 {
		return nil, &limitError{"The members of this organization make", wait}
	}
	return session, nil
}

const textCanceled = "The call was canceled."

// refuse returns the answer to a call that failed with err, and records how it ended. The user is
// told what to do next. Why it failed is for the log, as an error can name what is inside the
// network of the server.
func (c *call) refuse(ctx context.Context, err error) *mcp.CallToolResult {
	outcome, text := explain(err, c.registry.deps.APIKey)
	switch ended := ctx.Err(); {
	// A call that has sent a change goes on without its client. Nothing takes the place of what is
	// said then, as the client would send the change again.
	case c.record.Outcome == audit.Unknown:
	case ended == nil || !errors.Is(err, ended): // The end of the call is not why it failed.
	case errors.Is(ended, context.Canceled):
		outcome, text = audit.Canceled, textCanceled
	default:
		text = "The call took too long and was given up."
	}
	if c.tier == catalog.TierDecide && outcome != audit.InvalidInput {
		text = undecided(text)
	}
	c.record.Outcome = outcome
	c.log(ctx, outcome, err)
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}
