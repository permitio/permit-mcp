package catalog

import "maps"

// sections are the entries by the section of the path that their operations are in, the part after
// "/v2/".
var sections = map[string]map[string]Entry{
	"activity":         activityEntries,
	"api-key":          apiKeyEntries,
	"audit-log-replay": auditLogReplayEntries,
	"data-export":      dataExportEntries,
	"deprecated":       deprecatedEntries,
	"elements":         elementsEntries,
	"facts":            factsEntries,
	"history":          historyEntries,
	"internal":         internalEntries,
	"members":          membersEntries,
	"orgs":             orgsEntries,
	"pdps":             pdpsEntries,
	"policy_guards":    policyGuardsEntries,
	"projects":         projectsEntries,
	"schema":           schemaEntries,
}

// Default returns the operations of the Permit API with the decisions of this server about them.
func Default() (*Catalog, error) {
	file, err := PermitAPI()
	if err != nil {
		return nil, err
	}
	entries := map[string]Entry{}
	for _, section := range sections {
		maps.Copy(entries, section)
	}
	return New(file, entries)
}
