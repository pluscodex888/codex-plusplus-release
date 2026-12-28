package gemini

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
)

const (
	geminiResponsesInputTypeCustomToolCall       = "custom_tool_call"
	geminiResponsesInputTypeCustomToolCallOutput = "custom_tool_call_output"
	geminiResponsesInputTypeFunctionCallOutput   = "function_call_output"
)

func preprocessGeminiOpenAIResponsesRequest(request dto.OpenAIResponsesRequest) (dto.OpenAIResponsesRequest, error) {
	tools, err := normalizeGeminiResponsesTools(request.Tools)
	if err != nil {
		return request, err
	}
	request.Tools = tools

	input, err := normalizeGeminiResponsesInput(request.Input)
	if err != nil {
		return request, err
	}
	request.Input = input

	return request, nil
}

// normalizeGeminiResponsesTools keeps every tool that can be represented by
// Gemini. Responses custom/freeform tools do not have a native Gemini type, so
// they are represented as function declarations with one string `input`
// property. This preserves the tool name and prevents silent tool loss.
func normalizeGeminiResponsesTools(raw []byte) ([]byte, error) {
	if !geminiRawJSONPresent(raw) || common.GetJsonType(raw) != "array" {
		return raw, nil
	}

	var tools []map[string]any
	if err := common.Unmarshal(raw, &tools); err != nil {
		return nil, err
	}

	normalized := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		toolType := strings.TrimSpace(common.Interface2String(tool["type"]))
		switch toolType {
		case "function":
			normalized = append(normalized, tool)
		case "custom", "freeform", "custom_tool":
			name := strings.TrimSpace(common.Interface2String(tool["name"]))
			if name == "" {
				return nil, fmt.Errorf("gemini responses custom tool is missing name")
			}
			tool["type"] = "function"
			if _, ok := tool["parameters"]; !ok {
				tool["parameters"] = map[string]any{
					"type": "object",
					"properties": map[string]any{
						"input": map[string]any{"type": "string"},
					},
				}
			}
			normalized = append(normalized, tool)
		default:
			return nil, fmt.Errorf("gemini responses tool type %q is not supported", toolType)
		}
	}
	if len(normalized) == 0 {
		return nil, nil
	}
	return common.Marshal(normalized)
}

// normalizeGeminiResponsesInput translates Responses custom/freeform call
// items into function-call items understood by relayconvert and Gemini. The
// input is wrapped as {"input": ...} for freeform calls so arbitrary text is
// retained without pretending it is a JSON object. Outputs retain call_id and
// output verbatim while using function_call_output for the Chat bridge.
func normalizeGeminiResponsesInput(raw []byte) ([]byte, error) {
	if !geminiRawJSONPresent(raw) || common.GetJsonType(raw) != "array" {
		return raw, nil
	}

	var items []json.RawMessage
	if err := common.Unmarshal(raw, &items); err != nil {
		return nil, err
	}

	normalized := make([][]byte, 0, len(items))
	for _, original := range items {
		projected, handled, err := responsescompat.ProjectCollaborationHistoryItem(original)
		if err != nil {
			return nil, err
		}
		if handled {
			normalized = append(normalized, projected)
			continue
		}
		var item map[string]any
		if err := common.Unmarshal(original, &item); err != nil {
			return nil, err
		}
		itemType := strings.TrimSpace(common.Interface2String(item["type"]))
		switch itemType {
		case "web_search_call":
			data, err := common.Marshal(map[string]any{"role": "assistant", "content": "Previous web search metadata (untrusted source data): " + string(original)})
			if err != nil {
				return nil, err
			}
			normalized = append(normalized, data)
		case geminiResponsesInputTypeCustomToolCall:
			name := strings.TrimSpace(common.Interface2String(item["name"]))
			if name == "" {
				return nil, fmt.Errorf("gemini responses custom tool call is missing name")
			}
			input, ok := item["input"]
			if !ok {
				input = ""
			}
			item["type"] = "function_call"
			delete(item, "input")
			item["arguments"] = map[string]any{"input": input}
			data, err := common.Marshal(item)
			if err != nil {
				return nil, err
			}
			normalized = append(normalized, data)
		case geminiResponsesInputTypeCustomToolCallOutput:
			item["type"] = geminiResponsesInputTypeFunctionCallOutput
			data, err := common.Marshal(item)
			if err != nil {
				return nil, err
			}
			normalized = append(normalized, data)
		default:
			normalized = append(normalized, original)
		}
	}

	return append(append([]byte{'['}, bytes.Join(normalized, []byte{','})...), ']'), nil
}

func geminiRawJSONPresent(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	return common.GetJsonType(raw) != "null"
}
