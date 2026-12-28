package dto

const TeamVisualRevokeContextSchema = "team-visual-revoke-context/v1"

type TeamVisualRevokeContextRequest struct {
	Schema string `json:"schema"`
}

// This read-only snapshot is not a user decision, challenge, or execution grant.
// SessionID belongs to the immutable target; DeviceBindingDigest belongs to the
// currently authenticated desktop connection, not the original approving one.
type TeamVisualRevokeContextResponse struct {
	Schema              string                      `json:"schema"`
	ProjectID           string                      `json:"project_id"`
	SessionID           string                      `json:"session_id"`
	DeviceBindingDigest string                      `json:"device_binding_digest"`
	IssuedAtMs          int64                       `json:"issued_at_ms"`
	ExpiresAtMs         int64                       `json:"expires_at_ms"`
	Decision            *TeamVisualDecisionResponse `json:"decision"`
}
