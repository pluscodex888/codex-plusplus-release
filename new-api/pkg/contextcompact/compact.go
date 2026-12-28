// Package contextcompact keeps portable, account-bound compaction checkpoints
// independent of any model provider's opaque reasoning or compaction format.
package contextcompact

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

type Object = map[string]any

const (
	checkpointPrefix           = "aiot-compact-v1:"
	checkpointSummaryPrefix    = "aiot-compact-v2:"
	checkpointCompressedPrefix = "aiot-compact-v3:"
	checkpointCarrierPrefix    = "aiot-compact-v4:"
	maxCheckpointBytes         = 16 << 20
)

// Error identifies a compaction failure without exposing history or key bytes.
type Error struct {
	Code    string
	Message string
}

func (e *Error) Error() string { return e.Message }

func failure(code, message string) error { return &Error{Code: code, Message: message} }

// SupportsModel selects explicit conversational families, not unrelated models
// that merely contain a family name or media-generation variants.
func SupportsModel(model string) bool {
	model = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(model)), "-openai-compact")
	supported := false
	for _, family := range []string{"glm-", "deepseek-", "grok-", "gemini-"} {
		if strings.HasPrefix(model, family) && len(model) > len(family) {
			supported = true
			break
		}
	}
	if !supported {
		return false
	}
	for _, part := range strings.FieldsFunc(model, func(r rune) bool { return r == '-' || r == '_' || r == '/' }) {
		switch part {
		case "image", "images", "imagen", "imagine", "video", "audio", "tts", "embedding", "embeddings", "live", "music":
			return false
		}
	}
	return true
}

// Codec needs a stable deployment key, loaded by the host from durable secret
// configuration. A per-process random key would make saved threads unrecoverable.
type Codec struct{ Key []byte }

type checkpoint struct {
	Version        int             `json:"version"`
	Items          []Object        `json:"items"`
	ReplayPrefix   []string        `json:"replay_prefix,omitempty"`
	SummaryBinding *SummaryBinding `json:"summary_binding,omitempty"`
}

// SummaryBinding is authenticated checkpoint metadata, never an instruction or
// a client-provided source classification. The host must match every field to
// its current durable summary before inheriting covered source identities.
type SummaryBinding struct {
	SessionSHA256      string            `json:"session_sha256"`
	Branch             string            `json:"branch"`
	Epoch              int64             `json:"epoch"`
	SourceRevision     int64             `json:"source_revision"`
	SummaryRevision    int64             `json:"summary_revision"`
	SummarySHA256      string            `json:"summary_sha256"`
	SourceFingerprints map[string]string `json:"source_fingerprints"`
}

func EqualSummaryBinding(a, b *SummaryBinding) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	if a.SessionSHA256 != b.SessionSHA256 || a.Branch != b.Branch || a.Epoch != b.Epoch || a.SourceRevision != b.SourceRevision || a.SummaryRevision != b.SummaryRevision || a.SummarySHA256 != b.SummarySHA256 || len(a.SourceFingerprints) != len(b.SourceFingerprints) {
		return false
	}
	for ref, digest := range a.SourceFingerprints {
		if b.SourceFingerprints[ref] != digest {
			return false
		}
	}
	return true
}

// IsOwned distinguishes our checkpoints from native provider compaction items.
// Unknown versions still belong to this namespace and fail explicitly on decode.
func IsOwned(item Object) bool {
	content, _ := item["encrypted_content"].(string)
	return item["type"] == "compaction" && strings.HasPrefix(content, "aiot-compact-")
}

func (c Codec) aead() (cipher.AEAD, error) {
	if len(c.Key) != 32 {
		return nil, failure("context_compaction_key_unavailable", "Compaction requires a persistent 32-byte encryption key")
	}
	block, err := aes.NewCipher(c.Key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func checkpointAAD(userID int) []byte {
	return checkpointVersionAAD(userID, 1)
}

func checkpointVersionAAD(userID, version int) []byte {
	return []byte(fmt.Sprintf("aiopentool:contextcompact:v%d:user:%d", version, userID))
}

// Seal encrypts the entire replacement history. It contains no token/session
// credential, so an account can keep its checkpoint after a login token refresh.
func (c Codec) Seal(userID int, items []Object) (Object, error) {
	return c.SealWithPrefix(userID, items, nil)
}

// SealWithPrefix additionally authenticates the exact ordered user/developer
// prefix which a Responses v2 client replays before the checkpoint. The proof
// covers complete objects, including IDs and repeated occurrences, not text.
func (c Codec) SealWithPrefix(userID int, items, originalPrefix []Object) (Object, error) {
	return c.SealWithSummary(userID, items, originalPrefix, nil)
}

// SealWithSummary keeps optional durable lineage inside authenticated encrypted
// state. Legacy callers and checkpoints have no durable lineage by default.
func (c Codec) SealWithSummary(userID int, items, originalPrefix []Object, binding *SummaryBinding) (Object, error) {
	raw, version, err := checkpointPayload(userID, items, originalPrefix, binding)
	if err != nil {
		return nil, err
	}
	prefix := checkpointPrefix
	if version == 2 {
		prefix = checkpointSummaryPrefix
	}
	return c.sealPayload(userID, version, prefix, raw)
}

// checkpointPayload retains the original v1/v2 logical schemas independently
// of their transport representation. Compression never changes classification,
// replay coverage, lineage or the retained history.
func checkpointPayload(userID int, items, originalPrefix []Object, binding *SummaryBinding) ([]byte, int, error) {
	if userID <= 0 || len(items) == 0 {
		return nil, 0, failure("context_compaction_invalid", "Compaction requires an authenticated account and nonempty history")
	}
	for _, item := range items {
		if item["type"] == "compaction" || item["type"] == "compaction_trigger" {
			return nil, 0, failure("context_compaction_invalid", "Nested or native compaction cannot be sealed as portable history")
		}
	}
	proof := make([]string, 0, len(originalPrefix))
	for _, item := range originalPrefix {
		if !replayPrefixItem(item) {
			return nil, 0, failure("context_compaction_invalid", "Replay proof may only cover original user and developer messages")
		}
		digest, err := replayItemDigest(item)
		if err != nil {
			return nil, 0, err
		}
		proof = append(proof, digest)
	}
	version := 1
	if binding != nil {
		version = 2
	}
	raw, err := common.Marshal(checkpoint{Version: version, Items: coalesceNativeContext(items), ReplayPrefix: proof, SummaryBinding: binding})
	if err != nil {
		return nil, 0, err
	}
	if len(raw) > maxCheckpointBytes {
		return nil, 0, failure("context_compaction_invalid", "Compaction checkpoint exceeds its size limit")
	}
	return raw, version, nil
}

func (c Codec) sealPayload(userID, version int, prefix string, raw []byte) (Object, error) {
	aead, err := c.aead()
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err = io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	wire := aead.Seal(nonce, nonce, raw, checkpointVersionAAD(userID, version))
	return Object{
		"type":              "compaction",
		"id":                "cmp_aiot_" + base64.RawURLEncoding.EncodeToString(nonce),
		"encrypted_content": prefix + base64.RawURLEncoding.EncodeToString(wire),
	}, nil
}

// Expand decrypts only this gateway's checkpoints. Foreign provider items are
// preserved verbatim so a GPT request can continue on its native route. A host
// routing them to a non-native model must reject them explicitly; BuildPlan does.
func (c Codec) Expand(input []Object, userID int) ([]Object, bool, error) {
	hasOwned := false
	for _, item := range input {
		if IsOwned(item) {
			hasOwned = true
			break
		}
	}
	if !hasOwned {
		// Native GPT history is outside this codec's budget and key policy.
		return input, false, nil
	}
	output := make([]Object, 0, len(input))
	var budget ExpansionBudget
	changed := false
	for _, item := range input {
		restored, expanded, covered, err := c.ExpandItemWithPrefix(item, userID, output)
		if err != nil {
			return nil, false, err
		}
		if err = budget.ReplaceTail(covered, restored); err != nil {
			return nil, false, err
		}
		output = append(output[:len(output)-covered], restored...)
		changed = changed || expanded
	}
	raw, err := common.Marshal(output)
	if err != nil {
		return nil, false, err
	}
	if len(raw) > maxCheckpointBytes {
		return nil, false, failure("context_compaction_invalid", "Expanded compaction history exceeds its size limit")
	}
	var cloned []Object
	if err = common.DecodeJsonStrict(raw, &cloned); err != nil {
		return nil, false, err
	}
	return cloned, changed, nil
}

// ExpandItem lets the host discard one unusable checkpoint without weakening
// the codec. Authentication, version, key and size checks remain identical to
// Expand; no plaintext is returned on a failed check.
func (c Codec) ExpandItem(item Object, userID int) ([]Object, bool, error) {
	items, changed, _, err := c.ExpandItemWithPrefix(item, userID, nil)
	return items, changed, err
}

// ExpandItemWithPrefix returns how many immediately preceding objects are
// proven to be client replay already covered by this checkpoint. A partial,
// reordered, changed, non-adjacent or unauthenticated proof removes nothing.
// Objects following the checkpoint are never considered, even if identical.
func (c Codec) ExpandItemWithPrefix(item Object, userID int, preceding []Object) ([]Object, bool, int, error) {
	items, changed, covered, _, err := c.ExpandItemWithSummary(item, userID, preceding)
	return items, changed, covered, err
}

// ExpandItemWithSummary exposes lineage only after the entire checkpoint has
// passed authentication and shape validation. Foreign items carry no proof.
func (c Codec) ExpandItemWithSummary(item Object, userID int, preceding []Object) ([]Object, bool, int, *SummaryBinding, error) {
	if !IsOwned(item) {
		return []Object{item}, false, 0, nil, nil
	}
	if userID <= 0 {
		return nil, false, 0, nil, failure("context_compaction_auth_failed", "Compaction checkpoint does not belong to this account")
	}
	content, _ := item["encrypted_content"].(string)
	version, prefix := 1, checkpointPrefix
	if strings.HasPrefix(content, checkpointSummaryPrefix) {
		version, prefix = 2, checkpointSummaryPrefix
	} else if strings.HasPrefix(content, checkpointCompressedPrefix) {
		version, prefix = 3, checkpointCompressedPrefix
	} else if strings.HasPrefix(content, checkpointCarrierPrefix) {
		version, prefix = 4, checkpointCarrierPrefix
	}
	if !strings.HasPrefix(content, prefix) {
		return nil, false, 0, nil, failure("context_compaction_invalid", "Unsupported gateway compaction checkpoint version")
	}
	encoded := strings.TrimPrefix(content, prefix)
	if len(encoded) > base64.RawURLEncoding.EncodedLen(maxCheckpointBytes+64) {
		return nil, false, 0, nil, failure("context_compaction_invalid", "Compaction checkpoint exceeds its size limit")
	}
	wire, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, false, 0, nil, failure("context_compaction_invalid", "Invalid compaction checkpoint encoding")
	}
	aead, err := c.aead()
	if err != nil {
		return nil, false, 0, nil, err
	}
	if len(wire) < aead.NonceSize()+aead.Overhead() {
		return nil, false, 0, nil, failure("context_compaction_invalid", "Invalid compaction checkpoint length")
	}
	plain, err := aead.Open(nil, wire[:aead.NonceSize()], wire[aead.NonceSize():], checkpointVersionAAD(userID, version))
	if err != nil {
		return nil, false, 0, nil, failure("context_compaction_auth_failed", "Compaction checkpoint is invalid or does not belong to this account")
	}
	if len(plain) > maxCheckpointBytes {
		return nil, false, 0, nil, failure("context_compaction_invalid", "Compaction checkpoint exceeds its size limit")
	}
	if version == 4 {
		state, err := expandNativeCarrierCheckpoint(plain)
		if err != nil {
			return nil, false, 0, nil, err
		}
		return state.Items, true, nativeCarrierReplayCoverage(state.ReplayPrefix, preceding), state.SummaryBinding, nil
	}
	if version == 3 {
		// Authentication above must finish before parsing or decompressing any
		// v3 payload. The inner logical version then uses the unchanged strict
		// v1/v2 validators below; no recursive checkpoint decoding is allowed.
		plain, version, err = expandCompressedCheckpoint(plain)
		if err != nil {
			return nil, false, 0, nil, err
		}
	}
	var state checkpoint
	if version == 1 {
		// Preserve the original strict v1 schema, including rejection of an
		// explicitly null or case-variant unknown binding field.
		var legacy struct {
			Version      int      `json:"version"`
			Items        []Object `json:"items"`
			ReplayPrefix []string `json:"replay_prefix,omitempty"`
		}
		err = common.DecodeJsonStrict(plain, &legacy)
		state.Version, state.Items, state.ReplayPrefix = legacy.Version, legacy.Items, legacy.ReplayPrefix
	} else {
		err = common.DecodeJsonStrict(plain, &state)
	}
	if err != nil || state.Version != version || len(state.Items) == 0 || (version == 2 && state.SummaryBinding == nil) {
		return nil, false, 0, nil, failure("context_compaction_invalid", "Invalid portable compaction history")
	}
	for _, restored := range state.Items {
		if restored["type"] == "compaction" || restored["type"] == "compaction_trigger" {
			return nil, false, 0, nil, failure("context_compaction_invalid", "Nested compaction checkpoints are not portable")
		}
	}
	covered := 0
	if len(state.ReplayPrefix) > 0 && len(preceding) >= len(state.ReplayPrefix) {
		start := len(preceding) - len(state.ReplayPrefix)
		for i, want := range state.ReplayPrefix {
			if !replayPrefixItem(preceding[start+i]) {
				break
			}
			got, digestErr := replayItemDigest(preceding[start+i])
			if digestErr != nil || want != got {
				break
			}
			if i == len(state.ReplayPrefix)-1 {
				covered = len(state.ReplayPrefix)
			}
		}
	}
	return state.Items, true, covered, state.SummaryBinding, nil
}

func replayPrefixItem(item Object) bool {
	kind, _ := item["type"].(string)
	role, _ := item["role"].(string)
	return (kind == "" || kind == "message") && (role == "user" || role == "developer")
}

func replayItemDigest(item Object) (string, error) {
	raw, err := common.Marshal(item)
	if err != nil {
		return "", err
	}
	// Normalize numeric JSON and map ordering exactly as checkpoint decoding
	// does; duplicate object keys may never acquire an authenticated proof.
	var canonical Object
	if err = common.DecodeJsonStrict(raw, &canonical); err != nil {
		return "", err
	}
	raw, err = common.Marshal(canonical)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), nil
}

// Plan separates the content the summarizer may rewrite from original items
// that must survive. Its private selection preserves their original ordering.
type Plan struct {
	SummaryInput   []Object
	SummaryBatches [][]Object
	Retained       []Object
	Skipped        []HistoryDrop
	original       []Object
	keep           []bool
	originalBytes  int
	summaryCount   int
	roundStart     []int
	batchFor       []int
	taskUser       []int
	// Only the private summarizer may omit this duplicate context. Every
	// original system/developer item stays protected in Retained and Preserve.
	omitRetainedConstraints bool
}

// Preserve returns an independent copy of the uncompressed usable history.
// Invalid historical items already reported in Skipped are not reintroduced.
func (p Plan) Preserve() []Object {
	raw, err := common.Marshal(p.original)
	if err != nil {
		return nil
	}
	var out []Object
	if common.DecodeJsonStrict(raw, &out) != nil {
		return nil
	}
	return out
}

// BuildPlan preserves current user/system/developer instructions, the latest 16 items, early
// multimodal items, and every unfinished or cross-boundary tool round.
// It never manufactures a missing tool call or coerces native encrypted state.
func BuildPlan(input []Object) (Plan, error) {
	values := make([]any, len(input))
	for i, item := range input {
		values[i] = item
	}
	return BuildPlanWithAudit(values)
}

// BuildPlanWithAudit tolerates damaged individual history entries. Request
// controls and checkpoint authentication are validated separately by the host.
func BuildPlanWithAudit(input []any) (Plan, error) {
	items, skips, err := recoverPlanInput(input)
	if err != nil {
		return Plan{}, err
	}
	plan, err := buildPlan(items)
	plan.Skipped = skips
	return plan, err
}

func buildPlan(input []Object) (Plan, error) {
	var plan Plan
	raw, err := common.Marshal(input)
	if err != nil {
		return plan, err
	}
	if err = common.DecodeJsonStrict(raw, &plan.original); err != nil {
		return Plan{}, err
	}
	plan.originalBytes = len(raw)
	if len(raw) > maxCheckpointBytes {
		plan.Retained = plan.Preserve()
		return plan, failure("context_compaction_invalid", "Compaction history exceeds its size limit")
	}
	plan.keep = make([]bool, len(input))
	roundStart := make([]int, len(input))
	plan.roundStart = roundStart
	plan.taskUser = make([]int, len(input))
	latestUser := -1
	for i, item := range plan.original {
		if item["role"] == "user" {
			latestUser = i
		}
	}
	start := 0
	afterResult := false
	taskUser := -1
	for i, item := range plan.original {
		kind, _ := item["type"].(string)
		if kind == "compaction" {
			return Plan{}, failure("context_compaction_foreign", "Native compaction state must be expanded by its originating provider before switching models")
		}
		if kind == "compaction_trigger" {
			return Plan{}, failure("context_compaction_invalid", "Compaction trigger must be removed before planning history")
		}
		role, _ := item["role"].(string)
		if role == "user" {
			taskUser = i
		}
		plan.taskUser[i] = taskUser
		call, result := toolItemKind(kind)
		if status, _ := item["status"].(string); call && status != "" && status != "completed" {
			plan.keep[i] = true
		}
		if role == "user" || role == "system" || role == "developer" {
			plan.keep[i] = role != "user" || i == latestUser
			start = i + 1
			afterResult = false
			roundStart[i] = i
			continue
		}
		if afterResult && !result {
			start = i
			afterResult = false
		}
		roundStart[i] = start
		if result {
			afterResult = true
		}
	}
	tail := len(input) - 16
	if tail < 0 {
		tail = 0
	}
	for i := tail; i < len(plan.keep); i++ {
		plan.keep[i] = true
	}
	// Media and unknown native items stay intact. Tool-pair propagation below
	// also retains the calling round when the protected item is a tool result.
	for i, item := range plan.original {
		if hasMedia(item) || !portableItem(item) {
			if user := plan.taskUser[i]; user >= 0 {
				plan.keep[user] = true
			}
			for j := roundStart[i]; j < len(plan.original) && roundStart[j] == roundStart[i]; j++ {
				plan.keep[j] = true
			}
		}
	}
	calls := map[string]int{}
	results := map[string]int{}
	for i, item := range plan.original {
		kind, _ := item["type"].(string)
		call, result := toolItemKind(kind)
		if !call && !result {
			continue
		}
		id, _ := item["call_id"].(string)
		if id == "" {
			return Plan{}, failure("context_compaction_invalid", "Tool history is missing its call identity")
		}
		if call {
			if _, found := calls[id]; found {
				return Plan{}, failure("context_compaction_invalid", "Tool history has an ambiguous call identity")
			}
			calls[id] = i
		} else {
			if _, found := results[id]; found {
				return Plan{}, failure("context_compaction_invalid", "Tool history has duplicate results")
			}
			results[id] = i
		}
	}
	for id, result := range results {
		call, found := calls[id]
		if !found || call >= result {
			return Plan{}, failure("context_compaction_invalid", "Tool result has no preceding call in complete history")
		}
	}
	// Preserve complete assistant rounds, including any DeepSeek reasoning
	// needed for replay; do not expand to the whole long-running user task.
	for changed := true; changed; {
		changed = false
		for id, call := range calls {
			result, complete := results[id]
			if complete && !plan.keep[call] && !plan.keep[result] {
				continue
			}
			status, _ := plan.original[call]["status"].(string)
			if user := plan.taskUser[call]; user >= 0 && (!complete || status != "" && status != "completed") {
				plan.keep[user] = true
			}
			end := len(plan.original)
			if complete {
				end = result + 1
			}
			for j := roundStart[call]; j < end; j++ {
				if !plan.keep[j] {
					plan.keep[j] = true
					changed = true
				}
			}
		}
	}
	var selected []int
	for i, item := range plan.original {
		if plan.keep[i] {
			plan.Retained = append(plan.Retained, item)
		} else {
			plan.summaryCount++
			selected = append(selected, i)
		}
	}
	if plan.summaryCount == 0 {
		return plan, failure("context_compaction_no_reduction", "No completed older tool round can be safely compacted")
	}
	plan.SummaryInput = plan.batchInput(selected)
	plan.SummaryBatches = [][]Object{plan.SummaryInput}
	plan.batchFor = make([]int, len(plan.original))
	for i := range plan.batchFor {
		if plan.keep[i] {
			plan.batchFor[i] = -1
		}
	}
	return plan, nil
}

func portableItem(item Object) bool {
	kind, _ := item["type"].(string)
	if kind == "" || kind == "message" || kind == "reasoning" {
		return true
	}
	call, result := toolItemKind(kind)
	return call || result
}

func toolItemKind(kind string) (bool, bool) {
	switch kind {
	case "function_call", "custom_tool_call", "local_shell_call", "mcp_tool_call":
		return true, false
	case "function_call_output", "custom_tool_call_output", "local_shell_call_output", "mcp_tool_call_output":
		return false, true
	default:
		return false, false
	}
}

func hasMedia(value any) bool {
	switch v := value.(type) {
	case map[string]any:
		kind, _ := v["type"].(string)
		if strings.Contains(kind, "image") || strings.Contains(kind, "audio") || strings.Contains(kind, "video") || kind == "input_file" || kind == "file" {
			return true
		}
		if encrypted, found := v["encrypted_content"]; found && encrypted != nil {
			// Responses serializers retain this optional field as null or ""
			// for readable reasoning. Only actual/unknown provider state pins
			// the complete round; an empty placeholder is not opaque history.
			if text, ok := encrypted.(string); !ok || text != "" {
				return true
			}
		}
		for _, key := range []string{"thought_signature", "thoughtSignature", "signature", "encrypted_reasoning"} {
			if signature, found := v[key]; found && signature != nil {
				return true
			}
		}
		for _, child := range v {
			if hasMedia(child) {
				return true
			}
		}
	case []any:
		for _, child := range v {
			if hasMedia(child) {
				return true
			}
		}
	}
	return false
}

// Finish may only be called after the host verifies a successful terminal
// generation. Partial deltas, reasoning-only output and tool calls are not a
// summary. Failure leaves the original history available to the caller.
func Finish(plan Plan, summary string) ([]Object, error) {
	return FinishSummaries(plan, []string{summary})
}

// FinishSummaries inserts each verified batch summary at its original location.
// The host must verify each generation's terminal status before calling this.
func FinishSummaries(plan Plan, summaries []string) ([]Object, error) {
	if len(plan.original) == 0 || len(plan.keep) != len(plan.original) || plan.summaryCount == 0 {
		return plan.Preserve(), failure("context_compaction_no_reduction", "No completed older tool round can be safely compacted")
	}
	if len(summaries) != len(plan.SummaryBatches) {
		return plan.Preserve(), errors.New("summary count does not match compaction batches")
	}
	for i, summary := range summaries {
		if strings.TrimSpace(summary) == "" {
			return plan.Preserve(), failure("context_compaction_invalid", fmt.Sprintf("Compaction batch %d completed without a nonempty text summary", i))
		}
	}
	output := make([]Object, 0, len(plan.Retained)+len(summaries))
	inserted := make([]bool, len(summaries))
	for i, item := range plan.original {
		if plan.keep[i] {
			output = append(output, item)
			continue
		}
		batch := plan.batchFor[i]
		if batch < 0 || batch >= len(summaries) {
			return plan.Preserve(), errors.New("invalid compaction batch selection")
		}
		if !inserted[batch] {
			output = append(output, Object{"type": "message", "role": "assistant", "content": []any{Object{"type": "output_text", "text": strings.TrimSpace(summaries[batch])}}})
			inserted[batch] = true
		}
	}
	raw, err := common.Marshal(output)
	if err != nil {
		return plan.Preserve(), err
	}
	if len(raw) >= plan.originalBytes {
		return plan.Preserve(), failure("context_compaction_no_reduction", "Compaction summary did not reduce the conversation size")
	}
	var cloned []Object
	if err = common.DecodeJsonStrict(raw, &cloned); err != nil {
		return plan.Preserve(), err
	}
	return cloned, nil
}
