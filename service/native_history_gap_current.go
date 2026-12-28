package service

import (
	"bytes"
	"context"
	"errors"
	"os"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
)

// The continuity policy applies after source capture has been enabled. An exact
// emergency opt-out retains the previous source-observation requirement.
func CurrentNativeGapContinuationEnabled() bool {
	return os.Getenv("CONTEXT_SUMMARY_CURRENT_NATIVE_GAP_CONTINUATION") != "0" && NativeCheckpointCaptureEnabled()
}

// QualifyCurrentNativeHistoryGaps checks recognized current native items against
// both hot and indexed cold sources. A stale supplemental mirror is not the
// authority for current client history. Missing sources may produce an explicitly
// lossy alternative only after the caller attempted restoration and durably
// archived the exact original and projection. A known source that cannot be
// restored into the current request is also optional under the user's current-
// input continuity policy. Existing wire reason names describe the missing usable
// binding/completion in this derived view, not absence of every stored record.
// Identity/version conflicts and storage errors remain ineligible. No current
// client item becomes a completed source or a claim of recovered plaintext.
func QualifyCurrentNativeHistoryGaps(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, input []byte, candidateIndexes []int, restoredOriginal ...[]byte) ([]responsescompat.NativeHistoryGap, error) {
	if len(restoredOriginal) == 1 {
		return qualifyNativeHistoryGaps(ctx, store, cipher, scope, branch, snapshot, input, candidateIndexes, true, restoredOriginal[0], true)
	}
	return qualifyNativeHistoryGaps(ctx, store, cipher, scope, branch, snapshot, input, candidateIndexes, false, nil, true)
}

// RestoreCurrentNativeGapHistory retains independently verified readable pieces
// when an unrelated checkpoint has no binding. The result remains an intermediate
// view: every unresolved opaque item must still be qualified and archived.
func RestoreCurrentNativeGapHistory(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, input []byte) ([]byte, bool, error) {
	out, changed, err := RestoreNativeCheckpointGapHistory(ctx, store, cipher, scope, branch, snapshot, bytes.Clone(input))
	if !CurrentNativeGapContinuationEnabled() || !errors.Is(err, ErrNativeCheckpointBindingNotFound) {
		return out, changed, err
	}
	if err = nativeGapSnapshotCurrent(ctx, store, scope, branch, snapshot); err != nil {
		return input, false, err
	}
	view, bound, err := portableBoundReasoning(ctx, store, cipher, scope, branch, snapshot, bytes.Clone(input))
	if err != nil {
		return input, false, err
	}
	view, indexes, err := projectNativePortableColdWitnesses(ctx, store, cipher, scope, branch, snapshot, view)
	if err != nil {
		return input, false, err
	}
	if err = nativeGapSnapshotCurrent(ctx, store, scope, branch, snapshot); err != nil {
		return input, false, err
	}
	return view, bound || len(indexes) != 0, nil
}
