package model

// Immutable request identities, not billing rows. No prompt, token or user
// content is retained. The composite index bounds the one-hour threshold read.
type TeamPatrolActivity struct {
	UserID        int    `gorm:"primaryKey;autoIncrement:false;index:idx_team_patrol_activity_window,priority:1"`
	RequestDigest string `gorm:"type:varchar(64);primaryKey"`
	AcceptedAt    int64  `gorm:"not null;index:idx_team_patrol_activity_window,priority:2"`
}
