package service

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// A missing measurement is distinct from a malformed supplied measurement.
// Only the trusted ordinary fixed-price observer can admit the former.
func teamTerminalUsage(raw []byte, chat, allowMissing bool) (missing, valid bool) {
	var body map[string]json.RawMessage
	if len(raw) > dto.TeamContextByteBudget || common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.Unmarshal(raw, &body) != nil || body == nil {
		return false, false
	}
	if part := bytes.TrimSpace(body["error"]); len(part) > 0 && !bytes.Equal(part, []byte("null")) {
		return false, false
	}
	if chat {
		var choices []struct {
			FinishReason string `json:"finish_reason"`
		}
		if common.Unmarshal(body["choices"], &choices) != nil || len(choices) != 1 || choices[0].FinishReason != "stop" {
			return false, false
		}
	} else {
		var output []map[string]json.RawMessage
		if !TeamPlannerResponseComplete(raw) || common.Unmarshal(body["output"], &output) != nil || output == nil {
			return false, false
		}
		if part := bytes.TrimSpace(body["incomplete_details"]); len(part) > 0 && !bytes.Equal(part, []byte("null")) {
			return false, false
		}
		for _, item := range output {
			var status string
			if item == nil || (len(item["status"]) > 0 && (common.Unmarshal(item["status"], &status) != nil || status != "completed")) {
				return false, false
			}
		}
	}
	usage := bytes.TrimSpace(body["usage"])
	if len(usage) == 0 || bytes.Equal(usage, []byte("null")) {
		// A bare completed marker or empty Chat choice has no successful
		// generation evidence. Invalid structured plans with actual content
		// still settle normally; this is a protocol check, not plan approval.
		if chat {
			var choices []struct {
				Message struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"message"`
			}
			if common.Unmarshal(body["choices"], &choices) != nil || len(choices) != 1 || choices[0].Message.Role != "assistant" || strings.TrimSpace(choices[0].Message.Content) == "" {
				return true, false
			}
		} else {
			if !teamResponseHasGeneration(body["output"]) {
				return true, false
			}
		}
		return true, allowMissing
	}
	return false, teamMeasuredUsageValid(usage, chat)
}

// Inspect the original event rather than DTO zero values: missing or null
// counters are not measured zeroes. Failed terminals with real usage retain
// the ordinary billing path; this checks measurements, not success.
func TeamResponsesStreamHasMeasuredUsage(raw []byte) bool {
	var event struct {
		Response struct {
			Usage json.RawMessage `json:"usage"`
		} `json:"response"`
	}
	if len(raw) > dto.TeamContextByteBudget || common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.Unmarshal(raw, &event) != nil {
		return false
	}
	return teamMeasuredUsageValid(event.Response.Usage, false)
}

func teamMeasuredUsageValid(usage []byte, chat bool) bool {
	var fields map[string]json.RawMessage
	if common.Unmarshal(usage, &fields) != nil || fields == nil {
		return false
	}
	keys := []string{"input_tokens", "output_tokens", "total_tokens"}
	details := []string{"input_tokens_details", "output_tokens_details"}
	if chat {
		keys = []string{"prompt_tokens", "completion_tokens", "total_tokens"}
		details = []string{"prompt_tokens_details", "completion_tokens_details"}
	}
	counts := [3]int64{}
	for i, key := range keys {
		var count *int64
		if common.Unmarshal(fields[key], &count) != nil || count == nil || *count < 0 || *count > math.MaxInt32 {
			return false
		}
		counts[i] = *count
	}
	if counts[0] <= 0 || counts[2] <= 0 || counts[0]+counts[1] != counts[2] {
		return false
	}
	for i, key := range details {
		part := bytes.TrimSpace(fields[key])
		if len(part) == 0 || bytes.Equal(part, []byte("null")) {
			continue
		}
		var values map[string]json.RawMessage
		if common.Unmarshal(part, &values) != nil || values == nil {
			return false
		}
		var cacheTotal int64
		for _, name := range []string{"cached_tokens", "cached_creation_tokens", "reasoning_tokens", "text_tokens", "audio_tokens", "image_tokens"} {
			if value, present := values[name]; present {
				var count *int64
				if common.Unmarshal(value, &count) != nil || count == nil || *count < 0 || *count > counts[i] {
					return false
				}
				if name == "cached_tokens" || name == "cached_creation_tokens" {
					cacheTotal += *count
				}
			}
		}
		if i == 0 && cacheTotal > counts[0] {
			return false
		}
	}
	for _, key := range []string{"prompt_cache_hit_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"} {
		if value, present := fields[key]; present {
			var count *int64
			if common.Unmarshal(value, &count) != nil || count == nil || *count < 0 || *count > counts[0] {
				return false
			}
		}
	}
	return true
}

// The fixed-price exception requires actual generated text or a complete tool
// call, not just output:[{}]. This does not validate the generated business plan.
func teamResponseHasGeneration(raw []byte) bool {
	var output []struct {
		Type      string `json:"type"`
		Role      string `json:"role"`
		Name      string `json:"name"`
		CallID    string `json:"call_id"`
		Arguments string `json:"arguments"`
		Input     string `json:"input"`
		Content   []struct {
			Type    string `json:"type"`
			Text    string `json:"text"`
			Refusal string `json:"refusal"`
		} `json:"content"`
		Summary []struct {
			Text string `json:"text"`
		} `json:"summary"`
	}
	if common.Unmarshal(raw, &output) != nil || len(output) == 0 {
		return false
	}
	generated := false
	for _, item := range output {
		switch item.Type {
		case "message":
			if item.Role != "assistant" || len(item.Content) == 0 {
				return false
			}
			for _, part := range item.Content {
				if (part.Type == "output_text" && strings.TrimSpace(part.Text) != "") || (part.Type == "refusal" && strings.TrimSpace(part.Refusal) != "") {
					generated = true
				} else {
					return false
				}
			}
		case "function_call":
			var arguments map[string]json.RawMessage
			if item.Name == "" || item.CallID == "" || common.ValidateJSONNoDuplicateObjectKeys([]byte(item.Arguments)) != nil || common.Unmarshal([]byte(item.Arguments), &arguments) != nil || arguments == nil {
				return false
			}
			generated = true
		case "custom_tool_call":
			if item.Name == "" || item.CallID == "" || strings.TrimSpace(item.Input) == "" {
				return false
			}
			generated = true
		case "reasoning":
			for _, part := range item.Summary {
				if strings.TrimSpace(part.Text) != "" {
					generated = true
				}
			}
		default:
			return false
		}
	}
	return generated
}

func (o *TeamPlannerRelay) observeSuccessfulTerminal(raw []byte, chat bool) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	missing, valid := teamTerminalUsage(raw, chat, o.fixedPriceUsageOptional)
	if !valid || o.providerTerminal || o.providerFailure != nil {
		if o.providerTerminal {
			o.providerTerminalInvalid = true
		}
		return teamProtocolError("team_planner_incomplete", 502, "team response lacks complete terminal or trustworthy usage evidence")
	}
	o.providerTerminal, o.terminalWithoutUsage = true, missing
	return nil
}

// The adaptor calls this after complete canonical conversion and before normal
// billing. It grants no role completion; the middleware still records the actual
// delivered terminal. Thus its later observation is not a duplicate SSE event.
func (o *TeamRoleRelay) ObserveBillingResponse(raw []byte) {
	o.Billing.mu.Lock()
	defer o.Billing.mu.Unlock()
	missing, valid := teamTerminalUsage(raw, false, o.Billing.fixedPriceUsageOptional)
	if !valid {
		o.Billing.providerTerminalInvalid = true
		return
	}
	o.Billing.providerTerminal = true
	o.Billing.terminalWithoutUsage = missing
}

// Only this newly admitted missing-usage path waits past the first completed
// frame. The original request context bounds the read and ordinary streams keep
// their existing termination behavior.
func (o *TeamRoleRelay) RequiresMissingUsageStreamEnd() bool {
	o.Billing.mu.Lock()
	defer o.Billing.mu.Unlock()
	return o.Billing.fixedPriceUsageOptional && o.Billing.terminalWithoutUsage && o.Billing.providerTerminal
}

func (o *TeamRoleRelay) HasFixedPriceUsageException() bool {
	o.Billing.mu.Lock()
	defer o.Billing.mu.Unlock()
	return o.Billing.fixedPriceUsageOptional
}

func teamFixedPriceTerminalWithoutUsage(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if c == nil || c.Request == nil || info == nil {
		return false
	}
	o := TeamPlannerRelayFromContext(c.Request.Context())
	if role := TeamRoleRelayFromContext(c.Request.Context()); role != nil {
		o = &role.Billing
	}
	if o == nil {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	wrapped, ok := info.Billing.(*teamPlannerBilling)
	return ok && wrapped.observer == o && o.fixedPriceUsageOptional && o.terminalWithoutUsage && o.providerTerminal && !o.providerTerminalInvalid && o.billingError == nil
}
