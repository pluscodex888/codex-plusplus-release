package model

// Collection cursor is separate from business execution and the review clock.
type TeamLoopEventCursor struct {
	RunID          string `gorm:"primaryKey;size:64"`
	OwnerKey       string `gorm:"size:64"`
	ProjectID      string `gorm:"size:64;index"`
	LastSequence   int64
	NextPollAt     int64  `gorm:"index"`
	LastError      string `gorm:"size:128"`
	FailedSequence int64
	UpdatedAt      int64
}

// These rows observe workflows; they never grant execution or accept tasks.
type TeamLoopWorkflow struct {
	ID               string `gorm:"primaryKey;size:64"`
	OwnerKey         string `gorm:"size:64;index"`
	ProjectID        string `gorm:"size:64;index"`
	WorkflowKey      string `gorm:"size:128"`
	NextDueAt        int64
	ObservationDueAt int64
	NextPollAt       int64 `gorm:"index"`
	LastCheckedAt    int64
	LastCheckID      string `gorm:"size:64"`
	LastError        string `gorm:"size:128"`
	CreatedAt        int64
}

type TeamLoopObservationRecord struct {
	ID              string `gorm:"primaryKey;size:64"`
	WorkflowID      string `gorm:"size:64;index:idx_loop_observation_order,priority:1"`
	EventID         string `gorm:"size:128"`
	OccurredAt      int64  `gorm:"index:idx_loop_observation_order,priority:2"`
	PayloadJSON     TeamDocument
	PayloadSHA256   string `gorm:"size:64"`
	SourceGitCommit string `gorm:"size:64"`
	CreatedAt       int64
}

type TeamLoopCheckReceipt struct {
	ObservationDueAt        int64  `json:"observation_due_at,omitempty"`
	ObservationDelaySeconds int64  `json:"observation_delay_seconds,omitempty"`
	Trigger                 string `json:"trigger,omitempty" gorm:"size:32"`
	ID                      string `gorm:"primaryKey;size:64"`
	WorkflowID              string `gorm:"size:64;index"`
	DueAt                   int64
	CheckedAt               int64
	DelaySeconds            int64
	InputDigest             string `gorm:"size:64"`
	ResultJSON              TeamDocument
	EvidenceStatus          string `gorm:"size:64"`
}

// A finding does not disappear merely because its observations leave the window.
type TeamLoopPersistentFinding struct {
	ID              string `gorm:"primaryKey;size:64"`
	WorkflowID      string `gorm:"size:64;index"`
	State           string `gorm:"size:32"`
	FirstDetectedAt int64
	LastDetectedAt  int64
	LastCheckID     string `gorm:"size:64"`
	FindingJSON     TeamDocument
	ReviewRef       string `gorm:"size:160"`
	ReviewJSON      TeamDocument
	DispositionRef  string `gorm:"size:160"`
	DispositionJSON TeamDocument
	LastFollowupAt  int64
	FollowupRef     string `gorm:"size:160"`
	FollowupJSON    TeamDocument
}
