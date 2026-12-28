package contextcompact

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
)

// ClientCycle is client-carried history, not a server snapshot or an authority
// for permissions, billing, source eligibility or completed tool execution.
// Its common Items ALWAYS contain a usable readable window, even while native
// compaction has succeeded and common generation has not. No mirror is read.
type ClientCycle struct {
	Version       int                   `json:"version"`
	Scope         ClientHistoryScope    `json:"scope"`
	Boundary      ClientHistoryBoundary `json:"boundary"`
	ID            string                `json:"cycle_id"`
	SourceSHA256  string                `json:"source_sha256"`
	Common        ClientCycleLane       `json:"common"`
	Native        ClientCycleLane       `json:"native"`
	HistoryImages Object                `json:"history_images,omitempty"`
	// TaskIndex and TaskSharedItems are optional client-carried projections.
	// They are authenticated with the cycle but never grant execution or
	// permission authority.
	TaskIndex       []ClientTaskIndex     `json:"task_index,omitempty"`
	ActiveTaskID    string                `json:"active_task_id,omitempty"`
	TaskSharedItems []Object              `json:"task_shared_items,omitempty"`
	ReplayPrefix    []string              `json:"replay_prefix,omitempty"`
	ReplayProfile   string                `json:"replay_profile,omitempty"`
	Accepted        *ClientCycleAccepted  `json:"accepted,omitempty"`
	CommonTerminal  *ClientCommonTerminal `json:"common_terminal,omitempty"`
	NativeRebind    *ClientNativeRebind   `json:"native_rebind,omitempty"`
}

type ClientHistoryScope struct {
	SessionSHA256 string `json:"session_sha256"`
	Branch        string `json:"branch"`
	Epoch         int64  `json:"epoch"`
}

type ClientHistoryBoundary struct {
	ParentCycleID string `json:"parent_cycle_id,omitempty"`
	Revision      int64  `json:"revision"`
	FirstEvent    string `json:"first_event"`
	LastEvent     string `json:"last_event"`
}

type ClientCycleLane struct {
	Status         string   `json:"status"`
	SourceQuality  string   `json:"source_quality,omitempty"`
	DeliverySHA256 string   `json:"delivery_sha256,omitempty"`
	OutputSHA256   string   `json:"output_sha256,omitempty"`
	Model          string   `json:"model,omitempty"`
	Provider       string   `json:"provider,omitempty"`
	NativeDomain   string   `json:"native_domain,omitempty"`
	Items          []Object `json:"items,omitempty"`
}

// A result is correlated to the frozen source, not its arrival time. Callers
// must independently validate the actual provider response, source coverage and
// usage before constructing it. Quality describes material, never fidelity.
type ClientCycleResult struct {
	CycleID, SourceSHA256, DeliverySHA256 string
	SourceQuality, Model, Provider        string
	Items                                 []Object
}

var ErrClientCycleConflict = failure("context_compaction_cycle_conflict", "Client history cycle does not match its frozen source")

// NewClientCycle clones the complete current readable window. A pending common
// lane retains this window until a validated common result replaces it. The
// native lane cannot erase it, including in a GPT-only conversation.
func NewClientCycle(scope ClientHistoryScope, boundary ClientHistoryBoundary, readable []Object, nativeEnabled bool) (ClientCycle, error) {
	var out ClientCycle
	if !validClientScope(scope) || !validClientBoundary(boundary) || !validClientWindow(readable, false) {
		return out, ErrClientCycleConflict
	}
	prepared, archive, err := PrepareHistoryImages(readable, nil)
	if err != nil {
		return out, err
	}
	readable, err = RestoreHistoryImages(prepared, archive)
	if err != nil {
		return out, err
	}
	raw, err := common.Marshal(readable)
	if err != nil || len(raw) > maxCheckpointBytes {
		return out, ErrClientCycleConflict
	}
	var cloned []Object
	if common.DecodeJsonStrict(raw, &cloned) != nil {
		return out, ErrClientCycleConflict
	}
	// Hash the decoded canonical JSON so integer representation cannot change
	// the identity when a client sends the authenticated packet back later.
	out = ClientCycle{Version: 5, Scope: scope, Boundary: boundary, SourceSHA256: clientWindowDigest(cloned)}
	out.ID = out.identity()
	out.Common = ClientCycleLane{Status: "pending", Items: cloned}
	out.Native.Status = "not_requested"
	if nativeEnabled {
		out.Native.Status = "pending"
	}
	return out, nil
}

func (s ClientCycle) identity() string {
	raw, err := common.Marshal([]any{"client-history-cycle-v1", s.Scope, s.Boundary, s.SourceSHA256})
	if err != nil {
		return ""
	}
	return clientBytesDigest(raw)
}

func clientBytesDigest(raw []byte) string {
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

func clientWindowDigest(items []Object) string {
	raw, err := common.Marshal(items)
	if err != nil {
		return ""
	}
	return clientBytesDigest(raw)
}

func validClientDigest(value string) bool {
	raw, err := hex.DecodeString(value)
	return err == nil && len(raw) == sha256.Size && hex.EncodeToString(raw) == value
}

func validClientScope(scope ClientHistoryScope) bool {
	return validClientDigest(scope.SessionSHA256) && scope.Epoch > 0 && len(scope.Branch) <= 256
}

func validClientBoundary(b ClientHistoryBoundary) bool {
	return b.Revision > 0 && b.FirstEvent != "" && b.LastEvent != "" && len(b.FirstEvent) <= 256 && len(b.LastEvent) <= 256 &&
		(b.ParentCycleID == "" || validClientDigest(b.ParentCycleID))
}

func validClientWindow(items []Object, native bool) bool {
	if len(items) == 0 || len(items) > 32768 {
		return false
	}
	hasNative := false
	claudeNative := false
	for index, item := range items {
		if len(item) == 0 || item["type"] == "compaction_trigger" || IsOwned(item) {
			return false
		}
		if !native && hasPrivateClientHistoryState(item, 0) {
			return false
		}
		if item["type"] == "compaction" {
			content, _ := item["encrypted_content"].(string)
			claude := IsClaudeNativeCompaction(item)
			if !native || strings.TrimSpace(content) == "" && !claude || claudeNative || claude && (index != 0 || hasNative) {
				return false
			}
			// A malformed plaintext block must not masquerade as a GPT block.
			if !claude && (item["signature"] != nil || item["content"] != nil) {
				return false
			}
			claudeNative = claude
			hasNative = true
		}
	}
	return !native || hasNative
}

func validClientLane(lane ClientCycleLane, native bool, source string) bool {
	if lane.NativeDomain != "" && (!native || lane.Status != "ready" || !validClientDigest(lane.NativeDomain)) {
		return false
	}
	switch lane.Status {
	case "ready":
		if lane.Model == "" || len(lane.Model) > 128 || len(lane.Provider) > 128 || !validClientDigest(lane.DeliverySHA256) ||
			!validClientDigest(lane.OutputSHA256) || clientWindowDigest(lane.Items) != lane.OutputSHA256 || !validClientWindow(lane.Items, native) {
			return false
		}
		switch lane.SourceQuality {
		case "full_source", "native_plus_delta", "summary_only", "mixed":
			return true
		}
		return false
	case "pending", "failed", "unknown", "not_requested":
		if lane.Model != "" || lane.Provider != "" || lane.DeliverySHA256 != "" || lane.OutputSHA256 != "" || lane.SourceQuality != "" {
			return false
		}
		if native {
			return len(lane.Items) == 0
		}
		return lane.Status != "not_requested" && validClientWindow(lane.Items, false) && clientWindowDigest(lane.Items) == source
	}
	return false
}

func (s ClientCycle) Validate() error {
	commonSource := s.SourceSHA256
	if s.Accepted != nil {
		commonSource = s.Accepted.CommonSourceSHA256
	}
	if s.CommonTerminal != nil {
		commonSource = s.CommonTerminal.CommonSourceSHA256
	}
	if s.Version != 5 || !validClientScope(s.Scope) || !validClientBoundary(s.Boundary) || !validClientDigest(s.SourceSHA256) || s.ID != s.identity() ||
		!validClientLane(s.Common, false, commonSource) || !validClientLane(s.Native, true, s.SourceSHA256) || !validClientAcceptedCycle(s) || !validClientCommonTerminal(s) {
		return ErrClientCycleConflict
	}
	if !validClientTaskIndex(s.TaskIndex, s.ActiveTaskID, s.TaskSharedItems) {
		return ErrClientCycleConflict
	}
	if !validClientReplayProfile(s.ReplayProfile) || len(s.ReplayPrefix) > 32768 {
		return ErrClientCycleConflict
	}
	for _, digest := range s.ReplayPrefix {
		if !validClientDigest(digest) {
			return ErrClientCycleConflict
		}
	}
	if s.NativeRebind != nil {
		if err := s.NativeRebind.ValidateFor(s); err != nil {
			return err
		}
	}
	return nil
}

// WithResult never clears the other lane. An identical completed result is
// idempotent; a different late result cannot overwrite it. An unknown dispatch
// may be reconciled with a validated result, but this API never grants a send.
func (s ClientCycle) WithResult(native bool, result ClientCycleResult) (ClientCycle, error) {
	if s.Validate() != nil || result.CycleID != s.ID || result.SourceSHA256 != s.SourceSHA256 {
		return ClientCycle{}, ErrClientCycleConflict
	}
	raw, err := common.Marshal(result.Items)
	if err != nil || len(raw) > maxCheckpointBytes {
		return ClientCycle{}, ErrClientCycleConflict
	}
	var items []Object
	if common.DecodeJsonStrict(raw, &items) != nil {
		return ClientCycle{}, ErrClientCycleConflict
	}
	if !native {
		prepared, archive, imageErr := PrepareHistoryImages(items, nil)
		if imageErr != nil {
			return ClientCycle{}, imageErr
		}
		items, imageErr = RestoreHistoryImages(prepared, archive)
		if imageErr != nil {
			return ClientCycle{}, imageErr
		}
		if imageErr = RetainsHistoryImages(s.Common.Items, items); imageErr != nil {
			// Legacy v1 packets may have omitted older image payloads. Accept
			// only that exact marked projection, never arbitrary media edits.
			// New common results retain images and expire only file/video bytes.
			if !historicalMediaProjectionValid(s.Common.Items, items) {
				return ClientCycle{}, imageErr
			}
		}
		if !retainsProtectedClientHistory(s.Common.Items, items) {
			return ClientCycle{}, failure("context_compaction_exact_history_changed", "Common compaction must retain exact history and tool records")
		}
	}
	lane := ClientCycleLane{Status: "ready", Items: items, OutputSHA256: clientWindowDigest(items), DeliverySHA256: result.DeliverySHA256,
		SourceQuality: result.SourceQuality, Model: result.Model, Provider: result.Provider}
	if !validClientLane(lane, native, s.SourceSHA256) {
		return ClientCycle{}, ErrClientCycleConflict
	}
	target := &s.Common
	if native {
		target = &s.Native
	}
	if target.Status == "not_requested" {
		return ClientCycle{}, ErrClientCycleConflict
	}
	if target.Status == "ready" && (target.OutputSHA256 != lane.OutputSHA256 || target.DeliverySHA256 != lane.DeliverySHA256 ||
		target.Model != lane.Model || target.Provider != lane.Provider || target.SourceQuality != lane.SourceQuality) {
		return ClientCycle{}, ErrClientCycleConflict
	}
	if native && target.Status == "ready" {
		// Re-observing the identical result cannot erase its separately bound
		// credential proof. WithResult itself grants no new compatibility.
		lane.NativeDomain = target.NativeDomain
	}
	*target = lane
	if s.CommonTerminal != nil && s.Validate() != nil {
		return ClientCycle{}, ErrClientCycleConflict
	}
	return s, nil
}

// WithFailure preserves readable material. Retrying needs the host's existing
// invocation/lease and billing policy, never just changing this status back.
func (s ClientCycle) WithFailure(native, unknown bool) (ClientCycle, error) {
	if s.Validate() != nil {
		return ClientCycle{}, ErrClientCycleConflict
	}
	lane := &s.Common
	if native {
		lane = &s.Native
	}
	if lane.Status == "ready" || lane.Status == "not_requested" {
		return ClientCycle{}, ErrClientCycleConflict
	}
	lane.Status = "failed"
	if unknown {
		lane.Status = "unknown"
	}
	return s, nil
}

// State requires an actual client-save acknowledgement supplied by the host.
// Merely receiving both model responses never means the client has installed it.
func (s ClientCycle) State(clientSaved bool) (string, error) {
	if err := s.Validate(); err != nil {
		return "", err
	}
	if !clientSaved {
		return "uncommitted", nil
	}
	if s.Common.Status == "ready" && s.Native.Status == "ready" {
		return "synced", nil
	}
	if s.Common.Status != "ready" {
		return "common_pending", nil
	}
	if s.Native.Status == "not_requested" {
		return "common_only", nil
	}
	return "native_pending", nil
}

// All non-assistant items, non-text assistant records and recognized exact or
// control-bearing text stay byte-identical and in order. A summary is never a
// substitute for a user instruction, tool call or receipt. The text classifier
// is conservative, not a proof about every unknown natural-language entity.
func retainsProtectedClientHistory(before, after []Object) bool {
	if retainsProtectedClientHistoryVersion(before, after, false) {
		return true
	}
	// Some authenticated older packets carry v1 image omissions. Permit only
	// the exact old media projection, then apply the same text/order/reference
	// protection to every record. Missing images are never reconstructed.
	legacy, err := projectHistoricalMediaVersion(before, historicalMediaKeepRounds, true)
	return err == nil && historicalMediaSequence(legacy) == historicalMediaSequence(after) &&
		retainsProtectedClientHistoryVersion(before, after, true)
}

func retainsProtectedClientHistoryVersion(before, after []Object, legacyMedia bool) bool {
	normalizedBefore, err := projectHistoricalMediaVersion(before, historicalMediaKeepRounds, legacyMedia)
	if err != nil {
		return false
	}
	normalizedAfter, err := projectHistoricalMediaVersion(after, historicalMediaKeepRounds, legacyMedia)
	if err != nil {
		return false
	}
	structural := func(items []Object) []string {
		var identities []string
		for _, item := range items {
			if clientHistoryRecordProtected(item) {
				identities = append(identities, clientWindowDigest([]Object{item}))
			}
		}
		return identities
	}
	oldRecords, newRecords := structural(normalizedBefore), structural(normalizedAfter)
	if len(oldRecords) != len(newRecords) {
		return false
	}
	for i := range oldRecords {
		if oldRecords[i] == "" || oldRecords[i] != newRecords[i] {
			return false
		}
	}
	position := 0
	for index, item := range before {
		protected := clientHistoryRecordProtected(item)
		if !protected {
			text, ok := clientHistoryAssistantText(item)
			protected = !ok || contextsummary.RequiresExactSummaryText(text)
		}
		if !protected {
			continue
		}
		want := clientWindowDigest([]Object{normalizedBefore[index]})
		found := false
		for position < len(normalizedAfter) {
			got := clientWindowDigest([]Object{normalizedAfter[position]})
			position++
			if want != "" && (got == want || validClientCommonSummaryReplacement(item, after[position-1])) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func clientHistoryRecordProtected(item Object) bool {
	_, text := clientHistoryAssistantText(item)
	return !text
}

// Responses represents ordinary assistant prose as output_text arrays. Treat
// those exactly like plain assistant text, without opening images, tools,
// annotations or unknown provider fields to model rewriting. This is only an
// eligibility projection; the precise-text classifier still runs afterward.
func clientHistoryAssistantText(item Object) (string, bool) {
	if item["role"] != "assistant" {
		return "", false
	}
	if kind, _ := item["type"].(string); kind != "" && kind != "message" {
		return "", false
	}
	if value, exists := item["status"]; exists {
		if value != "completed" {
			return "", false
		}
	}
	if value, exists := item["phase"]; exists {
		if value != "final" && value != "final_answer" {
			return "", false
		}
	}
	for key := range item {
		switch key {
		case "type", "role", "content", "id", "status", "phase":
		case "internal_chat_message_metadata_passthrough":
			if !clientAssistantTransportMetadata(item[key]) {
				return "", false
			}
		default:
			return "", false
		}
	}
	if text, ok := item["content"].(string); ok {
		return text, true
	}
	var parts []Object
	switch content := item["content"].(type) {
	case []Object:
		parts = content
	case []any:
		for _, part := range content {
			object, ok := part.(map[string]any)
			if !ok {
				return "", false
			}
			parts = append(parts, object)
		}
	default:
		return "", false
	}
	if len(parts) == 0 {
		return "", false
	}
	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		if part["type"] != "output_text" && part["type"] != "text" {
			return "", false
		}
		text, ok := part["text"].(string)
		if !ok {
			return "", false
		}
		for key, value := range part {
			switch key {
			case "type", "text":
			case "annotations":
				annotations, ok := value.([]any)
				if !ok || len(annotations) != 0 {
					return "", false
				}
			default:
				return "", false
			}
		}
		texts = append(texts, text)
	}
	return strings.Join(texts, "\n"), true
}

// Unknown provider state cannot be promoted into readable common history. The
// fields are protocol keys, not text substrings; quoted user/code data remains
// unchanged. A structural depth bound also prevents unbounded recursive work.
func hasPrivateClientHistoryState(value any, depth int) bool {
	if depth > 48 {
		return true
	}
	switch object := value.(type) {
	case map[string]any:
		for key, child := range object {
			switch key {
			case "encrypted_content", "encrypted_reasoning", "thought_signature", "thoughtSignature", "reasoning_signature":
				if child != nil {
					if text, ok := child.(string); !ok || text != "" {
						return true
					}
				}
			case "signature":
				if object["type"] == "thinking" || object["type"] == "reasoning" {
					if child != nil {
						if text, ok := child.(string); !ok || text != "" {
							return true
						}
					}
				}
			}
			if hasPrivateClientHistoryState(child, depth+1) {
				return true
			}
		}
	case []any:
		for _, child := range object {
			if hasPrivateClientHistoryState(child, depth+1) {
				return true
			}
		}
	case []Object:
		for _, child := range object {
			if hasPrivateClientHistoryState(child, depth+1) {
				return true
			}
		}
	}
	return false
}
