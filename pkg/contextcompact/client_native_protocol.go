package contextcompact

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

type ClientNativeMode string

const (
	ClientNativeStandalone ClientNativeMode = "standalone"
	ClientNativeTrigger    ClientNativeMode = "trigger"
	ClientNativeInline     ClientNativeMode = "inline"
)

// ClientNativeRoute is supplied by the authenticated physical route resolver,
// never from client JSON or a logical model-name prefix. Each protocol requires
// its own verified capability; an inline success does not enable standalone.
type ClientNativeRoute struct {
	GPT                         bool
	Standalone, Trigger, Inline bool
	Model, Provider             string
}

type ClientNativeRequest struct {
	Standalone        bool
	Input             []Object
	ContextManagement json.RawMessage
}

// ClientNativeCapture is a request-local frozen view, not persistent storage.
// Source eligibility, scope/epoch authentication and the relation of readable
// input to an older native lane must already be verified by the host selector.
// This parser establishes no permission, billing owner or model dispatch lease.
type ClientNativeCapture struct {
	mode     ClientNativeMode
	route    ClientNativeRoute
	input    []Object
	readable []Object
	summary  *clientNativeSummarySource
	inline   *clientNativeInlineSource
}

type ClientNativeOnlyItem struct {
	Index  int
	Reason string
}

type ClientNativeWindow struct {
	Mode                                   ClientNativeMode
	Model, Provider                        string
	InputSHA256, ReadableInputSHA256       string
	ResponseSHA256, OutputSHA256           string
	RawResponse                            json.RawMessage
	Output, ReadableOutput, ReadableWindow []Object
	CheckpointIndexes                      []int
	NativeOnly                             []ClientNativeOnlyItem
	UnrepresentedIndexes                   []int
	// When CommonComplete is false the readable lists are partial views, not a
	// replacement checkpoint. The host must retain the original client/native
	// material and keep the ordinary task running, never publish this as full.
	NativeAvailable, CommonComplete bool
	// No per-checkpoint source coverage is inferred from opaque contents. The
	// entire accepted output is kept, even when inline emits several points.
	CoverageBoundary string
}

var ErrClientNativeProtocol = failure("context_compaction_native_protocol", "Native compaction protocol is invalid or not enabled for the actual target")

// PrepareClientNativeCapture returns nil,nil for a normal request without a
// compaction protocol. It never mutates the caller's input or sends a request.
// Unsupported native capability is an optional-lane result: the host retains
// the common lane and continues its ordinary request, rather than retrying it.
func PrepareClientNativeCapture(request ClientNativeRequest, route ClientNativeRoute, readable []Object) (*ClientNativeCapture, error) {
	trigger := false
	for index, item := range request.Input {
		if item["type"] == "compaction_trigger" {
			if trigger || index != len(request.Input)-1 || len(item) != 1 {
				return nil, ErrClientNativeProtocol
			}
			trigger = true
		}
	}
	inline, err := clientNativeInlineRequested(request.ContextManagement)
	if err != nil {
		return nil, err
	}
	count := 0
	for _, requested := range []bool{request.Standalone, trigger, inline} {
		if requested {
			count++
		}
	}
	if count == 0 {
		return nil, nil
	}
	if count != 1 || !route.GPT || strings.TrimSpace(route.Model) == "" || strings.TrimSpace(route.Provider) == "" ||
		len(route.Model) > 128 || len(route.Provider) > 256 || !validClientWindow(readable, false) {
		return nil, ErrClientNativeProtocol
	}
	mode, supported := ClientNativeStandalone, route.Standalone
	if trigger {
		mode, supported = ClientNativeTrigger, route.Trigger
	} else if inline {
		mode, supported = ClientNativeInline, route.Inline
	}
	if !supported || len(request.Input) == 0 {
		return nil, ErrClientNativeProtocol
	}
	input := request.Input
	if trigger {
		input = input[:len(input)-1]
	}
	if len(input) == 0 {
		return nil, ErrClientNativeProtocol
	}
	for _, item := range input {
		if IsOwned(item) {
			return nil, ErrClientNativeProtocol
		}
	}
	inputCopy, err := cloneClientNativeItems(input)
	if err != nil {
		return nil, err
	}
	readableCopy, err := cloneClientNativeItems(readable)
	if err != nil {
		return nil, err
	}
	return &ClientNativeCapture{mode: mode, route: route, input: inputCopy, readable: readableCopy}, nil
}

func clientNativeInlineRequested(raw []byte) (bool, error) {
	if len(raw) == 0 || strings.TrimSpace(string(raw)) == "null" {
		return false, nil
	}
	var entries []Object
	if len(raw) > 64<<10 || common.DecodeJsonStrict(raw, &entries) != nil || entries == nil {
		return false, ErrClientNativeProtocol
	}
	compaction := false
	for _, entry := range entries {
		kind, ok := entry["type"].(string)
		if !ok || kind == "" {
			return false, ErrClientNativeProtocol
		}
		if kind != "compaction" {
			continue
		}
		if compaction {
			return false, ErrClientNativeProtocol
		}
		compaction = true
		if threshold, exists := entry["compact_threshold"]; exists {
			value, ok := threshold.(json.Number)
			if !ok {
				return false, ErrClientNativeProtocol
			}
			integer, err := value.Int64()
			if err != nil || integer <= 0 {
				return false, ErrClientNativeProtocol
			}
		}
	}
	return compaction, nil
}

func cloneClientNativeItems(items []Object) ([]Object, error) {
	raw, err := common.Marshal(items)
	if err != nil || len(raw) > maxCheckpointBytes || len(items) > 32768 {
		return nil, ErrClientNativeProtocol
	}
	var copy []Object
	if common.DecodeJsonStrict(raw, &copy) != nil {
		return nil, ErrClientNativeProtocol
	}
	for _, item := range copy {
		if len(item) == 0 {
			return nil, ErrClientNativeProtocol
		}
	}
	return copy, nil
}

// CollectAccepted consumes only the actual accepted terminal response, after
// the host verifies attempt identity and completion. It does not parse partial
// SSE events, charge usage or infer that a tool call was executed. A completed
// inline response without a checkpoint is valid: the threshold was not reached.
func (capture *ClientNativeCapture) CollectAccepted(raw []byte) (ClientNativeWindow, error) {
	var out ClientNativeWindow
	if capture == nil || len(raw) == 0 || len(raw) > maxCheckpointBytes {
		return out, ErrClientNativeProtocol
	}
	var response Object
	if common.DecodeJsonStrict(raw, &response) != nil || response == nil || response["error"] != nil || response["incomplete_details"] != nil {
		return out, ErrClientNativeProtocol
	}
	object, _ := response["object"].(string)
	status, _ := response["status"].(string)
	if value := response["status"]; value != nil {
		if _, ok := value.(string); !ok {
			return out, ErrClientNativeProtocol
		}
	}
	if capture.mode == ClientNativeStandalone {
		if object != "response.compaction" || (status != "" && status != "completed") {
			return out, ErrClientNativeProtocol
		}
	} else if object != "response" || status != "completed" {
		return out, ErrClientNativeProtocol
	}
	values, ok := response["output"].([]any)
	if !ok || len(values) == 0 {
		return out, ErrClientNativeProtocol
	}
	items := make([]Object, 0, len(values))
	for _, value := range values {
		item, ok := value.(map[string]any)
		if !ok || len(item) == 0 || IsOwned(item) || item["type"] == "compaction_trigger" {
			return out, ErrClientNativeProtocol
		}
		items = append(items, item)
	}
	output, err := cloneClientNativeItems(items)
	if err != nil {
		return out, err
	}
	out = ClientNativeWindow{Mode: capture.mode, Model: capture.route.Model, Provider: capture.route.Provider,
		InputSHA256: clientWindowDigest(capture.input), ReadableInputSHA256: clientWindowDigest(capture.readable),
		ResponseSHA256: clientBytesDigest(raw), OutputSHA256: clientWindowDigest(output), RawResponse: append([]byte(nil), raw...), Output: output,
		CommonComplete: true, CoverageBoundary: "whole_accepted_window"}
	for index, item := range output {
		if item["type"] == "compaction" {
			content, ok := item["encrypted_content"].(string)
			if !ok || strings.TrimSpace(content) == "" {
				return ClientNativeWindow{}, ErrClientNativeProtocol
			}
			out.CheckpointIndexes = append(out.CheckpointIndexes, index)
			out.NativeOnly = append(out.NativeOnly, ClientNativeOnlyItem{Index: index, Reason: "compaction_frozen_source"})
			for key, value := range item {
				if !clientNativeCompactionEnvelopeField(key, value) {
					out.CommonComplete = false
					out.UnrepresentedIndexes = append(out.UnrepresentedIndexes, index)
					break
				}
			}
			continue
		}
		readable, knownPrivate := clientNativeReadableReasoning(item)
		if knownPrivate {
			out.NativeOnly = append(out.NativeOnly, ClientNativeOnlyItem{Index: index, Reason: "private_reasoning_ciphertext"})
			out.ReadableOutput = append(out.ReadableOutput, readable)
		} else if hasPrivateClientHistoryState(item, 0) || !clientNativeKnownReadableItem(item) {
			out.CommonComplete = false
			out.UnrepresentedIndexes = append(out.UnrepresentedIndexes, index)
		} else {
			out.ReadableOutput = append(out.ReadableOutput, item)
		}
	}
	out.NativeAvailable = len(out.CheckpointIndexes) > 0
	if !out.NativeAvailable && capture.mode != ClientNativeInline {
		return ClientNativeWindow{}, ErrClientNativeProtocol
	}
	// Standalone returns a canonical replacement of existing input, not a new
	// assistant turn. Appending those echoed records would duplicate history.
	commonItems := append([]Object(nil), capture.readable...)
	if capture.mode != ClientNativeStandalone {
		commonItems = append(commonItems, out.ReadableOutput...)
	}
	out.ReadableWindow, err = cloneClientNativeItems(commonItems)
	if err != nil {
		return ClientNativeWindow{}, err
	}
	// Independent copies keep a consumer's projection from mutating the native
	// canonical output or a subsequent read of this frozen capture.
	out.ReadableOutput, err = cloneClientNativeItems(out.ReadableOutput)
	return out, err
}

// Official compaction envelopes carry opaque metadata alongside ciphertext.
// These fields describe native state, not an additional readable history item.
// Keep them in Output/RawResponse unchanged; the common view uses frozen input.
// Unknown fields still require an explicit coverage decision.
func clientNativeCompactionEnvelopeField(key string, value any) bool {
	switch key {
	case "type", "id", "encrypted_content":
		return true
	case "metadata", "internal_chat_message_metadata_passthrough":
		if value == nil {
			return true
		}
		_, ok := value.(map[string]any)
		return ok
	default:
		return false
	}
}

func clientNativeKnownReadableItem(item Object) bool {
	kind, _ := item["type"].(string)
	switch kind {
	case "message", "reasoning", "agent_message":
		return true
	case "additional_tools":
		// Native compaction can echo the developer's tool catalog. This is
		// readable request control, not a call or an execution receipt. Keep
		// the entire declaration; the destination owns catalog adaptation.
		if role, exists := item["role"]; exists && role != "developer" {
			return false
		}
		tools, ok := item["tools"].([]any)
		if !ok {
			return false
		}
		for _, tool := range tools {
			if _, ok := tool.(map[string]any); !ok {
				return false
			}
		}
		return true
	case "web_search_call", "file_search_call", "image_generation_call",
		"code_interpreter_call", "mcp_call", "computer_call", "computer_tool_call":
		// These explicit provider-tool families are recognized by the existing
		// Responses DTO/adaptors, pool tool-usage accounting or CPA execution
		// fence. Keep the entire historical object, including an index-only
		// receipt or an in-progress status. This grants neither execution nor
		// a server-body lookup; actual destination compatibility is separate.
		// Callers must still reject private state recursively before using the
		// common view. Never generalize this list to arbitrary *_call kinds.
		return true
	}
	call, result := toolItemKind(kind)
	return call || result
}

// Only this known, independent reasoning envelope has a safe private field to
// omit in the common delivery copy. Its readable summary and all other known
// fields remain exact; arbitrary encrypted fields on tools/messages are gaps.
func clientNativeReadableReasoning(item Object) (Object, bool) {
	if item["type"] != "reasoning" {
		return nil, false
	}
	if content, ok := item["encrypted_content"].(string); !ok || content == "" {
		return nil, false
	}
	for key := range item {
		switch key {
		case "type", "id", "status", "summary", "encrypted_content":
		case "content":
			// The client serializes absent provider reasoning content as null.
			// A non-null payload needs its own readable-content contract.
			if item[key] != nil {
				return nil, false
			}
		case "internal_chat_message_metadata_passthrough":
			if value := item[key]; value != nil {
				if _, ok := value.(map[string]any); !ok {
					return nil, false
				}
			}
		default:
			return nil, false
		}
	}
	for _, key := range []string{"id", "status"} {
		if value := item[key]; value != nil {
			if _, ok := value.(string); !ok {
				return nil, false
			}
		}
	}
	summary, ok := item["summary"].([]any)
	if !ok {
		return nil, false
	}
	for _, value := range summary {
		part, ok := value.(map[string]any)
		if !ok || len(part) != 2 || part["type"] != "summary_text" {
			return nil, false
		}
		if _, ok := part["text"].(string); !ok {
			return nil, false
		}
	}
	projected := make(Object, len(item)-1)
	for key, value := range item {
		if key != "encrypted_content" {
			projected[key] = value
		}
	}
	if hasPrivateClientHistoryState(projected, 0) {
		return nil, false
	}
	return projected, true
}
