package model

// Source fields are frozen by F1. Receipt fields advance independently of
// filesystem writes, so a later outbox failure cannot roll back nonce/key data.
// This private staging table is neither a task nor a project document catalog.
type TeamProjectArchivePreparationItem struct {
	ID                 string       `gorm:"primaryKey;size:64"`
	SnapshotID         string       `gorm:"size:64;uniqueIndex:idx_team_prepare_order,priority:1;index:idx_team_prepare_due,priority:1"`
	OwnerKey           string       `gorm:"size:64;index"`
	ProjectID          string       `gorm:"size:64;index"`
	Ordinal            int64        `gorm:"uniqueIndex:idx_team_prepare_order,priority:2;index:idx_team_prepare_due,priority:3"`
	Kind               string       `gorm:"size:32"`
	TargetID           string       `gorm:"size:128"`
	SourceJSON         TeamDocument `json:"-"`
	BodyBase64         TeamDocument `json:"-"`
	BodySHA256         string       `gorm:"size:64" json:"-"`
	Bytes              int64
	ExistingObjectRef  string       `gorm:"size:64" json:"-"`
	State              string       `gorm:"size:32;index:idx_team_prepare_due,priority:2"`
	ObjectRef          string       `gorm:"size:64" json:"-"`
	ArchiveFilesJSON   TeamDocument `json:"-"`
	ArchiveFilesSHA256 string       `gorm:"size:64" json:"-"`
	FailureCode        string       `gorm:"size:128"`
	NextRetryAt        int64
	Revision           int64
	CreatedAt          int64
	UpdatedAt          int64
}
