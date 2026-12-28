package dto

// Sources is a read-only journal projection. It proves neither native display,
// user approval nor visual acceptance. Expected dimensions come from the
// immutable candidate; a host must decode the same full bytes it will display.
type TeamVisualDesignSources struct {
	Schema            string                   `json:"schema"`
	CandidateID       string                   `json:"candidate_id"`
	ManifestRawSHA256 string                   `json:"manifest_raw_sha256"`
	ManifestDigest    string                   `json:"manifest_digest"`
	InputSnapshotID   string                   `json:"input_snapshot_id"`
	GoalAnchorDigest  string                   `json:"goal_anchor_digest"`
	Scope             TeamVisualDesignScope    `json:"scope"`
	Images            []TeamVisualDesignSource `json:"images"`
}

type TeamVisualDesignSource struct {
	ImageID          string                         `json:"image_id"`
	ArtifactRef      string                         `json:"artifact_ref"`
	Path             string                         `json:"path"`
	SHA256           string                         `json:"sha256"`
	SizeBytes        int64                          `json:"size_bytes"`
	MimeType         string                         `json:"mime_type"`
	ExpectedWidthPX  int64                          `json:"expected_width_px"`
	ExpectedHeightPX int64                          `json:"expected_height_px"`
	Producer         TeamVisualDesignSourceProducer `json:"producer"`
}

// Kind is images, crop or local_inspection. Operation identity fields occur
// only for the latter two; Images fields only for images. No bearer material,
// upstream URL, binary body or model-authored approval is exposed.
type TeamVisualDesignSourceProducer struct {
	Kind             string `json:"kind"`
	RunID            string `json:"run_id"`
	TaskID           string `json:"task_id"`
	GrantID          string `json:"grant_id"`
	ClientInstanceID string `json:"client_instance_id"`
	PlanVersion      int64  `json:"plan_version"`
	WorkerEpoch      int64  `json:"worker_epoch"`
	InputSnapshotID  string `json:"input_snapshot_id"`
	BundleDigest     string `json:"bundle_digest"`
	OperationID      string `json:"operation_id,omitempty"`
	RequestDigest    string `json:"request_digest,omitempty"`
	ResultDigest     string `json:"result_digest,omitempty"`
	ModelStepID      string `json:"model_step_id,omitempty"`
	ResponseDigest   string `json:"response_digest,omitempty"`
	SourceKind       string `json:"source_kind,omitempty"`
	SourceDigest     string `json:"source_digest,omitempty"`
	LocalCommitID    string `json:"local_commit_id,omitempty"`
}
