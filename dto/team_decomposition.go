package dto

// TeamDecompositionBaseline is the server-validated candidate produced by a
// technical expert during the first decomposition of a complex heavy-team
// project. It is still a candidate until the client persists and acknowledges
// it; a model response never becomes a server authority by itself.
type TeamDecompositionBaseline struct {
	SchemaVersion  int                         `json:"schema_version"`
	State          string                      `json:"state"`
	ProjectID      string                      `json:"project_id"`
	BlueprintID    string                      `json:"blueprint_id"`
	Revision       int64                       `json:"revision"`
	Digest         string                      `json:"digest"`
	ScopeDigest    string                      `json:"scope_digest,omitempty"`
	Boundaries     []TeamDecompositionBoundary `json:"boundaries"`
	Tasks          []TeamDecompositionTask     `json:"tasks"`
	Risks          []TeamDecompositionRisk     `json:"risks"`
	KnownUnknowns  []string                    `json:"known_unknowns"`
	BudgetEstimate string                      `json:"budget_estimate"`
	NextAction     string                      `json:"next_action"`
}

type TeamDecompositionBoundary struct {
	BoundaryID string   `json:"boundary_id"`
	Name       string   `json:"name"`
	Surfaces   []string `json:"surfaces"`
	Scope      string   `json:"scope"`
}

type TeamDecompositionTask struct {
	TaskID            string   `json:"task_id"`
	Goal              string   `json:"goal"`
	Dependencies      []string `json:"dependencies"`
	ExecutionOwner    string   `json:"execution_owner"`
	AcceptanceOwner   string   `json:"acceptance_owner"`
	InputRefs         []string `json:"input_refs"`
	OutputRefs        []string `json:"output_refs"`
	InterfaceContract string   `json:"interface_contract"`
	AcceptanceIDs     []string `json:"acceptance_ids"`
	WriteScope        []string `json:"write_scope"`
	NextAction        string   `json:"next_action"`
}

type TeamDecompositionRisk struct {
	Risk            string `json:"risk"`
	Impact          string `json:"impact"`
	Owner           string `json:"owner"`
	ResumeCondition string `json:"resume_condition"`
}
