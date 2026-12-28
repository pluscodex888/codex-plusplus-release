package dto

const TeamVisualOperationBeginSchema = "team-visual-operation-begin/v1"

// Present only for a grant/operation requiring the new start protocol. An
// admission or a reconciliation response is never permission to execute it.
type TeamVisualExecution struct {
	Schema        string `json:"schema"`
	BindingDigest string `json:"binding_digest"`
	BeginRequired bool   `json:"begin_required"`
}

type TeamToolOperationBeginRequest struct {
	OperationID      string `json:"operation_id"`
	GrantID          string `json:"grant_id"`
	GrantToken       string `json:"grant_token"`
	ClientInstanceID string `json:"client_instance_id"`
	RequestDigest    string `json:"request_digest"`
	BindingDigest    string `json:"binding_digest"`
}

type TeamToolOperationBeginResponse struct {
	OperationID string `json:"operation_id"`
	MayExecute  bool   `json:"may_execute"`
	StartID     string `json:"start_id"`
	StartedAtMs int64  `json:"started_at_ms"`
}

type TeamToolOperationStartResponse struct {
	OperationID string `json:"operation_id"`
	State       string `json:"state"`
	StartID     string `json:"start_id"`
	StartedAtMs int64  `json:"started_at_ms"`
	MayExecute  bool   `json:"may_execute"`
}
