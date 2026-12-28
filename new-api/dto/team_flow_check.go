package dto

// A flow check is a diagnostic projection. Frozen documents, lease material,
// grants and model request/response bodies are deliberately not exposed.
type TeamFlowCheckItem struct {
	NotSentReceipt         *TeamFlowNotSentReceipt `json:"not_sent_receipt,omitempty"`
	ID                     string                  `json:"id"`
	Kind                   string                  `json:"kind"`
	ReportID               string                  `json:"report_id"`
	CanonicalRootID        string                  `json:"canonical_root_id"`
	State                  string                  `json:"state"`
	ReasonCode             string                  `json:"reason_code"`
	RunVersion             int64                   `json:"run_version"`
	WorkerEpoch            int64                   `json:"worker_epoch"`
	WorkspaceEpoch         string                  `json:"workspace_epoch"`
	CurrentScope           bool                    `json:"current_scope"`
	AttemptID              string                  `json:"attempt_id,omitempty"`
	AttemptGeneration      int64                   `json:"attempt_generation,omitempty"`
	PriorCheckID           string                  `json:"prior_check_id,omitempty"`
	PriorReportID          string                  `json:"prior_report_id,omitempty"`
	InputSnapshotID        string                  `json:"input_snapshot_id,omitempty"`
	FrozenInputState       string                  `json:"frozen_input_state"`
	FrozenInputDigest      string                  `json:"frozen_input_digest,omitempty"`
	CoverageDigest         string                  `json:"coverage_digest,omitempty"`
	CoverageCount          int                     `json:"coverage_count"`
	ReusedCoverageCount    int                     `json:"reused_coverage_count"`
	RequirementsDigest     string                  `json:"requirements_digest,omitempty"`
	CoverageCursorState    string                  `json:"coverage_cursor_state"`
	WindowStart            int64                   `json:"window_start"`
	WindowEnd              int64                   `json:"window_end"`
	ScheduledAt            int64                   `json:"scheduled_at"`
	ClaimDueAt             int64                   `json:"claim_due_at"`
	NextDueAt              int64                   `json:"next_due_at,omitempty"`
	AdmittedAt             int64                   `json:"admitted_at,omitempty"`
	ClaimDeadlineAt        int64                   `json:"claim_deadline_at"`
	DeadlineAt             int64                   `json:"deadline_at"`
	ObservedAt             int64                   `json:"observed_at"`
	OriginalTaskID         string                  `json:"original_task_id,omitempty"`
	OriginalModelStepID    string                  `json:"original_model_step_id,omitempty"`
	OriginalResultDigest   string                  `json:"original_result_digest,omitempty"`
	OriginalExpertState    string                  `json:"original_expert_state,omitempty"`
	OriginalAttemptChanged bool                    `json:"original_attempt_changed,omitempty"`
	CheckPerformed         bool                    `json:"check_performed"`
	Authorization          string                  `json:"authorization"`
	NextAction             string                  `json:"next_action"`
}

type TeamFlowCheckSnapshot struct {
	Activity   TeamPatrolActivityStatus `json:"activity"`
	Schema     string                   `json:"schema"`
	RunID      string                   `json:"run_id"`
	Run        TeamFlowRunScope         `json:"run"`
	AsOf       int64                    `json:"as_of"`
	ObservedAt int64                    `json:"observed_at"`
	Truncated  bool                     `json:"truncated"`
	Items      []TeamFlowCheckItem      `json:"items"`
}

// Scope observation for the independent diagnostic lane. This is not a grant.
// It avoids loading full run history through occupied ordinary control slots.
type TeamFlowRunScope struct {
	ID                 string `json:"id"`
	ProjectID          string `json:"project_id"`
	SessionID          string `json:"session_id"`
	ClientInstanceID   string `json:"client_instance_id"`
	WorkspaceID        string `json:"workspace_id"`
	WorkspaceEpoch     string `json:"workspace_epoch"`
	Version            int64  `json:"version"`
	WorkerEpoch        int64  `json:"worker_epoch"`
	State              string `json:"state"`
	InputSnapshotID    string `json:"input_snapshot_id"`
	CapabilitiesDigest string `json:"capabilities_digest"`
	ParentRunID        string `json:"parent_run_id"`
	WorkstreamKind     string `json:"workstream_kind"`
}
