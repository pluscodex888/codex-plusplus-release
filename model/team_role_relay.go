package model

// One durable claim per model step prevents duplicate HTTP requests from
// entering ordinary quota pre-consumption concurrently. It never contains
// the transient grant token or the user's API token.
type TeamRoleRelayAttempt struct {
	ID           string `gorm:"primaryKey;size:64"`
	RunID        string `gorm:"size:64;index"`
	ClaimID      string `gorm:"size:64"`
	WireProtocol string `gorm:"size:32"`
	WireDigest   string `gorm:"size:64"`
	CreatedAt    int64
	UpdatedAt    int64
}
