package tools

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/permitio/permit-mcp/v2/internal/catalog"
	"github.com/permitio/permit-mcp/v2/internal/oauth"
)

// PlantedTiers are the tiers of the tools that RegisterPlanted registers.
var PlantedTiers = []catalog.Tier{
	catalog.TierDecide, catalog.TierRead, catalog.TierDataWrite, catalog.TierPolicyWrite,
	catalog.TierDelete, catalog.TierAdmin,
}

// plantedInput is the input of a tool that writes, and deletes when it is told to.
type plantedInput struct {
	Delete bool `json:"delete,omitempty"`
}

// RegisterPlanted is Register with other tools: one for each tier, named like it, and one named
// change, whose calls need the scope to delete when their input says delete. A tool that runs calls
// ran.
func RegisterPlanted(s *mcp.Server, deps Deps, ran func()) []Info {
	r := newRegistry(s, deps)
	plant := func(name string, tier catalog.Tier, scopeOf func(plantedInput, bool) string) {
		add(r, definition[plantedInput, output]{
			name: name, title: "t", description: "d", operation: "test." + name,
			scope: tier.Scope(), tier: tier, destructive: tier == catalog.TierDelete,
			scopeOf: scopeOf,
			targets: func(plantedInput) []string { return nil },
			run: func(context.Context, *call, plantedInput) (output, error) {
				ran()
				return output{}, nil
			},
		})
	}
	for _, tier := range PlantedTiers {
		plant(string(tier), tier, nil)
	}
	plant("change", catalog.TierPolicyWrite, func(in plantedInput, _ bool) string {
		if in.Delete {
			return oauth.ScopeDelete
		}
		return ""
	})
	return r.infos
}
