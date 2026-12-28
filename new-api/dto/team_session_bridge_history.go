package dto

import "encoding/json"

// TeamSessionBridgeHistoryImportRequest carries the complete ordered history
// snapshot. The server validates and stores the exact bytes; it never trims,
// rewrites, or appends a partial snapshot.
type TeamSessionBridgeHistoryImportRequest struct {
	ImportID             string          `json:"import_id"`
	TeamID               string          `json:"team_id"`
	ProjectID            string          `json:"project_id"`
	SessionID            string          `json:"session_id"`
	SourceThreadID       string          `json:"source_thread_id"`
	TargetThreadID       string          `json:"target_thread_id"`
	ClientInstanceID     string          `json:"client_instance_id"`
	WorkspaceID          string          `json:"workspace_id"`
	WorkspaceEpoch       string          `json:"workspace_epoch"`
	SourceDigest         string          `json:"source_digest"`
	SourceHistoryDigest  string          `json:"source_history_digest"`
	HistoryDigest        string          `json:"history_digest"`
	TargetBaselineDigest string          `json:"target_baseline_digest"`
	History              json.RawMessage `json:"history"`
	HistoryRaw           string          `json:"history_raw,omitempty"`
}

type TeamSessionBridgeHistoryReceipt struct {
	ImportID             string `json:"import_id"`
	IntentID             string `json:"intent_id"`
	TeamID               string `json:"team_id"`
	ProjectID            string `json:"project_id"`
	SessionID            string `json:"session_id"`
	SourceThreadID       string `json:"source_thread_id"`
	TargetThreadID       string `json:"target_thread_id"`
	ClientInstanceID     string `json:"client_instance_id"`
	WorkspaceID          string `json:"workspace_id"`
	WorkspaceEpoch       string `json:"workspace_epoch"`
	SourceDigest         string `json:"source_digest"`
	SourceHistoryDigest  string `json:"source_history_digest"`
	HistoryDigest        string `json:"history_digest"`
	TargetBaselineDigest string `json:"target_baseline_digest"`
	HistoryBytes         int    `json:"history_bytes"`
	// cached means the server durably retained the immutable snapshot. It does
	// not mean the client applied it to a native thread.
	State string `json:"state"`
}
