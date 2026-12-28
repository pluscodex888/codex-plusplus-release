package model

// An immutable execution bundle is bound before the worker receives its grant.
// Model reports cannot replace the bundle, create evidence or move ownership.
type TeamRoleBundleRecord struct {
	ID              string `gorm:"primaryKey;size:64"`
	RunID           string `gorm:"size:64;index"`
	TaskID          string `gorm:"size:64;uniqueIndex"`
	InputSnapshotID string `gorm:"size:64"`
	RunVersion      int64
	WorkerEpoch     int64
	Digest          string `gorm:"size:64"`
	Content         TeamDocument
	CreatedAt       int64
}

type TeamRoleSubmission struct {
	ID             string `gorm:"primaryKey;size:64"`
	RunID          string `gorm:"size:64;index"`
	TaskID         string `gorm:"size:64;uniqueIndex"`
	BundleID       string `gorm:"size:64"`
	ModelStepID    string `gorm:"size:64;uniqueIndex"`
	ResultDigest   string `gorm:"size:64"`
	ResultJSON     TeamDocument
	ValidationJSON TeamDocument
	CandidateID    string `gorm:"size:64"`
	State          string `gorm:"size:32"` // proposed, locally_committed, accepted, needs_revision
	CreatedAt      int64
	UpdatedAt      int64
}

// Source rows remain authoritative. This record freezes scheduling obligations
// at a document ACK and records their explicit assignment in the accepted plan.
type TeamContextContinuation struct {
	ID                  string `gorm:"primaryKey;size:64"`
	RunID               string `gorm:"size:64;uniqueIndex:idx_team_context_continuation_candidate,priority:1"`
	TriggerCandidateID  string `gorm:"size:64;uniqueIndex:idx_team_context_continuation_candidate,priority:2"`
	TriggerKind         string `gorm:"size:32"`
	TriggerCauseID      string `gorm:"size:64"`
	CommittedReceiptID  string `gorm:"size:64"`
	RegistryDigest      string `gorm:"size:64"`
	SourcePlanVersion   int64
	TargetPlanVersion   int64
	ObligationsJSON     TeamDocument
	AcceptedCandidateID string `gorm:"size:64"`
	ReviewBindingsJSON  TeamDocument
	State               string `gorm:"size:32;index"`
	CreatedAt           int64
	UpdatedAt           int64
}

type TeamContextContinuationObligation struct {
	TaskID              string   `json:"task_id"`
	TaskKey             string   `json:"task_key"`
	RoleKey             string   `json:"role_key"`
	TaskState           string   `json:"task_state"`
	SpecificationDigest string   `json:"specification_digest"`
	SourcePlanVersion   int64    `json:"source_plan_version"`
	SubmissionID        string   `json:"submission_id,omitempty"`
	SubmissionState     string   `json:"submission_state,omitempty"`
	ResultDigest        string   `json:"result_digest,omitempty"`
	SourceBundleID      string   `json:"source_bundle_id,omitempty"`
	SourceBundleDigest  string   `json:"source_bundle_digest,omitempty"`
	AcceptanceOwner     string   `json:"acceptance_owner"`
	AcceptanceIDs       []string `json:"acceptance_ids"`
}

type TeamContextContinuationReviewBinding struct {
	SourceTaskID      string `json:"source_task_id"`
	ReviewTaskID      string `json:"review_task_id,omitempty"`
	ReplacementTaskID string `json:"replacement_task_id,omitempty"`
}

// Missing requirements and remaining work remain assigned even when a task is
// interrupted. A client's ACK is never evidence that a gap has been resolved.
type TeamGap struct {
	ID                     string `gorm:"primaryKey;size:64"`
	RunID                  string `gorm:"size:64;index"`
	TaskID                 string `gorm:"size:64;uniqueIndex:idx_team_gap_key,priority:1"`
	GapKey                 string `gorm:"size:128;uniqueIndex:idx_team_gap_key,priority:2"`
	Kind                   string `gorm:"size:64"`
	MissingItem            TeamDocument
	Impact                 TeamDocument
	CoordinatorRole        string `gorm:"size:64"`
	ResolutionOwner        string `gorm:"size:64"`
	AcceptanceOwner        string `gorm:"size:64"`
	NextAction             TeamDocument
	ResumeCondition        TeamDocument
	EvidenceJSON           TeamDocument
	State                  string `gorm:"size:32;index"`
	ResolutionTaskID       string `gorm:"size:64;index"`
	ResolutionAcceptanceID string `gorm:"size:64"`
	ResolvedAt             int64
	NextCheckAt            int64 `gorm:"index"`
	CreatedAt              int64
	UpdatedAt              int64
}

// A semantic failure/input gap may start one coordinator pass per unchanged
// evidence baseline. Reconnecting or changing task names cannot reset it.
type TeamCoordinatorTransition struct {
	ID          string `gorm:"primaryKey;size:64"`
	RunID       string `gorm:"size:64;uniqueIndex:idx_team_coordinator_cause,priority:1"`
	Fingerprint string `gorm:"size:64;uniqueIndex:idx_team_coordinator_cause,priority:2"`
	FromVersion int64
	ToVersion   int64
	CauseJSON   TeamDocument
	CreatedAt   int64
}

type TeamSemanticAcceptance struct {
	ID             string `gorm:"primaryKey;size:64"`
	RunID          string `gorm:"size:64;index"`
	SubmissionID   string `gorm:"size:64;uniqueIndex"`
	ReviewTaskID   string `gorm:"size:64"`
	ModelStepID    string `gorm:"size:64"`
	Decision       string `gorm:"size:32"`
	EvidenceJSON   TeamDocument
	DecisionDigest string `gorm:"size:64"`
	CreatedAt      int64
}
