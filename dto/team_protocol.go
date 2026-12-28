package dto

import "encoding/json"

const (
	TeamProtocolVersion   = 1
	TeamHistoryByteBudget = 2 * 1024 * 1024
	TeamContextByteBudget = 4 * 1024 * 1024
)

// IDs crossing the client boundary are decimal strings, never JS numbers.
// Owner identity is deliberately absent; authentication supplies it.
type TeamContextEnvelope struct {
	ProtocolVersion      int                  `json:"protocol_version"`
	ClientInstanceID     string               `json:"client_instance_id"`
	WorkspaceID          string               `json:"workspace_id"`
	WorkspaceEpoch       string               `json:"workspace_epoch"`
	ProjectID            string               `json:"project_id"`
	ProjectKey           string               `json:"project_key"`
	TeamID               string               `json:"team_id"`
	SessionID            string               `json:"session_id"`
	BranchID             string               `json:"branch_id"`
	ClientTurnID         string               `json:"client_turn_id"`
	IdempotencyKey       string               `json:"idempotency_key"`
	BaseContextReceiptID string               `json:"base_context_receipt_id"`
	BaseDigest           string               `json:"base_digest"`
	History              TeamContextHistory   `json:"history"`
	Constraints          []TeamContextFile    `json:"constraints"`
	Handoff              TeamContextHandoff   `json:"handoff"`
	WorkspaceManifest    json.RawMessage      `json:"workspace_manifest"`
	FileContext          []TeamContextFile    `json:"file_context"`
	ToolsCapabilities    json.RawMessage      `json:"tools_capabilities"`
	CapabilitiesDigest   string               `json:"capabilities_digest"`
	CurrentGoal          string               `json:"current_goal"`
	Objectives           TeamObjectiveContext `json:"objectives,omitempty"`
	SourceProjectRef     string               `json:"source_project_ref,omitempty"`
	// Carryover is an explicit, versioned admission record for taking over an
	// existing project. Historical consumption is audit data; only the
	// additional request ceiling is available to this run.
	Carryover *TeamContextCarryover `json:"carryover,omitempty"`
}

type TeamContextCarryover struct {
	SchemaVersion            int    `json:"schema_version"`
	SourceRunID              string `json:"source_run_id,omitempty"`
	OriginalConsumedRequests int    `json:"original_consumed_requests"`
	MaxAdditionalRequests    int    `json:"max_additional_requests"`
}

// TeamObjectiveContext is the durable project intent carried by every
// workspace receipt.  The client owns the document bytes; the server keeps the
// version and digest so planner/expert handoffs cannot silently lose intent.
type TeamObjectiveContext struct {
	SchemaVersion int      `json:"schema_version,omitempty"`
	Revision      int64    `json:"revision,omitempty"`
	LongTerm      string   `json:"long_term,omitempty"`
	MidTerm       string   `json:"mid_term,omitempty"`
	ShortTerm     string   `json:"short_term,omitempty"`
	DocumentRefs  []string `json:"document_refs,omitempty"`
	// These two documents are required construction inputs. Specialist roles
	// contribute content, but the assistant remains the canonical owner that
	// writes, merges and maintains them across handoffs and patrols.
	BusinessDesignRefs  []string `json:"business_design_refs,omitempty"`
	TechnicalDesignRefs []string `json:"technical_design_refs,omitempty"`
	Digest              string   `json:"digest,omitempty"`
}

type TeamContextHistory struct {
	Mode           string            `json:"mode"` // full, delta, none; current input is not history
	BaseSnapshotID string            `json:"base_snapshot_id"`
	Items          []json.RawMessage `json:"items"`
}

type TeamContextFile struct {
	Path   string `json:"path"`
	Scope  string `json:"scope,omitempty"`
	State  string `json:"state"` // loaded or not_loaded (never fabricate missing bytes)
	Body   string `json:"body"`
	Digest string `json:"digest"` // SHA-256 of UTF-8 body, not canonical JSON
}

type TeamContextHandoff struct {
	Epoch         string `json:"epoch"`
	Revision      int64  `json:"revision"`
	Content       string `json:"content"`        // exact UTF-8 HANDOFF.json bytes
	PayloadDigest string `json:"payload_digest"` // SHA-256 RFC 8785 of content
	FileDigest    string `json:"file_digest"`    // SHA-256 of the original content bytes
}

type TeamContextReceipt struct {
	ProjectID        string `json:"project_id"`
	ContextReceiptID string `json:"context_receipt_id"`
	SnapshotID       string `json:"snapshot_id"`
	ContextRevision  int64  `json:"context_revision"`
	Digest           string `json:"digest"`
	WorkspaceEpoch   string `json:"workspace_epoch"`
	HistoryBytes     int    `json:"history_bytes"`
}

type TeamProtocolError struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	Retryable  bool   `json:"retryable"`
	HTTPStatus int    `json:"-"`
}

func (e *TeamProtocolError) Error() string { return e.Code + ": " + e.Message }
