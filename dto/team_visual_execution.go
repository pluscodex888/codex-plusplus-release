package dto

import (
	"bytes"
	"encoding/json"
	"errors"

	"github.com/QuantumNous/new-api/common"
)

// A proposal references immutable historical candidates, not current approvals
// or an execution grant. Authority must be resolved separately by the server.
type TeamVisualDesignRef struct {
	SourceRunID string   `json:"source_run_id"`
	CandidateID string   `json:"candidate_id"`
	StateIDs    []string `json:"state_ids"`
}

type TeamVisualDesignRefs []TeamVisualDesignRef

// This optional field is omitted on old plans. Once present, every nested
// object must use its exact three fields, without aliases/nulls/duplicate keys.
func (refs *TeamVisualDesignRefs) UnmarshalJSON(raw []byte) error {
	invalid := errors.New("invalid visual design references")
	if len(raw) == 0 || len(raw) > 16384 || common.ValidateJSONNoDuplicateObjectKeys(raw) != nil {
		return invalid
	}
	var items []json.RawMessage
	if common.Unmarshal(raw, &items) != nil || len(items) < 1 || len(items) > 8 {
		return invalid
	}
	out := make(TeamVisualDesignRefs, 0, len(items))
	for _, item := range items {
		var fields map[string]json.RawMessage
		if common.Unmarshal(item, &fields) != nil || len(fields) != 3 {
			return invalid
		}
		for _, key := range []string{"source_run_id", "candidate_id", "state_ids"} {
			value, ok := fields[key]
			if !ok || bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
				return invalid
			}
		}
		var ref TeamVisualDesignRef
		if common.DecodeJsonStrict(item, &ref) != nil || len(ref.StateIDs) < 1 {
			return invalid
		}
		var states []json.RawMessage
		if common.Unmarshal(fields["state_ids"], &states) != nil {
			return invalid
		}
		for _, state := range states {
			if bytes.Equal(bytes.TrimSpace(state), []byte("null")) {
				return invalid
			}
		}
		out = append(out, ref)
	}
	*refs = out
	return nil
}
