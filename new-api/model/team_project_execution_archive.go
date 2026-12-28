package model

// A bounded, private preparation record for one execution-index page. It is
// not a Git publication receipt and does not replace the immutable index.
type TeamProjectExecutionArchivePage struct {
	ID                    string `gorm:"primaryKey;size:64"`
	SourceKey             string `gorm:"size:64;uniqueIndex"`
	OwnerKey              string `gorm:"size:64"`
	ProjectID             string `gorm:"size:64;index"`
	CaptureID             string `gorm:"size:64;index"`
	PageNo                int64
	BindingID             string `gorm:"size:64"`
	BindingRevision       int64
	SchemaVersion         string `gorm:"size:64"`
	SourcePageSHA256      string `gorm:"size:64"`
	SourcePageRoot        string `gorm:"size:64"`
	DescriptorCount       int64
	NextOrdinal           int64
	ItemsJSON             TeamDocument `json:"-"`
	ItemsSHA256           string       `gorm:"size:64"`
	MetadataObjectRef     string       `gorm:"size:64" json:"-"`
	MetadataSHA256        string       `gorm:"size:64" json:"-"`
	MetadataArchiveJSON   TeamDocument `json:"-"`
	MetadataArchiveSHA256 string       `gorm:"size:64" json:"-"`
	State                 string       `gorm:"size:32"`
	Revision              int64
	LeaseOwner            string `gorm:"size:128"`
	LeaseUntil            int64
	NextRetryAt           int64
	FailureCount          int64
	ConsecutiveFailures   int64
	FailureCode           string `gorm:"size:128"`
	FailedImplementation  string `gorm:"size:64"`
	PreparedAt            int64
	CreatedAt             int64 `gorm:"autoCreateTime:false"`
	UpdatedAt             int64 `gorm:"autoUpdateTime:false"`
}

type TeamProjectExecutionArchiveFailure struct {
	PageID          string `gorm:"primaryKey;size:64"`
	AttemptRevision int64  `gorm:"primaryKey;autoIncrement:false"`
	Ordinal         int64
	Phase           string `gorm:"size:32"`
	Code            string `gorm:"size:128"`
	Implementation  string `gorm:"size:64"`
	OccurredAt      int64
}
