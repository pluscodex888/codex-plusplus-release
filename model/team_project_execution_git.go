package model

// Derived transport state, never a replacement for task or acceptance state.
type TeamProjectExecutionGit struct {
	ID                   string `gorm:"primaryKey;size:64"`
	SourceKey            string `gorm:"size:64;uniqueIndex"`
	OwnerKey             string `gorm:"size:64"`
	ProjectID            string `gorm:"size:64;index"`
	CaptureID            string `gorm:"size:64;index"`
	BindingID            string `gorm:"size:64"`
	BindingRevision      int64
	IndexSHA256          string `gorm:"size:64" json:"-"`
	PageCount            int64
	NextPage             int64
	NextObject           int64
	StepCount            int64
	ObjectCount          int64
	TailJSON             TeamDocument `json:"-"`
	TailSHA256           string       `gorm:"size:64"`
	State                string       `gorm:"size:32"`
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

type TeamProjectExecutionGitStep struct {
	HeadID        string `gorm:"primaryKey;size:64"`
	Sequence      int64  `gorm:"primaryKey;autoIncrement:false"`
	PageNo        int64  `gorm:"index:idx_execution_git_page,priority:2"`
	ScopeID       string `gorm:"size:64;index:idx_execution_git_page,priority:1;index:idx_execution_git_object,priority:1"`
	ObjectRef     string `gorm:"size:64;index:idx_execution_git_object,priority:2"`
	Ordinal       int64
	Kind          string       `gorm:"size:16"`
	InputSHA256   string       `gorm:"size:64"`
	ReceiptJSON   TeamDocument `json:"-"`
	ReceiptSHA256 string       `gorm:"size:64"`
	PointerJSON   TeamDocument `json:"-"`
	PointerSHA256 string       `gorm:"size:64"`
	CreatedAt     int64        `gorm:"autoCreateTime:false"`
}

type TeamProjectExecutionGitFailure struct {
	HeadID          string `gorm:"primaryKey;size:64"`
	AttemptRevision int64  `gorm:"primaryKey;autoIncrement:false"`
	Step            int64
	Code            string `gorm:"size:128"`
	Implementation  string `gorm:"size:64"`
	OccurredAt      int64
}
