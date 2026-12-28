package dto

// Persistence proves owner/context binding only. Image provenance, actual
// display and an original human decision are not established by registration.
type TeamVisualDesignCandidate struct {
	CandidateID     string `json:"candidate_id"`
	RunID           string `json:"run_id"`
	BaselineID      string `json:"baseline_id"`
	Revision        int64  `json:"revision"`
	InputSnapshotID string `json:"input_snapshot_id"`
	RawSHA256       string `json:"raw_sha256"`
	Digest          string `json:"digest"`
	ProofState      string `json:"proof_state"`
	ManifestRaw     string `json:"manifest_raw"`
	CreatedAt       int64  `json:"created_at"`
}
