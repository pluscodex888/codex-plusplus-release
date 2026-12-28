package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
	"github.com/tidwall/gjson"
)

// Only an authenticated existing source permits a native owner to keep its
// original state. Version, scope, missing registry and storage failures never
// produce this sentinel and must not be mistaken for this benign no-gap case.
var ErrNativeHistoryGapSourcePresent = errors.New("native_history_gap_authenticated_source_present")

// An otherwise authenticated snapshot may lag behind the current request.
// An item it has never observed grants no authority to omit that item. The
// optional CPA sidecar may leave the original native request unchanged; direct
// portable destinations still require actual recovery or a qualified gap.
var ErrNativeHistoryGapSourceUnobserved = errors.New("native_history_gap_source_unobserved")

// QualifyNativeHistoryGaps proves a narrow source miss, not destination
// compatibility. The caller must first attempt exact restoration, establish
// that the actual destination needs readable history, and archive the final
// derived request before sending it. This reader never mutates history, renews
// a session, or registers client-provided text as a completed provider source.
func QualifyNativeHistoryGaps(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, input []byte, candidateIndexes []int) ([]responsescompat.NativeHistoryGap, error) {
	return qualifyNativeHistoryGaps(ctx, store, cipher, scope, branch, snapshot, input, candidateIndexes, false, nil)
}

// The caller has independently restored a complete authenticated checkpoint.
// Its preserved exact input can witness an absent completion, but cannot turn
// an unwitnessed reasoning item into a completed source merely by containing it.
func QualifyNativeRestoredHistoryGaps(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, input []byte, candidateIndexes []int, originalInput []byte) ([]responsescompat.NativeHistoryGap, error) {
	return qualifyNativeHistoryGaps(ctx, store, cipher, scope, branch, snapshot, input, candidateIndexes, true, originalInput)
}

func qualifyNativeHistoryGaps(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, input []byte, candidateIndexes []int, restored bool, originalInput []byte, currentInput ...bool) ([]responsescompat.NativeHistoryGap, error) {
	allowUnobserved := len(currentInput) == 1 && currentInput[0] && CurrentNativeGapContinuationEnabled()
	if len(candidateIndexes) == 0 {
		return nil, nil
	}
	if store == nil || cipher == nil || snapshot == nil || len(input) > ContextSummaryCompletionMaxBytes || len(candidateIndexes) > ContextSummaryCompletionMaxItems {
		return nil, model.ErrContextSummaryInvalid
	}
	var original []json.RawMessage
	if common.DecodeJsonStrict(input, &original) != nil || len(original) == 0 || len(original) > ContextSummaryHistoryMaxItems {
		return nil, model.ErrContextSummaryInvalid
	}
	if err := nativeGapSnapshotCurrent(ctx, store, scope, branch, snapshot); err != nil {
		return nil, err
	}
	bundle, err := LoadContextSummarySource(cipher, scope, branch, snapshot)
	if err != nil {
		return nil, err
	}
	if restored || allowUnobserved {
		rootsInput := originalInput
		if !restored {
			rootsInput = input
		}
		roots, _, e := canonicalNativeHistoryItems(rootsInput)
		if e != nil {
			return nil, e
		}
		bundle.NativeCheckpoints, e = resolveNativeCheckpointClosure(ctx, store, cipher, scope, branch, snapshot.LifecycleEpoch, snapshot.Revision, bundle.NativeCheckpoints, roots)
		if e != nil {
			return nil, e
		}
	}
	exact, _, err := canonicalNativeHistoryItems(bundle.Exact)
	if err != nil {
		return nil, err
	}
	exactCounts := make(map[string]int, len(exact))
	for _, item := range exact {
		exactCounts[nativeDigest(item)]++
	}
	// A declared identity which fails the registry check is a conflict. In
	// particular MatchCompletedSources(false) is NOT an absence certificate.
	identities := make([]model.ContextSummarySourceIdentity, 0, len(bundle.Sources))
	completed := make(map[string]bool, len(bundle.Sources))
	var covered map[string]string
	for _, source := range bundle.Sources {
		if exactCounts[source.ContentSHA256] == 0 {
			// A completed background may have been replaced by an authenticated
			// summary while its identity remains in the source ledger. Requiring
			// its raw text here would invalidate every later native candidate.
			// Reuse the normal summary lineage authority, not client prose or an
			// absent source alone, to distinguish that case from a broken bundle.
			if covered == nil {
				covered, err = nativeGapCoveredSources(cipher, scope, branch, snapshot)
				if err != nil {
					return nil, errors.Join(model.ErrContextSummaryConflict, err)
				}
			}
			if covered[source.Ref] != source.ContentSHA256 {
				return nil, model.ErrContextSummaryConflict
			}
		}
		identities = append(identities, model.ContextSummarySourceIdentity{EventID: source.Ref, EventRevision: source.EventRevision, ContentSHA256: source.ContentSHA256, SourceKind: model.ContextSummarySourceAssistant, ClassificationRevision: source.ClassificationRevision})
		completed[source.ContentSHA256] = true
	}
	if err := nativeGapMatchDeclaredSources(ctx, store, scope, branch, snapshot.LifecycleEpoch, identities); err != nil {
		return nil, err
	}
	var boundItems []json.RawMessage
	boundTokens := make(map[string]bool, len(bundle.NativeCheckpoints))
	for _, binding := range bundle.NativeCheckpoints {
		boundTokens[binding.CheckpointSHA256] = true
		declared := []model.ContextSummarySourceIdentity{binding.Source}
		for _, witness := range binding.ObservedSources {
			declared = append(declared, witness.Source)
		}
		if err := nativeGapMatchDeclaredSources(ctx, store, scope, branch, snapshot.LifecycleEpoch, declared); err != nil {
			return nil, err
		}
		witnessed := map[string]bool{}
		for _, witness := range binding.ObservedSources {
			witnessed[witness.InputSHA256] = true
		}
		for part, raw := range []json.RawMessage{binding.Input, binding.Replacement} {
			limit := ContextSummaryCompletionMaxItems
			if part == 0 {
				limit = ContextSummaryHistoryMaxItems
			}
			items, _, err := canonicalNativeItemsWithinLimit(raw, limit)
			if err != nil {
				return nil, err
			}
			for _, item := range items {
				if (restored || allowUnobserved) && part == 0 {
					if restored {
						exactCounts[nativeDigest(item)]++
					}
					if !witnessed[nativeDigest(item)] {
						continue
					}
				}
				boundItems = append(boundItems, item)
			}
		}
	}
	// Hot retention is not an absence certificate. Check only the current
	// indexed cold witnesses before permitting any omission from a restored view.
	if restored || allowUnobserved {
		records, observed, e := nativeCompletedWitnessEvidence(ctx, store, cipher, scope, branch, snapshot.LifecycleEpoch, input, nil, nil)
		if e != nil {
			return nil, e
		}
		for _, item := range observed {
			if _, ok := records[nativeDigest(item)]; ok {
				boundItems = append(boundItems, item)
			}
		}
	}
	var observedItems []json.RawMessage
	for _, item := range exact {
		if completed[nativeDigest(item)] {
			observedItems = append(observedItems, item)
		}
	}
	seen := make(map[int]bool, len(candidateIndexes))
	gaps := make([]responsescompat.NativeHistoryGap, 0, len(candidateIndexes))
	sourcePresent := func() error {
		// This is an early no-gap decision, so it needs the same final fence as
		// the successful absence result. A concurrent epoch is not benign.
		if err := nativeGapSnapshotCurrent(ctx, store, scope, branch, snapshot); err != nil {
			return err
		}
		return errors.Join(model.ErrContextSummaryConflict, ErrNativeHistoryGapSourcePresent)
	}
	for _, index := range candidateIndexes {
		if index < 0 || index >= len(original) || seen[index] || !responsescompat.RecognizedNativeHistoryGapItem(original[index]) {
			return nil, model.ErrContextSummaryInvalid
		}
		seen[index] = true
		item, err := CanonicalContextSummaryItem(original[index])
		if err != nil {
			return nil, err
		}
		digest := nativeDigest(item)
		if exactCounts[digest] == 0 && !allowUnobserved {
			if err := nativeGapSnapshotCurrent(ctx, store, scope, branch, snapshot); err != nil {
				return nil, err
			}
			return nil, errors.Join(model.ErrContextSummaryConflict, ErrNativeHistoryGapSourceUnobserved)
		}
		if completed[digest] && !allowUnobserved {
			return nil, sourcePresent()
		}
		if exactCounts[digest] > 0 {
			exactCounts[digest]--
		}
		value := gjson.ParseBytes(item)
		for _, field := range []string{"encrypted_content", "encrypted_reasoning"} {
			if token := value.Get(field).String(); !allowUnobserved && token != "" && boundTokens[nativeDigest([]byte(token))] {
				return nil, sourcePresent()
			}
		}
		// Strict readers retain existing-binding precedence. Current continuity
		// already attempted restoration; an unusable auxiliary binding cannot
		// veto its archived, explicitly lossy alternative.
		for _, known := range boundItems {
			if !allowUnobserved && nativeGapRelatedItem(item, known) {
				return nil, sourcePresent()
			}
		}
		for _, known := range observedItems {
			if !allowUnobserved && nativeGapRelatedItem(item, known) {
				return nil, sourcePresent()
			}
		}
		reason := "reasoning_completion_absent"
		if value.Get("type").String() == "compaction" {
			reason = "native_checkpoint_binding_absent"
		}
		gaps = append(gaps, responsescompat.NativeHistoryGap{Index: index, ItemSHA256: nativeDigest(original[index]), Reason: reason})
	}
	if err := nativeGapSnapshotCurrent(ctx, store, scope, branch, snapshot); err != nil {
		return nil, err
	}
	return gaps, nil
}

// nativeGapCoveredSources authenticates the published summary and its coverage
// using the same AEAD, source fingerprints and version rules as owned checkpoint
// lineage. These references only explain missing old raw text. They never make
// a native item eligible for omission: candidates still need an exact witness,
// and every declared identity still passes the registry check above.
func nativeGapCoveredSources(cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot) (map[string]string, error) {
	proof, err := ContextSummaryCheckpointBinding(cipher, scope, branch, snapshot)
	if err != nil {
		return nil, err
	}
	retained, _, err := ResolveContextSummaryLineage(cipher, scope, branch, snapshot, proof)
	if err != nil {
		return nil, err
	}
	covered := make(map[string]string, len(retained))
	for _, source := range retained {
		covered[source.Ref] = source.ContentSHA256
	}
	return covered, nil
}

func nativeGapSnapshotCurrent(ctx context.Context, store *model.ContextSummaryStore, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot) error {
	current, err := store.Metadata(ctx, scope, branch)
	if err != nil {
		return err
	}
	if current.ID != snapshot.ID || current.ScopeKey != snapshot.ScopeKey || current.BranchKey != snapshot.BranchKey || current.LifecycleEpoch != snapshot.LifecycleEpoch || current.Revision != snapshot.Revision || current.SourceDigest != snapshot.SourceDigest {
		return model.ErrContextSummaryConflict
	}
	return nil
}

func nativeGapMatchDeclaredSources(ctx context.Context, store *model.ContextSummaryStore, scope model.ContextSummaryScope, branch string, epoch int64, identities []model.ContextSummarySourceIdentity) error {
	for len(identities) > 0 {
		count := min(len(identities), model.ContextSummarySourceEventMaximum)
		matched, err := store.MatchCompletedSources(ctx, scope, branch, epoch, identities[:count])
		if err != nil {
			return err
		}
		if len(matched) != count {
			return model.ErrContextSummaryConflict
		}
		for _, ok := range matched {
			if !ok {
				return model.ErrContextSummaryConflict
			}
		}
		identities = identities[count:]
	}
	return nil
}

func nativeGapRelatedItem(item, known []byte) bool {
	if bytes.Equal(item, known) {
		return true
	}
	a, b := gjson.ParseBytes(item), gjson.ParseBytes(known)
	if a.Get("type").String() != b.Get("type").String() {
		return false
	}
	if id := a.Get("id").String(); id != "" && id == b.Get("id").String() {
		return true
	}
	for _, field := range []string{"encrypted_content", "encrypted_reasoning"} {
		if token := a.Get(field).String(); token != "" && (token == b.Get("encrypted_content").String() || token == b.Get("encrypted_reasoning").String()) {
			return true
		}
	}
	return a.Get("type").String() == "reasoning" && opaqueReasoningEchoFieldsOnly(item, known)
}
