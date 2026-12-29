package oauth_test

import (
	"testing"

	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

func TestScopes(t *testing.T) {
	for scope, want := range map[string]string{
		oauth.ScopeRead:        "permit:read",
		oauth.ScopeDataWrite:   "permit:data:write",
		oauth.ScopePolicyWrite: "permit:policy:write",
		oauth.ScopeDelete:      "permit:delete",
		oauth.ScopeAdmin:       "permit:admin",
	} {
		if scope != want {
			t.Errorf("the scope is %q, want %q", scope, want)
		}
	}
}

func TestCallerHasScope(t *testing.T) {
	caller := &oauth.Caller{Scopes: []string{oauth.ScopeRead, oauth.ScopeDelete}}
	tests := []struct {
		name   string
		caller *oauth.Caller
		scope  string
		want   bool
	}{
		{"a granted scope", caller, oauth.ScopeRead, true},
		{"the last granted scope", caller, oauth.ScopeDelete, true},
		{"a scope that is not granted", caller, oauth.ScopeAdmin, false},
		{"a part of a granted scope", caller, "permit", false},
		{"the empty scope", caller, "", false},
		{"a caller without scopes", &oauth.Caller{}, oauth.ScopeRead, false},
		{"no caller", nil, oauth.ScopeRead, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.caller.HasScope(tt.scope); got != tt.want {
				t.Errorf("HasScope(%q) = %t, want %t", tt.scope, got, tt.want)
			}
		})
	}
}
