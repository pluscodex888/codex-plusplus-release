package dto

// TeamSessionBridgeRequest carries only identity and digests. Full history is
// kept in the client-owned context receipt and is never reconstructed here.
type TeamSessionBridgeRequest struct {
	IntentKey            string `json:"intent_key"`
	ClientInstanceID     string `json:"client_instance_id"`
	WorkspaceID          string `json:"workspace_id"`
	WorkspaceEpoch       string `json:"workspace_epoch"`
	ProjectID            string `json:"project_id"`
	TeamID               string `json:"team_id"`
	SessionID            string `json:"session_id"`
	FromMode             string `json:"from_mode"`
	ToMode               string `json:"to_mode"`
	SourceReceiptID      string `json:"source_receipt_id"`
	SourceDigest         string `json:"source_digest"`
	HistoryDigest        string `json:"history_digest"`
	TargetBaselineDigest string `json:"target_baseline_digest"`
}

type TeamSessionBridgeReceipt struct {
	IntentID             string `json:"intent_id"`
	IntentKey            string `json:"intent_key"`
	TeamID               string `json:"team_id"`
	ProjectID            string `json:"project_id"`
	SessionID            string `json:"session_id"`
	ClientInstanceID     string `json:"client_instance_id"`
	WorkspaceID          string `json:"workspace_id"`
	WorkspaceEpoch       string `json:"workspace_epoch"`
	FromMode             string `json:"from_mode"`
	ToMode               string `json:"to_mode"`
	SourceReceiptID      string `json:"source_receipt_id"`
	SourceDigest         string `json:"source_digest"`
	HistoryDigest        string `json:"history_digest"`
	TargetBaselineDigest string `json:"target_baseline_digest"`
	State                string `json:"state"`
	ObservedDigest       string `json:"observed_digest,omitempty"`
}

type TeamSessionBridgeAckRequest struct {
	Applied        bool   `json:"applied"`
	ObservedDigest string `json:"observed_digest"`
}
