package helps

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// GLMResponsesURL uses the documented domestic Responses endpoint. Custom and
// international gateways are probed at their configured OpenAI-compatible base.
// It never changes the authority, avoiding cross-host credential forwarding.
func GLMResponsesURL(baseURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return "", err
	}
	path := strings.TrimRight(u.Path, "/")
	if strings.EqualFold(u.Hostname(), "open.bigmodel.cn") && path == "/api/paas/v4" {
		path = "/api/v1"
	}
	if !strings.HasSuffix(path, "/responses") {
		path += "/responses"
	}
	u.Path, u.RawPath = path, ""
	return u.String(), nil
}

func ApplyGLMNativeReasoningPolicy(body []byte, model string, provider *config.OpenAICompatibility) ([]byte, error) {
	if !HasGLMReasoningPolicy(model, provider) {
		return body, nil
	}
	effort := "high"
	if requested := gjson.GetBytes(body, "reasoning.effort").String(); requested == "low" || requested == "high" || requested == "max" {
		effort = requested
	}
	if provider.HighReasoning != nil && !*provider.HighReasoning {
		effort = "low"
	}
	result, err := sjson.SetBytes(body, "reasoning.effort", effort)
	if err != nil {
		return nil, err
	}
	// Chat-only fields are replaced by the native Responses reasoning object.
	result, err = sjson.DeleteBytes(result, "reasoning_effort")
	if err != nil {
		return nil, err
	}
	return sjson.DeleteBytes(result, "thinking")
}

// GLMResponsesUnsupported is deliberately narrow. A provider denial, invalid
// model, quota/rate limit, policy rejection, or transient outage is not evidence
// that the protocol is absent and must not cause a second generation request.
func GLMResponsesUnsupported(status int, body []byte) bool {
	if !gjson.ValidBytes(body) || !gjson.ParseBytes(body).IsObject() {
		return false
	}
	// A routing code cannot override a conflicting business/security denial.
	for _, path := range []string{"error.code", "code", "error.type", "type", "error.message", "message", "error"} {
		value := strings.ToLower(gjson.GetBytes(body, path).String())
		for _, denial := range []string{"auth", "permission", "policy", "safety", "cyber", "billing", "quota", "model", "api_key", "api key", "api-key", "access_denied", "access denied", "rate_limit"} {
			if strings.Contains(value, denial) {
				return false
			}
		}
	}
	for _, path := range []string{"error.param", "param"} {
		if param := gjson.GetBytes(body, path); param.Exists() && param.Type != gjson.Null && (param.Type != gjson.String || param.String() != "") {
			return false
		}
	}
	code := strings.ToLower(gjson.GetBytes(body, "error.code").String())
	if code == "" {
		code = strings.ToLower(gjson.GetBytes(body, "code").String())
	}
	if code == "" && (gjson.GetBytes(body, "error").Exists() || gjson.GetBytes(body, "type").Exists()) {
		// An unclassified structured error is not proof of a missing endpoint.
		return false
	}
	switch status {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		switch code {
		case "not_found", "route_not_found", "endpoint_not_found", "unsupported_endpoint", "unsupported_protocol", "responses_not_supported", "not_implemented":
			return true
		}
	case http.StatusBadRequest:
		switch code {
		case "unsupported_endpoint", "unsupported_protocol", "responses_not_supported":
			return true
		}
	}
	return false
}

// GLMCanFallbackToChat refuses lossy downgrades of native-only state or tools.
func GLMCanFallbackToChat(body []byte) bool {
	if !gjson.ValidBytes(body) || !gjson.ParseBytes(body).IsObject() {
		return false
	}
	// Match the direct GLM bridge's explicit-allow policy, and only admit
	// fields this executor's Responses-to-Chat converter actually preserves.
	// In particular, request_id/user_id/do_sample are supported by NewAPI's
	// direct converter but not this one, so they must not be silently dropped.
	allowed := map[string]bool{
		"model": true, "input": true, "instructions": true, "tools": true,
		"tool_choice": true, "reasoning": true, "text": true, "thinking": true,
		"parallel_tool_calls": true, "stream": true, "temperature": true,
		"top_p": true, "stop": true, "max_output_tokens": true,
		"store": true, "background": true,
		// These Chat-compatible fields, including metadata, are copied verbatim
		// by this converter. No client_tags/vendor field is treated as disposable.
		"user": true, "metadata": true, "service_tier": true, "seed": true,
		"presence_penalty": true, "frequency_penalty": true, "top_logprobs": true,
		"stream_options": true,
	}
	valid := true
	gjson.ParseBytes(body).ForEach(func(key, value gjson.Result) bool {
		if value.Type != gjson.Null && !allowed[key.String()] {
			valid = false
		}
		return valid
	})
	if !valid {
		return false
	}
	// The only deliberately omitted controls are inactive background mode,
	// plain-text output format, summary:"none", and thinking.type:"enabled";
	// Chat has the same behavior, and GLM policy already mandates thinking.
	for _, field := range []string{"store", "background"} {
		if value := gjson.GetBytes(body, field); value.Exists() && value.Type != gjson.Null && value.Type != gjson.False {
			return false
		}
	}
	if thinking := gjson.GetBytes(body, "thinking"); thinking.Exists() && thinking.Type != gjson.Null {
		if !thinking.IsObject() {
			return false
		}
		thinking.ForEach(func(key, value gjson.Result) bool {
			if value.Type != gjson.Null && (key.String() != "type" || value.Type != gjson.String || value.String() != "enabled") {
				valid = false
			}
			return valid
		})
	}
	if !valid {
		return false
	}
	if reasoning := gjson.GetBytes(body, "reasoning"); reasoning.Exists() && reasoning.Type != gjson.Null {
		if !reasoning.IsObject() {
			return false
		}
		reasoning.ForEach(func(key, value gjson.Result) bool {
			if value.Type == gjson.Null {
				return true
			}
			switch key.String() {
			case "effort":
				// Aliases such as medium/xhigh are not normalized by this path.
				valid = value.Type == gjson.String && (value.String() == "low" || value.String() == "high" || value.String() == "max")
			case "summary":
				valid = value.Type == gjson.String && value.String() == "none"
			default:
				valid = false
			}
			return valid
		})
	}
	if !valid {
		return false
	}
	if text := gjson.GetBytes(body, "text"); text.Exists() && text.Type != gjson.Null {
		if !text.IsObject() {
			return false
		}
		text.ForEach(func(key, value gjson.Result) bool {
			if value.Type == gjson.Null {
				return true
			}
			valid = key.String() == "format" && value.IsObject() && value.Get("type").Type == gjson.String && value.Get("type").String() == "text"
			if valid {
				value.ForEach(func(formatKey, formatValue gjson.Result) bool {
					valid = formatKey.String() == "type" && formatValue.Type == gjson.String && formatValue.String() == "text"
					return valid
				})
			}
			return valid
		})
	}
	if !valid {
		return false
	}
	for _, path := range []string{"previous_response_id", "conversation", "context_management", "prompt"} {
		value := gjson.GetBytes(body, path)
		if value.Exists() && value.Type != gjson.Null && value.Raw != `""` {
			return false
		}
	}
	if gjson.GetBytes(body, "background").Bool() || gjson.GetBytes(body, "store").Bool() {
		return false
	}
	if format := gjson.GetBytes(body, "text.format.type"); format.Exists() && format.String() != "text" {
		return false
	}
	if gjson.GetBytes(body, "tool_choice").IsObject() {
		return false
	}
	if choice := gjson.GetBytes(body, "tool_choice"); choice.Exists() && choice.Type != gjson.Null && choice.String() != "auto" && choice.String() != "none" {
		return false
	}
	for _, path := range []string{"max_tool_calls", "text.verbosity"} {
		value := gjson.GetBytes(body, path)
		if value.Exists() && value.Type != gjson.Null {
			return false
		}
	}
	for _, tool := range gjson.GetBytes(body, "tools").Array() {
		if tool.Get("type").String() != "function" {
			return false
		}
	}
	for _, item := range gjson.GetBytes(body, "input").Array() {
		if item.Get("encrypted_content").Exists() {
			return false
		}
		switch item.Get("type").String() {
		case "", "message", "function_call", "function_call_output":
		case "reasoning":
			if len(item.Get("summary").Array()) > 0 || !item.Get("content").IsArray() {
				return false
			}
			for _, part := range item.Get("content").Array() {
				if part.Get("type").String() != "reasoning_text" || part.Get("text").Type != gjson.String {
					return false
				}
			}
			continue
		default:
			return false
		}
		// The Chat tool message converter supports textual results only.
		if item.Get("type").String() == "function_call_output" && item.Get("output").Type != gjson.String {
			return false
		}
		// Responses permits a message's content to be a string. The existing
		// Chat converter preserves it directly; gjson.Array on a scalar would
		// otherwise treat that valid string as an unsupported content part.
		if item.Get("content").Type == gjson.String {
			continue
		}
		for _, content := range item.Get("content").Array() {
			switch content.Get("type").String() {
			case "input_text", "output_text", "input_image":
			default:
				return false
			}
		}
	}
	return true
}

// ResponsesToChatCapability reports whether the request can be downgraded to
// Chat without changing its meaning.  The converter is intentionally
// conservative: a false result is a pre-commit capability failure, so a
// generic routing layer can try another channel from the original request
// instead of silently dropping Responses state or tool semantics.
//
// Loss labels contain field paths only; values are never copied into an error
// or trace.  GLMCanFallbackToChat remains the compatibility predicate used by
// older callers, while this generic helper gives the hierarchy an explicit
// reason for refusing a lossy conversion.
func ResponsesToChatCapability(body []byte) (bool, []string) {
	if GLMCanFallbackToChat(body) {
		return true, nil
	}
	losses := make([]string, 0, 4)
	seen := make(map[string]struct{})
	add := func(path string) {
		if path == "" {
			return
		}
		if _, ok := seen[path]; ok {
			return
		}
		seen[path] = struct{}{}
		losses = append(losses, path)
	}
	if !gjson.ValidBytes(body) || !gjson.ParseBytes(body).IsObject() {
		return false, []string{"responses.invalid_json"}
	}
	root := gjson.ParseBytes(body)
	allowed := map[string]bool{
		"model": true, "input": true, "instructions": true, "tools": true,
		"tool_choice": true, "reasoning": true, "text": true, "thinking": true,
		"parallel_tool_calls": true, "stream": true, "temperature": true,
		"top_p": true, "stop": true, "max_output_tokens": true,
		"store": true, "background": true, "user": true, "metadata": true,
		"service_tier": true, "seed": true, "presence_penalty": true,
		"frequency_penalty": true, "top_logprobs": true, "stream_options": true,
	}
	root.ForEach(func(key, value gjson.Result) bool {
		if value.Type != gjson.Null && !allowed[key.String()] {
			add(key.String())
		}
		return true
	})
	for _, path := range []string{"previous_response_id", "conversation", "context_management", "prompt"} {
		value := gjson.GetBytes(body, path)
		if value.Exists() && value.Type != gjson.Null && value.Raw != `""` {
			add(path)
		}
	}
	for _, field := range []string{"store", "background"} {
		value := gjson.GetBytes(body, field)
		if value.Exists() && value.Type != gjson.Null && value.Type != gjson.False {
			add(field)
		}
	}
	if choice := gjson.GetBytes(body, "tool_choice"); choice.IsObject() {
		add("tool_choice")
	} else if choice.Exists() && choice.Type != gjson.Null && choice.String() != "auto" && choice.String() != "none" {
		add("tool_choice")
	}
	for _, path := range []string{"max_tool_calls", "text.verbosity"} {
		if value := gjson.GetBytes(body, path); value.Exists() && value.Type != gjson.Null {
			add(path)
		}
	}
	if reasoning := gjson.GetBytes(body, "reasoning"); reasoning.Exists() && reasoning.Type != gjson.Null {
		if !reasoning.IsObject() {
			add("reasoning")
		} else {
			reasoning.ForEach(func(key, value gjson.Result) bool {
				if value.Type == gjson.Null {
					return true
				}
				switch key.String() {
				case "effort":
					if value.Type != gjson.String || (value.String() != "low" && value.String() != "high" && value.String() != "max") {
						add("reasoning.effort")
					}
				case "summary":
					if value.Type != gjson.String || value.String() != "none" {
						add("reasoning.summary")
					}
				default:
					add("reasoning." + key.String())
				}
				return true
			})
		}
	}
	if thinking := gjson.GetBytes(body, "thinking"); thinking.Exists() && thinking.Type != gjson.Null {
		if !thinking.IsObject() {
			add("thinking")
		} else {
			thinking.ForEach(func(key, value gjson.Result) bool {
				if value.Type != gjson.Null && (key.String() != "type" || value.Type != gjson.String || value.String() != "enabled") {
					add("thinking." + key.String())
				}
				return true
			})
		}
	}
	if text := gjson.GetBytes(body, "text"); text.Exists() && text.Type != gjson.Null {
		if !text.IsObject() {
			add("text")
		} else {
			text.ForEach(func(key, value gjson.Result) bool {
				if key.String() != "format" || !value.IsObject() || value.Get("type").String() != "text" {
					add("text." + key.String())
				}
				value.ForEach(func(formatKey, formatValue gjson.Result) bool {
					if formatKey.String() != "type" || formatValue.Type != gjson.String || formatValue.String() != "text" {
						add("text.format." + formatKey.String())
					}
					return true
				})
				return true
			})
		}
	}
	for i, tool := range gjson.GetBytes(body, "tools").Array() {
		if tool.Get("type").String() != "function" {
			add(fmt.Sprintf("tools[%d].type", i))
		}
	}
	for i, item := range gjson.GetBytes(body, "input").Array() {
		prefix := fmt.Sprintf("input[%d]", i)
		if item.Get("encrypted_content").Exists() {
			add(prefix + ".encrypted_content")
		}
		switch item.Get("type").String() {
		case "", "message", "function_call", "function_call_output":
		case "reasoning":
			if len(item.Get("summary").Array()) > 0 || !item.Get("content").IsArray() {
				add(prefix + ".reasoning")
			}
			for j, part := range item.Get("content").Array() {
				if part.Get("type").String() != "reasoning_text" || part.Get("text").Type != gjson.String {
					add(fmt.Sprintf("%s.content[%d]", prefix, j))
				}
			}
		default:
			add(prefix + ".type")
		}
		if item.Get("type").String() == "function_call_output" && item.Get("output").Type != gjson.String {
			add(prefix + ".output")
		}
		if item.Get("content").Type == gjson.String {
			continue
		}
		for j, content := range item.Get("content").Array() {
			typ := content.Get("type").String()
			if typ != "input_text" && typ != "output_text" && typ != "input_image" {
				add(fmt.Sprintf("%s.content[%d].type", prefix, j))
			}
		}
	}
	if len(losses) == 0 {
		losses = append(losses, "responses.unsupported_semantics")
	}
	return false, losses
}
