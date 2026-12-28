package poolrouting

import (
	"github.com/tidwall/gjson"
	"strings"
)

const DedicatedImageModel = "gpt-image-2"
const DedicatedImageEntry = "gpt-image-2（第三方）"

// IsGPTImageSourceModel mirrors the New API image billing signer.
func IsGPTImageSourceModel(model string) bool {
	model = strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndexByte(model, '/'); i >= 0 {
		model = model[i+1:]
	}
	return strings.HasPrefix(model, "gpt-") && !strings.HasPrefix(model, "gpt-image-")
}

func IsDedicatedImageResponse(model string, body []byte) bool {
	return IsImageProtocolRequest("openai-response", model, body)
}

func IsImageProtocolRequest(protocol, model string, body []byte) bool {
	if !(IsGPTImageSourceModel(model) || IsClaudeImageSourceModel(model)) || gjson.GetBytes(body, "model").Str != model {
		return false
	}
	if RequiresImageGeneration(body) {
		return true
	}
	if protocol != "claude" {
		return false
	}
	tools := gjson.GetBytes(body, "tools")
	choice := gjson.GetBytes(body, "tool_choice")
	if !tools.IsArray() || !choice.IsObject() {
		return false
	}
	items := tools.Array()
	switch choice.Get("type").Str {
	case "any":
		return len(items) == 1 && items[0].Get("type").Str == "image_generation"
	case "tool":
		name := choice.Get("name").Str
		if name == "" {
			return false
		}
		count, builtin := 0, false
		for _, tool := range items {
			if tool.Get("name").Str == name {
				count++
				builtin = tool.Get("type").Str == "image_generation"
			}
		}
		return count == 1 && builtin
	}
	return false
}

func IsImageIngress(path, model string, body []byte) bool {
	switch path {
	case "/v1/images/generations", "/v1/images/edits":
		return model == DedicatedImageModel
	case "/v1/messages":
		return IsImageProtocolRequest("claude", model, body)
	case "/v1/responses", "/v1/server-assistant/responses", "/v1/chat/completions", "/v1/server-assistant/chat/completions":
		return IsDedicatedImageResponse(model, body)
	}
	return false
}

// A declaration with automatic tool selection remains an ordinary conversation.
func RequiresImageGeneration(body []byte) bool {
	tools := gjson.GetBytes(body, "tools")
	if !tools.IsArray() || !tools.Get(`#(type=="image_generation")`).Exists() {
		return false
	}
	choice := gjson.GetBytes(body, "tool_choice")
	return choice.Get("type").String() == "image_generation" || (choice.String() == "required" && tools.Get("#").Int() == 1)
}

func IsClaudeImageSourceModel(model string) bool {
	model = strings.TrimSpace(model)
	if slash := strings.LastIndex(model, "/"); slash >= 0 {
		model = model[slash+1:]
	}
	return strings.HasPrefix(strings.ToLower(model), "claude")
}
