package model

// Immutable source identity is separate from receive/lease state. No caller
// controlled filesystem paths are persisted or accepted by the object API.
type TeamProjectBlobObject struct {
	ID                   string `gorm:"primaryKey;size:64"`
	SourceKey            string `gorm:"size:64;uniqueIndex"`
	OwnerKey             string `gorm:"size:64;index:idx_team_blob_scope,priority:1"`
	ProjectID            string `gorm:"size:64;index:idx_team_blob_scope,priority:2"`
	BindingID            string `gorm:"size:64"`
	BindingRevision      int64
	SourceJSON           TeamDocument `json:"-"`
	Encoding             string       `gorm:"size:32"`
	Envelope             string       `gorm:"type:text" json:"-"`
	EnvelopeVersionsJSON TeamDocument `json:"-"`
	RestoreSourceJSON    TeamDocument `json:"-"`
	ExpectedBytes        int64
	ReservedBytes        int64
	ReceivedBytes        int64
	NextChunk            int64
	State                string `gorm:"size:32;index"`
	PlainSHA256          string `gorm:"size:64" json:"-"`
	ManifestSHA256       string `gorm:"size:64"`
	ManifestPlainSHA256  string `gorm:"size:64" json:"-"`
	ManifestBytes        int64
	LeaseOwner           string `gorm:"size:64"`
	LeaseUntil           int64
	Revision             int64
	FailureCode          string `gorm:"size:128"`
	NextRetryAt          int64
	CreatedAt            int64
	UpdatedAt            int64
	SealedAt             int64
}

type TeamProjectBlobChunk struct {
	ID           string `gorm:"primaryKey;size:96"`
	ObjectID     string `gorm:"size:64;uniqueIndex:idx_team_blob_chunk,priority:1"`
	ChunkIndex   int64  `gorm:"uniqueIndex:idx_team_blob_chunk,priority:2"`
	PlainBytes   int64
	PlainSHA256  string `gorm:"size:64" json:"-"`
	State        string `gorm:"size:32"`
	StoredBytes  int64
	StoredSHA256 string `gorm:"size:64"`
	CreatedAt    int64
}

// Discovery is resumable independently of body receipt. StateJSON contains
// only the fixed commit DFS stack and counters, never document contents.
type TeamProjectGitInventory struct {
	ID                  string       `gorm:"primaryKey;size:64"`
	ScopeKey            string       `gorm:"size:64;uniqueIndex"`
	OwnerKey            string       `gorm:"size:64;index"`
	ProjectID           string       `gorm:"size:64;index"`
	Commit              string       `gorm:"size:64"`
	ObservedCommit      string       `gorm:"size:64"`
	ObservedProofSHA256 string       `gorm:"size:64"`
	ObjectFormat        string       `gorm:"size:16"`
	Policy              string       `gorm:"size:64"`
	RepositoryScope     string       `gorm:"size:64"`
	StateJSON           TeamDocument `json:"-"`
	TreeDigest          string       `gorm:"size:64"`
	RecordCount         int64
	PageCount           int64
	Complete            bool
	Revision            int64
	CreatedAt           int64
	UpdatedAt           int64
}

type TeamProjectGitInventoryPage struct {
	ID          string       `gorm:"primaryKey;size:96"`
	InventoryID string       `gorm:"size:64;uniqueIndex:idx_team_inventory_page,priority:1"`
	Ordinal     int64        `gorm:"uniqueIndex:idx_team_inventory_page,priority:2"`
	PageJSON    TeamDocument `json:"-"`
	SHA256      string       `gorm:"size:64"`
	CreatedAt   int64
}

type TeamProjectGitTreeSpool struct {
	ID          string `gorm:"primaryKey;size:128"`
	InventoryID string `gorm:"size:64;index"`
	TreeOID     string `gorm:"size:64"`
	Bytes       int64
	SHA256      string `gorm:"size:64"`
	Complete    bool
	CreatedAt   int64
}
