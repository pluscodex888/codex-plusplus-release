package model

import (
	"errors"

	"gorm.io/gorm"
)

var ErrTeamVisualDesignCandidateImmutable = errors.New("visual design candidates are immutable")

// A candidate records a proposal, never a user approval or an execution grant.
// Source identity remains immutable when a later run reuses the same design.
type TeamVisualDesignCandidate struct {
	ID                   string `gorm:"primaryKey;size:64;index:idx_team_visual_directory,priority:5"`
	OwnerKey             string `gorm:"size:64;uniqueIndex:idx_team_visual_idem,priority:1;uniqueIndex:idx_team_visual_revision,priority:1;index:idx_team_visual_directory,priority:1"`
	RunID                string `gorm:"size:64;uniqueIndex:idx_team_visual_idem,priority:2;uniqueIndex:idx_team_visual_revision,priority:2"`
	IdempotencyKey       string `gorm:"size:128;uniqueIndex:idx_team_visual_idem,priority:3"`
	BaselineID           string `gorm:"size:128;uniqueIndex:idx_team_visual_revision,priority:3"`
	Revision             int64  `gorm:"uniqueIndex:idx_team_visual_revision,priority:4"`
	UserID               int
	AnswerUserID         string `gorm:"size:128"`
	TeamID               int64  `gorm:"index:idx_team_visual_directory,priority:3"`
	ProjectID            string `gorm:"size:64;index;index:idx_team_visual_directory,priority:2"`
	BindingID            string `gorm:"size:64"`
	InputSnapshotID      string `gorm:"size:64"`
	ContextDigest        string `gorm:"size:64"`
	ConfigSnapshotID     int64
	ConfigSnapshotDigest string `gorm:"size:64"`
	GoalAnchorDigest     string `gorm:"size:64"`
	RunVersion           int64
	ManifestJSON         TeamDocument
	RawSHA256            string `gorm:"size:64"`
	Digest               string `gorm:"size:64"`
	CreatedAt            int64  `gorm:"index:idx_team_visual_directory,priority:4"`
}

func (*TeamVisualDesignCandidate) BeforeUpdate(*gorm.DB) error {
	return ErrTeamVisualDesignCandidateImmutable
}
func (*TeamVisualDesignCandidate) BeforeDelete(*gorm.DB) error {
	return ErrTeamVisualDesignCandidateImmutable
}
