package dto

type TeamFlowCheckClaimRequest struct {
	Schema           string `json:"schema"`
	ClientInstanceID string `json:"client_instance_id"`
	ClaimKey         string `json:"claim_key"`
	GrantToken       string `json:"grant_token"`
}

type TeamFlowCheckClaim struct {
	Schema                  string             `json:"schema"`
	CheckID                 string             `json:"check_id"`
	Grant                   TeamExecutionGrant `json:"grant"`
	StepID                  string             `json:"step_id"`
	ModelStepIdempotencyKey string             `json:"model_step_idempotency_key"`
	MaxOutputTokens         int                `json:"max_output_tokens"`
	DeadlineAt              int64              `json:"deadline_at"`
	LeaseUntil              int64              `json:"lease_until"`
	Replay                  bool               `json:"replay"`
	ReconciliationRequired  bool               `json:"reconciliation_required"`
}
