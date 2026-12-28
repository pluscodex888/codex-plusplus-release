package controller

import "encoding/json"

// ID is the durable database identity used by recovery commands. Sequence is
// the per-run pagination cursor; callers must never substitute it for ID.
type teamRunEventProjection struct {
	ID        int64           `json:"id"`
	Sequence  int64           `json:"sequence"`
	Kind      string          `json:"kind"`
	Payload   json.RawMessage `json:"payload"`
	CreatedAt int64           `json:"created_at"`
}
