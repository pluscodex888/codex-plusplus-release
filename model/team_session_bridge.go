package model

// TeamSessionBridgeIntent is the server-side mirror of a client-owned
// direct↔team mode transition. It never contains or mutates ordinary smart
// session history; the client must submit and acknowledge the full snapshot.
type TeamSessionBridgeIntent struct {
	ID                   string `gorm:"primaryKey;size:128"`
	OwnerKey             string `gorm:"size:64;uniqueIndex:idx_team_bridge_owner_id,priority:1"`
	IntentKey            string `gorm:"size:128;uniqueIndex:idx_team_bridge_owner_id,priority:2"`
	UserID               int    `gorm:"index"`
	AnswerUserID         string `gorm:"size:128"`
	TeamID               int64  `gorm:"index"`
	ProjectID            string `gorm:"size:128;index"`
	SessionID            string `gorm:"size:128;index"`
	ClientInstanceID     string `gorm:"size:128"`
	WorkspaceID          string `gorm:"size:128"`
	WorkspaceEpoch       string `gorm:"size:128"`
	FromMode             string `gorm:"size:16"`
	ToMode               string `gorm:"size:16"`
	SourceReceiptID      string `gorm:"size:64"`
	SourceDigest         string `gorm:"size:64"`
	HistoryDigest        string `gorm:"size:64"`
	TargetBaselineDigest string `gorm:"size:64"`
	State                string `gorm:"size:16;index"`
	ObservedDigest       string `gorm:"size:64"`
	CreatedAt            int64
	UpdatedAt            int64
}
