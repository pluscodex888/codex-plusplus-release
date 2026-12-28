package serverassistant

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/nativehistory"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/privateaudit"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/requesttrace"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/responsescompat"
)

const CompactPath = "/codexpp/server-assistant/responses/compact"

// The assistant permits one 300-second native compact operation. Leave transfer
// and response delivery room instead of canceling it at the old 120-second cap.
const assistantCompactTimeout = 330 * time.Second

// CompactReply is one completed HTTP operation, not a generation turn or a
// replayable handoff. The assistant owns its official login and provider route.
type CompactReply struct {
	Body       []byte
	Headers    http.Header
	StatusCode int
}

// OpenCompact sends only the native compaction JSON and existing service token
// to the selected assistant. It never uses the auth card's model credentials,
// creates a session/turn, follows a redirect, or retries an uncertain send.
func OpenCompact(ctx context.Context, card CardConfig, body []byte) (*CompactReply, error) {
	if !card.Enabled {
		return nil, nil
	}
	if !validHandoffURL(card.URL) {
		return nil, &ReplyError{Code: "server_assistant_destination_invalid", Stage: "configuration", Outcome: "not_started"}
	}
	var input struct {
		Model  string          `json:"model"`
		Input  json.RawMessage `json:"input"`
		Stream bool            `json:"stream"`
	}
	if int64(len(body)) > MaxPartBytes || json.Unmarshal(body, &input) != nil || input.Model == "" || len(input.Input) == 0 || bytes.Equal(input.Input, []byte("null")) || input.Stream {
		return nil, &ReplyError{Code: "server_assistant_compact_input_invalid", Stage: "input", Outcome: "not_started"}
	}
	token := strings.TrimSpace(os.Getenv(ForwardTokenEnv))
	if token == "" {
		token = strings.TrimSpace(os.Getenv(PCForwardTokenEnv))
	}
	if len(token) < 32 || strings.ContainsAny(token, "\r\n") {
		return nil, &ReplyError{Code: "server_assistant_not_configured", Stage: "configuration", Outcome: "not_started", Cause: errors.New("service token is not configured")}
	}
	endpoint, _ := url.Parse(strings.TrimSpace(card.URL))
	endpoint.Path, endpoint.RawPath, endpoint.RawQuery, endpoint.Fragment = CompactPath, "", "", ""
	endpoint.ForceQuery = false
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, assistantCompactTimeout)
	defer cancel()
	// Register the deterministic tool conversion against the authenticated
	// ingress before changing input bytes. The assistant's signed hop binds
	// the projected input; the pool receipt still binds the original ingress.
	derived := nativehistory.DeriveClientDualAttemptInput(ctx, body, func(raw []byte) []byte {
		projected, projectErr := responsescompat.ProjectHistoryForGPT(raw, input.Model)
		if projectErr != nil {
			return nil
		}
		projected, projectErr = responsescompat.ProjectOfficialGPTCompactHistory(projected)
		if projectErr != nil {
			return nil
		}
		return projected
	})
	body, err := responsescompat.ProjectHistoryForGPT(body, input.Model)
	if err != nil {
		return nil, &ReplyError{Code: "server_assistant_compact_input_invalid", Stage: "input", Outcome: "not_started", Cause: err}
	}
	// The official compact endpoint receives the final Responses projection:
	// converted function items use fc_* IDs, while the canonical/raw history
	// remains in its relay-native custom_tool_call form.
	body, err = responsescompat.ProjectOfficialGPTCompactHistory(body)
	if err != nil {
		return nil, &ReplyError{Code: "server_assistant_compact_input_invalid", Stage: "input", Outcome: "not_started", Cause: err}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return nil, &ReplyError{Code: "server_assistant_request_invalid", Stage: "request", Outcome: "not_started", Cause: err}
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	nativeAttempt := nativehistory.PrepareAssistantNative(ctx, body, input.Model, "compact")
	if control := nativeAttempt.Control(body, token); control != "" {
		request.Header.Set(nativehistory.AssistantNativeControlHeader, control)
	}
	requesttrace.Get(ctx).Event("assistant_native_compact_dispatch", map[string]any{"projection_registered": derived, "prepared": nativeAttempt != nil, "control_present": request.Header.Get(nativehistory.AssistantNativeControlHeader) != ""})
	response, err := privateaudit.WrapClient(assistantReplyClient, "cli_proxy_to_server_assistant_compact").Do(request)
	if err != nil {
		return nil, &ReplyError{Code: "server_assistant_compact_dispatch_unknown", Stage: "compact_dispatch", Cause: err}
	}
	defer response.Body.Close()
	if response.ContentLength > MaxPartBytes {
		return nil, &ReplyError{Code: "server_assistant_compact_response_too_large", Stage: "compact_read", Outcome: "accepted"}
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, MaxPartBytes+1))
	if int64(len(data)) > MaxPartBytes {
		return nil, &ReplyError{Code: "server_assistant_compact_response_too_large", Stage: "compact_read", Outcome: "accepted"}
	}
	if err != nil {
		return nil, &ReplyError{Code: "server_assistant_compact_reply_incomplete", Stage: "compact_read", Outcome: "accepted", Cause: err}
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, &ReplyError{Code: "server_assistant_compact_failed", Stage: "compact", Outcome: "accepted", UpstreamStatus: response.StatusCode, UpstreamBody: data, UpstreamHeaders: replyDiagnosticHeaders(response.Header)}
	}
	var checkpoint struct {
		Object string `json:"object"`
	}
	if json.Unmarshal(data, &checkpoint) != nil || checkpoint.Object != "response.compaction" {
		return nil, &ReplyError{Code: "server_assistant_compact_response_invalid", Stage: "compact_read", Outcome: "accepted"}
	}
	proof, accepted := nativeAttempt.AcceptCompleted(response.Header.Get(nativehistory.AssistantNativeProofHeader), nativehistory.Digest(data), "", "")
	requesttrace.Get(ctx).Event("assistant_native_compact_complete", map[string]any{"proof_present": response.Header.Get(nativehistory.AssistantNativeProofHeader) != "", "proof_accepted": accepted, "proof_version": proof.Version})
	headers := replyDiagnosticHeaders(response.Header)
	headers.Set(SelectedHeader, "1")
	return &CompactReply{Body: data, Headers: headers, StatusCode: response.StatusCode}, nil
}
