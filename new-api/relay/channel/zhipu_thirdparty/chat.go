package zhipu_thirdparty

import (
	"encoding/json"
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/service"
)

// Keep actual tool result parts before the generic Chat converter stringifies
// them. In particular a browser screenshot must reach the gateway as an image.
func chatToResponses(body []byte) ([]byte, error) {
	var chat dto.GeneralOpenAIRequest
	if err := common.Unmarshal(body, &chat); err != nil {
		return nil, err
	}
	outputs := map[string]json.RawMessage{}
	for _, message := range chat.Messages {
		if message.Role != "tool" && message.Role != "function" {
			continue
		}
		if message.ToolCallId == "" {
			return nil, errors.New("third-party tool result is missing call_id")
		}
		if _, exists := outputs[message.ToolCallId]; exists {
			return nil, errors.New("duplicate third-party tool result")
		}
		raw, err := common.Marshal(message.Content)
		if err != nil {
			return nil, err
		}
		if common.GetJsonType(raw) == "array" {
			var parts []map[string]json.RawMessage
			if err = common.Unmarshal(raw, &parts); err != nil {
				return nil, err
			}
			for _, part := range parts {
				var kind string
				_ = common.Unmarshal(part["type"], &kind)
				switch kind {
				case "text":
					part["type"] = json.RawMessage(`"input_text"`)
				case "image_url":
					var image map[string]json.RawMessage
					if common.Unmarshal(part["image_url"], &image) != nil || image["url"] == nil {
						return nil, errors.New("invalid Chat tool image")
					}
					part["type"] = json.RawMessage(`"input_image"`)
					part["image_url"] = image["url"]
					if image["detail"] != nil {
						part["detail"] = image["detail"]
					}
				}
			}
			raw, err = common.Marshal(parts)
			if err != nil {
				return nil, err
			}
		}
		outputs[message.ToolCallId] = raw
	}
	converted, err := service.ChatCompletionsRequestToResponsesRequest(&chat)
	if err != nil {
		return nil, err
	}
	// Keep the exact format object for the dedicated validator. Parsing through
	// the generic DTO alone could discard unsupported JSON format extensions.
	var original map[string]json.RawMessage
	if err = common.Unmarshal(body, &original); err != nil {
		return nil, err
	}
	if format := original["response_format"]; len(format) != 0 {
		converted.Text, err = common.Marshal(map[string]json.RawMessage{"format": format})
		if err != nil {
			return nil, err
		}
	}
	if len(outputs) > 0 {
		var items []map[string]json.RawMessage
		if err = common.Unmarshal(converted.Input, &items); err != nil {
			return nil, err
		}
		for _, item := range items {
			var kind, id string
			_ = common.Unmarshal(item["type"], &kind)
			_ = common.Unmarshal(item["call_id"], &id)
			if kind == "function_call_output" {
				if output, ok := outputs[id]; ok {
					item["output"] = output
				}
			}
		}
		converted.Input, err = common.Marshal(items)
		if err != nil {
			return nil, err
		}
	}
	return common.Marshal(converted)
}
