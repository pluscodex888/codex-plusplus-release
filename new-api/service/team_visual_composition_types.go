package service

import "encoding/json"

// Exact frozen composition DTOs; no model-supplied authority or inferred optional fields.
type teamVisualCompositionCanvas struct {
	Width          int64   `json:"width"`
	Height         int64   `json:"height"`
	BackgroundRGBA []int64 `json:"background_rgba"`
}

type teamVisualCompositionLayer struct {
	LayerID       string                    `json:"layer_id"`
	SourceTaskKey string                    `json:"source_task_key"`
	Path          string                    `json:"path"`
	X             int64                     `json:"x"`
	Y             int64                     `json:"y"`
	Opacity       int64                     `json:"opacity"`
	Clip          teamVisualCompositionRect `json:"clip"`
}

type teamVisualCompositionRecipe struct {
	Schema     string                               `json:"schema"`
	Reference  teamVisualCompositionRecipeReference `json:"reference"`
	Canvas     teamVisualCompositionCanvas          `json:"canvas"`
	OutputPath string                               `json:"output_path"`
	Layers     []teamVisualCompositionLayer         `json:"layers"`
}

type teamVisualCompositionRegistrationCapability struct {
	Schema       string `json:"schema"`
	Kind         string `json:"kind"`
	SpecSchema   string `json:"spec_schema"`
	MaxSpecBytes int64  `json:"max_spec_bytes"`
}

type teamVisualCompositionCapability struct {
	Schema                       string `json:"schema"`
	Mode                         string `json:"mode"`
	ReadOnly                     bool   `json:"read_only"`
	DecoderProfile               string `json:"decoder_profile"`
	CompositionProfile           string `json:"composition_profile"`
	RequiresVisualOperationBegin bool   `json:"requires_visual_operation_begin"`
	MaxSpecBytes                 int64  `json:"max_spec_bytes"`
	MaxBindingBytes              int64  `json:"max_binding_bytes"`
	MaxResultBytes               int64  `json:"max_result_bytes"`
	MaxBindings                  int64  `json:"max_bindings"`
	MaxLayers                    int64  `json:"max_layers"`
	MaxSide                      int64  `json:"max_side"`
	MaxPixels                    int64  `json:"max_pixels"`
	MaxFileBytes                 int64  `json:"max_file_bytes"`
	MaxTotalFileBytes            int64  `json:"max_total_file_bytes"`
	MaxTotalSourcePixels         int64  `json:"max_total_source_pixels"`
	MaxOutputBytes               int64  `json:"max_output_bytes"`
}

type teamVisualCompositionRecipeOrigin struct {
	InputKey         string `json:"input_key"`
	InputRef         string `json:"input_ref"`
	ContextReceiptID string `json:"context_receipt_id"`
	ContextDigest    string `json:"context_digest"`
}

type teamVisualCompositionRecipeFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Body   string `json:"body"`
}

type teamVisualCompositionSourceOrigin struct {
	RunID              string          `json:"run_id"`
	TaskID             string          `json:"task_id"`
	TaskKey            string          `json:"task_key"`
	RoleKey            string          `json:"role_key"`
	PlanVersion        int64           `json:"plan_version"`
	WorkerEpoch        int64           `json:"worker_epoch"`
	InputSnapshotID    string          `json:"input_snapshot_id"`
	SubmissionID       string          `json:"submission_id"`
	ResultDigest       string          `json:"result_digest"`
	SourceBundleDigest string          `json:"source_bundle_digest"`
	AcceptanceOwner    string          `json:"acceptance_owner"`
	Access             string          `json:"access"`
	ArtifactRef        string          `json:"artifact_ref"`
	Producer           json.RawMessage `json:"producer"`
}

type teamVisualCompositionSource struct {
	Path      string                            `json:"path"`
	SHA256    string                            `json:"sha256"`
	SizeBytes int64                             `json:"size_bytes"`
	MimeType  string                            `json:"mime_type"`
	Width     int64                             `json:"width"`
	Height    int64                             `json:"height"`
	Origin    teamVisualCompositionSourceOrigin `json:"origin"`
}

type teamVisualCompositionBoundLayer struct {
	Index   int64                       `json:"index"`
	LayerID string                      `json:"layer_id"`
	Source  teamVisualCompositionSource `json:"source"`
	X       int64                       `json:"x"`
	Y       int64                       `json:"y"`
	Opacity int64                       `json:"opacity"`
	Clip    teamVisualCompositionRect   `json:"clip"`
}

type teamVisualCompositionBinding struct {
	Schema             string                            `json:"schema"`
	Authority          string                            `json:"authority"`
	Mode               string                            `json:"mode"`
	Scope              teamVisualPixelScope              `json:"scope"`
	RecipeOrigin       teamVisualCompositionRecipeOrigin `json:"recipe_origin"`
	Recipe             teamVisualCompositionRecipeFile   `json:"recipe"`
	Reference          teamVisualPixelReference          `json:"reference"`
	Canvas             teamVisualCompositionCanvas       `json:"canvas"`
	OutputPath         string                            `json:"output_path"`
	Layers             []teamVisualCompositionBoundLayer `json:"layers"`
	DecoderProfile     string                            `json:"decoder_profile"`
	CompositionProfile string                            `json:"composition_profile"`
}

type teamVisualCompositionArgs struct {
	BindingDigest string `json:"binding_digest"`
}

type teamVisualCompositionExecution struct {
	OperationID         string `json:"operation_id"`
	GrantID             string `json:"grant_id"`
	VisualBindingDigest string `json:"visual_binding_digest"`
	StartID             string `json:"start_id"`
}

type teamVisualCompositionFileObservation struct {
	Index          int64                                         `json:"index"`
	LayerID        string                                        `json:"layer_id"`
	Path           string                                        `json:"path"`
	ExpectedSHA256 string                                        `json:"expected_sha256"`
	Status         string                                        `json:"status"`
	ReasonCode     string                                        `json:"reason_code"`
	Observed       *teamVisualCompositionFileObservationObserved `json:"observed"`
}

type teamVisualCompositionLayerFact struct {
	Index         int64                     `json:"index"`
	SourceSHA256  string                    `json:"source_sha256"`
	SourceSize    int64                     `json:"source_size"`
	SourceWidth   int64                     `json:"source_width"`
	SourceHeight  int64                     `json:"source_height"`
	X             int64                     `json:"x"`
	Y             int64                     `json:"y"`
	Opacity       int64                     `json:"opacity"`
	Clip          teamVisualCompositionRect `json:"clip"`
	Coverage      teamVisualCompositionRect `json:"coverage"`
	SampledPixels int64                     `json:"sampled_pixels"`
}

type teamVisualCompositionComposition struct {
	Schema     string                           `json:"schema"`
	Profile    string                           `json:"profile"`
	PNGSHA256  string                           `json:"png_sha256"`
	PNGSize    int64                            `json:"png_size"`
	RGBASHA256 string                           `json:"rgba_sha256"`
	Width      int64                            `json:"width"`
	Height     int64                            `json:"height"`
	Layers     []teamVisualCompositionLayerFact `json:"layers"`
}

type teamVisualCompositionArtifact struct {
	Path   string `json:"path"`
	Digest string `json:"digest"`
	State  string `json:"state"`
}

type teamVisualCompositionFacts struct {
	Schema        string                                 `json:"schema"`
	ToolName      string                                 `json:"tool_name"`
	BindingDigest string                                 `json:"binding_digest"`
	RecipeSHA256  string                                 `json:"recipe_sha256"`
	Scope         teamVisualPixelScope                   `json:"scope"`
	Status        string                                 `json:"status"`
	ReasonCode    string                                 `json:"reason_code"`
	Execution     teamVisualCompositionExecution         `json:"execution"`
	Files         []teamVisualCompositionFileObservation `json:"files"`
	Composition   *teamVisualCompositionComposition      `json:"composition"`
}

type teamVisualCompositionResult struct {
	Success   bool                            `json:"success"`
	Facts     teamVisualCompositionFacts      `json:"facts"`
	Artifacts []teamVisualCompositionArtifact `json:"artifacts"`
}

type teamVisualCompositionRect struct {
	X      int64 `json:"x"`
	Y      int64 `json:"y"`
	Width  int64 `json:"width"`
	Height int64 `json:"height"`
}

type teamVisualCompositionImageOperationProducer struct {
	Kind          string `json:"kind"`
	OperationID   string `json:"operation_id"`
	ToolName      string `json:"tool_name"`
	GrantID       string `json:"grant_id"`
	RequestDigest string `json:"request_digest"`
	ResultDigest  string `json:"result_digest"`
}

type teamVisualCompositionImageManifestProducer struct {
	Kind            string `json:"kind"`
	ImageArtifactID string `json:"image_artifact_id"`
	GrantID         string `json:"grant_id"`
	ModelStepID     string `json:"model_step_id"`
	ResponseDigest  string `json:"response_digest"`
	LocalCommitID   string `json:"local_commit_id"`
}

type teamVisualCompositionRecipeReference struct {
	SourceRunID string `json:"source_run_id"`
	CandidateID string `json:"candidate_id"`
	StateID     string `json:"state_id"`
}

type teamVisualCompositionFileObservationObserved struct {
	SHA256    string `json:"sha256"`
	SizeBytes int64  `json:"size_bytes"`
}
