package dto

import "encoding/json"

const TeamRoleTransportRecoverySchema = "team-role-not-forwarded-continuation/v1"
const TeamRolePreReservationRecoverySchema = "team-role-pre-reservation-continuation/v1"
const TeamRoleVerifiedFailureRecoverySchema = "team-role-verified-failure-continuation/v1"

// Accepted only by a trusted recovery adapter with a current, bounded permit.
type TeamRoleTransportRecoveryRequest struct {
	Schema                   string `json:"schema"`
	Phase                    string `json:"phase"`
	RecoveryKey              string `json:"recovery_key"`
	OriginalStepID           string `json:"original_step_id"`
	ReceiptSequence          int64  `json:"receipt_sequence"`
	EvidenceDigest           string `json:"evidence_digest"`
	OriginalGrantID          string `json:"original_grant_id"`
	OriginalRequestKey       string `json:"original_request_key"`
	ClientAttemptID          string `json:"client_attempt_id"`
	NativeThreadID           string `json:"native_thread_id"`
	RunVersion               int64  `json:"run_version"`
	WorkerEpoch              int64  `json:"worker_epoch"`
	TaskRevision             int64  `json:"task_revision"`
	NewRequestKey            string `json:"new_request_key"`
	ActivationNonce          string `json:"activation_nonce,omitempty"`
	NewClientCanonicalDigest string `json:"new_client_canonical_digest,omitempty"`
	ResumeGrantID            string `json:"resume_grant_id,omitempty"`
	ResumeGrantToken         string `json:"resume_grant_token,omitempty"`
}

type TeamRoleTransportRecoveryAuthority struct {
	UnreservedPredecessor    bool                               `json:"unreserved_predecessor,omitempty"`
	ReconciliationReceipt    json.RawMessage                    `json:"reconciliation_receipt,omitempty"`
	Schema                   string                             `json:"schema"`
	ID                       string                             `json:"id"`
	RecoveryKey              string                             `json:"recovery_key"`
	ClaimID                  string                             `json:"claim_id"`
	State                    string                             `json:"state"`
	OriginalStepID           string                             `json:"original_step_id"`
	OriginalGrantID          string                             `json:"original_grant_id"`
	OriginalRequestKey       string                             `json:"original_request_key"`
	ReceiptSequence          int64                              `json:"receipt_sequence"`
	EvidenceDigest           string                             `json:"evidence_digest"`
	ClientAttemptID          string                             `json:"client_attempt_id"`
	NativeThreadID           string                             `json:"native_thread_id"`
	RunVersion               int64                              `json:"run_version"`
	WorkerEpoch              int64                              `json:"worker_epoch"`
	TaskRevision             int64                              `json:"task_revision"`
	NewRequestKey            string                             `json:"new_request_key"`
	NewClientCanonicalDigest string                             `json:"new_client_canonical_digest,omitempty"`
	ActivationNonce          string                             `json:"activation_nonce"`
	Deadline                 int64                              `json:"deadline"`
	PredecessorGrantID       string                             `json:"predecessor_grant_id,omitempty"`
	PredecessorDeadline      int64                              `json:"predecessor_deadline,omitempty"`
	PredecessorEventSequence int64                              `json:"predecessor_event_sequence,omitempty"`
	CompletedResponse        *TeamRoleCompletedResponseBinding  `json:"completed_response,omitempty"`
	DeliveryTurnID           string                             `json:"delivery_turn_id,omitempty"`
	DeliveryProposalDigest   string                             `json:"delivery_proposal_digest,omitempty"`
	DeliveryInputDigest      string                             `json:"delivery_input_digest,omitempty"`
	DeliveredRejection       *TeamRoleDeliveredRejectionBinding `json:"delivered_rejection,omitempty"`
	ResumeTurnID             string                             `json:"resume_turn_id,omitempty"`
	ResumeProposalDigest     string                             `json:"resume_proposal_digest,omitempty"`
	ResumeInputDigest        string                             `json:"resume_input_digest,omitempty"`
	ResumeRequestKey         string                             `json:"resume_request_key,omitempty"`
}
