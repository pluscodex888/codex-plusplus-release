package dto

// A settled negative execution fact, never permission to retry the step.
type TeamFlowNotSentReceipt struct {
	Schema                  string `json:"schema"`
	State                   string `json:"state"`
	CheckID                 string `json:"check_id"`
	RunID                   string `json:"run_id"`
	TaskID                  string `json:"task_id"`
	StepID                  string `json:"step_id"`
	GrantID                 string `json:"grant_id"`
	DispatchID              string `json:"dispatch_id"`
	ModelStepIdempotencyKey string `json:"model_step_idempotency_key"`
	ClientInstanceID        string `json:"client_instance_id"`
	SessionID               string `json:"session_id"`
	WorkspaceEpoch          string `json:"workspace_epoch"`
	RunVersion              int64  `json:"run_version"`
	WorkerEpoch             int64  `json:"worker_epoch"`
	SentAt                  int64  `json:"sent_at"`
	ActualQuota             int64  `json:"actual_quota"`
	ReservedQuota           int64  `json:"reserved_quota"`
	BillingConfirmed        bool   `json:"billing_confirmed"`
	SettledAt               int64  `json:"settled_at"`
}
