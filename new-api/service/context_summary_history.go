package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/tidwall/gjson"
)

// ContextSummaryHistoryDecision describes authenticated supplemental history
// that cannot be reused for the current request. ComparedSource is private
// evidence, never diagnostic log content. It does not authorize its reuse.
type ContextSummaryHistoryDecision struct {
	Reason            string
	SourceRevision    int64
	SourceEpoch       int64
	DifferenceIndexes []int
	ComparedSource    json.RawMessage
}

type ContextSummaryHistoryDecisionObserver func(ContextSummaryHistoryDecision) error

// ProjectContextSummaryHistory replaces only server-observed opaque reasoning
// when the request carries the entire matching recent source, including actual
// completed plaintext. It does not decode ciphertext, expand foreign compact
// checkpoints, invent missing messages, summarize, or execute historical tools.
// Reasoning authorization remains based on completed source records; native
// checkpoint retention and its versioned source format are handled separately.
func ProjectContextSummaryHistory(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, input []byte, observe ...ContextSummaryHistoryDecisionObserver) ([]byte, []int, error) {
	if snapshot == nil || store == nil || cipher == nil || len(input) > ContextSummaryCompletionMaxBytes {
		return input, nil, nil
	}
	current, err := store.Metadata(ctx, scope, branch)
	if err != nil {
		return input, nil, err
	}
	if current.LifecycleEpoch != snapshot.LifecycleEpoch || current.Revision != snapshot.Revision || current.SourceDigest != snapshot.SourceDigest {
		return input, nil, model.ErrContextSummaryConflict
	}
	bundle, err := LoadContextSummarySource(cipher, scope, branch, snapshot)
	if err != nil {
		return input, nil, err
	}
	identities := make(map[string]model.ContextSummarySourceIdentity, len(bundle.Sources))
	for _, record := range bundle.Sources {
		identities[record.ContentSHA256] = model.ContextSummarySourceIdentity{EventID: record.Ref, EventRevision: record.EventRevision, ContentSHA256: record.ContentSHA256, SourceKind: model.ContextSummarySourceAssistant, ClassificationRevision: record.ClassificationRevision}
	}
	// A Responses client may echo a completed reasoning item with transport
	// representation changes (for example, a different empty content array or
	// refreshed encrypted_content) while retaining the same item id.  The raw
	// server-assistant journal must still receive the authenticated source item;
	// otherwise the exact-prefix guard rejects the request before a portable
	// summary can be projected.  Repair only an authenticated reasoning witness
	// and only when every non-opaque field remains identical.  Tool calls,
	// messages, user input, and unknown fields remain strict.
	repaired, changed, err := repairAuthenticatedOpaqueEcho(bundle.Exact, input, identities)
	if err != nil {
		return input, nil, err
	}
	projected, indexes, err := projectCompletedHistoryFromWitnesses(ctx, store, scope, branch, snapshot, bundle.Exact, repaired, identities, observe...)
	if err != nil {
		return input, nil, err
	}
	if changed && len(indexes) == 0 {
		// The canonical source was restored for a same-provider raw echo, but no
		// readable completed segment was eligible for portable projection.
		return projected, nil, nil
	}
	return projected, indexes, nil
}

// ProjectContextSummaryHistoryWithLineage accepts an authenticated owned
// checkpoint's summary binding, not a client-provided summary marker. It only
// substitutes covered background in the saved comparison prefix. Protected
// items, completed reasoning witnesses and tool receipts keep their existing
// exact checks. The current request is never rebuilt from old source data.
func ProjectContextSummaryHistoryWithLineage(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, input []byte, proof *contextcompact.SummaryBinding) ([]byte, []int, error) {
	out, indexes, err := ProjectContextSummaryHistory(ctx, store, cipher, scope, branch, snapshot, input)
	if err != nil || len(indexes) != 0 || proof == nil || snapshot == nil || store == nil || cipher == nil || len(input) > ContextSummaryCompletionMaxBytes {
		return out, indexes, err
	}
	carried, err := CarriedContextSummaryBody(input, proof)
	if err != nil {
		return input, nil, err
	}
	retained, message, err := ResolveContextSummaryLineage(cipher, scope, branch, snapshot, proof, carried)
	if err != nil {
		return input, nil, err
	}
	bundle, err := LoadContextSummarySource(cipher, scope, branch, snapshot)
	if err != nil {
		return input, nil, err
	}
	covered := make(map[string]int, len(retained))
	var coveredIdentities []model.ContextSummarySourceIdentity
	for _, source := range retained {
		if source.ContentSHA256 == "" || !source.VerifiedBackground {
			return input, nil, model.ErrContextSummaryConflict
		}
		// Independent completed events may have identical canonical content.
		// Validate each registry identity and retain its occurrence budget.
		covered[source.ContentSHA256]++
		coveredIdentities = append(coveredIdentities, model.ContextSummarySourceIdentity{EventID: source.Ref, EventRevision: source.EventRevision, ContentSHA256: source.ContentSHA256, SourceKind: model.ContextSummarySourceAssistant, ClassificationRevision: source.ClassificationRevision})
	}
	if err = nativeGapMatchDeclaredSources(ctx, store, scope, branch, snapshot.LifecycleEpoch, coveredIdentities); err != nil {
		return input, nil, err
	}
	var saved []json.RawMessage
	if common.DecodeJsonStrict(bundle.Exact, &saved) != nil || len(saved) == 0 {
		return input, nil, model.ErrContextSummaryInvalid
	}
	messageRaw, err := common.Marshal(message)
	if err != nil {
		return input, nil, err
	}
	// A carried older summary may already be part of the exact source after a
	// later completion. Do not insert it twice when its old source ledger is
	// still retained. Unknown or different summaries are never accepted here.
	_, priorSummaryErr := CarriedContextSummaryBody(bundle.Exact, proof)
	inserted := priorSummaryErr == nil
	comparison := make([]json.RawMessage, 0, len(saved)+1)
	seen := make(map[string]int, len(covered))
	for _, raw := range saved {
		canonical, canonicalErr := CanonicalContextSummaryItem(raw)
		if canonicalErr != nil {
			return input, nil, canonicalErr
		}
		digest := sha256.Sum256(canonical)
		hash := hex.EncodeToString(digest[:])
		if covered[hash] > 0 {
			if seen[hash] >= covered[hash] {
				return input, nil, model.ErrContextSummaryConflict
			}
			seen[hash]++
			if !inserted {
				comparison = append(comparison, messageRaw)
				inserted = true
			}
			continue
		}
		comparison = append(comparison, raw)
	}
	if !inserted {
		return input, nil, model.ErrContextSummaryConflict
	}
	comparisonRaw, err := common.Marshal(comparison)
	if err != nil {
		return input, nil, err
	}
	identities := make(map[string]model.ContextSummarySourceIdentity, len(bundle.Sources))
	for _, source := range bundle.Sources {
		identities[source.ContentSHA256] = model.ContextSummarySourceIdentity{EventID: source.Ref, EventRevision: source.EventRevision, ContentSHA256: source.ContentSHA256, SourceKind: model.ContextSummarySourceAssistant, ClassificationRevision: source.ClassificationRevision}
	}
	// Only this authenticated summary can replace the old plaintext-source
	// requirement. Full protected-prefix comparison and final metadata CAS are
	// still performed by the existing completed-witness projector.
	return projectCompletedHistoryFromWitnessesWithSummary(ctx, store, scope, branch, snapshot, comparisonRaw, input, identities, true)
}

// repairAuthenticatedOpaqueEcho restores a provider-owned reasoning item from
// the encrypted source snapshot when the client changed only its opaque wire
// fields.  The source digest is checked before any repair, so an item id alone
// can never grant trust or allow a caller to replace arbitrary history.
func repairAuthenticatedOpaqueEcho(savedInput, input []byte, sources map[string]model.ContextSummarySourceIdentity) ([]byte, bool, error) {
	var saved, original []json.RawMessage
	if common.DecodeJsonStrict(savedInput, &saved) != nil || common.DecodeJsonStrict(input, &original) != nil || len(saved) == 0 || len(saved) > len(original) {
		return input, false, nil
	}
	witnesses := make(map[string]json.RawMessage)
	ambiguous := make(map[string]bool)
	for _, item := range saved {
		canonical, err := CanonicalContextSummaryItem(item)
		if err != nil {
			return input, false, err
		}
		value := gjson.ParseBytes(canonical)
		if value.Get("type").String() != "reasoning" || value.Get("id").String() == "" || !opaqueReasoningItem(value) {
			continue
		}
		digest := sha256.Sum256(canonical)
		if _, authenticated := sources[hex.EncodeToString(digest[:])]; !authenticated {
			continue
		}
		key := opaqueReasoningEchoKey(value)
		if _, duplicate := witnesses[key]; duplicate || ambiguous[key] {
			// Ambiguous ids must remain a hard mismatch.
			delete(witnesses, key)
			ambiguous[key] = true
			continue
		}
		witnesses[key] = canonical
	}
	if len(witnesses) == 0 {
		return input, false, nil
	}
	repaired := append([]json.RawMessage(nil), original...)
	changed := false
	for index := range repaired {
		canonical, err := CanonicalContextSummaryItem(repaired[index])
		if err != nil {
			return input, false, err
		}
		value := gjson.ParseBytes(canonical)
		if value.Get("type").String() != "reasoning" || value.Get("id").String() == "" {
			continue
		}
		if !opaqueReasoningItem(value) || index >= len(saved) {
			continue
		}
		savedValue := gjson.ParseBytes(saved[index])
		if opaqueReasoningEchoKey(savedValue) != opaqueReasoningEchoKey(value) {
			continue
		}
		witness, exists := witnesses[opaqueReasoningEchoKey(value)]
		if !exists || bytes.Equal(canonical, witness) || !opaqueReasoningEchoFieldsOnly(canonical, witness) {
			continue
		}
		repaired[index] = witness
		changed = true
	}
	if !changed {
		return input, false, nil
	}
	out, err := common.Marshal(repaired)
	if err != nil {
		return input, false, err
	}
	return out, true, nil
}

func opaqueReasoningEchoKey(value gjson.Result) string {
	return value.Get("type").String() + "\x00" + value.Get("id").String()
}

func opaqueReasoningItem(value gjson.Result) bool {
	return value.Get("encrypted_content").String() != "" || value.Get("encrypted_reasoning").String() != ""
}

func opaqueReasoningEchoFieldsOnly(incoming, witness []byte) bool {
	var got, want map[string]json.RawMessage
	if common.Unmarshal(incoming, &got) != nil || common.Unmarshal(witness, &want) != nil {
		return false
	}
	for key := range got {
		if key == "content" || key == "encrypted_content" || key == "encrypted_reasoning" {
			continue
		}
		if !bytes.Equal(got[key], want[key]) {
			return false
		}
	}
	for key := range want {
		if key == "content" || key == "encrypted_content" || key == "encrypted_reasoning" {
			continue
		}
		if !bytes.Equal(got[key], want[key]) {
			return false
		}
	}
	return true
}

// An authenticated completed reasoning item may be echoed without its opaque
// payload. Compare the remaining fields strictly, but never put the omitted
// ciphertext back into the current request. This is distinct from repairing a
// still-opaque same-provider echo above. Missing items, visible edits, unknown
// fields and unregistered ids remain real prefix differences.
func authenticatedOmittedOpaqueEcho(saved, supplied []byte, sources map[string]model.ContextSummarySourceIdentity) bool {
	canonical, err := CanonicalContextSummaryItem(saved)
	if err != nil {
		return false
	}
	witness, current := gjson.ParseBytes(canonical), gjson.ParseBytes(supplied)
	if witness.Get("type").String() != "reasoning" || witness.Get("id").String() == "" ||
		current.Get("type").String() != "reasoning" || current.Get("id").String() != witness.Get("id").String() ||
		!opaqueReasoningItem(witness) || opaqueReasoningItem(current) {
		return false
	}
	// Accept omission only, not arbitrary replacement or a type-changing null.
	for _, field := range []string{"encrypted_content", "encrypted_reasoning"} {
		if current.Get(field).Exists() {
			return false
		}
	}
	digest := sha256.Sum256(canonical)
	if _, known := sources[hex.EncodeToString(digest[:])]; !known {
		return false
	}
	comparable, err := ContextSummaryHistoryComparableItem(canonical)
	if err != nil {
		return false
	}
	var fields map[string]json.RawMessage
	if common.Unmarshal(comparable, &fields) != nil {
		return false
	}
	delete(fields, "encrypted_content")
	delete(fields, "encrypted_reasoning")
	withoutOpaque, err := common.Marshal(fields)
	if err != nil {
		return false
	}
	incoming, err := ContextSummaryHistoryComparableItem(supplied)
	return err == nil && bytes.Equal(withoutOpaque, incoming)
}

// Both recent-history and native-checkpoint recovery use the same completed
// source/receipt checks. Callers must obtain exact history and witnesses from
// the authenticated encrypted source snapshot, never from a client marker.
func projectCompletedHistoryFromWitnesses(ctx context.Context, store *model.ContextSummaryStore, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, savedInput, input []byte, byDigest map[string]model.ContextSummarySourceIdentity, observe ...ContextSummaryHistoryDecisionObserver) ([]byte, []int, error) {
	return projectCompletedHistoryFromWitnessesWithSummary(ctx, store, scope, branch, snapshot, savedInput, input, byDigest, false, observe...)
}

func projectCompletedHistoryFromWitnessesWithSummary(ctx context.Context, store *model.ContextSummaryStore, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, savedInput, input []byte, byDigest map[string]model.ContextSummarySourceIdentity, readableContextBound bool, observe ...ContextSummaryHistoryDecisionObserver) ([]byte, []int, error) {
	var original, saved []json.RawMessage
	if common.DecodeJsonStrict(input, &original) != nil || common.DecodeJsonStrict(savedInput, &saved) != nil || len(saved) == 0 {
		return input, nil, nil
	}
	var differences []int
	for index, item := range saved {
		if index >= len(original) {
			differences = append(differences, index)
			continue
		}
		supplied, suppliedErr := ContextSummaryHistoryComparableItem(original[index])
		comparable, comparisonErr := ContextSummaryHistoryComparableItem(item)
		if suppliedErr != nil || comparisonErr != nil {
			return input, nil, nil
		}
		if !bytes.Equal(comparable, supplied) && !authenticatedOmittedOpaqueEcho(item, original[index], byDigest) {
			differences = append(differences, index)
		}
	}
	if len(differences) > 0 {
		// User edits and shortened input invalidate this supplemental prefix,
		// not the current input. Do not restore any omitted message or tool.
		// A configured observer must durably retain the decision before reuse
		// is skipped. Legacy callers retain their previous no-projection result.
		if len(observe) > 0 && observe[0] != nil && snapshot != nil {
			if err := observe[0](ContextSummaryHistoryDecision{
				Reason:         "current_history_prefix_changed",
				SourceRevision: snapshot.Revision, SourceEpoch: snapshot.LifecycleEpoch,
				DifferenceIndexes: differences,
				ComparedSource:    append(json.RawMessage(nil), savedInput...),
			}); err != nil {
				return input, nil, err
			}
		}
		return input, nil, nil
	}
	var candidates, plaintext []int
	var identities []model.ContextSummarySourceIdentity
	for index, item := range saved {
		canonical, e := CanonicalContextSummaryItem(item)
		if e != nil {
			return input, nil, e
		}
		sum := sha256.Sum256(canonical)
		record, known := byDigest[hex.EncodeToString(sum[:])]
		if !known {
			continue
		}
		value := gjson.ParseBytes(canonical)
		opaque := value.Get("type").String() == "reasoning" && (value.Get("encrypted_content").String() != "" || value.Get("encrypted_reasoning").String() != "")
		_, readable := completedSourceText(canonical, true)
		kind := value.Get("type").String()
		if kind == "function_call" || kind == "custom_tool_call" {
			// Generation completion proves the call's bytes, not its execution.
			// A missing/duplicate/out-of-order receipt cannot authorize recovery.
			if !completedHistoryReceipt(original, index, kind, value.Get("call_id").String()) {
				return input, nil, nil
			}
			readable = true
		}
		if !opaque && !readable {
			continue
		}
		if opaque {
			if !opaqueReasoningItem(gjson.ParseBytes(original[index])) {
				// The client already omitted this payload. It is not a removed
				// fragment and must not be restored or counted as a projection.
				continue
			}
			candidates = append(candidates, index)
		} else {
			plaintext = append(plaintext, len(identities))
		}
		identities = append(identities, record)
	}
	if len(candidates) == 0 || len(plaintext) == 0 && !readableContextBound {
		return input, nil, nil
	}
	// Cold witnesses cover the lifetime conversation, not just the bounded hot
	// snapshot. Verify every page before publishing any projected item; the
	// store's query limit is not a lifetime-history limit.
	if err := nativeGapMatchDeclaredSources(ctx, store, scope, branch, snapshot.LifecycleEpoch, identities); err != nil {
		return input, nil, err
	}
	// Check the source again after event lookup. Reclassification and source
	// replacement must not silently authorize the earlier in-memory snapshot.
	current, err := store.Metadata(ctx, scope, branch)
	if err != nil {
		return input, nil, err
	}
	if current.Revision != snapshot.Revision || current.LifecycleEpoch != snapshot.LifecycleEpoch || current.SourceDigest != snapshot.SourceDigest {
		return input, nil, model.ErrContextSummaryConflict
	}
	projected := append([]json.RawMessage(nil), original...)
	for _, index := range candidates {
		var item map[string]json.RawMessage
		if err = common.Unmarshal(projected[index], &item); err != nil {
			return input, nil, err
		}
		delete(item, "encrypted_content")
		delete(item, "encrypted_reasoning")
		projected[index], err = common.Marshal(item)
		if err != nil {
			return input, nil, err
		}
	}
	// Keep any visible reasoning fields. The normal target converter handles
	// the now-readable item; the exact plaintext history and tool pairs remain.
	out, err := common.Marshal(projected)
	return out, candidates, err
}

func completedHistoryReceipt(items []json.RawMessage, callIndex int, kind, callID string) bool {
	if callID == "" {
		return false
	}
	calls, results := 0, 0
	for index, raw := range items {
		item := gjson.ParseBytes(raw)
		if item.Get("call_id").String() != callID {
			continue
		}
		switch item.Get("type").String() {
		case "function_call", "custom_tool_call":
			calls++
		case "function_call_output", "custom_tool_call_output":
			if index <= callIndex || item.Get("type").String() != kind+"_output" || !item.Get("output").Exists() {
				return false
			}
			if status := item.Get("status"); status.Exists() && status.String() != "completed" {
				return false
			}
			results++
		}
	}
	return calls == 1 && results == 1
}

// ContextSummaryHistoryComparableItem compares a completed server output with
// its client echo. Only transport annotations and empty standard fields are
// optional. IDs, plaintext, tool arguments/results, opaque bytes and unknown
// extensions remain exact. This is not a source-event identity or decryption.
func ContextSummaryHistoryComparableItem(raw []byte) ([]byte, error) {
	canonical, err := CanonicalContextSummaryItem(raw)
	if err != nil {
		return nil, err
	}
	var item map[string]any
	if err = common.DecodeJsonStrict(canonical, &item); err != nil {
		return nil, err
	}
	// The server-assistant canonical journal uses agent_message for an
	// inter-agent turn, while the Responses client echoes that same completed
	// item as a message. Keep the identity strict for every other field and
	// normalize only this known wire-level type projection.
	if item["type"] == "agent_message" {
		item["type"] = "message"
	}
	// The native Responses client echoes turn_id in its passthrough field and
	// omits the mirrored metadata object. Ignore only that exact duplicate;
	// arbitrary metadata or a disagreeing turn remains part of the identity.
	if metadata, ok := item["metadata"].(map[string]any); ok && len(metadata) == 1 {
		if turn, ok := metadata["turn_id"].(string); ok && turn != "" {
			if transport, ok := item["internal_chat_message_metadata_passthrough"].(map[string]any); ok && transport["turn_id"] == turn {
				delete(item, "metadata")
			}
		}
	}
	delete(item, "internal_chat_message_metadata_passthrough")
	if item["status"] == "completed" {
		delete(item, "status")
	}
	if item["type"] == "reasoning" {
		for _, field := range []string{"content", "summary"} {
			if value, present := item[field]; present && emptyHistoryMetadata(value) {
				delete(item, field)
			}
		}
	}
	if parts, ok := item["content"].([]any); ok {
		for _, value := range parts {
			part, ok := value.(map[string]any)
			if !ok || part["type"] != "output_text" {
				continue
			}
			for _, field := range []string{"annotations", "logprobs"} {
				if value, present := part[field]; present && emptyHistoryMetadata(value) {
					delete(part, field)
				}
			}
		}
	}
	return common.Marshal(item)
}

func emptyHistoryMetadata(value any) bool {
	if value == nil {
		return true
	}
	items, ok := value.([]any)
	return ok && len(items) == 0
}

// observedHistoryWitnesses binds an echo comparison to the original exact
// completed identity. Retaining that original representation prevents client
// annotations from erasing provenance on the next successful turn.
func ContextSummaryHistoryWitnesses(bundle *ContextSummarySourceBundle) map[string]json.RawMessage {
	known := make(map[string]bool, len(bundle.Sources))
	for _, record := range bundle.Sources {
		known[record.ContentSHA256] = true
	}
	var items []json.RawMessage
	if common.DecodeJsonStrict(bundle.Exact, &items) != nil {
		return nil
	}
	witnesses := make(map[string]json.RawMessage)
	for _, raw := range items {
		canonical, err := CanonicalContextSummaryItem(raw)
		if err != nil {
			continue
		}
		sum := sha256.Sum256(canonical)
		if !known[hex.EncodeToString(sum[:])] {
			continue
		}
		comparable, err := ContextSummaryHistoryComparableItem(raw)
		if err == nil {
			witnesses[string(comparable)] = canonical
		}
	}
	return witnesses
}
