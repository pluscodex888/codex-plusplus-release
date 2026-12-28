package model

// These are project records and immutable observation/archival records, not a
// second task state machine. Credentials and private prompts are never views.
type TeamProjectRepositoryBinding struct {
	ID                string       `gorm:"primaryKey;size:64"`
	OwnerKey          string       `gorm:"size:64;index:idx_team_repo_scope,priority:1"`
	ProjectID         string       `gorm:"size:64;index:idx_team_repo_scope,priority:2"`
	RepositoryID      string       `gorm:"size:256"`
	Provider          string       `gorm:"size:64"`
	NormalizedRemote  string       `gorm:"size:2048"`
	Branch            string       `gorm:"size:256"`
	EvidencePrefix    string       `gorm:"size:512"`
	SourceRoot        string       `gorm:"size:2048"`
	GitTopLevel       string       `gorm:"size:2048"`
	AuthorizationRef  string       `gorm:"size:256"`
	AuthorizationJSON TeamDocument `json:"-"`
	CredentialRef     string       `gorm:"size:256" json:"-"`
	Revision          int64
	State             string `gorm:"size:32"`
	Private           bool
	GitObjectFormat   string `gorm:"size:16"`
	VerifiedCommit    string `gorm:"size:64"`
	VerifiedAt        int64
	CreatedAt         int64
	UpdatedAt         int64
}

// PayloadJSON and ManifestJSON are frozen once the version is persisted.
// Archive fields form the durable outbox; their status never changes tasks.
type TeamProjectProgressSnapshot struct {
	ID                    string `gorm:"primaryKey;size:64"`
	OwnerKey              string `gorm:"size:64;uniqueIndex:idx_team_progress_version,priority:1"`
	ProjectID             string `gorm:"size:64;uniqueIndex:idx_team_progress_version,priority:2;index"`
	DataVersion           string `gorm:"size:128;uniqueIndex:idx_team_progress_version,priority:3"`
	SchemaVersion         string `gorm:"size:64"`
	SourceWatermarkJSON   TeamDocument
	SourceDigest          string `gorm:"size:64;index"`
	PayloadJSON           TeamDocument
	PayloadSHA256         string `gorm:"size:64"`
	ManifestJSON          TeamDocument
	ManifestSHA256        string `gorm:"size:64"`
	CoverageGapsJSON      TeamDocument
	CapturedAt            int64  `gorm:"index"`
	Freshness             string `gorm:"size:32"`
	MaintainerTaskID      string `gorm:"size:64"`
	MaintenanceResultRef  string `gorm:"size:256"`
	BindingID             string `gorm:"size:64"`
	BindingRevision       int64
	ArchiveState          string `gorm:"size:32;index:idx_team_archive_due,priority:1"`
	ArchiveRelativePath   string `gorm:"size:512"`
	ArchiveVersion        int    `gorm:"default:0"`
	PartitionPlanJSON     TeamDocument
	PartitionPlanSHA256   string `gorm:"size:64"`
	PartitionReceiptsJSON TeamDocument
	PartitionFailuresJSON TeamDocument
	// Public Git projection references authenticated encrypted originals; it
	// never substitutes for the full immutable server payload/manifest.
	ArchiveProjectionJSON TeamDocument `json:"-"`
	// F1 commits exact private source facts before any filesystem operation.
	// F2 seals ManifestJSON once all independently persisted objects are ready.
	PreparationManifestJSON   TeamDocument `json:"-"`
	PreparationManifestSHA256 string       `gorm:"size:64" json:"-"`
	GitObjectFormat           string       `gorm:"size:16"`
	GitCommit                 string       `gorm:"size:64"`
	VerifiedRemoteRef         string       `gorm:"size:256"`
	VerifiedRemoteCommit      string       `gorm:"size:64"`
	VerifiedAt                int64
	ArchiveErrorCode          string `gorm:"size:128"`
	NextRetryAt               int64  `gorm:"index:idx_team_archive_due,priority:2"`
	LeaseOwner                string `gorm:"size:128"`
	LeaseUntil                int64
	Revision                  int64
	CreatedAt                 int64
	UpdatedAt                 int64
}

// ActiveSlot is a hash of owner/project/lineage, without the policy version.
// NULL releases the slot on all three supported databases; historical episodes
// retain EpisodeKey and frozen neighbors after the active claim is released.
type TeamTaskResultReviewEpisode struct {
	ID                       string  `gorm:"primaryKey;size:64"`
	OwnerKey                 string  `gorm:"size:64;index"`
	ProjectID                string  `gorm:"size:64;index"`
	RunID                    string  `gorm:"size:64;index"`
	TaskID                   string  `gorm:"size:64;index"`
	TaskLineageID            string  `gorm:"size:64;index"`
	EpisodeKey               string  `gorm:"size:64;uniqueIndex"`
	ActiveSlot               *string `gorm:"size:64;uniqueIndex"`
	PolicyVersion            string  `gorm:"size:64"`
	ResultAnchor             string  `gorm:"size:128"`
	StartedAt                int64
	DetectedAt               int64
	ElapsedSeconds           int64
	NeighboringTaskIDsJSON   TeamDocument
	NeighborhoodJSON         TeamDocument
	NeighborhoodDigest       string `gorm:"size:64"`
	ReportID                 string `gorm:"size:64;index"`
	ExpertTaskID             string `gorm:"size:64;index"`
	State                    string `gorm:"size:32;index:idx_team_review_due,priority:1"`
	ReasonCode               string `gorm:"size:128"`
	NextCheckAt              int64  `gorm:"index:idx_team_review_due,priority:2"`
	LeaseOwner               string `gorm:"size:128"`
	LeaseUntil               int64
	DeadlineAt               int64
	DecisionRef              string `gorm:"size:256"`
	DecisionJSON             TeamDocument
	AssistantDispositionRef  string `gorm:"size:256"`
	AssistantDispositionJSON TeamDocument
	Revision                 int64
	CreatedAt                int64
	UpdatedAt                int64
}

// Document content and task adoption are separate facts. Missing content is
// not a received document; metadata never authorizes reading arbitrary paths.
type TeamProjectDocumentVersion struct {
	ID                 string `gorm:"primaryKey;size:64"`
	BindingID          string `gorm:"size:64;index"`
	BindingRevision    int64
	PreviousVersionID  string `gorm:"size:64"`
	OwnerKey           string `gorm:"size:64;uniqueIndex:idx_team_document_version,priority:1;index:idx_team_document_source,priority:1"`
	ProjectID          string `gorm:"size:64;uniqueIndex:idx_team_document_version,priority:2;index;index:idx_team_document_source,priority:2"`
	DocumentID         string `gorm:"size:64;uniqueIndex:idx_team_document_version,priority:3"`
	Revision           int64  `gorm:"uniqueIndex:idx_team_document_version,priority:4"`
	DataVersion        string `gorm:"size:128;index"`
	LogicalPath        string `gorm:"size:1024"`
	Kind               string `gorm:"size:64;index"`
	ContentSHA256      string `gorm:"size:64"`
	Bytes              int64
	ContentType        string        `gorm:"size:128"`
	ContentEncoding    string        `gorm:"size:16"`
	Content            *TeamDocument `json:"-"`
	ObjectRef          string        `gorm:"size:1024" json:"-"`
	Availability       string        `gorm:"size:32"`
	ReceivedAt         int64
	SourceKind         string `gorm:"size:64;index:idx_team_document_source,priority:3"`
	SourceID           string `gorm:"size:128;index:idx_team_document_source,priority:4"`
	SourceVersion      string `gorm:"size:128"`
	SourceGitCommit    string `gorm:"size:64"`
	ArchiveGitCommit   string `gorm:"size:64"`
	AdoptedTaskIDsJSON TeamDocument
	CreatedAt          int64
}
