package helps

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// ProjectCustomHistoryForChat applies the existing custom-input envelope only
// to historical Responses items. It neither declares nor executes a tool.
// Each destination must call this with its immutable original request.
func ProjectCustomHistoryForChat(raw []byte) ([]byte, error) {
	projected := raw
	changed := false
	for i, item := range gjson.GetBytes(raw, "input").Array() {
		kind := item.Get("type").String()
		if kind != "custom_tool_call" && kind != "custom_tool_call_output" {
			continue
		}
		callID := item.Get("call_id")
		if callID.Type != gjson.String || callID.String() == "" {
			return nil, fmt.Errorf("custom tool history input[%d].call_id must be a nonempty string", i)
		}
		if !changed {
			projected = bytes.Clone(raw)
			changed = true
		}
		path := fmt.Sprintf("input.%d", i)
		var err error
		if kind == "custom_tool_call" {
			name, input := item.Get("name"), item.Get("input")
			if name.Type != gjson.String || name.String() == "" {
				return nil, fmt.Errorf("custom tool history input[%d].name must be a nonempty string", i)
			}
			if input.Type != gjson.String {
				return nil, fmt.Errorf("custom tool history input[%d].input must be a string", i)
			}
			arguments, marshalErr := json.Marshal(map[string]string{"input": input.String()})
			if marshalErr != nil {
				return nil, fmt.Errorf("custom tool history input[%d] cannot be encoded", i)
			}
			projected, err = sjson.SetBytes(projected, path+".type", "function_call")
			if err == nil {
				projected, err = sjson.SetBytes(projected, path+".arguments", string(arguments))
			}
			if err == nil {
				projected, err = sjson.DeleteBytes(projected, path+".input")
			}
		} else {
			if !item.Get("output").Exists() {
				return nil, fmt.Errorf("custom tool history input[%d].output is required", i)
			}
			projected, err = sjson.SetBytes(projected, path+".type", "function_call_output")
		}
		if err != nil {
			return nil, fmt.Errorf("custom tool history input[%d] cannot be projected", i)
		}
	}
	return projected, nil
}
