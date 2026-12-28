package openai

import (
	"encoding/json"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
)

// A provider's terminal failure is a controller error even when HTTP was 200.
// Otherwise the smart-stream controller commits provisional failed output.
func responsesTerminalError(data []byte) *types.NewAPIError {
	var event struct {
		Type     string          `json:"type"`
		Error    json.RawMessage `json:"error"`
		Response struct {
			Status            string          `json:"status"`
			Error             json.RawMessage `json:"error"`
			IncompleteDetails struct {
				Reason string `json:"reason"`
			} `json:"incomplete_details"`
		} `json:"response"`
	}
	if common.Unmarshal(data, &event) != nil {
		return nil
	}
	failed := event.Type == "error" || event.Type == "response.error" || event.Type == "response.failed" || event.Type == "response.incomplete"
	if event.Type == "response.completed" || event.Type == "response.done" {
		failed = event.Response.Status != "completed"
	}
	if !failed {
		return nil
	}
	for _, raw := range []json.RawMessage{event.Response.Error, event.Error, data} {
		var provider types.OpenAIError
		if common.Unmarshal(raw, &provider) == nil && (provider.Message != "" || provider.Code != nil) {
			return types.WithOpenAIError(provider, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
	}
	message := "Responses stream ended without a successful terminal response"
	if event.Response.IncompleteDetails.Reason != "" {
		message += ": " + event.Response.IncompleteDetails.Reason
	}
	if event.Response.IncompleteDetails.Reason == "content_filter" {
		return types.WithOpenAIError(types.OpenAIError{Type: "content_filter", Code: "content_filter", Message: message}, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	return types.WithOpenAIError(types.OpenAIError{Type: "upstream_protocol_error", Code: "upstream_stream_incomplete", Message: message}, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
}
