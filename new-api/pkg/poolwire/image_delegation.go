package poolwire

import (
	"strings"

	"github.com/tidwall/gjson"
)

// This is the explicit builtin-image delegation contract, not a fallback list.
// New API mirrors this predicate when authorizing the same immutable request.
const ClaudeImageDelegationModel = "gpt-6.1-sol"
const DedicatedImageModel = "gpt-image-2"

// IsGPTImageSourceModel identifies text models eligible for explicit image delegation.
func IsGPTImageSourceModel(model string) bool {
	name := strings.ToLower(strings.TrimSpace(model))
	if slash := strings.LastIndex(name, "/"); slash >= 0 {
		name = name[slash+1:]
	}
	return strings.HasPrefix(name, "gpt-") && !strings.HasPrefix(name, "gpt-image-")
}

func ExplicitImageDelegationTarget(source, path string, body []byte) string {
	if !(IsGPTImageSourceModel(source) || IsClaudeImageSourceModel(source)) || !gjson.ValidBytes(body) {
		return ""
	}
	tools := gjson.GetBytes(body, "tools")
	if !tools.IsArray() {
		return ""
	}
	choice := gjson.GetBytes(body, "tool_choice")
	list := tools.Array()
	required := choice.Type == gjson.String && choice.String() == "required" && len(list) == 1
	if path == "/v1/messages" && IsClaudeImageSourceModel(source) {
		switch choice.Get("type").String() {
		case "any":
			required = len(list) == 1
		case "tool":
			name := choice.Get("name")
			if name.Type != gjson.String || strings.TrimSpace(name.Str) == "" {
				return ""
			}
			var matches int
			var image bool
			for _, tool := range list {
				if tool.Get("name").Type == gjson.String && tool.Get("name").Str == name.Str {
					matches++
					image = tool.Get("type").String() == "image_generation"
				}
			}
			if matches == 1 && image {
				return DedicatedImageModel
			}
			return ""
		}
	}
	if !required && choice.Get("type").String() != "image_generation" {
		return ""
	}
	for _, tool := range list {
		if tool.Get("type").String() == "image_generation" {
			return DedicatedImageModel
		}
	}
	return ""
}

func IsClaudeImageSourceModel(model string) bool {
	model = strings.TrimSpace(model)
	if slash := strings.LastIndex(model, "/"); slash >= 0 {
		model = model[slash+1:]
	}
	return strings.HasPrefix(strings.ToLower(model), "claude")
}

func ClaudeImageDelegationTarget(model string, body []byte) string {
	if !IsClaudeImageSourceModel(model) || !gjson.ValidBytes(body) {
		return ""
	}
	tools := gjson.GetBytes(body, "tools").Array()
	found := false
	for _, tool := range tools {
		if tool.Get("type").String() == "image_generation" {
			found = true
		}
	}
	if !found {
		return ""
	}
	choice := gjson.GetBytes(body, "tool_choice")
	if choice.Get("type").String() == "image_generation" {
		return ClaudeImageDelegationModel
	}
	if choice.Exists() && choice.Type != gjson.Null && choice.String() != "auto" && choice.String() != "required" {
		return ""
	}
	if len(tools) == 1 {
		return ClaudeImageDelegationModel
	}
	return ""
}
