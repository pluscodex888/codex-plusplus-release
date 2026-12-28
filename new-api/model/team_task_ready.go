package model

// TeamTaskReadyFact is written in the same transaction that first makes this
// assignment ready. It is an outbox fact, not permission to dispatch or execute.
type TeamTaskReadyFact struct {
	ID             int64  `gorm:"primaryKey"`
	OwnerKey       string `gorm:"size:64;uniqueIndex:idx_team_ready_assignment,priority:1"`
	TaskID         string `gorm:"size:64;uniqueIndex:idx_team_ready_assignment,priority:2"`
	RunVersion     int64  `gorm:"uniqueIndex:idx_team_ready_assignment,priority:3"`
	WorkerEpoch    int64  `gorm:"uniqueIndex:idx_team_ready_assignment,priority:4"`
	TaskRevision   int64  `gorm:"uniqueIndex:idx_team_ready_assignment,priority:5"`
	UserID         int
	AnswerUserID   string `gorm:"size:128"`
	RunID          string `gorm:"size:64;index"`
	SessionID      string `gorm:"size:128"`
	WorkspaceEpoch string `gorm:"size:128"`
	PolicyVersion  string `gorm:"size:64"`
	ReadyAt        int64
	SourceKind     string `gorm:"size:64"`
	SourceID       string `gorm:"size:128"`
	SourceTaskID   string `gorm:"size:64"`
	ReceiptID      string `gorm:"size:64"`
}
