package catalog

// dataExportEntries are the decisions about the operations below /v2/data-export.
var dataExportEntries = map[string]Entry{
	"start_organization_export": {
		Reason: "It exports all data of the organization, secrets too.",
		Tier:   TierAdmin,
	},
	"get_organization_export": {
		Reason: "It answers with a link to all data of the organization, secrets too.",
		Tier:   TierAdmin,
	},
}
