package dto

// These observations are diagnostic facts, never execution authorization.
type TeamWaitItem struct {
	ID              string `json:"id"`
	Kind            string `json:"kind"`
	State           string `json:"state"`
	ReasonCode      string `json:"reason_code"`
	ResponsibleRole string `json:"responsible_role"`
	SubjectID       string `json:"subject_id"`
	TaskRevision    int64  `json:"task_revision,omitempty"`
	SourceKind      string `json:"source_kind,omitempty"`
	SourceID        string `json:"source_id,omitempty"`
	SourceTaskID    string `json:"source_task_id,omitempty"`
	SourceReceiptID string `json:"source_receipt_id,omitempty"`
	LastBlockCode   string `json:"last_block_code,omitempty"`
	LastBlockAt     int64  `json:"last_block_at,omitempty"`
	RunVersion      int64  `json:"run_version"`
	WorkerEpoch     int64  `json:"worker_epoch"`
	WorkspaceEpoch  string `json:"workspace_epoch"`
	CurrentScope    bool   `json:"current_scope"`
	EvidenceRef     string `json:"evidence_ref"`
	PatrolReportID  string `json:"patrol_report_id,omitempty"`
	StartedAt       int64  `json:"started_at"`
	DeadlineAt      int64  `json:"deadline_at"`
	ObservedAt      int64  `json:"observed_at"`
	ResolvedAt      int64  `json:"resolved_at,omitempty"`
	NextAction      string `json:"next_action"`
	NextCheckAt     int64  `json:"next_check_at,omitempty"`
	CheckCount      *int64 `json:"check_count,omitempty"`
	Authorization   string `json:"authorization"`
}

type TeamWaitSnapshot struct {
	Schema     string         `json:"schema"`
	RunID      string         `json:"run_id"`
	ObservedAt int64          `json:"observed_at"`
	AsOf       int64          `json:"as_of"`
	Truncated  bool           `json:"truncated"`
	Items      []TeamWaitItem `json:"items"`
}
