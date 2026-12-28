package dto

const TeamVisualHandoffRecoverySchema = "team-visual-handoff-recovery/v1"

// This records a saved local fact. It cannot accept a delivery, approve a
// design, or grant execution. Unknown/not-applied claims need a future trusted
// Host journal protocol and cannot be supplied through this request.
type TeamVisualHandoffRecoveryRequest struct {
	Schema           string `json:"schema"`
	CommitID         string `json:"commit_id"`
	ContextReceiptID string `json:"context_receipt_id"`
	FileDigest       string `json:"file_digest"`
}

type TeamVisualHandoffRecoveryResponse struct {
	Schema                 string `json:"schema"`
	RunID                  string `json:"run_id"`
	CandidateID            string `json:"candidate_id"`
	CommitID               string `json:"commit_id"`
	BaseReceiptID          string `json:"base_receipt_id"`
	FileDigest             string `json:"file_digest"`
	PayloadDigest          string `json:"payload_digest"`
	GrantID                string `json:"grant_id"`
	RevokeDecisionID       string `json:"revoke_decision_id"`
	Disposition            string `json:"disposition"`
	ContextReceiptID       string `json:"context_receipt_id"`
	SemanticAccepted       bool   `json:"semantic_accepted"`
	MayExecute             bool   `json:"may_execute"`
	QuiescencePending      bool   `json:"quiescence_pending"`
	ReconciliationDeferred bool   `json:"reconciliation_deferred"`
	Replayed               bool   `json:"replayed"`
}
