package dto

// The visual scope is part of the existing image specification's v2 bytes.
// It is a proposed mapping until the server verifies its write/ACK provenance.
// Registration installs a restriction; it never approves implementation.
type TeamVisualProtectionScope struct {
	BaselineID string                      `json:"baseline_id"`
	Revision   int64                       `json:"revision"`
	States     []TeamVisualProtectionState `json:"states"`
}

type TeamVisualProtectionState struct {
	StateID              string                          `json:"state_id"`
	PageID               string                          `json:"page_id"`
	RequirementDocuments []TeamVisualRequirementDocument `json:"requirement_documents"`
	ImplementationPaths  []string                        `json:"implementation_paths"`
}

type TeamVisualRequirementDocument struct {
	RequirementID string `json:"requirement_id"`
	Ref           string `json:"ref"`
	SHA256        string `json:"sha256"`
}
