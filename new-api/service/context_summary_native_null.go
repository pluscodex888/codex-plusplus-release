package service

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// An explicit null encryption field contains no provider state. Keep all
// readable content and metadata, and never interpret strings or other JSON
// types as absent. This is a projection, not a source identity normalization.
func portableNullReasoningEncryption(input []byte) ([]byte, bool, error) {
	var items []json.RawMessage
	if err := common.Unmarshal(input, &items); err != nil {
		return input, false, err
	}
	changed := false
	for i, item := range items {
		if gjson.GetBytes(item, "type").String() != "reasoning" {
			continue
		}
		for _, field := range []string{"encrypted_content", "encrypted_reasoning"} {
			value := gjson.GetBytes(item, field)
			if !value.Exists() || value.Type != gjson.Null {
				continue
			}
			var err error
			item, err = sjson.DeleteBytes(item, field)
			if err != nil {
				return input, false, err
			}
			items[i] = item
			changed = true
		}
	}
	if !changed {
		return input, false, nil
	}
	out, err := common.Marshal(items)
	if err != nil {
		return input, false, err
	}
	return out, true, nil
}
