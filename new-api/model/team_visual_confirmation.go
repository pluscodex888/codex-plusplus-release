package model

import (
	"errors"

	"gorm.io/gorm"
)

var ErrTeamVisualAuthorityRetained = errors.New("visual design authority history must be retained")

// All runs, candidate revisions and overlapping state selections in one
// project baseline share this CAS head. RunID must not enter its unique key.
// Version is advanced only by the decision service's conditional transaction.
type TeamVisualDecisionScope struct {
	ID           string `gorm:"primaryKey;size:64;<-:create"`
	OwnerKey     string `gorm:"size:64;not null;<-:create;uniqueIndex:idx_team_visual_scope,priority:1"`
	UserID       int    `gorm:"not null;<-:create"`
	AnswerUserID string `gorm:"size:128;not null;<-:create"`
	TeamID       int64  `gorm:"not null;<-:create"`
	ProjectID    string `gorm:"size:64;not null;<-:create;uniqueIndex:idx_team_visual_scope,priority:2"`
	BaselineID   string `gorm:"size:128;not null;<-:create;uniqueIndex:idx_team_visual_scope,priority:3"`
	Version      int64  `gorm:"not null"`
	CreatedAtMs  int64  `gorm:"not null;<-:create"`
	UpdatedAtMs  int64  `gorm:"not null"`
}

func (*TeamVisualDecisionScope) BeforeDelete(*gorm.DB) error {
	return ErrTeamVisualAuthorityRetained
}

// Proposal, source and challenge bytes are create-only. A receipt is filled
// exactly once by issued -> displayed CAS, requiring display_receipt_id IS NULL.
// Later receipt replay compares DisplayRequestRawSHA256 and the exact body;
// it never rewrites the original report, signature or source observation.
type TeamVisualDisplayChallenge struct {
	ID                      string       `gorm:"primaryKey;size:64;<-:create"`
	OwnerKey                string       `gorm:"size:64;not null;<-:create;uniqueIndex:idx_team_visual_challenge_idem,priority:1;index:idx_team_visual_challenge_candidate,priority:1"`
	UserID                  int          `gorm:"not null;<-:create"`
	AnswerUserID            string       `gorm:"size:128;not null;<-:create"`
	TeamID                  int64        `gorm:"not null;<-:create"`
	ProjectID               string       `gorm:"size:64;not null;<-:create;uniqueIndex:idx_team_visual_challenge_idem,priority:2"`
	ScopeID                 string       `gorm:"size:64;not null;<-:create;index"`
	CandidateID             string       `gorm:"size:64;not null;<-:create;index:idx_team_visual_challenge_candidate,priority:2"`
	SourceRunID             string       `gorm:"size:64;not null;<-:create"`
	DisplayRunID            string       `gorm:"size:64;not null;<-:create;index"`
	SessionID               string       `gorm:"size:128;not null;<-:create"`
	ClientInstanceID        string       `gorm:"size:128;not null;<-:create"`
	WorkspaceID             string       `gorm:"size:128;not null;<-:create"`
	WorkspaceEpoch          string       `gorm:"size:128;not null;<-:create"`
	ManifestRawSHA256       string       `gorm:"size:64;not null;<-:create"`
	ManifestDigest          string       `gorm:"size:64;not null;<-:create"`
	StateIDsJSON            TeamDocument `gorm:"not null;<-:create"`
	RequirementIDsJSON      TeamDocument `gorm:"not null;<-:create"`
	GalleryDigest           string       `gorm:"size:64;not null;<-:create"`
	SourcesJSON             TeamDocument `gorm:"not null;<-:create"`
	DeviceBindingDigest     string       `gorm:"size:64;not null;<-:create"`
	SurfaceKind             string       `gorm:"size:64;not null;<-:create"`
	SurfaceBindingRef       string       `gorm:"size:128;not null;<-:create"`
	ExpectedDecisionVersion int64        `gorm:"not null;<-:create"`
	NonceHash               string       `gorm:"size:64;not null;<-:create;uniqueIndex:idx_team_visual_challenge_nonce"`
	ChallengeJSON           TeamDocument `gorm:"not null;<-:create"`
	ChallengeDigest         string       `gorm:"size:64;not null;<-:create"`
	IdempotencyKey          string       `gorm:"size:128;not null;<-:create;uniqueIndex:idx_team_visual_challenge_idem,priority:3"`
	RequestJSON             TeamDocument `gorm:"not null;<-:create"`
	RequestRawSHA256        string       `gorm:"size:64;not null;<-:create"`
	SourceJSON              TeamDocument `gorm:"not null;<-:create"`
	State                   string       `gorm:"size:32;not null;index:idx_team_visual_challenge_expiry,priority:1"`
	ExpiresAtMs             int64        `gorm:"not null;<-:create;index:idx_team_visual_challenge_expiry,priority:2"`
	CreatedAtMs             int64        `gorm:"not null;<-:create"`
	UpdatedAtMs             int64        `gorm:"not null"`
	DisplayReceiptID        *string      `gorm:"size:64;uniqueIndex:idx_team_visual_display_receipt"`
	DisplayPayloadJSON      TeamDocument
	DisplayPayloadDigest    string `gorm:"size:64"`
	DisplayRequestJSON      TeamDocument
	DisplayRequestRawSHA256 string `gorm:"size:64"`
	DevicePublicKey         string `gorm:"size:64"`
	DeviceSignature         string `gorm:"size:128"`
	DisplaySourceJSON       TeamDocument
	DisplayedAtMs           int64
	ReceivedAtMs            int64
}

func (*TeamVisualDisplayChallenge) BeforeDelete(*gorm.DB) error {
	return ErrTeamVisualAuthorityRetained
}
