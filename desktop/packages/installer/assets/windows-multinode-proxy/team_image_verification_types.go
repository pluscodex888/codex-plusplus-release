package main

type ImageVerificationInput struct {
	SpecPath     string `json:"spec_path"`
	SpecSHA256   string `json:"spec_sha256"`
	SubmissionID string `json:"submission_id"`
}
type imageVerificationBinding struct {
	Schema          string                   `json:"schema"`
	Authority       string                   `json:"authority"`
	Mode            string                   `json:"mode"`
	RunID           string                   `json:"run_id"`
	TaskID          string                   `json:"task_id"`
	PlanVersion     imageVerificationInteger `json:"plan_version"`
	WorkspaceEpoch  string                   `json:"workspace_epoch"`
	InputSnapshotID string                   `json:"input_snapshot_id"`
	SpecOrigin      struct {
		InputKey         string `json:"input_key"`
		InputRef         string `json:"input_ref"`
		ContextReceiptID string `json:"context_receipt_id"`
	} `json:"spec_origin"`
	Spec struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
		Body   string `json:"body"`
	} `json:"spec"`
	Target struct {
		TaskID             string `json:"task_id"`
		SubmissionID       string `json:"submission_id"`
		ResultDigest       string `json:"result_digest"`
		SourceBundleDigest string `json:"source_bundle_digest"`
	} `json:"target"`
	CoverageIDs []string `json:"coverage_ids"`
	Artifacts   []struct {
		AssetID     string `json:"asset_id"`
		Path        string `json:"path"`
		SHA256      string `json:"sha256"`
		EvidenceRef string `json:"evidence_ref"`
	} `json:"artifacts"`
}
type imageVerificationSelected struct {
	binding imageVerificationBinding
	spec    imageVerificationSpec
	digest  string
}
