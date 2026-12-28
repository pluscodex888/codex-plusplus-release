package dto

import "encoding/json"

const TeamReportCorrectionSuccessorSchema = "team-report-correction-successor/v1"
const TeamReviewCorrectionSuccessorSchema = "team-review-correction-successor/v1"

type TeamReportCorrectionSuccessorRequest struct {
	CorrectionKind           string          `json:"correction_kind,omitempty"`
	Schema                   string          `json:"schema"`
	Phase                    string          `json:"phase"`
	CorrectionID             string          `json:"correction_id"`
	OriginalStepID           string          `json:"original_step_id"`
	OriginalGrantID          string          `json:"original_grant_id"`
	OriginalGrantToken       string          `json:"original_grant_token"`
	OriginalRequestKey       string          `json:"original_request_key"`
	ReportDigest             string          `json:"report_digest"`
	ReceiptSequence          int64           `json:"receipt_sequence"`
	EvidenceDigest           string          `json:"evidence_digest"`
	ClientAttemptID          string          `json:"client_attempt_id"`
	NativeThreadID           string          `json:"native_thread_id"`
	RunVersion               int64           `json:"run_version"`
	WorkerEpoch              int64           `json:"worker_epoch"`
	TaskRevision             int64           `json:"task_revision"`
	NewRequestKey            string          `json:"new_request_key"`
	ActivationNonce          string          `json:"activation_nonce,omitempty"`
	NewClientCanonicalDigest string          `json:"new_client_canonical_digest,omitempty"`
	NewClientRequest         json.RawMessage `json:"new_client_request,omitempty"`
	ResumeGrantID            string          `json:"resume_grant_id,omitempty"`
	ResumeGrantToken         string          `json:"resume_grant_token,omitempty"`
	FailedStepID             string          `json:"failed_step_id,omitempty"`
	PreviousRequestKey       string          `json:"previous_request_key,omitempty"`
}

type TeamReportCorrectionSuccessorAuthority struct {
	CorrectionKind           string                                 `json:"correction_kind,omitempty"`
	Schema                   string                                 `json:"schema"`
	ID                       string                                 `json:"id"`
	CorrectionID             string                                 `json:"correction_id"`
	State                    string                                 `json:"state"`
	OriginalStepID           string                                 `json:"original_step_id"`
	OriginalGrantID          string                                 `json:"original_grant_id"`
	OriginalRequestKey       string                                 `json:"original_request_key"`
	ReportDigest             string                                 `json:"report_digest"`
	ReceiptSequence          int64                                  `json:"receipt_sequence"`
	EvidenceDigest           string                                 `json:"evidence_digest"`
	ReconciliationReceipt    json.RawMessage                        `json:"reconciliation_receipt"`
	ClientAttemptID          string                                 `json:"client_attempt_id"`
	NativeThreadID           string                                 `json:"native_thread_id"`
	NewRequestKey            string                                 `json:"new_request_key"`
	NewClientCanonicalDigest string                                 `json:"new_client_canonical_digest,omitempty"`
	ActivationNonce          string                                 `json:"activation_nonce"`
	Deadline                 int64                                  `json:"deadline"`
	LeaseCreatedAt           int64                                  `json:"lease_created_at"`
	RunStartedModelSteps     int                                    `json:"run_started_model_steps"`
	TaskStartedModelSteps    int                                    `json:"task_started_model_steps"`
	FirstModelStepID         string                                 `json:"first_model_step_id,omitempty"`
	UnsentRetry              *TeamReportSuccessorUnsentRetryReceipt `json:"unsent_retry,omitempty"`
}

type TeamReportSuccessorUnsentRetryReceipt struct {
	Schema                string `json:"schema"`
	ReceiptSequence       int64  `json:"receipt_sequence"`
	SuccessorID           string `json:"successor_id"`
	FailedStepID          string `json:"failed_step_id"`
	PreviousGrantID       string `json:"previous_grant_id"`
	PreviousRequestKey    string `json:"previous_request_key"`
	NewRequestKey         string `json:"new_request_key"`
	GrantID               string `json:"grant_id"`
	ClientCanonicalDigest string `json:"client_canonical_digest"`
	RunStartedModelSteps  int    `json:"run_started_model_steps"`
	TaskStartedModelSteps int    `json:"task_started_model_steps"`
}
