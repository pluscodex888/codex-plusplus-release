package model

import (
	"errors"
	"gorm.io/gorm"
)

// Registrations retain their original identity, proof and absolute expiry.
// Renewal is another row and cannot move a frozen capability's lookup.
type TeamCommandRuntimeRegistration struct {
	ID                  string `gorm:"primaryKey;size:64"`
	OwnerKey            string `gorm:"size:64;not null;uniqueIndex:idx_team_command_runtime_idem,priority:1"`
	IdempotencyKey      string `gorm:"size:128;not null;uniqueIndex:idx_team_command_runtime_idem,priority:2"`
	UserID              int    `gorm:"not null;index"`
	AnswerUserID        string `gorm:"size:128;not null"`
	TeamID              int64  `gorm:"not null"`
	ClientInstanceID    string `gorm:"size:128;not null"`
	WorkspaceID         string `gorm:"size:128;not null"`
	WorkspaceEpoch      string `gorm:"size:128;not null"`
	ProjectKey          string `gorm:"size:128;not null"`
	SessionID           string `gorm:"size:128;not null"`
	BranchID            string `gorm:"size:128;not null"`
	RequestDigest       string `gorm:"size:64;not null"`
	RequestRawSHA256    string `gorm:"size:64;not null"`
	HostProofDigest     string `gorm:"size:64;not null"`
	CandidateFileSHA256 string `gorm:"size:64;not null"`
	RequestJSON         TeamDocument
	RuntimeJSON         TeamDocument
	PrincipalJSON       TeamDocument
	GatewaySourceJSON   TeamDocument
	CreatedAtMS         int64 `gorm:"not null"`
	ValidUntilMS        int64 `gorm:"not null;index"`
}

var ErrTeamCommandRuntimeImmutable = errors.New("command runtime registrations are immutable")

func (*TeamCommandRuntimeRegistration) BeforeUpdate(*gorm.DB) error {
	return ErrTeamCommandRuntimeImmutable
}
func (*TeamCommandRuntimeRegistration) BeforeDelete(*gorm.DB) error {
	return ErrTeamCommandRuntimeImmutable
}
