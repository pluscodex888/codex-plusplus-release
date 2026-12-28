package dto

// Typed diagnostic findings cannot authorize execution or resolve business work.
type TeamAssistantFlowEvaluation struct {
	Schema       string            `json:"schema"`
	CheckID      string            `json:"check_id"`
	ReportID     string            `json:"report_id"`
	InputDigest  string            `json:"input_digest"`
	Quality      string            `json:"quality"`
	EvidenceRefs []string          `json:"evidence_refs"`
	Findings     []TeamFlowFinding `json:"findings"`
}
type TeamFlowFinding struct {
	FactRef         string `json:"fact_ref"`
	Status          string `json:"status"`
	Owner           string `json:"owner"`
	NextAction      string `json:"next_action"`
	ResumeCondition string `json:"resume_condition"`
}
