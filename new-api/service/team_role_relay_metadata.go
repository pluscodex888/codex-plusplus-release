package service

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
)

// Responses metadata is response correlation data, not model instructions.
// A trusted Chat bridge keeps it in the local request journal and restores it
// into canonical Responses envelopes without sending an unsupported Chat field.
func (o *TeamRoleRelay) RestoreResponseMetadata(raw []byte, stream bool) ([]byte, error) {
	metadata := o.Authorization.ClientMetadata
	if len(metadata) == 0 || string(metadata) == "null" || len(raw) == 0 {
		return raw, nil
	}
	var body map[string]json.RawMessage
	if err := common.Unmarshal(raw, &body); err != nil {
		return raw, nil
	}
	if body == nil {
		return raw, nil
	}
	if !stream {
		body["metadata"] = metadata
		return common.Marshal(body)
	}
	var response map[string]json.RawMessage
	if common.Unmarshal(body["response"], &response) != nil || response == nil {
		return raw, nil
	}
	response["metadata"] = metadata
	encoded, err := common.Marshal(response)
	if err != nil {
		return nil, err
	}
	body["response"] = encoded
	return common.Marshal(body)
}
