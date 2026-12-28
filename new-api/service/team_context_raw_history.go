package service

import (
	"bytes"
	"encoding/json"
	"sort"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
)

// Read only the original history array. Validation still uses the typed
// envelope, but provider numbers, escapes and whitespace are not re-encoded.
func rawTeamContextHistory(raw []byte) ([]byte, error) {
	var envelope struct {
		History struct {
			Items json.RawMessage `json:"items"`
		} `json:"history"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, err
	}
	if len(envelope.History.Items) == 0 {
		return []byte("null"), nil
	} // legacy DTO omitted/nil items
	return []byte(envelope.History.Items), nil
}

func appendRawTeamContextHistory(base, delta []byte) []byte {
	// Both arrays have already been decoded and validated before this call.
	content := func(raw []byte) []byte {
		raw = bytes.TrimSpace(raw)
		if bytes.Equal(raw, []byte("null")) {
			return nil
		}
		return raw[1 : len(raw)-1]
	}
	before, after := content(base), content(delta)
	if len(bytes.TrimSpace(after)) == 0 {
		return append([]byte(nil), base...)
	}
	if len(bytes.TrimSpace(before)) == 0 {
		return append([]byte(nil), delta...)
	}
	result := append([]byte{'['}, before...)
	result = append(result, ',')
	result = append(result, after...)
	return append(result, ']')
}

// json.Marshal compacts RawMessage and escapes HTML even inside a history
// field. Assemble this already validated field verbatim; ordinary envelope
// fields retain the existing encoder and digest contract.
func marshalTeamContextWithHistory(e dto.TeamContextEnvelope, history []byte) ([]byte, error) {
	encoded, err := common.Marshal(e)
	if err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(encoded, &fields); err != nil {
		return nil, err
	}
	header, err := common.Marshal(struct {
		Mode string `json:"mode"`
		Base string `json:"base_snapshot_id"`
	}{e.History.Mode, e.History.BaseSnapshotID})
	if err != nil {
		return nil, err
	}
	rawHistory := append(header[:len(header)-1], []byte(`,"items":`)...)
	rawHistory = append(rawHistory, history...)
	rawHistory = append(rawHistory, '}')
	fields["history"] = rawHistory
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var output bytes.Buffer
	output.WriteByte('{')
	for i, key := range keys {
		if i > 0 {
			output.WriteByte(',')
		}
		name, _ := json.Marshal(key)
		output.Write(name)
		output.WriteByte(':')
		output.Write(fields[key])
	}
	output.WriteByte('}')
	return output.Bytes(), nil
}
