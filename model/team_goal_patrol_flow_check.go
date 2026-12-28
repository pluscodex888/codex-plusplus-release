package model

// TeamGoalPatrolCheck is a versioned diagnostic child of the existing hourly
// report. A diagnostic row alone cannot authorize a task or model call.
// Frozen identities reference immutable original report/attempt bytes. The
// separately gated execution path must atomically bind a contract, grant and
// budget reservation before using the execution fields below.
// Later observations cannot replace the reference with a newer attempt.
type TeamGoalPatrolCheck struct {
	ID                  string `gorm:"primaryKey;size:64"`
	Schema              string `gorm:"size:64"`
	ReportID            string `gorm:"size:64;uniqueIndex:idx_team_flow_report_kind,priority:1"`
	Kind                string `gorm:"size:64;uniqueIndex:idx_team_flow_report_kind,priority:2"`
	OwnerKey            string `gorm:"size:64;index:idx_team_flow_scope,priority:1"`
	UserID              int
	AnswerUserID        string `gorm:"size:128"`
	ProjectID           string `gorm:"size:64"`
	CanonicalRootID     string `gorm:"size:64;index:idx_team_flow_scope,priority:2"`
	SessionID           string `gorm:"size:128"`
	WorkspaceEpoch      string `gorm:"size:128"`
	RunVersion          int64
	WorkerEpoch         int64
	InputSnapshotID     string `gorm:"size:64"`
	AttemptID           string `gorm:"size:64"`
	AttemptGeneration   int64
	PriorCheckID        string       `gorm:"size:64"`
	PriorReportID       string       `gorm:"size:64"`
	State               string       `gorm:"size:64"`
	ReasonCode          string       `gorm:"size:64"`
	FrozenInputState    string       `gorm:"size:32"`
	FrozenInputJSON     TeamDocument `json:"-"`
	FrozenInputDigest   string       `gorm:"size:64"`
	FrozenCoverageJSON  TeamDocument `json:"-"`
	CoverageDigest      string       `gorm:"size:64"`
	CoverageCount       int
	ReusedCoverageCount int
	RequirementsDigest  string `gorm:"size:64"`
	CoverageCursorState string `gorm:"size:32"`
	WindowStart         int64
	WindowEnd           int64
	ScheduledAt         int64
	// ClaimDueAt is the first eligible time; ClaimDeadlineAt is the latest
	// diagnostic wakeup time. DeadlineAt is an execution deadline and stays
	// zero until a future independently authorized execution lane sets it.
	ClaimDueAt               int64
	NextDueAt                int64
	AdmittedAt               int64
	ClaimDeadlineAt          int64
	DeadlineAt               int64
	Revision                 int64
	LeaseOwner               string `gorm:"size:128" json:"-"`
	LeaseUntil               int64
	OriginalTaskID           string       `gorm:"size:64"`
	OriginalDispatchID       string       `gorm:"size:64"`
	OriginalGrantID          string       `gorm:"size:64" json:"-"`
	OriginalModelStepID      string       `gorm:"size:64"`
	OriginalResultDigest     string       `gorm:"size:64"`
	ResultJSON               TeamDocument `json:"-"`
	ResultDigest             string       `gorm:"size:64"`
	OutboxID                 string       `gorm:"size:64"`
	ACKEventID               int64
	ObservedAt               int64
	CreatedAt                int64
	ExecutionSchema          string       `gorm:"size:64"`
	ExecutionClaimKeyHash    string       `gorm:"size:64" json:"-"`
	ExecutionClientID        string       `gorm:"size:128"`
	ExecutionQuoteID         string       `gorm:"size:64"`
	ExecutionBundleID        string       `gorm:"size:64"`
	ExecutionBundleDigest    string       `gorm:"size:64"`
	ExecutionContractJSON    TeamDocument `json:"-"`
	ExecutionContractDigest  string       `gorm:"size:64"`
	ExecutionStepKey         string       `gorm:"size:128"`
	ExecutionMaxOutputTokens int
	ExecutionReservedQuota   int64
	ExecutionClaimedAt       int64
	TerminalEvidenceState    string `gorm:"size:64"`
	TerminalEvidenceDigest   string `gorm:"size:64"`
	ResultSubmissionID       string `gorm:"size:64"`
	ResultValidatedAt        int64
	DocumentReceiptID        string `gorm:"size:64"`
	DocumentAcknowledgedAt   int64
}
