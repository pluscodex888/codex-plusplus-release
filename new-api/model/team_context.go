package model

import (
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// TeamDocument supports the byte-budgeted mirror on every supported DB.
// MySQL TEXT would silently cap a long conversation at 64 KiB.
type TeamDocument string

func (TeamDocument) GormDataType() string { return "string" }
func (TeamDocument) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db.Dialector.Name() == "mysql" {
		return "longtext"
	}
	return "text"
}

type TeamProject struct {
	ID        string `gorm:"primaryKey;size:64"`
	OwnerKey  string `gorm:"size:64;index"`
	SourceKey string `gorm:"size:64;uniqueIndex"`
	// Stable dashboard identity survives explicit physical workspace binding.
	// Empty on projects created through the original client adoption path.
	RegistrationKey string `gorm:"size:64;index"`
	UserID          int    `gorm:"index"`
	AnswerUserID    string `gorm:"size:128"`
	TeamID          int64  `gorm:"index"`
	ProjectKey      string `gorm:"size:128"`
	CreatedAt       int64
	ActiveRunID     string `gorm:"size:64"`
	Version         int64
	// Project opt-in and the verified repository binding are independent of
	// global execution gates. Missing historical values never opt a project in.
	DisplayName     string `gorm:"size:256"`
	AIEnabled       bool
	AIEnabledAt     int64
	AIEnabledSource string `gorm:"size:256"`
	// Nil preserves the enabled default; an explicit project pause wins.
	AssistantResidentEnabled *bool  `gorm:"index"`
	RepositoryBindingID      string `gorm:"size:64;index"`
	// Owned import checkpoints refer to immutable document-version rows. They
	// do not change task state or the last qualifying business result.
	DocumentInventoryVersionID string `gorm:"size:64"`
	DocumentImportPageID       string `gorm:"size:64"`
	// Transport checkpoints are not task progress or accepted document versions.
	DocumentCollectionJSON     TeamDocument `json:"-"`
	DocumentCollectionRevision int64        `gorm:"default:0" json:"-"`
	// Carryover is populated only by the server when an explicitly adopted
	// project references an owned, terminal source project. Client context may
	// echo the resulting record, but cannot choose its budget.
	CarryoverSourceProjectID       string `gorm:"size:64;index"`
	CarryoverSourceRunID           string `gorm:"size:64;index"`
	CarryoverOriginalMaxRequests   int
	CarryoverOriginalConsumed      int
	CarryoverMaxAdditionalRequests int
	CarryoverConsumedRequests      int
	// A source project may be claimed by only one continuation chain. The
	// claim is made atomically when the destination run starts, so abandoned
	// context snapshots do not consume the source.
	CarryoverContinuationProjectID string `gorm:"size:64;index"`
}

// One binding per owner/team/client/workspace/session. No model-generated
// content mutates this record; only a client's committed context CAS can.
type TeamWorkspaceBinding struct {
	ID               string `gorm:"primaryKey;size:64"`
	OwnerKey         string `gorm:"size:64;index"`
	UserID           int    `gorm:"index"`
	AnswerUserID     string `gorm:"size:128"`
	TeamID           int64  `gorm:"index"`
	ClientInstanceID string `gorm:"size:128"`
	WorkspaceID      string `gorm:"size:128"`
	WorkspaceEpoch   string `gorm:"size:128"`
	ProjectID        string `gorm:"size:128"`
	SessionID        string `gorm:"size:128"`
	BranchID         string `gorm:"size:128"`
	Version          int64
	LatestReceiptID  string `gorm:"size:64"`
	LatestDigest     string `gorm:"size:64"`
	UpdatedAt        int64
}

// Append-only records retain the readable source and full ordered history.
// RequestDigest checks idempotency; Digest identifies the resolved full mirror.
type TeamContextReceipt struct {
	ID              string `gorm:"primaryKey;size:64"`
	OwnerKey        string `gorm:"size:64;index:idx_team_receipt_idem,unique,priority:1"`
	BindingID       string `gorm:"size:64;index:idx_team_receipt_idem,unique,priority:2"`
	IdempotencyKey  string `gorm:"size:128;index:idx_team_receipt_idem,unique,priority:3"`
	UserID          int    `gorm:"index"`
	AnswerUserID    string `gorm:"size:128"`
	TeamID          int64  `gorm:"index"`
	ProjectID       string `gorm:"size:128"`
	SessionID       string `gorm:"size:128"`
	ClientTurnID    string `gorm:"size:128"`
	WorkspaceEpoch  string `gorm:"size:128"`
	ContextRevision int64
	RequestDigest   string `gorm:"size:64"`
	Digest          string `gorm:"size:64"`
	EnvelopeJSON    TeamDocument
	HistoryJSON     TeamDocument
	HistoryBytes    int
	CreatedAt       int64
}
