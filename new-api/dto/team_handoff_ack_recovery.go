package dto

const TeamHandoffAckRecoverySchema = "team-handoff-ack-recovery/v1"
const TeamHandoffAckValidationSchema = "team-handoff-ack-validation/v1"

type TeamHandoffAckRequest struct {
	CommitID         string `json:"commit_id"`
	ContextReceiptID string `json:"context_receipt_id"`
}

// A current validation result permits no execution or semantic acceptance.
type TeamHandoffAckValidationResponse struct {
	Schema           string `json:"schema"`
	Ready            bool   `json:"ready"`
	RunID            string `json:"run_id"`
	CandidateID      string `json:"candidate_id"`
	CommitID         string `json:"commit_id"`
	ContextReceiptID string `json:"context_receipt_id"`
	BodySHA256       string `json:"body_sha256"`
	RunVersion       int64  `json:"run_version"`
	WorkerEpoch      int64  `json:"worker_epoch"`
	ValidationPolicy string `json:"validation_policy"`
	EvidenceDigest   string `json:"evidence_digest"`
	ClientInstanceID string `json:"client_instance_id"`
	WorkspaceID      string `json:"workspace_id"`
	WorkspaceEpoch   string `json:"workspace_epoch"`
	SessionID        string `json:"session_id"`
}

// This is delivery of an existing local commit, never role execution authority.
type TeamHandoffAckRecoveryResponse struct {
	AckOnly              bool   `json:"ack_only"`
	CoordinationDeferred bool   `json:"coordination_deferred"`
	RunID                string `json:"run_id"`
	CandidateID          string `json:"candidate_id"`
	CommitID             string `json:"commit_id"`
	ContextReceiptID     string `json:"context_receipt_id"`
	SemanticAccepted     bool   `json:"semantic_accepted"`
}
