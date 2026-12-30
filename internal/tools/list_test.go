package tools

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// versions are the two versions of the protocol that the server serves.
var versions = []string{"2026-07-28", "2025-11-25"}

// listing is a server with a tool of each tier and one that did not go through add, and a client
// of it.
type listing struct {
	t      *testing.T
	client *mcp.ClientSession
	// caller is who the next lists are for; nil is nobody.
	caller *oauth.Caller
	// sent is what the server sent for the last page.
	sent string
}

// newListing returns a listing whose client speaks version and gets pageSize tools on a page, or
// all of them when pageSize is 0.
func newListing(t *testing.T, apiKey bool, version string, pageSize int) *listing {
	t.Helper()
	s := mcp.NewServer(&mcp.Implementation{Name: "test"},
		&mcp.ServerOptions{PageSize: pageSize})
	r := newRegistry(s, Deps{APIKey: apiKey, Logger: slog.New(slog.DiscardHandler)})
	for _, tier := range []catalog.Tier{
		catalog.TierDecide, catalog.TierRead, catalog.TierDataWrite, catalog.TierPolicyWrite,
		catalog.TierDelete, catalog.TierAdmin,
	} {
		add(r, ofTier(tier))
	}
	mcp.AddTool(s, &mcp.Tool{Name: "stray"},
		func(context.Context, *mcp.CallToolRequest, struct{}) (*mcp.CallToolResult, any, error) {
			return nil, nil, nil
		})

	l := &listing{t: t}
	// The last one added runs first: it signs the caller in, as Protect does, and keeps what the
	// server sends.
	s.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			list, ok := req.(*mcp.ListToolsRequest)
			if !ok {
				return next(ctx, method, req)
			}
			list.Extra = &mcp.RequestExtra{TokenInfo: tokenInfo(t, l.caller)}
			result, err := next(ctx, method, req)
			sent, encoding := json.Marshal(result)
			if encoding != nil {
				t.Error(encoding)
			}
			l.sent = string(sent)
			return result, err
		}
	})
	forServer, forClient := mcp.NewInMemoryTransports()
	served, err := s.Connect(t.Context(), forServer, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	l.client, err = client.Connect(t.Context(), forClient,
		&mcp.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = l.client.Close()
		_ = served.Wait()
	})
	if got := l.client.InitializeResult().ProtocolVersion; got != version {
		t.Fatalf("the protocol version is %s, want %s", got, version)
	}
	return l
}

// ofTier returns a tool of tier, named after it.
func ofTier(tier catalog.Tier) definition[input, output] {
	d := planted(answers)
	d.name, d.tier, d.scope = string(tier), tier, tier.Scope()
	d.destructive = tier == catalog.TierDelete
	return d
}

// names returns the names of the tools on all pages of the list.
func (l *listing) names() []string {
	l.t.Helper()
	var names []string
	for tool, err := range l.client.Tools(l.t.Context(), nil) {
		if err != nil {
			l.t.Fatal(err)
		}
		names = append(names, tool.Name)
	}
	return names
}

// TestTheListFollowsTheScopes checks which tools are listed to whom.
func TestTheListFollowsTheScopes(t *testing.T) {
	ofTiers := []string{"admin", "data_write", "decide", "delete", "policy_write", "read"}
	everyScope := member("dana", oauth.ScopeRead, oauth.ScopeDataWrite, oauth.ScopePolicyWrite,
		oauth.ScopeDelete, oauth.ScopeAdmin)
	for name, tt := range map[string]struct {
		apiKey bool
		caller *oauth.Caller
		want   []string
	}{
		"permit:read": {
			caller: member("dana", oauth.ScopeRead), want: []string{"decide", "read"},
		},
		"permit:data:write": {
			caller: member("dana", oauth.ScopeDataWrite), want: []string{"data_write"},
		},
		"permit:policy:write": {
			caller: member("dana", oauth.ScopePolicyWrite), want: []string{"policy_write"},
		},
		"permit:delete": {
			caller: member("dana", oauth.ScopeDelete), want: []string{"delete"},
		},
		"permit:admin": {
			caller: member("dana", oauth.ScopeAdmin), want: []string{"admin"},
		},
		"every scope":        {caller: everyScope, want: ofTiers},
		"no scope of a tool": {caller: member("dana", "openid")},
		"no caller":          {},
		"an API key": {
			apiKey: true, want: slices.Concat(ofTiers, []string{"stray"}),
		},
	} {
		for _, version := range versions {
			t.Run(name+"/"+version, func(t *testing.T) {
				l := newListing(t, tt.apiKey, version, 0)
				l.caller = tt.caller
				if got := l.names(); !slices.Equal(got, tt.want) {
					t.Errorf("the tools are %q, want %q", got, tt.want)
				}
				if len(tt.want) == 0 && !strings.Contains(l.sent, `"tools":[]`) {
					t.Errorf("an empty list was sent as %s", l.sent)
				}
			})
		}
	}
}

// TestTheListFollowsTheTokenOfEachRequest has tokens take turns on one connection.
func TestTheListFollowsTheTokenOfEachRequest(t *testing.T) {
	for _, version := range versions {
		t.Run(version, func(t *testing.T) {
			l := newListing(t, false, version, 0)
			for _, turn := range []struct {
				caller *oauth.Caller
				want   []string
			}{
				{member("dana", oauth.ScopeDelete), []string{"delete"}},
				{member("dana", oauth.ScopeRead), []string{"decide", "read"}},
				{member("dana", oauth.ScopeDelete), []string{"delete"}},
				{nil, nil},
			} {
				l.caller = turn.caller
				if got := l.names(); !slices.Equal(got, turn.want) {
					t.Errorf("the tools are %q, want %q", got, turn.want)
				}
			}
		})
	}
}

// TestAFilteredListKeepsItsCursor pages through the list, where a page can come out empty.
func TestAFilteredListKeepsItsCursor(t *testing.T) {
	for _, version := range versions {
		t.Run(version, func(t *testing.T) {
			l := newListing(t, false, version, 2)
			l.caller = member("dana", oauth.ScopeRead)
			if got, want := l.names(), []string{"decide", "read"}; !slices.Equal(got, want) {
				t.Errorf("the tools are %q, want %q", got, want)
			}
		})
	}
}
