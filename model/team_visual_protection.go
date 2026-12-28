package model

import "gorm.io/gorm"

// Immutable registration provenance. Old revisions are never the hot-path
// scope index, and no lifetime revision-count limit is imposed.
type TeamVisualProtectionRevision struct {
	ID                 string       `gorm:"primaryKey;size:64"`
	OwnerKey           string       `gorm:"size:64;not null;index:idx_visual_protection_revision_project,priority:1"`
	ProjectID          string       `gorm:"size:64;not null;index:idx_visual_protection_revision_project,priority:2"`
	BaselineID         string       `gorm:"size:128;not null"`
	Revision           int64        `gorm:"not null"`
	SourceRunID        string       `gorm:"size:64;not null"`
	SourceTaskID       string       `gorm:"size:64;not null"`
	SourceCandidateID  string       `gorm:"size:64;not null"`
	CommittedReceiptID string       `gorm:"size:64;not null"`
	ClientInstanceID   string       `gorm:"size:128;not null"`
	WorkspaceID        string       `gorm:"size:128;not null"`
	WorkspaceEpoch     string       `gorm:"size:128;not null"`
	SpecPath           string       `gorm:"size:1024;not null"`
	SpecSHA256         string       `gorm:"size:64;not null"`
	ScopeJSON          TeamDocument `gorm:"not null"`
	ScopeDigest        string       `gorm:"size:64;not null"`
	CreatedAt          int64        `gorm:"not null"`
}

func (*TeamVisualProtectionRevision) BeforeUpdate(*gorm.DB) error {
	return ErrTeamVisualAuthorityRetained
}
func (*TeamVisualProtectionRevision) BeforeDelete(*gorm.DB) error {
	return ErrTeamVisualAuthorityRetained
}

// A normalized, append-only restriction projection. A planner, a new context,
// or a revocation cannot remove its paths. This row grants no execution right.
type TeamVisualProtectionPath struct {
	ID               string `gorm:"primaryKey;size:64"`
	OwnerKey         string `gorm:"size:64;not null;index:idx_visual_protection_path_project,priority:1"`
	ProjectID        string `gorm:"size:64;not null;index:idx_visual_protection_path_project,priority:2"`
	BaselineID       string `gorm:"size:128;not null"`
	StateID          string `gorm:"size:128;not null"`
	PageID           string `gorm:"size:128;not null"`
	NormalizedPath   string `gorm:"size:1024;not null;index:idx_visual_protection_path_prefix,length:191"`
	PathSHA256       string `gorm:"size:64;not null;index:idx_visual_protection_path_sha"`
	OriginRevisionID string `gorm:"size:64;not null"`
	CreatedAt        int64  `gorm:"not null"`
}

func (*TeamVisualProtectionPath) BeforeUpdate(*gorm.DB) error { return ErrTeamVisualAuthorityRetained }
func (*TeamVisualProtectionPath) BeforeDelete(*gorm.DB) error { return ErrTeamVisualAuthorityRetained }
