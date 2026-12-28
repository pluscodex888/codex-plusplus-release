package dto

import "encoding/json"

const TeamRoleCompletedResponseRecoverySchema = "team-role-completed-response-continuation/v1"
const TeamRoleCompletedResponseBindingSchema = "team-role-completed-response/v1"
const TeamRoleDeliveredRejectionRecoverySchema = "team-role-delivered-rejection-continuation/v1"
const TeamRoleDeliveredRejectionBindingSchema = "team-role-delivered-rejection/v1"
const TeamRoleOrdinaryCompletedResponseRecoverySchema = "team-role-ordinary-completed-response-continuation/v1"

// A preserved local denial after the completed response reached its native
// consumer. This is evidence for a new model turn, never redelivery authority.
type TeamRoleDeliveredRejectionBinding struct {
	Schema                   string `json:"schema"`
	PredecessorEventSequence int64  `json:"predecessor_event_sequence"`
	DeliveryTurnID           string `json:"delivery_turn_id"`
	DeliveryProposalDigest   string `json:"delivery_proposal_digest"`
	DeliveryInputDigest      string `json:"delivery_input_digest"`
	ToolCallID               string `json:"tool_call_id"`
	ToolName                 string `json:"tool_name"`
	ArgumentsSHA256          string `json:"arguments_sha256"`
	RejectionOutputSHA256    string `json:"rejection_output_sha256"`
	EvidenceDigest           string `json:"evidence_digest"`
}

// Server canonical digests and client transport/delivery byte digests are
// intentionally separate. This binding never contains a response body.
type TeamRoleCompletedResponseBinding struct {
	Schema            string `json:"schema"`
	SourceGrantID     string `json:"source_grant_id"`
	StepID            string `json:"step_id"`
	RequestKey        string `json:"request_key"`
	RequestDigest     string `json:"request_digest"`
	ResponseDigest    string `json:"response_digest"`
	TransportSHA256   string `json:"transport_sha256"`
	DeliverySSESHA256 string `json:"delivery_sse_sha256"`
	EvidenceDigest    string `json:"evidence_digest"`
}

type TeamRoleCompletedResponseRequest struct {
	ReconciliationReceipt    json.RawMessage                    `json:"reconciliation_receipt,omitempty"`
	Schema                   string                             `json:"schema"`
	Phase                    string                             `json:"phase"`
	RecoveryKey              string                             `json:"recovery_key"`
	CompletedResponse        TeamRoleCompletedResponseBinding   `json:"completed_response"`
	ClientAttemptID          string                             `json:"client_attempt_id"`
	NativeThreadID           string                             `json:"native_thread_id"`
	RunVersion               int64                              `json:"run_version"`
	WorkerEpoch              int64                              `json:"worker_epoch"`
	TaskRevision             int64                              `json:"task_revision"`
	ResumeGrantID            string                             `json:"resume_grant_id"`
	ResumeGrantToken         string                             `json:"resume_grant_token"`
	ActivationNonce          string                             `json:"activation_nonce,omitempty"`
	DeliveryTurnID           string                             `json:"delivery_turn_id,omitempty"`
	DeliveryProposalDigest   string                             `json:"delivery_proposal_digest,omitempty"`
	DeliveryInputDigest      string                             `json:"delivery_input_digest,omitempty"`
	DeliveredRejection       *TeamRoleDeliveredRejectionBinding `json:"delivered_rejection,omitempty"`
	ResumeTurnID             string                             `json:"resume_turn_id,omitempty"`
	ResumeProposalDigest     string                             `json:"resume_proposal_digest,omitempty"`
	ResumeInputDigest        string                             `json:"resume_input_digest,omitempty"`
	ResumeRequestKey         string                             `json:"resume_request_key,omitempty"`
	NewClientCanonicalDigest string                             `json:"new_client_canonical_digest,omitempty"`
}
