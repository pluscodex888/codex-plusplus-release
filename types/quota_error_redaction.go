package types

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Quota error presentation is separate from the original error used for billing,
// fallback and durable diagnostics. Never change the error or its HTTP status.
func quotaPresentationCode(code, kind, message string) string {
	for _, candidate := range []string{code, kind} {
		candidate = strings.ToLower(strings.TrimSpace(candidate))
		switch candidate {
		case "insufficient_user_quota", "insufficient_quota", "insufficient_balance", "balance_insufficient",
			"insufficient_funds", "credit_exhausted", "credit_balance_too_low", "credit_limit_reached",
			"billing_hard_limit_reached", "billing_limit_reached", "quota_exhausted", "payment_required":
			return candidate
		}
	}
	text := strings.ToLower(message)
	for _, phrase := range []string{
		"insufficient balance", "balance is insufficient", "insufficient funds", "insufficient credits",
		"credit balance is too low", "credit balance too low", "credit balance exhausted", "credits exhausted",
		"not enough credits", "insufficient quota", "exceeded your current quota", "billing hard limit",
		"余额不足", "余额不够", "余额已耗尽", "账户欠费", "账号欠费", "额度不足", "预扣费额度失败",
	} {
		if strings.Contains(text, phrase) {
			return "insufficient_quota"
		}
	}
	return ""
}

// MarshalJSON limits quota-denial presentation to a stable code. The in-memory
// value still contains the complete provider error for existing consumers.
func (e OpenAIError) MarshalJSON() ([]byte, error) {
	type wireError OpenAIError
	if code := quotaPresentationCode(fmt.Sprint(e.Code), e.Type, e.Message); code != "" {
		return common.Marshal(wireError{Message: code, Type: code, Code: code, Retryable: e.Retryable})
	}
	return common.Marshal(wireError(e))
}

func (e ClaudeError) MarshalJSON() ([]byte, error) {
	type wireError ClaudeError
	if code := quotaPresentationCode(e.Type, e.Type, e.Message); code != "" {
		return common.Marshal(wireError{Message: code, Type: code})
	}
	return common.Marshal(wireError(e))
}

// RedactQuotaErrorJSON sanitizes only protocol error locations in a delivery
// copy. Normal model text, tool arguments/results, IDs and usage are untouched.
// Call this after internal observation and before serializing HTTP/SSE output.
func RedactQuotaErrorJSON(raw []byte) []byte {
	if !bytes.Contains(raw, []byte(`"error"`)) || !gjson.ValidBytes(raw) {
		return raw
	}
	kind := gjson.GetBytes(raw, "type").String()
	switch kind {
	case "", "error", "response.error", "response.failed", "response.incomplete", "response":
	default:
		return raw
	}
	var rootCode string
	for _, path := range []string{"error", "response.error"} {
		value := gjson.GetBytes(raw, path)
		if !value.Exists() || value.Type == gjson.Null {
			continue
		}
		message := value.Get("message").String()
		if value.Type == gjson.String {
			message = value.String()
		}
		code := quotaPresentationCode(value.Get("code").String(), value.Get("type").String(), message)
		if code == "" {
			continue
		}
		public, _ := common.Marshal(map[string]string{"type": code, "code": code, "message": code})
		updated, err := sjson.SetRawBytes(raw, path, public)
		if err != nil {
			continue
		}
		raw = updated
		if path == "error" {
			rootCode = code
		}
	}
	if kind == "error" || kind == "response.error" {
		if rootCode == "" {
			rootCode = quotaPresentationCode(gjson.GetBytes(raw, "code").String(), kind, gjson.GetBytes(raw, "message").String())
		}
		if rootCode != "" {
			// Error-event extensions may repeat raw balances or entire upstream
			// bodies. Keep only the protocol discriminator and sequence number.
			public := map[string]any{"type": kind, "code": rootCode, "message": rootCode}
			if sequence := gjson.GetBytes(raw, "sequence_number"); sequence.Exists() {
				public["sequence_number"] = json.RawMessage(sequence.Raw)
			}
			if nested := gjson.GetBytes(raw, "error"); nested.Exists() {
				public["error"] = json.RawMessage(nested.Raw)
			}
			output, _ := common.Marshal(public)
			return output
		}
	}
	if rootCode != "" {
		if kind == "" {
			public, _ := common.Marshal(map[string]any{"error": map[string]string{"type": rootCode, "code": rootCode, "message": rootCode}})
			return public
		}
		// Some HTTP envelopes duplicate the nested error in a top-level message.
		for _, path := range []string{"message", "code"} {
			if gjson.GetBytes(raw, path).Exists() {
				if updated, err := sjson.SetBytes(raw, path, rootCode); err == nil {
					raw = updated
				}
			}
		}
	}
	return raw
}
