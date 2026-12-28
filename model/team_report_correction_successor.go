package model

// One report-only successor after a trusted, persisted local-rejection receipt.
// The original correction/consumption/step remain immutable history. This row
// is the unique new consumption fence, never a replacement ordinary tool grant.
type TeamReportCorrectionSuccessor struct {
	ID                       string `gorm:"primaryKey;size:64"`
	CorrectionID             string `gorm:"size:64;uniqueIndex"`
	OriginalModelStepID      string `gorm:"size:64;uniqueIndex"`
	OriginalGrantID          string `gorm:"size:64"`
	OriginalRequestKey       string `gorm:"size:128"`
	RunID                    string `gorm:"size:64;index"`
	TaskID                   string `gorm:"size:64;index"`
	OwnerKey                 string `gorm:"size:64"`
	ReportDigest             string `gorm:"size:64"`
	BundleDigest             string `gorm:"size:64"`
	ReceiptSequence          int64
	EvidenceDigest           string `gorm:"size:64"`
	ClientInstanceID         string `gorm:"size:128"`
	ClientAttemptID          string `gorm:"size:128"`
	NativeThreadID           string `gorm:"size:128"`
	RunVersion               int64
	WorkerEpoch              int64
	TaskRevision             int64
	RunStartedModelSteps     int
	TaskStartedModelSteps    int
	NewRequestKey            string `gorm:"size:128"`
	NewClientCanonicalDigest string `gorm:"size:64"`
	GrantID                  string `gorm:"size:64;uniqueIndex"`
	QuoteID                  string `gorm:"size:64"`
	ActivationNonce          string `gorm:"size:64"`
	State                    string `gorm:"size:32"`
	FirstModelStepID         string `gorm:"size:64"`
	Deadline                 int64
	CreatedAt                int64
	LeaseCreatedAt           int64
	ActivatedAt              int64
}
