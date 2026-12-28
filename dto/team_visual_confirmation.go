package dto

const (
	TeamVisualDisplayRequestSchema   = "team-visual-display-request/v1"
	TeamVisualDisplayChallengeSchema = "team-visual-display-challenge/v1"
	TeamVisualDisplayProofSchema     = "team-visual-display-proof/v1"
	TeamVisualDisplayEventSchema     = "team-visual-display-event/v1"
	TeamVisualReviewGalleryDomain    = "team-visual-review-gallery/v1"
)

// These contracts describe a display challenge and a device-signed report.
// Neither a challenge nor a recorded report is user approval or a grant.
// Every JSON field is required; the service validates the exact recursive shape.
type TeamVisualDisplayRequest struct {
	Schema            string   `json:"schema"`
	DisplayRunID      string   `json:"display_run_id"`
	StateIDs          []string `json:"state_ids"`
	SurfaceKind       string   `json:"surface_kind"`
	SurfaceBindingRef string   `json:"surface_binding_ref"`
	IdempotencyKey    string   `json:"idempotency_key"`
}

// Gallery identity is the complete original-image list in candidate order.
// The existing source producer tuple is retained separately by the service.
type TeamVisualGalleryImage struct {
	ImageID     string `json:"image_id"`
	ArtifactRef string `json:"artifact_ref"`
	SHA256      string `json:"sha256"`
	SizeBytes   int64  `json:"size_bytes"`
	MimeType    string `json:"mime_type"`
	WidthPX     int64  `json:"width_px"`
	HeightPX    int64  `json:"height_px"`
}

type TeamVisualDisplayChallengePayload struct {
	Schema                  string                   `json:"schema"`
	ChallengeID             string                   `json:"challenge_id"`
	ScopeID                 string                   `json:"scope_id"`
	CandidateID             string                   `json:"candidate_id"`
	SourceRunID             string                   `json:"source_run_id"`
	DisplayRunID            string                   `json:"display_run_id"`
	ProjectID               string                   `json:"project_id"`
	SessionID               string                   `json:"session_id"`
	ClientInstanceID        string                   `json:"client_instance_id"`
	WorkspaceID             string                   `json:"workspace_id"`
	WorkspaceEpoch          string                   `json:"workspace_epoch"`
	BaselineID              string                   `json:"baseline_id"`
	Revision                int64                    `json:"revision"`
	ManifestRawSHA256       string                   `json:"manifest_raw_sha256"`
	ManifestDigest          string                   `json:"manifest_digest"`
	StateIDs                []string                 `json:"state_ids"`
	RequirementIDs          []string                 `json:"requirement_ids"`
	Images                  []TeamVisualGalleryImage `json:"images"`
	GalleryDigest           string                   `json:"gallery_digest"`
	DeviceBindingDigest     string                   `json:"device_binding_digest"`
	SurfaceKind             string                   `json:"surface_kind"`
	SurfaceBindingRef       string                   `json:"surface_binding_ref"`
	ExpectedDecisionVersion int64                    `json:"expected_decision_version"`
	Nonce                   string                   `json:"nonce"`
	IssuedAtMs              int64                    `json:"issued_at_ms"`
	ExpiresAtMs             int64                    `json:"expires_at_ms"`
}

// ChallengeRaw preserves the exact server-created JSON bytes and nonce.
type TeamVisualDisplayChallengeResponse struct {
	ChallengeID     string `json:"challenge_id"`
	ChallengeRaw    string `json:"challenge_raw"`
	ChallengeDigest string `json:"challenge_digest"`
	ExpiresAtMs     int64  `json:"expires_at_ms"`
	Replayed        bool   `json:"replayed"`
}

type TeamVisualDisplayedImage struct {
	ImageID        string `json:"image_id"`
	SHA256         string `json:"sha256"`
	WidthPX        int64  `json:"width_px"`
	HeightPX       int64  `json:"height_px"`
	DisplayEventID string `json:"display_event_id"`
}

// This signed payload is a controlled client's report, not cryptographic proof
// of a physical human. Only the dedicated display event path may produce it.
type TeamVisualDisplayPayload struct {
	Schema              string                     `json:"schema"`
	ChallengeID         string                     `json:"challenge_id"`
	ChallengeDigest     string                     `json:"challenge_digest"`
	DeviceBindingDigest string                     `json:"device_binding_digest"`
	SurfaceKind         string                     `json:"surface_kind"`
	SurfaceBindingRef   string                     `json:"surface_binding_ref"`
	ManifestDigest      string                     `json:"manifest_digest"`
	GalleryDigest       string                     `json:"gallery_digest"`
	StateIDs            []string                   `json:"state_ids"`
	RequirementIDs      []string                   `json:"requirement_ids"`
	PresentationID      string                     `json:"presentation_id"`
	DisplayGeneration   int64                      `json:"display_generation"`
	Images              []TeamVisualDisplayedImage `json:"images"`
	DisplayedAtMs       int64                      `json:"displayed_at_ms"`
	DisplayReceiptID    string                     `json:"display_receipt_id"`
}

type TeamVisualDisplayProofRequest struct {
	Schema          string                   `json:"schema"`
	DisplayPayload  TeamVisualDisplayPayload `json:"display_payload"`
	DevicePublicKey string                   `json:"device_public_key"`
	DeviceSignature string                   `json:"device_signature"`
}

type TeamVisualDisplayReceiptResponse struct {
	DisplayReceiptID string `json:"display_receipt_id"`
	ChallengeID      string `json:"challenge_id"`
	ReceiptDigest    string `json:"receipt_digest"`
	ManifestDigest   string `json:"manifest_digest"`
	GalleryDigest    string `json:"gallery_digest"`
	Replayed         bool   `json:"replayed"`
}
