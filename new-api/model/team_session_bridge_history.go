package model

// TeamSessionBridgeHistory is the server-side cache of one complete client
// history snapshot. It is immutable after the first successful import and is
// never read by ordinary /v1/responses or SmartSession routing.
type TeamSessionBridgeHistory struct {
	ID                   string       `gorm:"primaryKey;size:128"`
	OwnerKey             string       `gorm:"size:64;uniqueIndex:idx_team_bridge_history_owner_intent,priority:1"`
	IntentID             string       `gorm:"size:128;uniqueIndex:idx_team_bridge_history_owner_intent,priority:2"`
	UserID               int          `gorm:"index"`
	AnswerUserID         string       `gorm:"size:128"`
	TeamID               int64        `gorm:"index"`
	ProjectID            string       `gorm:"size:128;index"`
	SessionID            string       `gorm:"size:128;index"`
	SourceThreadID       string       `gorm:"size:128"`
	TargetThreadID       string       `gorm:"size:128"`
	ClientInstanceID     string       `gorm:"size:128"`
	WorkspaceID          string       `gorm:"size:128"`
	WorkspaceEpoch       string       `gorm:"size:128"`
	SourceDigest         string       `gorm:"size:64"`
	HistoryDigest        string       `gorm:"size:64"`
	TargetBaselineDigest string       `gorm:"size:64"`
	HistoryBytes         int          `gorm:"not null"`
	HistoryJSON          TeamDocument `gorm:"not null"`
	State                string       `gorm:"size:16;index"`
	CreatedAt            int64
	UpdatedAt            int64
}
