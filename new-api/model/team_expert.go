package model

// A fault keeps its identity across turns, reconnects and runs. The first
// baseline is immutable; later code versions belong to the attempt history.
// The active slot lives on this unique row, not on an epoch-scoped row.
type TeamIssue struct {
	ID                     string `gorm:"primaryKey;size:64"`
	OwnerKey               string `gorm:"size:64;uniqueIndex:idx_team_issue_fault,priority:1"`
	ProjectID              string `gorm:"size:64;uniqueIndex:idx_team_issue_fault,priority:2"`
	FaultFingerprint       string `gorm:"size:64;uniqueIndex:idx_team_issue_fault,priority:3"`
	InitialRunID           string `gorm:"size:64"`
	InitialTaskID          string `gorm:"size:64"`
	InitialInputSnapshotID string `gorm:"size:64"`
	InitialEvidenceID      string `gorm:"size:64"`
	InitialEvidenceDigest  string `gorm:"size:64"`
	AcceptanceVersion      string `gorm:"size:64"`
	State                  string `gorm:"size:32"`
	Version                int64
	ActiveEscalationID     string `gorm:"size:64"`
	EscalationEpoch        int64
	LatestEvidenceDigest   string `gorm:"size:64"`
	CreatedAt              int64
	UpdatedAt              int64
}

// Only authenticated, terminal tool-journal evidence can create an attempt.
// A replayed action cannot become another failed repair merely by changing the
// model's attempt ID. Durations are never inferred from wall-clock row age.
type TeamIssueAttempt struct {
	ID                    string `gorm:"primaryKey;size:64"`
	IssueID               string `gorm:"size:64;uniqueIndex:idx_team_issue_action,priority:1;index"`
	ActionOperationID     string `gorm:"size:64;uniqueIndex:idx_team_issue_action,priority:2"`
	ResultOperationID     string `gorm:"size:64"`
	RunID                 string `gorm:"size:64"`
	TaskID                string `gorm:"size:64"`
	AcceptanceVersion     string `gorm:"size:64"`
	Kind                  string `gorm:"size:32"`
	Hypothesis            TeamDocument
	CodeVersion           string `gorm:"size:128"`
	ActionDigest          string `gorm:"size:64"`
	ResultDigest          string `gorm:"size:64"`
	ResultState           string `gorm:"size:32"`
	EffectiveMilliseconds int64
	EnvironmentBlocked    bool
	ProgressJSON          TeamDocument
	Digest                string `gorm:"size:64"`
	CreatedAt             int64
	Sequence              int64
}

// Claiming an expert slot records a candidate. It does not grant tools, charge
// money, transfer a write owner or claim that a diagnostic report fixed a bug.
type TeamExpertEscalation struct {
	ID              string `gorm:"primaryKey;size:64"`
	IssueID         string `gorm:"size:64;index"`
	OwnerKey        string `gorm:"size:64;index"`
	ProjectID       string `gorm:"size:64;index"`
	RunID           string `gorm:"size:64;index"`
	SourceTaskID    string `gorm:"size:64"`
	ExpertTaskID    string `gorm:"size:64"`
	InputSnapshotID string `gorm:"size:64"`
	RunVersion      int64
	WorkerEpoch     int64
	Epoch           int64
	CandidateKey    string `gorm:"size:64;uniqueIndex"`
	EvidenceDigest  string `gorm:"size:64"`
	// Digest of the immutable expert role bundle that was actually bound. This
	// prevents a later caller from reusing an issue/quote with another bundle.
	BundleDigest       string `gorm:"size:64"`
	QuoteID            string `gorm:"size:64"`
	Deadline           int64
	DecisionJSON       TeamDocument
	LatestDecisionJSON TeamDocument
	ResultRef          string `gorm:"size:128"`
	State              string `gorm:"size:32"`
	Version            int64
	CreatedAt          int64
	UpdatedAt          int64
}
