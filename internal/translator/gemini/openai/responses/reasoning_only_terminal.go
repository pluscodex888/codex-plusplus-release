package responses

import (
	"context"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/logging"
	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Reasoning or an empty result cannot by itself complete an interactive turn.
// Keep its original output for diagnosis and surface a
// distinct local translation error instead of silently completing the task.
func classifyGeminiReasoningOnlyTerminal(ctx context.Context, model string, response []byte, finishReason string) ([]byte, bool) {
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(model)), "gemini-") {
		return response, false
	}
	items := gjson.GetBytes(response, "output").Array()
	for _, item := range items {
		if item.Get("type").String() != "reasoning" {
			return response, false
		}
	}
	response, _ = sjson.SetBytes(response, "status", "failed")
	response, _ = sjson.SetBytes(response, "error.code", "gemini_no_actionable_output")
	message := "The upstream model ended after reasoning without a reply or tool call."
	if len(items) == 0 {
		// A failed Responses envelope still needs a typed output array. Without
		// it, downstream validation hides the actual empty upstream completion.
		response, _ = sjson.SetRawBytes(response, "output", []byte(`[]`))
		message = "The upstream model ended without a reply or tool call."
	}
	response, _ = sjson.SetBytes(response, "error.message", message)
	response, _ = sjson.SetBytes(response, "error.type", "upstream_response_error")
	response, _ = sjson.SetBytes(response, "error.source", "response_translation")
	response, _ = sjson.SetBytes(response, "error.upstream_finish_reason", finishReason)
	// Request logs may be disabled and gateways may reconstruct error envelopes.
	// Keep terminal diagnosis correlatable without recording any output content.
	log.WithFields(log.Fields{
		"component":              "gemini_responses_terminal",
		"request_id":             logging.GetRequestID(ctx),
		"model":                  model,
		"upstream_finish_reason": finishReason,
		"output_count":           len(items),
		"reasoning_output_count": len(items),
		"error_code":             "gemini_no_actionable_output",
	}).Errorf("Gemini response ended without actionable output: upstream_finish_reason=%q output_count=%d reasoning_output_count=%d error_code=gemini_no_actionable_output", finishReason, len(items), len(items))
	return response, true
}
