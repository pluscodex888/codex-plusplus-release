package service

// Exact wire DTOs for the fixed pixel comparison contract. No optional wire fields.

type teamVisualPixelCapability struct {
	Schema            string `json:"schema"`
	Mode              string `json:"mode"`
	ReadOnly          bool   `json:"read_only"`
	DecoderProfile    string `json:"decoder_profile"`
	MaxSpecBytes      int64  `json:"max_spec_bytes"`
	MaxBindings       int64  `json:"max_bindings"`
	MaxFileBytes      int64  `json:"max_file_bytes"`
	MaxTotalFileBytes int64  `json:"max_total_file_bytes"`
	MaxPixels         int64  `json:"max_pixels"`
	MaxSide           int64  `json:"max_side"`
	MaxSpans          int64  `json:"max_spans"`
	MaxResultBytes    int64  `json:"max_result_bytes"`
}

type teamVisualPixelSpec struct {
	Schema         string                       `json:"schema"`
	Reference      teamVisualPixelSpecReference `json:"reference"`
	Actual         teamVisualPixelSpecActual    `json:"actual"`
	DecoderProfile string                       `json:"decoder_profile"`
}

type teamVisualPixelSpecReference struct {
	SourceRunID string `json:"source_run_id"`
	CandidateID string `json:"candidate_id"`
	StateID     string `json:"state_id"`
}

type teamVisualPixelSpecActual struct {
	SourceTaskKey string `json:"source_task_key"`
	Path          string `json:"path"`
}

type teamVisualPixelScope struct {
	OwnerKey         string `json:"owner_key"`
	TeamID           string `json:"team_id"`
	ProjectID        string `json:"project_id"`
	RunID            string `json:"run_id"`
	TaskID           string `json:"task_id"`
	PlanVersion      int64  `json:"plan_version"`
	WorkerEpoch      int64  `json:"worker_epoch"`
	BindingID        string `json:"binding_id"`
	SessionID        string `json:"session_id"`
	ClientInstanceID string `json:"client_instance_id"`
	WorkspaceID      string `json:"workspace_id"`
	WorkspaceEpoch   string `json:"workspace_epoch"`
	InputSnapshotID  string `json:"input_snapshot_id"`
	RoleKey          string `json:"role_key"`
}

type teamVisualPixelSpecOrigin struct {
	InputKey           string `json:"input_key"`
	InputRef           string `json:"input_ref"`
	ContextReceiptID   string `json:"context_receipt_id"`
	SourceBundleDigest string `json:"source_bundle_digest"`
}

type teamVisualPixelSpecFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Body   string `json:"body"`
}

type teamVisualPixelReference struct {
	SourceRunID       string `json:"source_run_id"`
	CandidateID       string `json:"candidate_id"`
	BaselineID        string `json:"baseline_id"`
	Revision          int64  `json:"revision"`
	ManifestRawSHA256 string `json:"manifest_raw_sha256"`
	ManifestDigest    string `json:"manifest_digest"`
	StateID           string `json:"state_id"`
	ReferenceImageID  string `json:"reference_image_id"`
	EnvironmentDigest string `json:"environment_digest"`
	DataFixtureSHA256 string `json:"data_fixture_sha256"`
	SourceDigest      string `json:"source_digest"`
	ArtifactRef       string `json:"artifact_ref"`
	Path              string `json:"path"`
	SHA256            string `json:"sha256"`
	SizeBytes         int64  `json:"size_bytes"`
	MimeType          string `json:"mime_type"`
	Width             int64  `json:"width"`
	Height            int64  `json:"height"`
}

type teamVisualPixelActual struct {
	TaskID          string `json:"task_id"`
	TaskKey         string `json:"task_key"`
	RoleKey         string `json:"role_key"`
	PlanVersion     int64  `json:"plan_version"`
	WorkerEpoch     int64  `json:"worker_epoch"`
	InputSnapshotID string `json:"input_snapshot_id"`
	SubmissionID    string `json:"submission_id"`
	ResultDigest    string `json:"result_digest"`
	AcceptanceOwner string `json:"acceptance_owner"`
	Access          string `json:"access"`
	ArtifactRef     string `json:"artifact_ref"`
	Path            string `json:"path"`
	SHA256          string `json:"sha256"`
	SizeBytes       int64  `json:"size_bytes"`
	MimeType        string `json:"mime_type"`
}

type teamVisualPixelBinding struct {
	Schema          string                          `json:"schema"`
	Authority       string                          `json:"authority"`
	Mode            string                          `json:"mode"`
	Scope           teamVisualPixelScope            `json:"scope"`
	SpecOrigin      teamVisualPixelSpecOrigin       `json:"spec_origin"`
	Spec            teamVisualPixelSpecFile         `json:"spec"`
	Reference       teamVisualPixelReference        `json:"reference"`
	Actual          teamVisualPixelActual           `json:"actual"`
	DecoderProfile  string                          `json:"decoder_profile"`
	ReviewTarget    *teamVisualPixelReviewTarget    `json:"review_target"`
	ReplayOrigin    *teamVisualPixelReplayOrigin    `json:"replay_origin"`
	AcceptanceRules []teamVisualPixelAcceptanceRule `json:"acceptance_rules"`
}

type teamVisualPixelReviewTarget struct {
	TaskID             string `json:"task_id"`
	RoleKey            string `json:"role_key"`
	SubmissionID       string `json:"submission_id"`
	ResultDigest       string `json:"result_digest"`
	SourceBundleDigest string `json:"source_bundle_digest"`
}

type teamVisualPixelReplayOrigin struct {
	OperationID   string `json:"operation_id"`
	BindingDigest string `json:"binding_digest"`
	ResultDigest  string `json:"result_digest"`
}

type teamVisualPixelAcceptanceRule struct {
	AcceptanceID string   `json:"acceptance_id"`
	Kind         string   `json:"kind"`
	SpecRef      string   `json:"spec_ref"`
	SpecSHA256   string   `json:"spec_sha256"`
	CheckIDs     []string `json:"check_ids"`
}

type teamVisualPixelArgs struct {
	BindingDigest string `json:"binding_digest"`
}

type teamVisualPixelObserved struct {
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

type teamVisualPixelFileObservation struct {
	Path           string                   `json:"path"`
	ExpectedSHA256 string                   `json:"expected_sha256"`
	Status         string                   `json:"status"`
	ReasonCode     string                   `json:"reason_code"`
	Observed       *teamVisualPixelObserved `json:"observed"`
}

type teamVisualPixelSpan struct {
	Y      int64 `json:"y"`
	StartX int64 `json:"start_x"`
	EndX   int64 `json:"end_x"`
}

type teamVisualPixelComparison struct {
	Schema                string                `json:"schema"`
	ReferenceSHA256       string                `json:"reference_sha256"`
	ActualSHA256          string                `json:"actual_sha256"`
	ReferencePixelsSHA256 string                `json:"reference_pixels_sha256"`
	ActualPixelsSHA256    string                `json:"actual_pixels_sha256"`
	Width                 int64                 `json:"width"`
	Height                int64                 `json:"height"`
	ComparedPixels        int64                 `json:"compared_pixels"`
	DiffPixels            int64                 `json:"diff_pixels"`
	RowDiffPixels         []int64               `json:"row_diff_pixels"`
	MaxDelta              int64                 `json:"max_delta"`
	Equal                 bool                  `json:"equal"`
	Spans                 []teamVisualPixelSpan `json:"spans"`
	SpansTruncated        bool                  `json:"spans_truncated"`
}

type teamVisualPixelFacts struct {
	Schema         string                         `json:"schema"`
	BindingDigest  string                         `json:"binding_digest"`
	DecoderProfile string                         `json:"decoder_profile"`
	Reference      teamVisualPixelFileObservation `json:"reference"`
	Actual         teamVisualPixelFileObservation `json:"actual"`
	Status         string                         `json:"status"`
	ReasonCode     string                         `json:"reason_code"`
	Comparison     *teamVisualPixelComparison     `json:"comparison"`
}

type teamVisualPixelResult struct {
	Success bool                 `json:"success"`
	Facts   teamVisualPixelFacts `json:"facts"`
}
