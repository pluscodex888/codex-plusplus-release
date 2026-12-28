package model

// Independent derived publication state. An active capture switch cannot
// erase an older cut's archival position or its failures.
type TeamProjectRecordGit struct {
	ID                   string `gorm:"primaryKey;size:64"`
	SourceKey            string `gorm:"size:64;uniqueIndex"`
	OwnerKey             string `gorm:"size:64"`
	ProjectID            string `gorm:"size:64;index"`
	CaptureID            string `gorm:"size:64;index"`
	BindingID            string `gorm:"size:64"`
	BindingRevision      int64
	FactDigest           string       `gorm:"size:64" json:"-"`
	CursorJSON           TeamDocument `json:"-"`
	CursorSHA256         string       `gorm:"size:64"`
	ObjectJSON           TeamDocument `json:"-"`
	ObjectSHA256         string       `gorm:"size:64"`
	NextFile             int
	StepCount            int64
	TailJSON             TeamDocument `json:"-"`
	TailSHA256           string       `gorm:"size:64"`
	AuditSequence        int64
	AuditTailSHA256      string `gorm:"size:64"`
	State                string `gorm:"size:32;index"`
	Revision             int64
	LeaseOwner           string `gorm:"size:128"`
	LeaseUntil           int64
	NextRetryAt          int64
	FailureCount         int64
	ConsecutiveFailures  int64
	FailureCode          string `gorm:"size:128"`
	FailedImplementation string `gorm:"size:64"`
	GitCommit            string `gorm:"size:64"`
	VerifiedAt           int64
	CreatedAt            int64 `gorm:"autoCreateTime:false"`
	UpdatedAt            int64 `gorm:"autoUpdateTime:false"`
}

// Prepared plans are committed before the first possible network send and
// retain the exact input after an unknown send or receipt-transaction failure.
type TeamProjectRecordGitStep struct {
	HeadID        string       `gorm:"primaryKey;size:64"`
	Sequence      int64        `gorm:"primaryKey;autoIncrement:false"`
	State         string       `gorm:"size:32"`
	PlanJSON      TeamDocument `json:"-"`
	PlanSHA256    string       `gorm:"size:64"`
	ReceiptJSON   TeamDocument `json:"-"`
	ReceiptSHA256 string       `gorm:"size:64"`
	PointerJSON   TeamDocument `json:"-"`
	PointerSHA256 string       `gorm:"size:64"`
	CreatedAt     int64        `gorm:"autoCreateTime:false"`
}

type TeamProjectRecordGitFailure struct {
	HeadID          string `gorm:"primaryKey;size:64"`
	AttemptRevision int64  `gorm:"primaryKey;autoIncrement:false"`
	Step            int64
	Code            string `gorm:"size:128"`
	Implementation  string `gorm:"size:64"`
	OccurredAt      int64
}
