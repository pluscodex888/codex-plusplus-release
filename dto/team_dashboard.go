package dto

// Dashboard responses expose only project facts, never execution authority.
// Nil times/ratios mean unknown. IDs and data versions are opaque strings.
type TeamDashboardRepository struct {
	Revision        int64   `json:"revision"`
	BindingID       string  `json:"binding_id"`
	State           string  `json:"state"`
	RepositoryID    string  `json:"repository_id"`
	RemoteURL       string  `json:"remote_url"`
	Branch          string  `json:"branch"`
	GitObjectFormat string  `json:"git_object_format"`
	VerifiedCommit  *string `json:"verified_commit"`
	VerifiedAt      *int64  `json:"verified_at"`
}

type TeamDashboardProject struct {
	ProjectID              string                   `json:"project_id"`
	ProjectName            string                   `json:"project_name"`
	TeamID                 int64                    `json:"team_id"`
	TeamName               string                   `json:"team_name"`
	TeamEnabled            bool                     `json:"team_enabled"`
	BoardAvailable         bool                     `json:"board_available"`
	UnavailableReason      *string                  `json:"unavailable_reason"`
	LatestDataVersion      *string                  `json:"latest_data_version"`
	LastBusinessProgressAt *int64                   `json:"last_business_progress_at"`
	PendingReviewCount     int64                    `json:"pending_review_count"`
	Repository             *TeamDashboardRepository `json:"repository"`
}

type TeamDashboardProjectList struct {
	Items      []TeamDashboardProject `json:"items"`
	NextCursor *string                `json:"next_cursor"`
	ObservedAt int64                  `json:"observed_at"`
}

type TeamDashboardArchive struct {
	State           string  `json:"state"`
	GitCommit       *string `json:"git_commit"`
	GitObjectFormat string  `json:"git_object_format"`
	ManifestSHA256  *string `json:"manifest_sha256"`
	VerifiedAt      *int64  `json:"verified_at"`
	ErrorCode       *string `json:"error_code"`
}

type TeamDashboardProgressCount struct {
	Accepted        *int64   `json:"accepted"`
	Total           *int64   `json:"total"`
	Percent         *float64 `json:"percent"`
	Basis           string   `json:"basis"`
	BaselineVersion *string  `json:"baseline_version"`
}

type TeamDashboardRunWatermark struct {
	RunID         string `json:"run_id"`
	Version       int64  `json:"version"`
	WorkerEpoch   int64  `json:"worker_epoch"`
	EventSequence int64  `json:"event_sequence"`
}

type TeamDashboardWatermark struct {
	Runs                    []TeamDashboardRunWatermark `json:"runs"`
	DocumentVersionIDs      []string                    `json:"document_version_ids"`
	ExecutionEvidenceDigest string                      `json:"execution_evidence_digest,omitempty"`
	Digest                  string                      `json:"digest"`
}

type TeamDashboardTiming struct {
	StartedAt               *int64 `json:"started_at"`
	EndedAt                 *int64 `json:"ended_at"`
	CurrentAttemptStartedAt *int64 `json:"current_attempt_started_at"`
	CurrentAttemptSeconds   *int64 `json:"current_attempt_seconds"`
	WallSeconds             *int64 `json:"wall_seconds"`
	ActiveSeconds           *int64 `json:"active_seconds"`
	NoResultSeconds         *int64 `json:"no_result_seconds"`
	Status                  string `json:"status"`
}

type TeamDashboardReview struct {
	State           string   `json:"state"`
	EpisodeID       string   `json:"episode_id"`
	DetectedAt      *int64   `json:"detected_at"`
	NeighborTaskIDs []string `json:"neighbor_task_ids"`
	Summary         *string  `json:"summary"`
	Disposition     *string  `json:"disposition"`
}

type TeamDashboardTask struct {
	TaskID             string               `json:"task_id"`
	RunID              string               `json:"run_id"`
	TaskKey            string               `json:"task_key"`
	Title              string               `json:"title"`
	RoleKey            string               `json:"role_key"`
	State              string               `json:"state"`
	PlanVersion        int64                `json:"plan_version"`
	ParentTaskID       *string              `json:"parent_task_id"`
	TaskLineageID      *string              `json:"task_lineage_id"`
	AttemptCount       *int                 `json:"attempt_count"`
	WaitingReason      *string              `json:"waiting_reason"`
	NextAction         *string              `json:"next_action"`
	AcceptanceState    string               `json:"acceptance_state"`
	ResultDigest       *string              `json:"result_digest"`
	Timing             TeamDashboardTiming  `json:"timing"`
	Review             *TeamDashboardReview `json:"review"`
	DocumentVersionIDs []string             `json:"document_version_ids"`
	// Nil means an older snapshot never captured independent issue experts;
	// a non-nil empty list is an observed absence, not missing history.
	IssueExpertFeedback *[]TeamDashboardFeedback `json:"issue_expert_feedback,omitempty"`
}

type TeamDashboardRoleCounts struct {
	Tasks     int `json:"tasks"`
	Delivered int `json:"delivered"`
	Accepted  int `json:"accepted"`
	Waiting   int `json:"waiting"`
	Failed    int `json:"failed"`
}

type TeamDashboardRole struct {
	CurrentTasksScope string                  `json:"current_tasks_scope,omitempty"`
	RunID             string                  `json:"run_id"`
	RoleKey           string                  `json:"role_key"`
	DisplayName       string                  `json:"display_name"`
	State             string                  `json:"state"`
	Counts            TeamDashboardRoleCounts `json:"counts"`
	CurrentTaskIDs    []string                `json:"current_task_ids"`
	Tasks             []TeamDashboardTask     `json:"tasks"`
}

type TeamDashboardProgress struct {
	PageScope         string                           `json:"page_scope,omitempty"`
	TaskRelationships []TeamDashboardTaskRelationships `json:"task_relationships"`
	SchemaVersion     string                           `json:"schema_version"`
	ProjectID         string                           `json:"project_id"`
	ProjectName       string                           `json:"project_name"`
	TeamID            int64                            `json:"team_id"`
	DataVersion       string                           `json:"data_version"`
	ObservedAt        int64                            `json:"observed_at"`
	SourceWatermark   TeamDashboardWatermark           `json:"source_watermark"`
	Freshness         string                           `json:"freshness"`
	CoverageGaps      []string                         `json:"coverage_gaps"`
	BoardAvailable    bool                             `json:"board_available"`
	UnavailableReason *string                          `json:"unavailable_reason"`
	Repository        *TeamDashboardRepository         `json:"repository"`
	Archive           *TeamDashboardArchive            `json:"archive"`
	Progress          TeamDashboardProgressCount       `json:"progress"`
	Roles             []TeamDashboardRole              `json:"roles"`
	NextCursor        *string                          `json:"next_cursor"`
}

type TeamDashboardTaskRelationships struct {
	TaskID       string                  `json:"task_id"`
	Dependencies []TeamDashboardTaskLink `json:"dependencies"`
	Children     []TeamDashboardTaskLink `json:"children"`
	Replaces     []TeamDashboardTaskLink `json:"replaces"`
}

type TeamDashboardTaskLink struct {
	TaskID  string `json:"task_id"`
	RunID   string `json:"run_id"`
	TaskKey string `json:"task_key"`
	State   string `json:"state"`
}

type TeamDashboardEvent struct {
	ID        int64  `json:"id"`
	Sequence  int64  `json:"sequence"`
	Kind      string `json:"kind"`
	CreatedAt *int64 `json:"created_at"`
}

type TeamDashboardFeedback struct {
	ID          string  `json:"id"`
	Kind        string  `json:"kind"`
	State       string  `json:"state"`
	TaskID      string  `json:"task_id"`
	Summary     *string `json:"summary"`
	Disposition *string `json:"disposition"`
	ResultRef   *string `json:"result_ref"`
	CreatedAt   *int64  `json:"created_at"`
}

type TeamDashboardEvidence struct {
	GitCommit       *string `json:"git_commit,omitempty"`
	GitRemoteRef    *string `json:"git_remote_ref,omitempty"`
	GitSHA256       *string `json:"git_sha256,omitempty"`
	GitVerifiedAt   *int64  `json:"git_verified_at,omitempty"`
	EvidenceID      string  `json:"evidence_id"`
	SourceKind      string  `json:"source_kind"`
	SourceID        string  `json:"source_id"`
	SourceVersion   string  `json:"source_version"`
	ContentSHA256   string  `json:"content_sha256"`
	Bytes           *int64  `json:"bytes"`
	RelativeGitPath string  `json:"relative_git_path"`
	Availability    string  `json:"availability"`
	UploaderScript  *string `json:"uploader_script,omitempty"`
	DeletionScript  *string `json:"deletion_script,omitempty"`
	ReceiptRef      *string `json:"receipt_ref,omitempty"`
}

type TeamDashboardTaskDetail struct {
	CoverageGaps   []string                `json:"coverage_gaps"`
	Task           TeamDashboardTask       `json:"task"`
	Dependencies   []TeamDashboardTaskLink `json:"dependencies"`
	Children       []TeamDashboardTaskLink `json:"children"`
	Replaces       []TeamDashboardTaskLink `json:"replaces"`
	Events         []TeamDashboardEvent    `json:"events"`
	ExpertFeedback []TeamDashboardFeedback `json:"expert_feedback"`
	Evidence       []TeamDashboardEvidence `json:"evidence"`
	Documents      []TeamDashboardDocument `json:"documents"`
	NextCursor     *string                 `json:"next_cursor"`
	DataVersion    string                  `json:"data_version"`
}

type TeamDashboardDocument struct {
	DocumentID       string   `json:"document_id"`
	VersionID        string   `json:"version_id"`
	LogicalPath      string   `json:"logical_path"`
	Kind             string   `json:"kind"`
	Revision         int64    `json:"revision"`
	ContentSHA256    string   `json:"content_sha256"`
	Bytes            *int64   `json:"bytes"`
	ReceivedAt       *int64   `json:"received_at"`
	SourceGitCommit  *string  `json:"source_git_commit"`
	ArchiveGitCommit *string  `json:"archive_git_commit"`
	Availability     string   `json:"availability"`
	AdoptedTaskIDs   []string `json:"adopted_task_ids"`
}

type TeamDashboardDocumentList struct {
	Items        []TeamDashboardDocument `json:"items"`
	NextCursor   *string                 `json:"next_cursor"`
	DataVersion  string                  `json:"data_version"`
	CoverageGaps []string                `json:"coverage_gaps"`
}

type TeamDashboardDocumentBody struct {
	Document    TeamDashboardDocument `json:"document"`
	ContentType string                `json:"content_type"`
	Content     string                `json:"content"`
}

type TeamDashboardEvidenceVersion struct {
	DataVersion          string                   `json:"data_version"`
	CapturedAt           *int64                   `json:"captured_at"`
	Repository           *TeamDashboardRepository `json:"repository"`
	Archive              *TeamDashboardArchive    `json:"archive"`
	VerifiedRemoteRef    *string                  `json:"verified_remote_ref"`
	VerifiedRemoteCommit *string                  `json:"verified_remote_commit"`
	Evidence             []TeamDashboardEvidence  `json:"evidence"`
	CoverageGaps         []string                 `json:"coverage_gaps"`
}

type TeamDashboardEvidenceList struct {
	Items       []TeamDashboardEvidenceVersion `json:"items"`
	NextCursor  *string                        `json:"next_cursor"`
	DataVersion string                         `json:"data_version"`
}
