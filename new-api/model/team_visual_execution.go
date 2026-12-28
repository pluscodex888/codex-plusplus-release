package model

import "gorm.io/gorm"

// Installed with its grant, never switched to a new decision during renewal.
// The reverse scope/state index identifies exactly affected grants later.
type TeamVisualGrantBinding struct {
	GrantID              string `gorm:"primaryKey;size:64"`
	ScopeID              string `gorm:"primaryKey;size:64;index:idx_visual_grant_state,priority:1"`
	StateID              string `gorm:"primaryKey;size:128;index:idx_visual_grant_state,priority:2"`
	RunID                string `gorm:"size:64;not null"`
	TaskID               string `gorm:"size:64;not null;index"`
	DecisionID           string `gorm:"size:64;not null"`
	DecisionVersion      int64  `gorm:"not null"`
	CandidateID          string `gorm:"size:64;not null"`
	ManifestDigest       string `gorm:"size:64;not null"`
	StateInputsDigest    string `gorm:"size:64;not null"`
	ProtectionRevisionID string `gorm:"size:64;not null"`
	SpecSHA256           string `gorm:"size:64;not null"`
	RequirementsDigest   string `gorm:"size:64;not null"`
	BindingDigest        string `gorm:"size:64;not null"`
}

func (*TeamVisualGrantBinding) BeforeUpdate(*gorm.DB) error { return ErrTeamVisualAuthorityRetained }
func (*TeamVisualGrantBinding) BeforeDelete(*gorm.DB) error { return ErrTeamVisualAuthorityRetained }

// One successful Begin is the server start linearization point. A read/replay
// of this immutable fact cannot issue another execution permission.
type TeamToolOperationStart struct {
	OperationID      string `gorm:"primaryKey;size:64"`
	ID               string `gorm:"size:64;not null;uniqueIndex"`
	OwnerKey         string `gorm:"size:64;not null"`
	RunID            string `gorm:"size:64;not null;index"`
	TaskID           string `gorm:"size:64;not null"`
	GrantID          string `gorm:"size:64;not null"`
	ClientInstanceID string `gorm:"size:128;not null"`
	RequestDigest    string `gorm:"size:64;not null"`
	BindingDigest    string `gorm:"size:64;not null"`
	StartedAtMs      int64  `gorm:"not null"`
}

func (*TeamToolOperationStart) BeforeUpdate(*gorm.DB) error { return ErrTeamVisualAuthorityRetained }
func (*TeamToolOperationStart) BeforeDelete(*gorm.DB) error { return ErrTeamVisualAuthorityRetained }
