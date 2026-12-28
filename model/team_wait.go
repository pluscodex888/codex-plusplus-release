package model

// TeamWaitRecord is a diagnostic projection over existing execution identities.
// No row grants a model call, dispatch, cancellation or retry.
type TeamWaitRecord struct {
	ID              string `gorm:"primaryKey;size:64"`
	OwnerKey        string `gorm:"size:64;index:idx_team_wait_scope,priority:1"`
	UserID          int
	AnswerUserID    string `gorm:"size:128"`
	RunID           string `gorm:"size:64;index:idx_team_wait_scope,priority:2"`
	CanonicalRootID string `gorm:"size:64"`
	SessionID       string `gorm:"size:128"`
	WorkspaceEpoch  string `gorm:"size:128"`
	RunVersion      int64
	WorkerEpoch     int64
	PolicyVersion   string `gorm:"size:64"`
	Kind            string `gorm:"size:64"`
	SubjectID       string `gorm:"size:64"`
	SourceEventID   int64
	TaskRevision    int64
	ReadyFactID     int64
	SourceKind      string `gorm:"size:64"`
	SourceID        string `gorm:"size:128"`
	SourceTaskID    string `gorm:"size:64"`
	SourceReceiptID string `gorm:"size:64"`
	LastBlockCode   string `gorm:"size:64"`
	LastBlockAt     int64
	EvidenceRef     string `gorm:"size:192"`
	PatrolReportID  string `gorm:"size:64"`
	State           string `gorm:"size:32;index:idx_team_wait_state,priority:1;index:idx_team_wait_due,priority:1"`
	ReasonCode      string `gorm:"size:64"`
	ResponsibleRole string `gorm:"size:64"`
	NextAction      string `gorm:"size:128"`
	StartedAt       int64
	DeadlineAt      int64 `gorm:"index:idx_team_wait_state,priority:2"`
	ObservedAt      int64
	NextCheckAt     int64 `gorm:"index:idx_team_wait_due,priority:2"`
	ResolvedAt      int64
	Revision        int64
	CreatedAt       int64
}

// The keyset cursor is durable across process restarts and prevents a fixed
// first batch from starving later runs. Its lease is only for observations.
type TeamWaitScanCursor struct {
	ID              string `gorm:"primaryKey;size:64"`
	AfterRunID      string `gorm:"size:64"`
	AfterEventID    int64
	AfterReadyID    int64
	Revision        int64
	LeaseOwner      string `gorm:"size:64"`
	LeaseUntil      int64
	LastCompletedAt int64
}
