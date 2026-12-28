package dto

const TeamTaskBudgetRecoverySchema = "team-task-budget-recovery/v1"
const TeamTaskBudgetRecoveryBodyLimit = 8192

type TeamTaskBudgetRecoveryRequest struct {
	DecisionKey               string `json:"decision_key"`
	RejectionEventID          int64  `json:"rejection_event_id"`
	RejectedRequestKey        string `json:"rejected_request_key"`
	OldClientCanonicalDigest  string `json:"old_client_canonical_digest"`
	NewRecoveryKey            string `json:"new_recovery_key"`
	NewClientCanonicalDigest  string `json:"new_client_canonical_digest"`
	ClientCanonicalVersion    string `json:"client_canonical_version"`
	TargetRemainingModelSteps int    `json:"target_remaining_model_steps"`
	ClientInstanceID          string `json:"client_instance_id"`
	GrantID                   string `json:"grant_id"`
	RunVersion                int64  `json:"run_version"`
	WorkerEpoch               int64  `json:"worker_epoch"`
	TaskRevision              int64  `json:"task_revision"`
}

type TeamTaskBudgetRecoveryResponse struct {
	TeamTaskBudgetRecoveryRequest
	Schema                  string `json:"schema"`
	DecisionID              string `json:"decision_id"`
	State                   string `json:"state"`
	Reason                  string `json:"reason"`
	Authorization           string `json:"authorization"`
	RunID                   string `json:"run_id"`
	TaskID                  string `json:"task_id"`
	SessionID               string `json:"session_id"`
	WorkspaceID             string `json:"workspace_id"`
	WorkspaceEpoch          string `json:"workspace_epoch"`
	BundleDigest            string `json:"bundle_digest"`
	CapabilitiesDigest      string `json:"capabilities_digest"`
	ContextReceiptID        string `json:"context_receipt_id"`
	PreviousGrantID         string `json:"previous_grant_id"`
	ExpiresAt               int64  `json:"expires_at"`
	RunMaxModelSteps        int    `json:"run_max_model_steps"`
	RunStartedModelSteps    int    `json:"run_started_model_steps"`
	RunMaxCostQuota         int64  `json:"run_max_cost_quota"`
	TaskMaxBefore           int    `json:"task_max_before"`
	TaskMaxAfter            int    `json:"task_max_after"`
	OtherAllocatedRemaining int64  `json:"other_allocated_remaining"`
	RunRemaining            int64  `json:"run_remaining"`
	AllocationDeficit       int64  `json:"allocation_deficit"`
	ModelStepID             string `json:"model_step_id,omitempty"`
	ConsumedAt              int64  `json:"consumed_at,omitempty"`
}
