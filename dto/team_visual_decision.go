package dto

const (
	TeamVisualDecisionSubmitSchema = "team-visual-decision-submit/v1"
	TeamVisualRejectSchema         = "team-visual-reject/v1"
	TeamVisualUserEventSchema      = "team-visual-user-event/v1"
	TeamVisualRevokeSchema         = "team-visual-revoke/v1"
	TeamVisualRevokeEventSchema    = "team-visual-revoke-event/v1"
)

// All fields are required, including the unused null reject_payload or empty
// decision_raw. A signature attests to a controlled UI report, not a human.
type TeamVisualDecisionSubmitRequest struct {
	Schema             string                     `json:"schema"`
	ChallengeID        string                     `json:"challenge_id"`
	Decision           string                     `json:"decision"`
	DecisionRaw        string                     `json:"decision_raw"`
	RejectPayload      *TeamVisualRejectPayload   `json:"reject_payload"`
	NativeEventPayload TeamVisualUserEventPayload `json:"native_event_payload"`
	DevicePublicKey    string                     `json:"device_public_key"`
	DeviceSignature    string                     `json:"device_signature"`
}

type TeamVisualRejectPayload struct {
	Schema                  string                  `json:"schema"`
	CandidateID             string                  `json:"candidate_id"`
	ManifestDigest          string                  `json:"manifest_digest"`
	StateIDs                []string                `json:"state_ids"`
	RequirementIDs          []string                `json:"requirement_ids"`
	ExpectedDecisionVersion int64                   `json:"expected_decision_version"`
	IdempotencyKey          string                  `json:"idempotency_key"`
	Event                   TeamVisualDecisionInput `json:"event"`
}

type TeamVisualDecisionInput struct {
	EventID      string `json:"event_id"`
	ClientTurnID string `json:"client_turn_id"`
	InputText    string `json:"input_text"`
	InputSHA256  string `json:"input_sha256"`
}

// DecisionDigest is JCS SHA of the complete old decision or strict reject
// payload. Current display identity remains separate from historical scope.
type TeamVisualUserEventPayload struct {
	Schema              string `json:"schema"`
	ChallengeID         string `json:"challenge_id"`
	ChallengeDigest     string `json:"challenge_digest"`
	Decision            string `json:"decision"`
	DecisionDigest      string `json:"decision_digest"`
	DisplayReceiptID    string `json:"display_receipt_id"`
	ReceiptDigest       string `json:"receipt_digest"`
	DisplayRunID        string `json:"display_run_id"`
	ProjectID           string `json:"project_id"`
	SessionID           string `json:"session_id"`
	ClientInstanceID    string `json:"client_instance_id"`
	WorkspaceID         string `json:"workspace_id"`
	WorkspaceEpoch      string `json:"workspace_epoch"`
	DeviceBindingDigest string `json:"device_binding_digest"`
	SurfaceKind         string `json:"surface_kind"`
	SurfaceBindingRef   string `json:"surface_binding_ref"`
	OccurredAtMs        int64  `json:"occurred_at_ms"`
}

type TeamVisualRevokeRequest struct {
	Schema          string                  `json:"schema"`
	Payload         TeamVisualRevokePayload `json:"payload"`
	DevicePublicKey string                  `json:"device_public_key"`
	DeviceSignature string                  `json:"device_signature"`
}

type TeamVisualRevokePayload struct {
	Schema                  string                  `json:"schema"`
	ProjectID               string                  `json:"project_id"`
	DecisionID              string                  `json:"decision_id"`
	SessionID               string                  `json:"session_id"`
	StateIDs                []string                `json:"state_ids"`
	ExpectedDecisionVersion int64                   `json:"expected_decision_version"`
	IdempotencyKey          string                  `json:"idempotency_key"`
	Event                   TeamVisualDecisionInput `json:"event"`
	DeviceBindingDigest     string                  `json:"device_binding_digest"`
	SurfaceKind             string                  `json:"surface_kind"`
	SurfaceBindingRef       string                  `json:"surface_binding_ref"`
	OccurredAtMs            int64                   `json:"occurred_at_ms"`
}

type TeamVisualEffectiveState struct {
	StateID           string   `json:"state_id"`
	PageID            string   `json:"page_id"`
	CandidateID       string   `json:"candidate_id"`
	DecisionID        string   `json:"decision_id"`
	DecisionVersion   int64    `json:"decision_version"`
	ManifestDigest    string   `json:"manifest_digest"`
	StateInputsDigest string   `json:"state_inputs_digest"`
	RequirementIDs    []string `json:"requirement_ids"`
	State             string   `json:"state"`
}

// Historical record and current projection are explicitly separate. Neither
// is an execution grant. States are only those selected by this record.
type TeamVisualDecisionResponse struct {
	DecisionID          string                     `json:"decision_id"`
	ScopeID             string                     `json:"scope_id"`
	CandidateID         string                     `json:"candidate_id"`
	RecordedVersion     int64                      `json:"recorded_version"`
	Decision            string                     `json:"decision"`
	StateIDs            []string                   `json:"state_ids"`
	RequirementIDs      []string                   `json:"requirement_ids"`
	RequestRawSHA256    string                     `json:"request_raw_sha256"`
	CreatedAtMs         int64                      `json:"created_at_ms"`
	Replayed            bool                       `json:"replayed"`
	CurrentScopeVersion int64                      `json:"current_scope_version"`
	EffectiveStates     []TeamVisualEffectiveState `json:"effective_states"`
}
