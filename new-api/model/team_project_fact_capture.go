package model

// A capture is a private immutable observation, never another task state.
// RequestScopeKey hashes owner/project/request to avoid a wide unique index.
type TeamProjectFactCapture struct {
	ID                    string `gorm:"primaryKey;size:64"`
	RequestScopeKey       string `gorm:"size:64;uniqueIndex"`
	RequestKey            string `gorm:"size:128"`
	OwnerKey              string `gorm:"size:64;index:idx_team_fact_scope,priority:1"`
	ProjectID             string `gorm:"size:64;index:idx_team_fact_scope,priority:2"`
	UserID                int
	AnswerUserID          string `gorm:"size:128"`
	BindingID             string `gorm:"size:64"`
	BindingRevision       int64
	SchemaVersion         string `gorm:"size:64"`
	SourceColumnsDigest   string `gorm:"size:64"`
	CopyPolicy            string `gorm:"size:64"`
	State                 string `gorm:"size:32;index"`
	CopyAttempt           int64
	CopyStartedAt         int64
	StagedAt              int64
	ReadyAt               int64
	ObservedAt            int64
	SourceCountsJSON      TeamDocument `json:"-"`
	SourceBytesJSON       TeamDocument `json:"-"`
	SourceDigest          string       `gorm:"size:64"`
	DataVersion           string       `gorm:"size:128"`
	ResultPageRoot        string       `gorm:"size:64"`
	ResultPageCount       int64
	ProgressSnapshotID    string       `gorm:"size:64"`
	PredecessorCaptureID  string       `gorm:"size:64"`
	SupersededByCaptureID string       `gorm:"size:64"`
	SupersessionJSON      TeamDocument `json:"-"`
	FailureCode           string       `gorm:"size:128"`
	FailureHistoryJSON    TeamDocument `json:"-"`
	NextRetryAt           int64
	CancelRequested       bool
	LeaseOwner            string `gorm:"size:128"`
	LeaseUntil            int64
	Revision              int64
	CreatedAt             int64 `gorm:"autoCreateTime:false"`
	UpdatedAt             int64 `gorm:"autoUpdateTime:false"`
}

type TeamProjectFactCaptureSource struct {
	CaptureID         string `gorm:"primaryKey;size:64"`
	SourceKind        string `gorm:"primaryKey;size:64"`
	State             string `gorm:"size:32"`
	ExpectedRows      int64
	ProcessedRows     int64
	LastTextID        string `gorm:"size:256"`
	LastNumericID     int64
	RollingDigest     string `gorm:"size:64"`
	CanonicalBytes    int64
	PageCount         int64
	FailureCode       string       `gorm:"size:128"`
	FailureDetailJSON TeamDocument `json:"-"`
	Revision          int64
	CreatedAt         int64 `gorm:"autoCreateTime:false"`
	UpdatedAt         int64 `gorm:"autoUpdateTime:false"`
}

// A single maintenance slot per authorized project prevents each scheduler
// tick from creating another identical immutable fact cut. Observation times
// are deliberately separate from task progress and the capture's original time.
type TeamProjectFactCaptureHead struct {
	ScopeKey               string `gorm:"primaryKey;size:64"`
	OwnerKey               string `gorm:"size:64"`
	ProjectID              string `gorm:"size:64"`
	UserID                 int
	AnswerUserID           string `gorm:"size:128"`
	ActiveCaptureID        string `gorm:"size:64"`
	ReadyCaptureID         string `gorm:"size:64"`
	SchemaVersion          string `gorm:"size:64"`
	SourceColumnsDigest    string `gorm:"size:64"`
	CanonicalPolicyVersion string `gorm:"size:64"`
	Revision               int64
	LeaseOwner             string `gorm:"size:128"`
	LeaseUntil             int64
	NextCheckAt            int64
	LastCheckedAt          int64
	LastCheckCode          string `gorm:"size:128"`
	CheckFailureCount      int64
	CopyFailurePolicy      string       `gorm:"size:512"`
	CopyFailureCode        string       `gorm:"size:128"`
	FailureHistoryJSON     TeamDocument `json:"-"`
	CreatedAt              int64        `gorm:"autoCreateTime:false"`
	UpdatedAt              int64        `gorm:"autoUpdateTime:false"`
}

// Private pages reference the same staged cut. Public DTOs are projected from
// these facts under current ownership; raw page JSON is not an HTTP response.
type TeamProjectFactPage struct {
	CaptureID          string `gorm:"primaryKey;size:64"`
	PageKind           string `gorm:"primaryKey;size:64"`
	PageNo             int64  `gorm:"primaryKey;autoIncrement:false"`
	FirstKey           string `gorm:"size:256"`
	LastKey            string `gorm:"size:256"`
	ItemCount          int64
	PayloadJSON        TeamDocument `json:"-"`
	PayloadSHA256      string       `gorm:"size:64"`
	PreviousPageDigest string       `gorm:"size:64"`
	PageDigest         string       `gorm:"size:64"`
	CreatedAt          int64        `gorm:"autoCreateTime:false"`
}
