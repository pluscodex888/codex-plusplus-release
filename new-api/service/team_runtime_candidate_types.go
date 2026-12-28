package service

// Static delivery collection is a read-only observation, not build or browser proof.
type teamRuntimeCandidateCapability struct {
	Schema            string `json:"schema"`
	Mode              string `json:"mode"`
	ReadOnly          bool   `json:"read_only"`
	MaxSpecBytes      int64  `json:"max_spec_bytes"`
	MaxManifestBytes  int64  `json:"max_manifest_bytes"`
	MaxBindings       int64  `json:"max_bindings"`
	MaxBindingBytes   int64  `json:"max_binding_bytes"`
	MaxResultBytes    int64  `json:"max_result_bytes"`
	MaxResources      int64  `json:"max_resources"`
	MaxFileBytes      int64  `json:"max_file_bytes"`
	MaxTotalFileBytes int64  `json:"max_total_file_bytes"`
}

type teamRuntimeCandidateOrigin struct {
	InputKey         string `json:"input_key"`
	InputRef         string `json:"input_ref"`
	ContextReceiptID string `json:"context_receipt_id"`
	ContextDigest    string `json:"context_digest"`
}

type teamRuntimeCandidateProducer struct {
	Kind          string `json:"kind"`
	OperationID   string `json:"operation_id"`
	ToolName      string `json:"tool_name"`
	GrantID       string `json:"grant_id"`
	RequestDigest string `json:"request_digest"`
	ResultDigest  string `json:"result_digest"`
	ArtifactRef   string `json:"artifact_ref"`
	SHA256        string `json:"sha256"`
	SizeBytes     int64  `json:"size_bytes"`
}

type teamRuntimeCandidateSource struct {
	InputKey           string                       `json:"input_key"`
	InputRef           string                       `json:"input_ref"`
	RunID              string                       `json:"run_id"`
	TaskID             string                       `json:"task_id"`
	TaskKey            string                       `json:"task_key"`
	RoleKey            string                       `json:"role_key"`
	PlanVersion        int64                        `json:"plan_version"`
	WorkerEpoch        int64                        `json:"worker_epoch"`
	InputSnapshotID    string                       `json:"input_snapshot_id"`
	SubmissionID       string                       `json:"submission_id"`
	ResultDigest       string                       `json:"result_digest"`
	SourceBundleDigest string                       `json:"source_bundle_digest"`
	AcceptanceOwner    string                       `json:"acceptance_owner"`
	Access             string                       `json:"access"`
	ManifestProducer   teamRuntimeCandidateProducer `json:"manifest_producer"`
}

type teamRuntimeCandidateBinding struct {
	Schema            string                     `json:"schema"`
	Authority         string                     `json:"authority"`
	OriginKind        string                     `json:"origin_kind"`
	Scope             teamVisualPixelScope       `json:"scope"`
	SpecOrigin        teamRuntimeCandidateOrigin `json:"spec_origin"`
	Spec              teamVisualPixelSpecFile    `json:"spec"`
	ManifestOrigin    teamRuntimeCandidateOrigin `json:"manifest_origin"`
	Manifest          teamVisualPixelSpecFile    `json:"manifest"`
	Source            teamRuntimeCandidateSource `json:"source"`
	ResourceSetDigest string                     `json:"resource_set_digest"`
}

type teamRuntimeCandidateArgs struct {
	BindingDigest string `json:"binding_digest"`
}

type teamRuntimeCandidateResourceObservation struct {
	Index      int64  `json:"index"`
	ResourceID string `json:"resource_id"`
	Path       string `json:"path"`
	SHA256     string `json:"sha256"`
	SizeBytes  int64  `json:"size_bytes"`
}

type teamRuntimeCandidateCollection struct {
	SpecSHA256        string                                    `json:"spec_sha256"`
	ManifestSHA256    string                                    `json:"manifest_sha256"`
	ManifestSizeBytes int64                                     `json:"manifest_size_bytes"`
	ResourceSetDigest string                                    `json:"resource_set_digest"`
	TotalSizeBytes    int64                                     `json:"total_size_bytes"`
	Resources         []teamRuntimeCandidateResourceObservation `json:"resources"`
}

type teamRuntimeCandidateFailure struct {
	Stage         string `json:"stage"`
	ResourceIndex *int64 `json:"resource_index"`
	ReasonCode    string `json:"reason_code"`
}

type teamRuntimeCandidateFacts struct {
	Schema           string                          `json:"schema"`
	OperationID      string                          `json:"operation_id"`
	GrantID          string                          `json:"grant_id"`
	BindingDigest    string                          `json:"binding_digest"`
	OriginKind       string                          `json:"origin_kind"`
	BuildStatus      string                          `json:"build_status"`
	Status           string                          `json:"status"`
	ReasonCode       string                          `json:"reason_code"`
	Collection       *teamRuntimeCandidateCollection `json:"collection"`
	CollectionDigest *string                         `json:"collection_digest"`
	Failure          *teamRuntimeCandidateFailure    `json:"failure"`
}

type teamRuntimeCandidateResult struct {
	Success   bool                      `json:"success"`
	Facts     teamRuntimeCandidateFacts `json:"facts"`
	Artifacts []struct{}                `json:"artifacts"`
}
