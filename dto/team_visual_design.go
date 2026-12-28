package dto

// These are proposed design inputs, not execution grants or acceptance facts.
// A syntactically valid decision still requires authenticated user-event and
// actual display/artifact provenance before any future storage or admission.
const (
	TeamVisualDesignManifestSchema       = "team-visual-design-manifest/v1"
	TeamVisualDesignDecisionSchema       = "team-visual-design-decision/v1"
	TeamVisualDesignCandidateDraftSchema = "team-visual-design-candidate-draft/v1"
)

type TeamVisualDesignScope struct {
	UserID               int    `json:"user_id"`
	AnswerUserID         string `json:"answer_user_id"`
	TeamID               string `json:"team_id"`
	TemplateKey          string `json:"template_key"`
	ConfigSnapshotDigest string `json:"config_snapshot_digest"`
	ProjectID            string `json:"project_id"`
	RunID                string `json:"run_id"`
	SessionID            string `json:"session_id"`
	ClientInstanceID     string `json:"client_instance_id"`
	WorkspaceID          string `json:"workspace_id"`
	WorkspaceEpoch       string `json:"workspace_epoch"`
}

type TeamVisualDesignDocumentRef struct {
	Ref    string `json:"ref"`
	SHA256 string `json:"sha256"`
}

type TeamVisualDesignImage struct {
	ImageID     string `json:"image_id"`
	ArtifactRef string `json:"artifact_ref"`
	SHA256      string `json:"sha256"`
	WidthPX     int64  `json:"width_px"`
	HeightPX    int64  `json:"height_px"`
}

// The environment document freezes the remaining rendering inputs (font files,
// renderer, time/data/randomness, theme and loading/animation state). Its body
// and the actual environment must be authenticated separately; a SHA is no proof.
type TeamVisualDesignEnvironment struct {
	Document       TeamVisualDesignDocumentRef `json:"document"`
	OSBuild        string                      `json:"os_build"`
	BrowserBuild   string                      `json:"browser_build"`
	FontSetSHA256  string                      `json:"font_set_sha256"`
	ViewportWidth  int64                       `json:"viewport_width"`
	ViewportHeight int64                       `json:"viewport_height"`
	DPR            float64                     `json:"dpr"`
	Zoom           float64                     `json:"zoom"`
	ColorProfile   string                      `json:"color_profile"`
	Locale         string                      `json:"locale"`
	Theme          string                      `json:"theme"`
}

type TeamVisualDesignState struct {
	StateID            string                      `json:"state_id"`
	PageID             string                      `json:"page_id"`
	RequirementIDs     []string                    `json:"requirement_ids"`
	ReferenceImageID   string                      `json:"reference_image_id"`
	Environment        TeamVisualDesignEnvironment `json:"environment"`
	DataFixture        TeamVisualDesignDocumentRef `json:"data_fixture"`
	DataLayoutContract TeamVisualDesignDocumentRef `json:"data_layout_contract"`
	LayerSpecification TeamVisualDesignDocumentRef `json:"layer_specification"`
}

type TeamVisualDesignManifest struct {
	Schema           string                  `json:"schema"`
	Scope            TeamVisualDesignScope   `json:"scope"`
	BaselineID       string                  `json:"baseline_id"`
	Revision         int64                   `json:"revision"`
	InputSnapshotID  string                  `json:"input_snapshot_id"`
	GoalAnchorDigest string                  `json:"goal_anchor_digest"`
	RequirementIDs   []string                `json:"requirement_ids"`
	Images           []TeamVisualDesignImage `json:"images"`
	States           []TeamVisualDesignState `json:"states"`
}

// The model can describe a design but cannot manufacture the future context
// receipt or authenticated owner/run scope. Hosts freeze those separately only
// after the existing context write, readback and handoff acknowledgement.
type TeamVisualDesignCandidateDraft struct {
	Schema         string                  `json:"schema"`
	BaselineID     string                  `json:"baseline_id"`
	Revision       int64                   `json:"revision"`
	RequirementIDs []string                `json:"requirement_ids"`
	Images         []TeamVisualDesignImage `json:"images"`
	States         []TeamVisualDesignState `json:"states"`
}

// All fields are claims until matched to the original authenticated native user
// event and a real display receipt. Model text and a client Boolean are not proof.
type TeamVisualDesignUserEvent struct {
	EventID                 string `json:"event_id"`
	ClientTurnID            string `json:"client_turn_id"`
	InputText               string `json:"input_text"`
	InputSHA256             string `json:"input_sha256"`
	DisplayReceiptID        string `json:"display_receipt_id"`
	DisplayedManifestDigest string `json:"displayed_manifest_digest"`
}

type TeamVisualDesignDecision struct {
	Schema                  string                    `json:"schema"`
	Scope                   TeamVisualDesignScope     `json:"scope"`
	CandidateID             string                    `json:"candidate_id"`
	BaselineID              string                    `json:"baseline_id"`
	Revision                int64                     `json:"revision"`
	ManifestDigest          string                    `json:"manifest_digest"`
	Decision                string                    `json:"decision"`
	StateIDs                []string                  `json:"state_ids"`
	RequirementIDs          []string                  `json:"requirement_ids"`
	SourceEvent             TeamVisualDesignUserEvent `json:"source_event"`
	ExpectedDecisionVersion int64                     `json:"expected_decision_version"`
	IdempotencyKey          string                    `json:"idempotency_key"`
}
