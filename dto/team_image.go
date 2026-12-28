package dto

import "encoding/json"

// Derived from completed Images evidence and acknowledged local artifacts.
// It does not claim that an image provider returned a textual role report.
type TeamImageRoleResultView struct {
	TaskID      string          `json:"task_id"`
	ModelStepID string          `json:"model_step_id"`
	GrantID     string          `json:"grant_id"`
	Result      TeamRoleResult  `json:"result"`
	HistoryItem json.RawMessage `json:"history_item"`
}

// TeamImageArtifactAck is sent by the trusted client after it has downloaded
// and durably committed an image. It contains facts about the local file, not
// arbitrary model text or a URL that the server would fetch.
type TeamImageArtifactAck struct {
	RunID            string `json:"run_id"`
	ArtifactID       string `json:"artifact_id"`
	GrantID          string `json:"grant_id"`
	GrantToken       string `json:"grant_token"`
	ClientInstanceID string `json:"client_instance_id"`
	LocalCommitID    string `json:"local_commit_id"`
	LocalPath        string `json:"local_path"`
	SHA256           string `json:"sha256"`
	SizeBytes        int64  `json:"size_bytes"`
	MimeType         string `json:"mime_type"`
}

type TeamImageArtifactView struct {
	ID             string   `json:"id"`
	RunID          string   `json:"run_id"`
	TaskID         string   `json:"task_id"`
	ModelStepID    string   `json:"model_step_id"`
	GrantID        string   `json:"grant_id"`
	Model          string   `json:"model"`
	Ordinal        int      `json:"ordinal"`
	ResponseDigest string   `json:"response_digest"`
	SourceKind     string   `json:"source_kind"`
	SourceDigest   string   `json:"source_digest"`
	State          string   `json:"state"`
	LocalCommitID  string   `json:"local_commit_id,omitempty"`
	LocalPath      string   `json:"local_path,omitempty"`
	SHA256         string   `json:"sha256,omitempty"`
	SizeBytes      int64    `json:"size_bytes,omitempty"`
	MimeType       string   `json:"mime_type,omitempty"`
	AcceptanceIDs  []string `json:"acceptance_ids,omitempty"`
}
