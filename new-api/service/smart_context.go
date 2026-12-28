package service

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/glmbridge"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

var gptIdentity = regexp.MustCompile(`(?i)\b(?:chatgpt|gpt(?:-[a-z0-9][a-z0-9._-]*)?)\b`)

func retainUnprojectedHistoryMetadata(source, target map[string]any) {
	for _, key := range []string{"metadata", "internal_chat_message_metadata_passthrough"} {
		if value, present := source[key]; present {
			target[key] = value
		}
	}
}

// PrepareGLMFallback preserves visible conversation and function call history,
// but rebuilds provider metadata from an allowlist. Never rewrite user/tool/code
// text. Provider identity in system instructions is replaced with the real model.
// Opaque state cannot be reconstructed from a foreign provider's response ID.
func PrepareGLMFallback(body []byte, responses bool, route operation_setting.GLMFallbackRoute) (dto.Request, []byte, error) {
	var source map[string]any
	if err := common.DecodeJsonStrict(body, &source); err != nil {
		return nil, nil, err
	}
	if responses {
		// Internal tool catalogs are removed at the provider boundary too, but
		// fallback and inline-history validation run before that boundary.
		// Use the same narrow rule without dropping real tools or unknown items.
		clean, removals, err := responsescompat.StripInternalResponsesItemsWithAudit(body)
		if err != nil {
			return nil, nil, err
		}
		if len(removals) > 0 {
			body = clean
			if err := common.DecodeJsonStrict(body, &source); err != nil {
				return nil, nil, err
			}
		}
		// The source can be GPT; project only the fallback copy according to
		// its target model before portable-history validation and conversion.
		clean, metadataRemovals, err := responsescompat.StripCodexHistoryMetadataWithAudit(body, route.Model)
		if err != nil {
			return nil, nil, err
		}
		if len(metadataRemovals) > 0 {
			body = clean
			if err := common.DecodeJsonStrict(body, &source); err != nil {
				return nil, nil, err
			}
		}
	}
	// Provider continuation state is never forwarded across model families.
	// When the request already contains a complete portable history, discard
	// those opaque hints and rebuild the GLM request from the inline items. A
	// delta-only request still fails closed because silently inventing history
	// would make tools and billing non-deterministic.
	fullInlineContext := false
	if responses {
		if rawInput, ok := source["input"].([]any); ok {
			if encodedInput, encodeErr := json.Marshal(rawInput); encodeErr == nil {
				if items, decodeErr := decodeSmartItems(encodedInput, true); decodeErr == nil {
					// A single new user item plus a previous_response_id is only a
					// delta. Require an assistant/tool item before deleting opaque
					// provider state; the session store normally expands this first.
					fullInlineContext = historyIsComplete(items)
				}
			}
		}
	}
	for _, key := range []string{"previous_response_id", "conversation", "prompt", "context_management"} {
		if v := source[key]; v != nil && v != "" {
			if fullInlineContext {
				delete(source, key)
				continue
			}
			return nil, nil, fmt.Errorf("fallback requires full inline context: %s", key)
		}
	}
	if source["background"] == true {
		return nil, nil, fmt.Errorf("background requests cannot be replayed")
	}
	for _, key := range []string{"modalities", "audio", "web_search_options"} {
		if source[key] != nil {
			return nil, nil, fmt.Errorf("unsupported generation modality: %s", key)
		}
	}
	out := map[string]any{"model": route.Model}
	for _, key := range []string{"stream", "temperature", "top_p"} {
		if value, ok := source[key]; ok {
			out[key] = value
		}
	}
	if value, present := source["tool_choice"]; present {
		out["tool_choice"] = value
	}
	if value, present := source["tools"]; present && value != nil {
		if _, ok := value.([]any); !ok {
			return nil, nil, fmt.Errorf("tools must be an array")
		}
	}
	if tools, ok := source["tools"].([]any); ok {
		for _, raw := range tools {
			tool, ok := raw.(map[string]any)
			if !ok || (!responses && tool["type"] != "function") || tool["type"] == "image_generation" {
				return nil, nil, fmt.Errorf("nonportable tool: no fallback")
			}
		}
		var exact map[string]json.RawMessage
		if err := common.Unmarshal(body, &exact); err != nil {
			return nil, nil, err
		}
		out["tools"] = exact["tools"]
		if choice, ok := exact["tool_choice"]; ok {
			out["tool_choice"] = choice
		}
	}
	for _, key := range []string{"parallel_tool_calls", "text", "response_format", "stop"} {
		if value, ok := source[key]; ok {
			out[key] = value
		}
	}
	if responses {
		out["reasoning"] = map[string]any{"effort": route.Effort}
		if value, ok := source["max_output_tokens"]; ok {
			out["max_output_tokens"] = value
		}
		if rawInstructions, present := source["instructions"]; present {
			instructions, ok := rawInstructions.(string)
			if !ok {
				return nil, nil, fmt.Errorf("nonportable instructions")
			}
			out["instructions"] = gptIdentity.ReplaceAllString(instructions, route.Model)
		}
		switch input := source["input"].(type) {
		case string:
			out["input"] = input
		case []any:
			items := make([]any, 0, len(input))
			for _, raw := range input {
				item, ok := raw.(map[string]any)
				if !ok {
					return nil, nil, fmt.Errorf("invalid input item")
				}
				typ, _ := item["type"].(string)
				if typ == "reasoning" {
					var cleanReasoning map[string]any
					// Foreign encrypted state cannot be replayed. Keep visible raw
					// reasoning, or preserve a summary as explicitly labelled history.
					if value, present := item["content"]; present && value != nil {
						if _, ok := value.([]any); !ok {
							return nil, nil, fmt.Errorf("reasoning content must be an array")
						}
					}
					if parts, ok := item["content"].([]any); ok && len(parts) > 0 {
						for _, rawPart := range parts {
							part, ok := rawPart.(map[string]any)
							if !ok || part["type"] != "reasoning_text" {
								return nil, nil, fmt.Errorf("nonportable reasoning content")
							}
							if _, ok := part["text"].(string); !ok {
								return nil, nil, fmt.Errorf("nonportable reasoning text")
							}
						}
						cleanReasoning = map[string]any{"type": "reasoning", "content": parts}
					} else if parts, ok := item["summary"].([]any); ok {
						var summaries []string
						for _, rawPart := range parts {
							if part, ok := rawPart.(map[string]any); ok {
								if text, ok := part["text"].(string); ok {
									summaries = append(summaries, text)
								}
							}
						}
						if len(summaries) > 0 {
							cleanReasoning = map[string]any{"type": "message", "role": "assistant", "content": "Previous reasoning summary:\n" + strings.Join(summaries, "\n")}
						}
					}
					if cleanReasoning != nil {
						retainUnprojectedHistoryMetadata(item, cleanReasoning)
						items = append(items, cleanReasoning)
					} else if item["metadata"] != nil || item["internal_chat_message_metadata_passthrough"] != nil {
						return nil, nil, fmt.Errorf("fallback cannot preserve unknown metadata on opaque reasoning")
					}
					continue
				}
				clean := map[string]any{}
				switch typ {
				case "", "message":
					role, _ := item["role"].(string)
					content, err := glmMessageContent(item["content"], role, true, route)
					if err != nil {
						return nil, nil, err
					}
					if role == "developer" {
						role = "system"
					}
					clean = map[string]any{"type": "message", "role": role, "content": content}
				case "function_call", "custom_tool_call":
					for _, key := range []string{"type", "call_id", "name", "namespace", "arguments", "input"} {
						if value, ok := item[key]; ok {
							clean[key] = value
						}
					}
				case "function_call_output", "custom_tool_call_output":
					for _, key := range []string{"type", "call_id", "output"} {
						clean[key] = item[key]
					}
					content, err := glmMessageContent(item["output"], "tool", true, route)
					if err != nil {
						return nil, nil, err
					}
					clean["output"] = content
				case "web_search_call":
					// Native provider calls have no portable call_id/result pair.
					// Preserve the recorded observation as labelled history instead
					// of rejecting fallback or inventing a function call to replay.
					if item["status"] != "completed" {
						return nil, nil, fmt.Errorf("fallback requires completed web search history")
					}
					if _, ok := item["action"].(map[string]any); !ok {
						return nil, nil, fmt.Errorf("fallback requires a recorded web search action")
					}
					observation, err := common.Marshal(item)
					if err != nil {
						return nil, nil, err
					}
					clean = map[string]any{"type": "message", "role": "assistant", "content": "[Historical web search observation; not a request to execute. Only the fields below were recorded; missing page content is not available.]\n" + string(observation)}
				default:
					return nil, nil, fmt.Errorf("nonportable history item: %s", typ)
				}
				// A known UI key can be projected away; unknown keys must reach
				// the provider adapter's compatibility decision, not disappear.
				retainUnprojectedHistoryMetadata(item, clean)
				items = append(items, clean)
			}
			if len(items) == 0 {
				return nil, nil, fmt.Errorf("no portable context")
			}
			out["input"] = items
		default:
			return nil, nil, fmt.Errorf("missing context")
		}
	} else {
		out["reasoning_effort"] = route.Effort
		out["thinking"] = map[string]any{"type": "enabled"}
		for _, key := range []string{"max_tokens", "max_completion_tokens"} {
			if value, ok := source[key]; ok {
				out["max_tokens"] = value
			}
		}
		messages, ok := source["messages"].([]any)
		if !ok || len(messages) == 0 {
			return nil, nil, fmt.Errorf("missing messages")
		}
		cleanMessages := make([]any, 0, len(messages))
		for _, raw := range messages {
			message, ok := raw.(map[string]any)
			if !ok {
				return nil, nil, fmt.Errorf("invalid message")
			}
			role, _ := message["role"].(string)
			content, err := glmMessageContent(message["content"], role, false, route)
			if err != nil {
				return nil, nil, err
			}
			if role == "developer" {
				role = "system"
			}
			clean := map[string]any{"role": role, "content": content}
			for _, key := range []string{"tool_calls", "tool_call_id", "name"} {
				if value, ok := message[key]; ok {
					clean[key] = value
				}
			}
			if rawReasoning, ok := message["reasoning_content"]; ok {
				if role != "assistant" {
					return nil, nil, fmt.Errorf("reasoning_content requires an assistant message")
				}
				if _, ok := rawReasoning.(string); !ok {
					return nil, nil, fmt.Errorf("reasoning_content must be text")
				}
				clean["reasoning_content"] = rawReasoning
			}
			if calls, ok := message["tool_calls"].([]any); ok {
				for _, call := range calls {
					c, ok := call.(map[string]any)
					if !ok || c["type"] != "function" {
						return nil, nil, fmt.Errorf("nonportable tool history")
					}
				}
			}
			cleanMessages = append(cleanMessages, clean)
		}
		out["messages"] = cleanMessages
	}
	raw, err := common.Marshal(out)
	if err != nil {
		return nil, nil, err
	}
	if responses {
		// Capability validation only. Encoding belongs to the outgoing GLM relay
		// path, so retries and channel selection cannot double-map tool names.
		if _, _, err := glmbridge.NewCodec(raw); err != nil {
			return nil, nil, err
		}
	}
	var request dto.Request = &dto.GeneralOpenAIRequest{}
	if responses {
		request = &dto.OpenAIResponsesRequest{}
	}
	if err := common.Unmarshal(raw, request); err != nil {
		return nil, nil, err
	}
	return request, raw, nil
}

func glmMessageContent(content any, role string, responses bool, route operation_setting.GLMFallbackRoute) (any, error) {
	if role != "system" && role != "developer" && role != "user" && role != "assistant" && role != "tool" {
		return nil, fmt.Errorf("unsupported message role")
	}
	if content == nil {
		return nil, nil
	}
	if text, ok := content.(string); ok {
		if role == "system" || role == "developer" {
			text = gptIdentity.ReplaceAllString(text, route.Model)
		}
		return text, nil
	}
	parts, ok := content.([]any)
	if !ok {
		return nil, fmt.Errorf("unsupported content")
	}
	clean := make([]any, 0, len(parts))
	for _, raw := range parts {
		part, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("invalid content part")
		}
		typ, _ := part["type"].(string)
		switch typ {
		case "text", "input_text", "output_text":
			text, ok := part["text"].(string)
			if !ok {
				return nil, fmt.Errorf("invalid text")
			}
			if role == "system" || role == "developer" {
				text = gptIdentity.ReplaceAllString(text, route.Model)
			}
			if responses {
				typ = "input_text"
				if role == "assistant" {
					typ = "output_text"
				}
			} else {
				typ = "text"
			}
			clean = append(clean, map[string]any{"type": typ, "text": text})
		case "input_image", "image_url":
			if route.Model != "glm-5.3-flash" || part["file_id"] != nil {
				return nil, fmt.Errorf("nonportable image context")
			}
			url := part["image_url"]
			if url == nil || strings.TrimSpace(common.Interface2String(url)) == "" {
				return nil, fmt.Errorf("missing image URL")
			}
			clean = append(clean, map[string]any{"type": typ, "image_url": url})
		default:
			return nil, fmt.Errorf("nonportable content: %s", typ)
		}
	}
	return clean, nil
}
