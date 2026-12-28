package dto

const (
	TeamCommandRuntimeRegisterSchema   = "team-command-runtime-register/v1"
	TeamCommandRuntimeHostProofDomain  = "team-command-runtime-host-proof/v1"
	TeamCommandRuntimeCandidatesSchema = "team-command-runtime-candidates/v1"
)

// This scope exists before context adoption assigns a project or binding ID.
type TeamCommandRuntimeScope struct {
	TeamID           string `json:"team_id"`
	ClientInstanceID string `json:"client_instance_id"`
	WorkspaceID      string `json:"workspace_id"`
	WorkspaceEpoch   string `json:"workspace_epoch"`
	ProjectKey       string `json:"project_key"`
	SessionID        string `json:"session_id"`
	BranchID         string `json:"branch_id"`
}

// Observation times are deliberately excluded: every consumption requires a
// fresh gateway observation of these same identity and fencing fields.
type TeamCommandRuntimePrincipal struct {
	Profile           string `json:"profile"`
	DeviceID          string `json:"device_id"`
	AuthVersion       string `json:"auth_version"`
	OwnershipRevision string `json:"ownership_revision"`
	CredentialVersion string `json:"credential_version"`
	PublicKeySHA256   string `json:"public_key_sha256"`
	TerminalGatewayID string `json:"terminal_gateway_id"`
	TunnelGeneration  string `json:"tunnel_generation"`
	DesktopBindID     string `json:"desktop_bind_id"`
	ConnectionEpoch   string `json:"connection_epoch"`
}

type TeamCommandRuntimeRegistrationRequest struct {
	Schema           string                  `json:"schema"`
	IdempotencyKey   string                  `json:"idempotency_key"`
	Scope            TeamCommandRuntimeScope `json:"scope"`
	Runtime          TeamCommandTestRuntime  `json:"runtime"`
	DeviceID         string                  `json:"device_id"`
	ObservedAtMS     int64                   `json:"observed_at_ms"`
	ProofExpiresAtMS int64                   `json:"proof_expires_at_ms"`
	DevicePublicKey  string                  `json:"device_public_key"`
	DeviceSignature  string                  `json:"device_signature"`
}

type TeamCommandRuntimeCandidate struct {
	Runtime       TeamCommandTestRuntime `json:"runtime"`
	RunnerProfile string                 `json:"runner_profile"`
	ValidUntilMS  int64                  `json:"valid_until_ms"`
}

type TeamCommandRuntimeRegistration struct {
	Schema              string                  `json:"schema"`
	RegistrationID      string                  `json:"registration_id"`
	Scope               TeamCommandRuntimeScope `json:"scope"`
	Runtime             TeamCommandTestRuntime  `json:"runtime"`
	RunnerProfile       string                  `json:"runner_profile"`
	CreatedAtMS         int64                   `json:"created_at_ms"`
	ValidUntilMS        int64                   `json:"valid_until_ms"`
	CandidateFileSHA256 string                  `json:"candidate_file_sha256"`
}
