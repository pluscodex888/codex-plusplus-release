package model

// This is a private derived index of a fixed fact capture. Indexed is not a
// Git receipt or task acceptance. Its eight source counters stay bounded.
type TeamProjectExecutionIndex struct {
	CaptureID            string       `gorm:"primaryKey;size:64"`
	OwnerKey             string       `gorm:"size:64"`
	ProjectID            string       `gorm:"size:64;index"`
	SchemaVersion        string       `gorm:"size:64"`
	State                string       `gorm:"size:32"`
	NextCursor           string       `gorm:"size:2048"`
	SourcesJSON          TeamDocument `json:"-"`
	PageCount            int64
	ScannedCount         int64
	DescriptorCount      int64
	CoverageGapCount     int64
	PageRoot             string `gorm:"size:64"`
	Revision             int64
	LeaseOwner           string `gorm:"size:128"`
	LeaseUntil           int64
	NextRetryAt          int64
	FailureCount         int64
	ConsecutiveFailures  int64
	FailureCode          string `gorm:"size:128"`
	FailedReaderRevision string `gorm:"size:64"`
	CreatedAt            int64  `gorm:"autoCreateTime:false"`
	UpdatedAt            int64  `gorm:"autoUpdateTime:false"`
}

type TeamProjectExecutionIndexPage struct {
	CaptureID        string `gorm:"primaryKey;size:64"`
	PageNo           int64  `gorm:"primaryKey;autoIncrement:false"`
	InputCursor      string `gorm:"size:2048"`
	SourceKind       string `gorm:"size:64"`
	ScannedCount     int64
	DescriptorCount  int64
	CoverageGapCount int64
	PayloadJSON      TeamDocument `json:"-"`
	PayloadSHA256    string       `gorm:"size:64"`
	PreviousRoot     string       `gorm:"size:64"`
	PageRoot         string       `gorm:"size:64"`
	CreatedAt        int64        `gorm:"autoCreateTime:false"`
}

// Failures are append-only rows rather than an ever-growing JSON array in
// the head. The original failing cursor is a hash, never source body text.
type TeamProjectExecutionIndexFailure struct {
	CaptureID       string `gorm:"primaryKey;size:64"`
	AttemptRevision int64  `gorm:"primaryKey;autoIncrement:false"`
	PageNo          int64
	CursorSHA256    string `gorm:"size:64"`
	Phase           string `gorm:"size:32"`
	Code            string `gorm:"size:128"`
	ReaderRevision  string `gorm:"size:64"`
	OccurredAt      int64
}
