package model

import "gorm.io/gorm"

// Immutable decisions share one baseline scope across runs and revisions.
// The project idempotency key also permits recovery after a lost first ACK.
type TeamVisualDecisionRecord struct {
	ID                      string       `gorm:"primaryKey;size:64;index:idx_visual_decision_directory,priority:4"`
	OwnerKey                string       `gorm:"size:64;not null;uniqueIndex:idx_visual_decision_idem,priority:1;uniqueIndex:idx_visual_decision_event,priority:1;index:idx_visual_decision_directory,priority:1"`
	UserID                  int          `gorm:"not null"`
	AnswerUserID            string       `gorm:"size:128;not null"`
	ProjectID               string       `gorm:"size:64;not null;uniqueIndex:idx_visual_decision_idem,priority:2;uniqueIndex:idx_visual_decision_event,priority:2;index:idx_visual_decision_directory,priority:2"`
	SessionID               string       `gorm:"size:128;not null;uniqueIndex:idx_visual_decision_event,priority:3"`
	ScopeID                 string       `gorm:"size:64;not null;uniqueIndex:idx_visual_decision_version,priority:1"`
	Version                 int64        `gorm:"not null;uniqueIndex:idx_visual_decision_version,priority:2"`
	CandidateID             string       `gorm:"size:64;not null"`
	SourceRunID             string       `gorm:"size:64;not null"`
	DisplayRunID            string       `gorm:"size:64;not null"`
	BaselineID              string       `gorm:"size:128;not null"`
	Revision                int64        `gorm:"not null"`
	ManifestDigest          string       `gorm:"size:64;not null"`
	Decision                string       `gorm:"size:32;not null"`
	TargetDecisionID        string       `gorm:"size:64;not null;index:idx_visual_revoke_target"`
	StateIDsJSON            TeamDocument `gorm:"not null"`
	RequirementIDsJSON      TeamDocument `gorm:"not null"`
	ReceiptID               *string      `gorm:"size:64"`
	ChallengeID             string       `gorm:"size:64;not null"`
	EventID                 string       `gorm:"size:128;not null;uniqueIndex:idx_visual_decision_event,priority:4"`
	ClientTurnID            string       `gorm:"size:128;not null"`
	InputText               TeamDocument `gorm:"not null"`
	InputSHA256             string       `gorm:"size:64;not null"`
	ExpectedDecisionVersion int64        `gorm:"not null"`
	IdempotencyKey          string       `gorm:"size:128;not null;uniqueIndex:idx_visual_decision_idem,priority:3"`
	RequestJSON             TeamDocument `gorm:"not null"`
	RequestRawSHA256        string       `gorm:"size:64;not null"`
	EventPayloadJSON        TeamDocument `gorm:"not null"`
	EventPayloadDigest      string       `gorm:"size:64;not null"`
	DevicePublicKey         string       `gorm:"size:64;not null"`
	DeviceSignature         string       `gorm:"size:128;not null"`
	SourceJSON              TeamDocument `gorm:"not null"`
	CreatedAtMs             int64        `gorm:"not null;index:idx_visual_decision_directory,priority:3"`
}

func (*TeamVisualDecisionRecord) BeforeUpdate(*gorm.DB) error { return ErrTeamVisualAuthorityRetained }
func (*TeamVisualDecisionRecord) BeforeDelete(*gorm.DB) error { return ErrTeamVisualAuthorityRetained }

// Only decision transactions update selected states. No execution permissions
// are issued here; a later execution gate must verify each state reference.
type TeamVisualStateAuthorization struct {
	ScopeID            string       `gorm:"primaryKey;size:64"`
	StateID            string       `gorm:"primaryKey;size:128"`
	PageID             string       `gorm:"size:128;not null"`
	CandidateID        string       `gorm:"size:64;not null"`
	DecisionID         string       `gorm:"size:64;not null;index:idx_visual_state_decision"`
	DecisionVersion    int64        `gorm:"not null"`
	ManifestDigest     string       `gorm:"size:64;not null"`
	StateInputsDigest  string       `gorm:"size:64;not null"`
	RequirementIDsJSON TeamDocument `gorm:"not null"`
	State              string       `gorm:"size:32;not null"`
	UpdatedAtMs        int64        `gorm:"not null"`
}

func (*TeamVisualStateAuthorization) BeforeDelete(*gorm.DB) error {
	return ErrTeamVisualAuthorityRetained
}
