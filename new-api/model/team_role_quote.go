package model

// A quote is a server-priced estimate for initial role preparation, never a
// client amount or a financial charge. Every actual model step is repriced and
// reserved against the current ordinary billing rules before pre-consumption.
type TeamRoleQuote struct {
	ID                  string `gorm:"primaryKey;size:64"`
	RunID               string `gorm:"size:64;index"`
	TaskID              string `gorm:"size:64;index"`
	OwnerKey            string `gorm:"size:64"`
	Model               string `gorm:"size:255"`
	ReasoningEffort     string `gorm:"size:32"`
	InputSnapshotID     string `gorm:"size:64"`
	PriceDigest         string `gorm:"size:64"`
	PricesJSON          TeamDocument
	EstimatedInputBytes int
	MaxOutputTokens     int
	EstimatedQuota      int64
	ExpiresAt           int64
	CreatedAt           int64
}
