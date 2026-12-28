package service

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
)

// SmartSessionState is the portable, provider-neutral portion of a smart
// scheduling session. LastResponseID is only a local continuity fence, never
// forwarded to a different model family.
type SmartSessionState struct {
	Items             []json.RawMessage
	Complete          bool
	Revision          uint64
	Updated           time.Time
	LastResponseID    string
	bytes             int
	anchored          bool
	pendingOwner      string
	conflicted        bool
	previousCommitted *SmartSessionState
}

// SmartSessionHistoryError describes a cache representation that cannot be
// trusted. Request preparation skips unavailable history instead of aborting a
// valid current turn; cache conversion still uses this diagnostic internally.
type SmartSessionHistoryError struct{ Reason string }

func (e *SmartSessionHistoryError) Error() string { return "smart session " + e.Reason }

const (
	smartSessionStateTTL    = 24 * time.Hour
	smartSessionMaxBodySize = 2 << 20
	smartSessionCacheBytes  = 128 << 20
	smartSessionCacheCount  = 4096
)

var smartSessionStates = struct {
	sync.Mutex
	items map[string]SmartSessionState
	bytes int
}{items: make(map[string]SmartSessionState)}

// ResetSmartSessionStates is intended for focused tests and controlled
// process-local cache invalidation. Production callers should let TTL cleanup
// reclaim expired sessions.
func ResetSmartSessionStates() {
	smartSessionStates.Lock()
	defer smartSessionStates.Unlock()
	smartSessionStates.items = make(map[string]SmartSessionState)
	smartSessionStates.bytes = 0
}

func getSmartSessionState(sessionKey string) (SmartSessionState, bool) {
	if strings.TrimSpace(sessionKey) == "" {
		return SmartSessionState{}, false
	}
	smartSessionStates.Lock()
	defer smartSessionStates.Unlock()
	cleanupSmartSessionStatesLocked(time.Now())
	state, ok := smartSessionStates.items[sessionKey]
	if !ok {
		return SmartSessionState{}, false
	}
	state.Items = cloneRawItems(state.Items)
	return state, true
}

func cleanupSmartSessionStatesLocked(now time.Time) {
	for key, state := range smartSessionStates.items {
		if now.Sub(state.Updated) > smartSessionStateTTL {
			deleteSmartSessionStateLocked(key)
		}
	}
}

func putSmartSessionStateLocked(sessionKey string, state SmartSessionState) {
	if strings.TrimSpace(sessionKey) == "" {
		return
	}
	// This is a cache budget, not a protocol item limit. Never retain a suffix:
	// that can remove the tool call paired with a later tool result, and must
	// not turn an otherwise valid direct request into a client error.
	deleteSmartSessionStateLocked(sessionKey)
	state.bytes = 2
	for _, item := range state.Items {
		state.bytes += len(item) + 32 // payload plus per-item slice overhead
	}
	if len(state.Items) == 0 || state.bytes > smartSessionMaxBodySize {
		return
	}
	if state.previousCommitted != nil {
		state.bytes += state.previousCommitted.bytes
	}
	for len(smartSessionStates.items) >= smartSessionCacheCount || smartSessionStates.bytes+state.bytes > smartSessionCacheBytes {
		var oldestKey string
		var oldestTime time.Time
		for key, cached := range smartSessionStates.items {
			if oldestKey == "" || cached.Updated.Before(oldestTime) {
				oldestKey, oldestTime = key, cached.Updated
			}
		}
		deleteSmartSessionStateLocked(oldestKey)
	}
	state.Items = cloneRawItems(state.Items)
	state.Updated = time.Now()
	smartSessionStates.items[sessionKey] = state
	smartSessionStates.bytes += state.bytes
}

func deleteSmartSessionStateLocked(sessionKey string) {
	if previous, ok := smartSessionStates.items[sessionKey]; ok {
		smartSessionStates.bytes -= previous.bytes
		delete(smartSessionStates.items, sessionKey)
	}
}

func invalidateSmartSessionState(sessionKey string, requestID ...string) {
	smartSessionStates.Lock()
	defer smartSessionStates.Unlock()
	if len(requestID) > 0 && smartSessionStates.items[sessionKey].pendingOwner != requestID[0] {
		return
	}
	deleteSmartSessionStateLocked(sessionKey)
}

func cloneRawItems(items []json.RawMessage) []json.RawMessage {
	if len(items) == 0 {
		return nil
	}
	copyItems := make([]json.RawMessage, 0, len(items))
	for _, item := range items {
		copyItems = append(copyItems, append(json.RawMessage(nil), item...))
	}
	return copyItems
}

func decodeSmartItems(value json.RawMessage, responses bool) ([]json.RawMessage, error) {
	value = bytes.TrimSpace(value)
	if len(value) == 0 || bytes.Equal(value, []byte("null")) {
		return nil, nil
	}
	var text string
	if common.Unmarshal(value, &text) == nil {
		if !responses {
			return nil, fmt.Errorf("chat history must be an array")
		}
		item, _ := common.Marshal(map[string]any{"type": "message", "role": "user", "content": text})
		return []json.RawMessage{item}, nil
	}
	var array []json.RawMessage
	if err := common.Unmarshal(value, &array); err != nil {
		return nil, fmt.Errorf("smart session history must be an array: %w", err)
	}
	items := make([]json.RawMessage, 0, len(array))
	for _, raw := range array {
		items = append(items, append(json.RawMessage(nil), raw...))
	}
	return items, nil
}

func historyIsComplete(items []json.RawMessage) bool {
	// A tool result is a continuation, not proof of complete history. Require
	// an initial user turn and a prior matching call for every result. Pending
	// calls at the tail are valid: their outputs arrive on the next turn.
	started, assistant := false, false
	calls := make(map[string]string)
	for _, raw := range items {
		var item struct {
			Role       string `json:"role"`
			Type       string `json:"type"`
			CallID     string `json:"call_id"`
			ToolCallID string `json:"tool_call_id"`
			ToolCalls  []struct {
				ID string `json:"id"`
			} `json:"tool_calls"`
		}
		if common.Unmarshal(raw, &item) != nil {
			return false
		}
		if item.Role == "system" || item.Role == "developer" || item.Type == "reasoning" {
			continue
		}
		if !started {
			if item.Role != "user" {
				return false
			}
			started = true
		}
		switch item.Type {
		case "function_call", "custom_tool_call":
			if item.CallID == "" || calls[item.CallID] != "" {
				return false
			}
			calls[item.CallID] = item.Type
			assistant = true
		case "function_call_output", "custom_tool_call_output":
			if calls[item.CallID] != strings.TrimSuffix(item.Type, "_output") {
				return false
			}
			delete(calls, item.CallID)
		}
		if item.Role == "assistant" {
			assistant = true
			for _, call := range item.ToolCalls {
				if call.ID == "" || calls[call.ID] != "" {
					return false
				}
				calls[call.ID] = "function_call"
			}
		}
		if item.Role == "tool" {
			if item.ToolCallID == "" || calls[item.ToolCallID] == "" {
				return false
			}
			delete(calls, item.ToolCallID)
		}
	}
	return started && assistant
}

func rawItemsEqual(left, right []json.RawMessage) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if !bytes.Equal(bytes.TrimSpace(left[i]), bytes.TrimSpace(right[i])) {
			return false
		}
	}
	return true
}

func mergeSmartItems(previous, current []json.RawMessage) []json.RawMessage {
	if len(previous) == 0 {
		return cloneRawItems(current)
	}
	if len(current) >= len(previous) {
		prefix := true
		for i := range previous {
			if !bytes.Equal(bytes.TrimSpace(previous[i]), bytes.TrimSpace(current[i])) {
				prefix = false
				break
			}
		}
		if prefix {
			return cloneRawItems(current)
		}
	}
	if rawItemsEqual(previous, current) {
		return cloneRawItems(previous)
	}
	return append(cloneRawItems(previous), cloneRawItems(current)...)
}

// ObserveSmartSessionRequest records portable request items. A complete
// inline history replaces the previous snapshot; a delta appends to it.
func ObserveSmartSessionRequest(sessionKey string, body []byte, responses bool, requestID ...string) error {
	if strings.TrimSpace(sessionKey) == "" || len(body) == 0 {
		return nil
	}
	if len(body) > smartSessionMaxBodySize {
		invalidateSmartSessionState(sessionKey)
		return nil
	}
	var source map[string]json.RawMessage
	if err := common.Unmarshal(body, &source); err != nil {
		return err
	}
	field := "messages"
	if responses {
		field = "input"
	}
	items, err := decodeSmartItems(source[field], responses)
	if err != nil || len(items) == 0 {
		return err
	}
	items, err = canonicalSmartSessionItems(items, responses)
	if err != nil {
		// An optional cache conversion cannot reject a valid direct request.
		invalidateSmartSessionState(sessionKey)
		return nil
	}
	smartSessionStates.Lock()
	defer smartSessionStates.Unlock()
	cleanupSmartSessionStatesLocked(time.Now())
	state := smartSessionStates.items[sessionKey]
	owner := ""
	if len(requestID) > 0 {
		owner = requestID[0]
	}
	if owner != "" && state.pendingOwner != "" && state.pendingOwner != owner {
		state.conflicted = true
	}
	if owner != "" && state.pendingOwner == "" && state.Complete {
		committed := state
		committed.previousCommitted = nil
		state.previousCommitted = &committed
	}
	state.pendingOwner = owner
	if !responses || !smartSessionHasOpaqueState(source) || historyIsComplete(items) {
		// Chat messages and Responses without continuation are authoritative
		// inline histories, including an intentionally restarted conversation.
		state.Items = cloneRawItems(items)
		state.LastResponseID = ""
		state.anchored = true
	} else {
		state.Items = mergeSmartItems(state.Items, items)
	}
	state.Complete = state.anchored && !state.conflicted && historyIsComplete(state.Items)
	state.Revision++
	putSmartSessionStateLocked(sessionKey, state)
	return nil
}

// RecordSmartSessionResponse appends a canonical assistant/tool result from a
// buffered Responses or Chat response. It intentionally accepts only the
// response payload, never provider headers or credentials.
func RecordSmartSessionResponse(sessionKey string, body []byte, responses bool, requestID ...string) error {
	if strings.TrimSpace(sessionKey) == "" || len(body) == 0 {
		return nil
	}
	if len(body) > smartSessionMaxBodySize {
		invalidateSmartSessionState(sessionKey, requestID...)
		return nil
	}
	var source map[string]json.RawMessage
	if err := common.Unmarshal(body, &source); err != nil {
		return err
	}
	var items []json.RawMessage
	if responses {
		var status string
		if common.Unmarshal(source["status"], &status) != nil || status != "completed" {
			return nil
		}
		// A contradictory completed/error envelope is not a committed response.
		// Leave the pending owner intact so normal failure cleanup can restore
		// the previous committed history instead of anchoring partial output.
		if detail := strings.TrimSpace(string(source["error"])); detail != "" && detail != "null" {
			return nil
		}
		if err := common.Unmarshal(source["output"], &items); err != nil {
			return nil
		}
	} else {
		var choices []struct {
			Message      json.RawMessage `json:"message"`
			FinishReason string          `json:"finish_reason"`
		}
		if err := common.Unmarshal(source["choices"], &choices); err != nil || len(choices) == 0 || len(choices[0].Message) == 0 {
			return nil
		}
		switch choices[0].FinishReason {
		case "stop", "tool_calls", "function_call":
		default:
			return nil
		}
		items = []json.RawMessage{choices[0].Message}
	}
	if len(items) == 0 {
		return nil
	}
	items, err := canonicalSmartSessionItems(items, responses)
	if err != nil {
		invalidateSmartSessionState(sessionKey, requestID...)
		return err
	}
	smartSessionStates.Lock()
	defer smartSessionStates.Unlock()
	cleanupSmartSessionStatesLocked(time.Now())
	state, ok := smartSessionStates.items[sessionKey]
	if !ok {
		return nil
	}
	if len(requestID) > 0 && requestID[0] != state.pendingOwner {
		return nil
	}
	if state.conflicted {
		deleteSmartSessionStateLocked(sessionKey)
		return nil
	}
	var responseID string
	_ = common.Unmarshal(source["id"], &responseID)
	if responseID != "" && responseID == state.LastResponseID {
		return nil
	}
	state.Items = append(cloneRawItems(state.Items), cloneRawItems(items)...)
	state.Complete = state.anchored && historyIsComplete(state.Items)
	state.LastResponseID = responseID
	state.pendingOwner = ""
	state.previousCommitted = nil
	state.Revision++
	putSmartSessionStateLocked(sessionKey, state)
	return nil
}

// FinishSmartSessionRequest releases the pending owner on all terminal paths,
// including upstream errors where no successful response is recorded.
func FinishSmartSessionRequest(sessionKey, requestID string) {
	smartSessionStates.Lock()
	defer smartSessionStates.Unlock()
	state, ok := smartSessionStates.items[sessionKey]
	if ok && requestID != "" && state.pendingOwner == requestID {
		// A failed attempt must not destroy the parent needed to retry its
		// previous_response_id. Only successfully committed output replaces it.
		if !state.conflicted && state.previousCommitted != nil {
			putSmartSessionStateLocked(sessionKey, *state.previousCommitted)
		} else {
			deleteSmartSessionStateLocked(sessionKey)
		}
	}
}

// PrepareSmartSessionRequest expands a provider continuation into portable
// inline history. Missing or unusable history is omitted, not fabricated.
// Callers with request context should use the audited variant below.
func PrepareSmartSessionRequest(sessionKey string, body []byte, responses bool) ([]byte, bool, error) {
	out, changed, _, err := PrepareSmartSessionRequestWithAudit(sessionKey, body, responses)
	return out, changed, err
}

// PrepareSmartSessionRequestWithAudit keeps current request controls and valid
// inline messages when a portable continuation cannot be reconstructed. Only a
// verified, same-session committed snapshot may supply missing messages. The
// caller logs request/model identity and sanitized removed history diagnostics.
func PrepareSmartSessionRequestWithAudit(sessionKey string, body []byte, responses bool) ([]byte, bool, []responsescompat.HistoryDrop, error) {
	if strings.TrimSpace(sessionKey) == "" || !responses || len(body) == 0 {
		return body, false, nil, nil
	}
	// Validate request controls against the original bytes before decoding a
	// map can collapse duplicate keys. Do not use the cleaned delta until its
	// available parent has been merged: its tool calls may live in that parent.
	checked, initialDrops, err := responsescompat.RecoverHistoryWithAudit(body)
	if err != nil {
		return nil, false, nil, err
	}
	var source map[string]json.RawMessage
	if err := common.Unmarshal(body, &source); err != nil {
		return nil, false, nil, err
	}
	var model string
	_ = common.Unmarshal(source["model"], &model)
	if source == nil {
		return nil, false, nil, fmt.Errorf("smart session request must be an object")
	}
	if !smartSessionHasOpaqueState(source) {
		return checked, !bytes.Equal(checked, body), initialDrops, nil
	}
	current, err := decodeSmartItems(source["input"], true)
	if err != nil {
		return nil, false, nil, err
	}
	state, ok := getSmartSessionState(sessionKey)
	fullInline := historyIsComplete(current)
	var previousID string
	_ = common.Unmarshal(source["previous_response_id"], &previousID)
	if ok && previousID != "" && previousID == state.LastResponseID && !smartItemsHavePrefix(current, state.Items) {
		// A new user turn followed by an assistant prefill is still a delta.
		// Only an actual prefix match proves that this contains the parent.
		fullInline = false
	}
	var drops []responsescompat.HistoryDrop
	if fullInline {
		state.Items = cloneRawItems(current)
	} else {
		reason := ""
		switch {
		case !ok || len(state.Items) == 0:
			reason = "smart_session_history_unavailable"
		case state.pendingOwner != "" || state.conflicted:
			reason = "smart_session_history_pending_or_conflicted"
		case !state.Complete:
			reason = "smart_session_history_incomplete"
		case previousID != "" && state.LastResponseID != "" && previousID != state.LastResponseID:
			reason = "smart_session_history_response_mismatch"
		}
		if reason == "" {
			state.Items = append(cloneRawItems(state.Items), cloneRawItems(current)...)
		} else {
			// Lack of a local cache is not proof that official provider state has
			// expired. Preserve its valid delta for that provider; a non-GPT
			// fallback must separately project the request for its target model.
			name := strings.ToLower(strings.TrimSpace(model))
			portableOnly := strings.HasPrefix(name, "glm-") || strings.HasPrefix(name, "deepseek") || strings.HasPrefix(name, "grok-") || strings.HasPrefix(name, "gemini-")
			serverWebParent := strings.HasPrefix(previousID, "resp_newapi_")
			if !portableOnly || serverWebParent {
				owner := "provider"
				if serverWebParent {
					// The durable server-web receipt is independent of this cache.
					// Its owner must get a chance to restore it before it is dropped.
					owner = "server_web"
				}
				drops = append(drops, responsescompat.HistoryDrop{Index: -1, Type: "smart_session_cache", Reason: reason + "_" + owner + "_continuation_retained", Body: common.NewHistoryDiagnostic(nil, "smart_session_cache_unavailable")})
				drops = append(drops, initialDrops...)
				return checked, !bytes.Equal(checked, body), drops, nil
			}
			drops = append(drops, responsescompat.HistoryDrop{Index: -1, Type: "smart_session_cache", Reason: reason, Body: common.NewHistoryDiagnostic(nil, "smart_session_cache_unavailable")})
			state.Items = cloneRawItems(current)
		}
	}
	encodedItems, err := common.Marshal(state.Items)
	if err != nil {
		return nil, false, drops, err
	}
	source["input"] = encodedItems
	for _, key := range []string{"previous_response_id", "conversation", "prompt", "context_management"} {
		delete(source, key)
	}
	// Preparing remains read-only. Clean only after merging, so a valid delta
	// tool result can still find the call stored in its committed parent.
	out, err := common.Marshal(source)
	if err != nil {
		return nil, false, drops, err
	}
	out, repairs, err := responsescompat.RecoverHistoryWithAudit(out)
	drops = append(drops, repairs...)
	return out, true, drops, err
}

// Cache one Responses schema even when the client used Chat. Use the same
// converter as live requests, keeping system/developer messages in place.
func canonicalSmartSessionItems(items []json.RawMessage, responses bool) ([]json.RawMessage, error) {
	if responses {
		return items, nil
	}
	result := make([]json.RawMessage, 0, len(items))
	for _, raw := range items {
		var message dto.Message
		if err := common.Unmarshal(raw, &message); err != nil {
			return nil, err
		}
		// The compatibility converter has best-effort branches for file/audio/
		// video and unknown parts. Those may keep only the type. Such a result
		// must never be certified as a complete portable session snapshot.
		if message.Role != "tool" && message.Content != nil && !message.IsStringContent() {
			var rawParts struct {
				Content []struct {
					Type string `json:"type"`
				} `json:"content"`
			}
			if err := common.Unmarshal(raw, &rawParts); err != nil {
				return nil, &SmartSessionHistoryError{Reason: "cannot cache malformed Chat content"}
			}
			for _, part := range rawParts.Content {
				switch part.Type {
				case dto.ContentTypeText, dto.ContentTypeImageURL, dto.ContentTypeInputImage:
				default:
					return nil, &SmartSessionHistoryError{Reason: "cannot cache unsupported Chat content type " + part.Type}
				}
			}
		}
		if message.Role == "system" || message.Role == "developer" {
			result = append(result, raw)
			continue
		}
		converted, err := ChatCompletionsRequestToResponsesRequest(&dto.GeneralOpenAIRequest{
			Model: "canonical-session", Messages: []dto.Message{message},
		})
		if err != nil {
			return nil, err
		}
		convertedItems, err := decodeSmartItems(converted.Input, true)
		if err != nil {
			return nil, err
		}
		result = append(result, convertedItems...)
	}
	return result, nil
}

func smartItemsHavePrefix(items, prefix []json.RawMessage) bool {
	if len(prefix) == 0 || len(items) < len(prefix) {
		return false
	}
	for i := range prefix {
		if bytes.Equal(bytes.TrimSpace(items[i]), bytes.TrimSpace(prefix[i])) {
			continue
		}
		var left, right any
		if common.Unmarshal(items[i], &left) != nil || common.Unmarshal(prefix[i], &right) != nil || !reflect.DeepEqual(left, right) {
			return false
		}
	}
	return true
}

func smartSessionHasOpaqueState(source map[string]json.RawMessage) bool {
	for _, key := range []string{"previous_response_id", "conversation", "prompt", "context_management"} {
		raw := bytes.TrimSpace(source[key])
		if len(raw) > 0 && !bytes.Equal(raw, []byte("null")) && !bytes.Equal(raw, []byte(`""`)) {
			return true
		}
	}
	return false
}
