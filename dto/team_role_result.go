package dto

// RoleResult is a model's report, never an authority to assign ownership,
// settle billing, close a gap, or mark the project complete.
type TeamRoleResult struct {
	SchemaVersion         int                        `json:"schema_version"`
	TaskID                string                     `json:"task_id"`
	RoleKey               string                     `json:"role_key"`
	ContractVersion       string                     `json:"contract_version"`
	InputSnapshotID       string                     `json:"input_snapshot_id"`
	ActivityKind          string                     `json:"activity_kind"`
	Outcome               string                     `json:"outcome"`
	Summary               string                     `json:"summary"`
	Deliverables          []TeamRoleDeliverable      `json:"deliverables"`
	Evidence              []TeamRoleEvidence         `json:"evidence"`
	Gaps                  []TeamRoleGapProposal      `json:"gaps"`
	Decisions             []string                   `json:"decisions"`
	Assumptions           []string                   `json:"assumptions"`
	RemainingWork         []TeamRoleRemainingWork    `json:"remaining_work"`
	NextRecipient         string                     `json:"next_recipient"`
	TestResults           []TeamRoleTestResult       `json:"test_results"`
	DecompositionBaseline *TeamDecompositionBaseline `json:"decomposition_baseline,omitempty"`
	AssetManifest         *TeamAssetManifest         `json:"asset_manifest,omitempty"`
}

// Resource metadata travels with the original role submission. It is not an
// independent acceptance decision or proof of a license claim.
type TeamAssetManifest struct {
	Schema string           `json:"schema"`
	Assets []TeamAssetEntry `json:"assets"`
}

type TeamAssetEntry struct {
	AssetID       string  `json:"asset_id"`
	ArtifactRef   string  `json:"artifact_ref"`
	OperationRef  string  `json:"operation_ref"`
	Path          string  `json:"path"`
	Digest        string  `json:"digest"`
	Format        string  `json:"format"`
	Width         int     `json:"width"`
	Height        int     `json:"height"`
	LogicalWidth  float64 `json:"logical_width"`
	LogicalHeight float64 `json:"logical_height"`
	Scale         float64 `json:"scale"`
	Theme         string  `json:"theme"`
	State         string  `json:"state"`
	Usage         string  `json:"usage"`
	License       string  `json:"license"`
	SourceRef     string  `json:"source_ref"`
	SourceDigest  string  `json:"source_digest"`
}

type TeamRoleDeliverable struct {
	ArtifactRef   string   `json:"artifact_ref"`
	Digest        string   `json:"digest"`
	Status        string   `json:"status"`
	AcceptanceIDs []string `json:"acceptance_ids"`
}

type TeamRoleEvidence struct {
	Source          string `json:"source"`
	Version         string `json:"version"`
	ActualResultRef string `json:"actual_result_ref"`
}

type TeamRoleGapProposal struct {
	GapKey                  string   `json:"gap_key"`
	Kind                    string   `json:"kind"`
	MissingItem             string   `json:"missing_item"`
	Impact                  string   `json:"impact"`
	Evidence                []string `json:"evidence"`
	AffectedAcceptanceIDs   []string `json:"affected_acceptance_ids"`
	ProposedResolutionOwner string   `json:"proposed_resolution_owner"`
	NextAction              string   `json:"next_action"`
	ResumeCondition         string   `json:"resume_condition"`
}

type TeamRoleRemainingWork struct {
	Description        string `json:"description"`
	ResponsibilityKind string `json:"responsibility_kind"`
	NextAction         string `json:"next_action"`
}

type TeamRoleTestResult struct {
	AcceptanceID string `json:"acceptance_id"`
	Status       string `json:"status"` // pass/fail/not_run/blocked/inconclusive
	EvidenceRef  string `json:"evidence_ref"`
	Reason       string `json:"reason"`
}
