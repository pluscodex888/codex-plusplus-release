package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
	"github.com/tidwall/gjson"
)

const NativeCheckpointCompact = "responses_compact"
const NativeCheckpointTrigger = "responses_trigger"

// This distinguishes absent source evidence from a stale revision, revoked
// lifecycle, invalid witness, or ambiguous binding. Callers may degrade only
// the former after archiving the original history.
var ErrNativeCheckpointBindingNotFound = errors.New("native_checkpoint_binding_not_found")

// Reader support is unconditional. New v3 writes and CPA attachment are an
// explicit deployment opt-in, and the emergency disable always takes priority.
func NativeCheckpointCaptureEnabled() bool {
	return os.Getenv("CONTEXT_SUMMARY_NATIVE_CHECKPOINT_ENABLED") == "1" && os.Getenv("CONTEXT_SUMMARY_NATIVE_CHECKPOINT_DISABLED") != "1"
}

const nativeCheckpointLimit = 8

// Native checkpoints are exact protected history, not summary background. The
// enclosing source cipher binds these bytes to owner/session/branch/revision.
// Producer identifies the accepted relay attempt, not an inferred physical card.
type ContextSummaryNativeCheckpoint struct {
	ScopeSHA256       string                             `json:"scope_sha256"`
	Branch            string                             `json:"branch"`
	Epoch             int64                              `json:"epoch"`
	SourceRevision    int64                              `json:"source_revision"`
	CheckpointSHA256  string                             `json:"checkpoint_sha256"`
	InputSHA256       string                             `json:"input_sha256"`
	ReplacementSHA256 string                             `json:"replacement_sha256"`
	Input             json.RawMessage                    `json:"input"`
	Replacement       json.RawMessage                    `json:"replacement"`
	Source            model.ContextSummarySourceIdentity `json:"source"`
	Producer          NativeCheckpointProducer           `json:"producer"`
	ObservedSources   []NativeCheckpointSourceWitness    `json:"observed_sources,omitempty"`
}

// Witnesses contain identities only; the original message exists once in Input.
// The input hash accounts for the already-known client echo normalization while
// Source remains the actual server-observed completed event identity.
type NativeCheckpointSourceWitness struct {
	InputSHA256 string                             `json:"input_sha256"`
	Source      model.ContextSummarySourceIdentity `json:"source"`
}

type NativeCheckpointProducer struct {
	Kind      string `json:"kind"`
	RequestID string `json:"request_id"`
	AttemptID string `json:"attempt_id"`
	Mode      string `json:"mode"`
}

// This capability is constructed only by the accepted response collector.
type nativeCheckpointCandidate struct {
	replacement json.RawMessage
	producer    NativeCheckpointProducer
}

func nativeDigest(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }
func nativeScope(scope model.ContextSummaryScope) string {
	return nativeDigest([]byte(fmt.Sprintf("%d\x00%s", scope.OwnerUserID, scope.SessionID)))
}

func validContextSummarySourceVersion(bundle ContextSummarySourceBundle) bool {
	return (bundle.Version == "aiot.context-summary.source.v2" && len(bundle.NativeCheckpoints) == 0) ||
		(bundle.Version == "aiot.context-summary.source.v3" && len(bundle.NativeCheckpoints) > 0)
}

func canonicalNativeItems(raw []byte) ([]json.RawMessage, []byte, error) {
	return canonicalNativeItemsWithinLimit(raw, ContextSummaryCompletionMaxItems)
}

func canonicalNativeItemsWithinLimit(raw []byte, maxItems int) ([]json.RawMessage, []byte, error) {
	return canonicalNativeItemsWithBudgets(raw, maxItems, ContextSummaryCompletionMaxBytes)
}

func canonicalNativeItemsWithBudgets(raw []byte, maxItems, maxBytes int) ([]json.RawMessage, []byte, error) {
	if len(raw) == 0 || len(raw) > maxBytes {
		return nil, nil, ErrContextSummaryCompletionInvalid
	}
	var items []json.RawMessage
	if common.DecodeJsonStrict(raw, &items) != nil || len(items) == 0 || len(items) > maxItems {
		return nil, nil, ErrContextSummaryCompletionInvalid
	}
	for i := range items {
		canonical, err := CanonicalContextSummaryItem(items[i])
		if err != nil {
			return nil, nil, err
		}
		items[i] = canonical
	}
	encoded, err := common.Marshal(items)
	if err == nil && len(encoded) > maxBytes {
		return nil, nil, contextsummary.ErrSummaryTooLarge
	}
	return items, encoded, err
}

// A dedicated compact result has no status. Its exact object type is accepted
// only on the dedicated adapter path; ordinary Responses still needs completed.
func nativeCheckpointCompletedItems(body []byte, mode string) ([]json.RawMessage, json.RawMessage, error) {
	if len(body) > ContextSummaryCompletionMaxBytes || common.ValidateJSONNoDuplicateObjectKeys(body) != nil {
		return nil, nil, ErrContextSummaryCompletionInvalid
	}
	var fields map[string]json.RawMessage
	if common.Unmarshal(body, &fields) != nil {
		return nil, nil, ErrContextSummaryCompletionInvalid
	}
	if value := bytes.TrimSpace(fields["error"]); len(value) > 0 && !bytes.Equal(value, []byte("null")) {
		return nil, nil, ErrContextSummaryCompletionInvalid
	}
	var status, object string
	_ = common.Unmarshal(fields["status"], &status)
	_ = common.Unmarshal(fields["object"], &object)
	if mode == NativeCheckpointCompact {
		if object != "response.compaction" || (status != "" && status != "completed") {
			return nil, nil, ErrContextSummaryCompletionInvalid
		}
	} else if mode != NativeCheckpointTrigger || status != "completed" {
		return nil, nil, ErrContextSummaryCompletionInvalid
	}
	items, replacement, err := canonicalNativeItems(fields["output"])
	if err != nil {
		return nil, nil, err
	}
	var checkpoints []json.RawMessage
	for _, item := range items {
		value := gjson.ParseBytes(item)
		if state := value.Get("status"); state.Exists() && state.String() != "completed" {
			return nil, nil, ErrContextSummaryCompletionInvalid
		}
		if value.Get("type").String() == "compaction" {
			if value.Get("encrypted_content").String() == "" {
				return nil, nil, ErrContextSummaryCompletionInvalid
			}
			checkpoints = append(checkpoints, item)
		}
	}
	if len(checkpoints) == 0 && mode == NativeCheckpointTrigger {
		outputs, e := contextSummaryCompletedItems(body, true)
		return outputs, nil, e
	}
	if len(checkpoints) != 1 {
		return nil, nil, ErrContextSummaryCompletionInvalid
	}
	return checkpoints, replacement, nil
}

// ValidateNativeCompactCompletion is a bounded format check, not an authority
// grant. The accepted-attempt collector independently rechecks the same bytes.
func ValidateNativeCompactCompletion(body []byte) error {
	_, _, err := nativeCheckpointCompletedItems(body, NativeCheckpointCompact)
	return err
}

func validateNativeCheckpointBundle(bindings []ContextSummaryNativeCheckpoint, scope model.ContextSummaryScope, branch string, revision int64) error {
	if len(bindings) > nativeCheckpointLimit {
		return ErrContextSummaryCompletionInvalid
	}
	seen := map[string]bool{}
	budget := model.ContextSummaryNativeCheckpointMaxBytes
	for _, binding := range bindings {
		budget -= len(binding.Input) + len(binding.Replacement)
		if budget < 0 {
			return contextsummary.ErrSummaryTooLarge
		}
		if binding.ScopeSHA256 != nativeScope(scope) || binding.Branch != branch || binding.Epoch <= 0 || binding.SourceRevision <= 0 || binding.SourceRevision > revision || seen[binding.CheckpointSHA256] {
			return model.ErrContextSummaryConflict
		}
		seen[binding.CheckpointSHA256] = true
		if binding.Producer.Kind != "accepted_relay_attempt" || binding.Producer.RequestID == "" || binding.Producer.AttemptID == "" || (binding.Producer.Mode != NativeCheckpointCompact && binding.Producer.Mode != NativeCheckpointTrigger) {
			return model.ErrContextSummaryInvalid
		}
		originalItems, original, err := canonicalNativeHistoryItems(binding.Input)
		if err != nil || !bytes.Equal(original, binding.Input) || nativeDigest(original) != binding.InputSHA256 {
			return model.ErrContextSummaryConflict
		}
		if len(binding.ObservedSources) > ContextSummaryCompletionMaxItems {
			return ErrContextSummaryCompletionInvalid
		}
		originalHashes := map[string]bool{}
		for _, item := range originalItems {
			originalHashes[nativeDigest(item)] = true
		}
		witnessHashes := map[string]bool{}
		for _, witness := range binding.ObservedSources {
			if !originalHashes[witness.InputSHA256] || witnessHashes[witness.InputSHA256] || witness.Source.SourceKind != model.ContextSummarySourceAssistant || witness.Source.EventID == "" || len(witness.Source.EventID) > 256 || witness.Source.EventRevision <= 0 || witness.Source.ClassificationRevision <= 0 || len(witness.Source.ContentSHA256) != 64 {
				return model.ErrContextSummaryConflict
			}
			witnessHashes[witness.InputSHA256] = true
		}
		items, replacement, err := canonicalNativeItems(binding.Replacement)
		if err != nil || !bytes.Equal(replacement, binding.Replacement) || nativeDigest(replacement) != binding.ReplacementSHA256 {
			return model.ErrContextSummaryConflict
		}
		found := 0
		for _, item := range items {
			value := gjson.ParseBytes(item)
			if value.Get("type").String() == "compaction" {
				found++
				if value.Get("encrypted_content").String() == "" || nativeDigest([]byte(value.Get("encrypted_content").String())) != binding.CheckpointSHA256 || nativeDigest(item) != binding.Source.ContentSHA256 {
					return model.ErrContextSummaryConflict
				}
			}
		}
		if found != 1 || binding.Source.SourceKind != model.ContextSummarySourceAssistant || binding.Source.EventID == "" || binding.Source.EventRevision <= 0 {
			return model.ErrContextSummaryInvalid
		}
	}
	return nil
}

func nativeCheckpointBinding(scope model.ContextSummaryScope, branch string, epoch, revision int64, input []byte, source ContextSummaryCompletedSource) (ContextSummaryNativeCheckpoint, error) {
	var result ContextSummaryNativeCheckpoint
	if source.nativeCheckpoint == nil {
		return result, ErrContextSummaryCompletionInvalid
	}
	items, original, err := canonicalNativeHistoryItems(input)
	if err != nil {
		return result, err
	}
	// The trigger is a transport command, not conversation history. Keep the
	// original immutable input, removing it only from a restored request copy.
	trigger := false
	for _, item := range items {
		trigger = trigger || gjson.GetBytes(item, "type").String() == "compaction_trigger"
	}
	if source.nativeCheckpoint.producer.Mode == NativeCheckpointTrigger && !trigger {
		return result, model.ErrContextSummaryConflict
	}
	_, replacement, err := canonicalNativeItems(source.nativeCheckpoint.replacement)
	if err != nil {
		return result, err
	}
	result = ContextSummaryNativeCheckpoint{ScopeSHA256: nativeScope(scope), Branch: branch, Epoch: epoch, SourceRevision: revision, CheckpointSHA256: nativeDigest([]byte(gjson.GetBytes(source.CanonicalItem, "encrypted_content").String())), InputSHA256: nativeDigest(original), ReplacementSHA256: nativeDigest(replacement), Input: original, Replacement: replacement, Source: source.Identity, Producer: source.nativeCheckpoint.producer}
	return result, validateNativeCheckpointBundle([]ContextSummaryNativeCheckpoint{result}, scope, branch, revision)
}

func captureNativeCheckpointWitnesses(ctx context.Context, store *model.ContextSummaryStore, scope model.ContextSummaryScope, branch string, epoch int64, input []byte, records map[string]contextsummary.Source, observed map[string]json.RawMessage) ([]NativeCheckpointSourceWitness, error) {
	items, _, err := canonicalNativeHistoryItems(input)
	if err != nil {
		return nil, err
	}
	var candidates []NativeCheckpointSourceWitness
	var identities []model.ContextSummarySourceIdentity
	seen := map[string]bool{}
	for _, item := range items {
		inputHash := nativeDigest(item)
		if seen[inputHash] {
			continue
		}
		seen[inputHash] = true
		canonical := item
		if comparable, e := ContextSummaryHistoryComparableItem(item); e == nil {
			if original, found := observed[string(comparable)]; found {
				canonical = original
			}
		}
		record, found := records[nativeDigest(canonical)]
		if !found {
			continue
		}
		identity := model.ContextSummarySourceIdentity{EventID: record.Ref, EventRevision: record.EventRevision, ContentSHA256: record.ContentSHA256, SourceKind: model.ContextSummarySourceAssistant, ClassificationRevision: record.ClassificationRevision}
		candidates = append(candidates, NativeCheckpointSourceWitness{InputSHA256: inputHash, Source: identity})
		identities = append(identities, identity)
	}
	if len(identities) == 0 {
		return nil, nil
	}
	matched, err := store.MatchCompletedSources(ctx, scope, branch, epoch, identities)
	if err != nil {
		return nil, err
	}
	var witnesses []NativeCheckpointSourceWitness
	for i, valid := range matched {
		if valid {
			witnesses = append(witnesses, candidates[i])
		}
	}
	return witnesses, nil
}

// Drop only bindings not referenced by the current exact history or a retained
// checkpoint's immutable input. Unknown ancestor state remains unrecoverable.
func retainNativeCheckpointClosure(bindings []ContextSummaryNativeCheckpoint, input []json.RawMessage) []ContextSummaryNativeCheckpoint {
	needed := map[string]bool{}
	var scan func([]json.RawMessage)
	scan = func(items []json.RawMessage) {
		for _, item := range items {
			value := gjson.ParseBytes(item)
			if value.Get("type").String() != "compaction" {
				continue
			}
			hash := nativeDigest([]byte(value.Get("encrypted_content").String()))
			if needed[hash] {
				continue
			}
			needed[hash] = true
			for _, binding := range bindings {
				if binding.CheckpointSHA256 == hash {
					var original []json.RawMessage
					if common.Unmarshal(binding.Input, &original) == nil {
						scan(original)
					}
					break
				}
			}
		}
	}
	scan(input)
	var out []ContextSummaryNativeCheckpoint
	for _, binding := range bindings {
		if needed[binding.CheckpointSHA256] {
			out = append(out, binding)
		}
	}
	return out
}

func nativeCompleteTools(items []json.RawMessage) bool {
	calls, outputs := map[string]int{}, map[string]int{}
	for i, item := range items {
		value := gjson.ParseBytes(item)
		kind := value.Get("type").String()
		id := value.Get("call_id").String()
		switch kind {
		case "function_call", "custom_tool_call":
			if !completedHistoryReceipt(items, i, kind, id) {
				return false
			}
			calls[id]++
		case "function_call_output", "custom_tool_call_output":
			outputs[id]++
		}
	}
	for id, count := range outputs {
		if id == "" || count != 1 || calls[id] != 1 {
			return false
		}
	}
	return true
}

// RestoreNativeCheckpointHistory returns an independent exact request view.
// It never rewrites the source, executes tools, manufactures missing history or
// treats the source's protected messages as compression-eligible background.
func RestoreNativeCheckpointHistory(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, input []byte) ([]byte, bool, error) {
	return restoreNativeCheckpointHistory(ctx, store, cipher, scope, branch, snapshot, input, false)
}

func restoreNativeCheckpointHistory(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, input []byte, embeddedSummary bool, portable ...bool) ([]byte, bool, error) {
	if snapshot == nil || store == nil || cipher == nil {
		return input, false, nil
	}
	current, err := store.Metadata(ctx, scope, branch)
	if err != nil {
		return input, false, err
	}
	if current.Revision != snapshot.Revision || current.LifecycleEpoch != snapshot.LifecycleEpoch || current.SourceDigest != snapshot.SourceDigest {
		return input, false, model.ErrContextSummaryConflict
	}
	bundle, err := LoadContextSummarySource(cipher, scope, branch, snapshot)
	if err != nil {
		return input, false, err
	}
	items, _, err := canonicalNativeHistoryItems(input)
	if err != nil {
		return input, false, err
	}
	bundle.NativeCheckpoints, err = resolveNativeCheckpointClosure(ctx, store, cipher, scope, branch, snapshot.LifecycleEpoch, snapshot.Revision, bundle.NativeCheckpoints, items)
	if err != nil {
		return input, false, err
	}
	changed := false
	used := map[string]bool{}
	for depth := 0; depth <= nativeCheckpointLimit; depth++ {
		hasCheckpoint := false
		for _, item := range items {
			hasCheckpoint = hasCheckpoint || gjson.GetBytes(item, "type").String() == "compaction"
		}
		if !hasCheckpoint {
			break
		}
		if depth == nativeCheckpointLimit {
			return input, false, model.ErrContextSummaryConflict
		}
		var matched *ContextSummaryNativeCheckpoint
		prefixLength := 0
		prefixOffset := 0
		checkpointIndex := -1
		if embeddedSummary {
			for i, item := range items {
				if gjson.GetBytes(item, "type").String() == "compaction" {
					if checkpointIndex >= 0 {
						return input, false, model.ErrContextSummaryConflict
					}
					checkpointIndex = i
				}
			}
		}
		for i := range bundle.NativeCheckpoints {
			binding := &bundle.NativeCheckpoints[i]
			var replacement []json.RawMessage
			if common.Unmarshal(binding.Replacement, &replacement) != nil || len(replacement) > len(items) {
				continue
			}
			offsets := []int{0}
			if embeddedSummary {
				for j, item := range replacement {
					if gjson.GetBytes(item, "type").String() != "compaction" {
						continue
					}
					offset := checkpointIndex - j
					if offset < 0 {
						offsets = nil
						break
					}
					offsets = []int{offset}
					for _, prefix := range items[:offset] {
						if !nativeSummaryProtectedMessage(prefix) {
							offsets = nil
							break
						}
					}
					break
				}
			}
			for _, offset := range offsets {
				if offset+len(replacement) > len(items) {
					continue
				}
				equal := true
				for j := range replacement {
					a, e1 := ContextSummaryHistoryComparableItem(replacement[j])
					b, e2 := ContextSummaryHistoryComparableItem(items[offset+j])
					if e1 != nil || e2 != nil || !bytes.Equal(a, b) {
						equal = false
						break
					}
				}
				if equal {
					if matched != nil {
						return input, false, model.ErrContextSummaryConflict
					}
					matched = binding
					prefixLength = len(replacement)
					prefixOffset = offset
				}
			}
		}
		if matched == nil {
			return input, false, errors.Join(model.ErrContextSummaryConflict, ErrNativeCheckpointBindingNotFound)
		}
		if used[matched.CheckpointSHA256] {
			return input, false, model.ErrContextSummaryConflict
		}
		used[matched.CheckpointSHA256] = true
		confirmed, e := store.MatchCompletedSources(ctx, scope, branch, snapshot.LifecycleEpoch, []model.ContextSummarySourceIdentity{matched.Source})
		if e != nil {
			return input, false, e
		}
		if len(confirmed) != 1 || !confirmed[0] {
			return input, false, model.ErrContextSummaryConflict
		}
		var original []json.RawMessage
		if common.Unmarshal(matched.Input, &original) != nil {
			return input, false, model.ErrContextSummaryConflict
		}
		next := make([]json.RawMessage, 0, len(original)+len(items)-prefixLength)
		// Carry current protected messages unchanged at every nested expansion.
		// Include them in the projection prefix so witness indexes stay aligned.
		next = append(next, items[:prefixOffset]...)
		for _, item := range original {
			if gjson.GetBytes(item, "type").String() != "compaction_trigger" {
				next = append(next, item)
			}
		}
		savedInput, e := common.Marshal(next)
		if e != nil {
			return input, false, e
		}
		next = append(next, items[prefixOffset+prefixLength:]...)
		if len(next) > ContextSummaryHistoryMaxItems {
			return input, false, ErrContextSummaryCompletionInvalid
		}
		raw, e := common.Marshal(next)
		if e != nil || len(raw) > model.ContextSummaryNativeCheckpointMaxBytes {
			return input, false, ErrContextSummaryCompletionInvalid
		}
		witnesses := make(map[string]model.ContextSummarySourceIdentity, len(matched.ObservedSources))
		for _, witness := range matched.ObservedSources {
			witnesses[witness.InputSHA256] = witness.Source
		}
		// A portable view retains literal messages from this authenticated exact
		// checkpoint input even when those messages are protected client input,
		// not completed assistant background. Their presence permits removal of
		// separately witnessed opaque reasoning; it grants them no provenance,
		// summary eligibility or execution status. Strict readers are unchanged.
		boundReadable := false
		if len(portable) > 0 && portable[0] {
			for _, item := range original {
				_, readable := completedSourceText(item, true)
				boundReadable = boundReadable || readable || nativeProtectedLiteralText(item)
			}
		}
		projected, _, e := projectCompletedHistoryFromWitnessesWithSummary(ctx, store, scope, branch, snapshot, savedInput, raw, witnesses, boundReadable)
		if e != nil {
			return input, false, e
		}
		if common.Unmarshal(projected, &next) != nil {
			return input, false, ErrContextSummaryCompletionInvalid
		}
		items = next
		changed = true
	}
	if !changed {
		return input, false, nil
	}
	// Cold witnesses may have been archived after this immutable checkpoint
	// was accepted. They become visible only after expansion. Resolve them
	// once against this exact derived view, retaining all normal identity,
	// source revision, readable-context and tool-receipt checks. Strict summary
	// readers and the explicit intermediate gap reader keep their contracts.
	if len(portable) > 0 && portable[0] && !(len(portable) > 1 && portable[1]) {
		hasOpaqueReasoning := false
		for _, item := range items {
			hasOpaqueReasoning = hasOpaqueReasoning || opaqueReasoningItem(gjson.ParseBytes(item))
		}
		if hasOpaqueReasoning {
			expanded, e := common.Marshal(items)
			if e != nil {
				return input, false, e
			}
			projected, _, e := projectNativePortableColdWitnesses(ctx, store, cipher, scope, branch, snapshot, expanded)
			if e != nil {
				return input, false, e
			}
			if common.Unmarshal(projected, &items) != nil {
				return input, false, ErrContextSummaryCompletionInvalid
			}
		}
	}
	if !nativeCompleteTools(items) {
		return input, false, ErrContextSummaryCompletionTools
	}
	// A proven compact mapping does not decrypt a reasoning token or encrypted
	// tool result. Only the existing completed-source projection may remove it.
	for _, item := range items {
		value := gjson.ParseBytes(item)
		for _, field := range []string{"encrypted_content", "encrypted_reasoning"} {
			v := value.Get(field)
			if v.Exists() && v.Type != gjson.Null && (v.Type != gjson.String || v.String() != "") {
				if len(portable) > 1 && portable[1] {
					continue
				} // retained for separate gap qualification
				return input, false, model.ErrContextSummaryConflict
			}
		}
	}
	current, err = store.Metadata(ctx, scope, branch)
	if err != nil {
		return input, false, err
	}
	if current.Revision != snapshot.Revision || current.SourceDigest != snapshot.SourceDigest || current.LifecycleEpoch != snapshot.LifecycleEpoch {
		return input, false, model.ErrContextSummaryConflict
	}
	out, err := common.Marshal(items)
	return out, true, err
}
