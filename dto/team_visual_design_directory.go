package dto

// Source is the original candidate identity, not the run used to discover it.
// These ten fields map to the host's TeamVisualDesignCandidateSource.
type TeamVisualDesignCandidateSource struct {
	RunID                string `json:"run_id"`
	ProjectID            string `json:"project_id"`
	SessionID            string `json:"session_id"`
	TeamID               string `json:"team_id"`
	ConfigSnapshotDigest string `json:"config_snapshot_digest"`
	ClientInstanceID     string `json:"client_instance_id"`
	WorkspaceID          string `json:"workspace_id"`
	WorkspaceEpoch       string `json:"workspace_epoch"`
	InputSnapshotID      string `json:"input_snapshot_id"`
	GoalAnchorDigest     string `json:"goal_anchor_digest"`
}

type TeamVisualDesignCandidateEntry struct {
	CandidateID string                          `json:"candidate_id"`
	BaselineID  string                          `json:"baseline_id"`
	Revision    int64                           `json:"revision"`
	CreatedAt   int64                           `json:"created_at"`
	RawSHA256   string                          `json:"raw_sha256"`
	Digest      string                          `json:"digest"`
	Source      TeamVisualDesignCandidateSource `json:"source"`
}

type TeamVisualDesignCandidateDirectory struct {
	Candidates      []TeamVisualDesignCandidateEntry `json:"candidates"`
	NextCandidateID string                           `json:"next_candidate_id"`
}
