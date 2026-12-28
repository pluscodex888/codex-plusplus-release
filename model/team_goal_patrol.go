package model

// TeamGoalPatrolReport is the append-only server audit for one hourly patrol
// window. ObjectiveAuditJSON contains the exact objective document used for
// the evaluation plus the server-owned patrol result; it does not overwrite
// the client-owned TeamContextReceipt.
type TeamGoalPatrolReport struct {
	ID               string `gorm:"primaryKey;size:64"`
	OwnerKey         string `gorm:"size:64;index"`
	ProjectID        string `gorm:"size:64;index"`
	RunID            string `gorm:"size:64;index"`
	SessionID        string `gorm:"size:128;index"`
	PatrolWindowKey  string `gorm:"size:192;uniqueIndex"`
	GoalAnchorDigest string `gorm:"size:64;index"`
	InputSnapshotID  string `gorm:"size:64"`
	// Empty means the original report-backed reservation. Replacement attempts
	// never overwrite that reservation's frozen inputs or hourly admission.
	ActiveAttemptID         string `gorm:"size:64;index" json:"-"`
	ActiveAttemptGeneration int64  `gorm:"-" json:"-"`
	// Server-only provenance. Legacy rows remain readable but cannot acquire a
	// trusted terminal without an admitted assignment and a real relay result.
	RunVersion           int64  `json:"-"`
	WorkerEpoch          int64  `json:"-"`
	WorkspaceEpoch       string `gorm:"size:128" json:"-"`
	ExpertTaskID         string `gorm:"size:64;index" json:"-"`
	ExpertBundleID       string `gorm:"size:64" json:"-"`
	ExpertBundleDigest   string `gorm:"size:64" json:"-"`
	ExpertModelStepID    string `gorm:"size:64" json:"-"`
	ExpertResponseDigest string `gorm:"size:64" json:"-"`
	GoalCommitID         string `gorm:"size:128" json:"-"`
	GoalReceiptID        string `gorm:"size:64" json:"-"`
	// A queue claim is not permission to dispatch a model. The producer freezes
	// its complete input before the separately versioned execution contract opens.
	ExpertQueueState      string       `gorm:"size:64" json:"-"`
	ExpertAdmittedAt      int64        `gorm:"index" json:"-"`
	ExpertScheduledTaskID string       `gorm:"size:64;index" json:"-"`
	ExpertTaskSpecJSON    TeamDocument `json:"-"`
	ExpertTaskSpecDigest  string       `gorm:"size:64" json:"-"`
	ExpertReasoningEffort string       `gorm:"size:32" json:"-"`
	ExpertInputJSON       TeamDocument `json:"-"`
	ExpertInputDigest     string       `gorm:"size:64" json:"-"`
	// Full census is server-local audit material. The expert receives only its
	// digest/counts plus originals requiring review, not all closed history.
	ExpertCoverageJSON   TeamDocument `json:"-"`
	ExpertCoverageDigest string       `gorm:"size:64" json:"-"`
	WindowStart          int64        `gorm:"index"`
	WindowEnd            int64        `gorm:"index"`
	// These fields make the five-hour diagnosis queryable without parsing the
	// audit document. They are observations, not an acceptance or dispatch
	// grant; the report still freezes the full evidence below.
	LastVerifiedStepProgressAt int64  `gorm:"index"`
	LastBusinessAcceptanceAt   int64  `gorm:"index"`
	StagnationEpisodeKey       string `gorm:"size:128;index"`
	StagnationSeconds          int64
	StagnationDetected         bool   `gorm:"index"`
	Quality                    string `gorm:"size:32;index"` // good, needs_attention, blocked
	EvaluationJSON             TeamDocument
	ObjectiveAuditJSON         TeamDocument
	ExpertState                string `gorm:"size:32;index"` // not_requested, pending, completed, failed
	ExpertModel                string `gorm:"size:128"`
	ExpertResultJSON           TeamDocument
	ExpertResultDigest         string `gorm:"size:64"`
	CreatedAt                  int64
	UpdatedAt                  int64
}

// TeamGoalPatrolAttempt replaces only an unsent reservation. ReportID retains
// the original hourly audit/window and the one admission charge. ID is also
// the new reserved task ID; legacy report reservations are generation zero.
type TeamGoalPatrolAttempt struct {
	ID                    string `gorm:"primaryKey;size:64"`
	ReportID              string `gorm:"size:64;uniqueIndex:idx_team_patrol_attempt_generation,priority:1"`
	Generation            int64  `gorm:"uniqueIndex:idx_team_patrol_attempt_generation,priority:2"`
	PreviousTaskID        string `gorm:"size:64"`
	InputSnapshotID       string `gorm:"size:64"`
	RunVersion            int64
	WorkerEpoch           int64
	WorkspaceEpoch        string `gorm:"size:128"`
	GoalAnchorDigest      string `gorm:"size:64"`
	ExpertModel           string `gorm:"size:128"`
	ExpertReasoningEffort string `gorm:"size:32"`
	ExpertInputJSON       TeamDocument
	ExpertInputDigest     string `gorm:"size:64"`
	ExpertTaskSpecJSON    TeamDocument
	ExpertTaskSpecDigest  string `gorm:"size:64"`
	ExpertCoverageJSON    TeamDocument
	ExpertCoverageDigest  string `gorm:"size:64"`
	ExpertQueueState      string `gorm:"size:64"`
	ExpertState           string `gorm:"size:32"`
	ExpertTaskID          string `gorm:"size:64;index"`
	ExpertBundleID        string `gorm:"size:64"`
	ExpertBundleDigest    string `gorm:"size:64"`
	ExpertModelStepID     string `gorm:"size:64"`
	ExpertResponseDigest  string `gorm:"size:64"`
	ExpertResultJSON      TeamDocument
	ExpertResultDigest    string `gorm:"size:64"`
	ObjectiveAuditJSON    TeamDocument
	Quality               string `gorm:"size:32"`
	GoalCommitID          string `gorm:"size:128"`
	GoalReceiptID         string `gorm:"size:64"`
	CreatedAt             int64
	UpdatedAt             int64
}
