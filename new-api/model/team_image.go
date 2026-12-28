package model

// TeamImageArtifact is a metadata-only manifest for a completed image role
// response. Image bytes are never copied into the team journal; the client
// downloads/stores them and acknowledges the local file identity separately.
type TeamImageArtifact struct {
	ID             string `gorm:"primaryKey;size:64"`
	OwnerKey       string `gorm:"size:64;index"`
	RunID          string `gorm:"size:64;index"`
	TaskID         string `gorm:"size:64;index"`
	GrantID        string `gorm:"size:64;index"`
	StepID         string `gorm:"size:64;index"`
	Ordinal        int
	ResponseDigest string `gorm:"size:64"`
	SourceKind     string `gorm:"size:16"` // url or base64
	SourceDigest   string `gorm:"size:64"`
	SourceURL      string `gorm:"size:2048"`
	MimeType       string `gorm:"size:128"`
	State          string `gorm:"size:32;index"` // terminal_pending or staged
	LocalPath      string `gorm:"size:2048"`
	LocalCommitID  string `gorm:"size:128"`
	LocalSHA256    string `gorm:"size:64"`
	LocalSize      int64
	LocalMimeType  string `gorm:"size:128"`
	CreatedAt      int64
	UpdatedAt      int64
}
