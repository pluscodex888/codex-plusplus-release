package dto

// A requirement is an immutable observation, not a claim that the assistant
// fulfilled it. Raw user JSON is a string to preserve every original byte.
type TeamPatrolRequirement struct {
	RequirementID         string   `json:"requirement_id"`
	RunID                 string   `json:"run_id"`
	TurnID                string   `json:"turn_id"`
	ReceiptID             string   `json:"receipt_id"`
	ParentTurnID          string   `json:"parent_turn_id"`
	AcceptedAt            int64    `json:"accepted_at"`
	UserInputJSON         string   `json:"user_input_json"`
	InputSHA256           string   `json:"input_sha256"`
	TurnKind              string   `json:"turn_kind"`
	TargetTaskID          string   `json:"target_task_id"`
	RunState              string   `json:"run_state"`
	PendingActionRecorded bool     `json:"pending_action_recorded"`
	HandlingDigest        string   `json:"handling_digest"`
	CoverageReason        string   `json:"coverage_reason"`
	EvidenceRefs          []string `json:"evidence_refs"`
	MissingEvidence       []string `json:"missing_evidence"`
}

type TeamPatrolRequirementReview struct {
	RequirementID     string   `json:"requirement_id"`
	InputSHA256       string   `json:"input_sha256"`
	HandlingDigest    string   `json:"handling_digest"`
	AssistantJudgment string   `json:"assistant_judgment"`
	Resolution        string   `json:"resolution"`
	Reason            string   `json:"reason"`
	EvidenceRefs      []string `json:"evidence_refs"`
	CorrectionOwner   string   `json:"correction_owner,omitempty"`
	CorrectionAction  string   `json:"correction_action,omitempty"`
}
