package dto

const TeamVisualDecisionDirectorySchema = "team-visual-decision-directory/v1"

// Immutable historical summaries only. Read an individual decision for its
// current scope/state projection; neither response is an execution grant.
type TeamVisualDecisionDirectoryEntry struct {
	DecisionID      string `json:"decision_id"`
	ScopeID         string `json:"scope_id"`
	CandidateID     string `json:"candidate_id"`
	RecordedVersion int64  `json:"recorded_version"`
	Decision        string `json:"decision"`
	CreatedAtMs     int64  `json:"created_at_ms"`
}

type TeamVisualDecisionDirectory struct {
	Schema         string                             `json:"schema"`
	ProjectID      string                             `json:"project_id"`
	Decisions      []TeamVisualDecisionDirectoryEntry `json:"decisions"`
	NextDecisionID string                             `json:"next_decision_id"`
}
