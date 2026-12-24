package catalog

// auditLogReplayEntries are the decisions about the operations below /v2/audit-log-replay.
var auditLogReplayEntries = map[string]Entry{
	"run_audit_log_replay": {
		Reason: "It sends recorded decisions to the address of a PDP that the caller picks.",
		Tier:   TierAdmin,
	},
}
