package service

import (
	"context"
	"encoding/json"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
)

// Preserve accepted output independently of the optional snapshot publication.
// Only a confirmed newer revision in the same live epoch qualifies; arbitrary
// conflicts and uncertain database writes must not be retried as source loss.
func archiveConcurrentCompletedSources(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, epoch, dispatchedRevision int64, input []byte, sources []ContextSummaryCompletedSource) error {
	for _, source := range sources {
		if source.nativeCheckpoint != nil {
			return archiveConcurrentNativeCheckpoint(ctx, store, cipher, scope, branch, epoch, dispatchedRevision, input, sources)
		}
	}
	current, err := store.Current(ctx, scope, branch)
	if err != nil {
		return err
	}
	if dispatchedRevision < 0 || current.LifecycleEpoch != epoch || current.Revision <= dispatchedRevision {
		return model.ErrContextSummaryConflict
	}
	// This bounded transaction rechecks authenticated scope, epoch and expiry.
	// It stores only collector-owned completed outputs, never the old input.
	return ArchiveContextSummaryCompletionWitnesses(ctx, store, cipher, scope, branch, epoch, sources)
}

// A successfully delivered native checkpoint must not disappear merely because
// another accepted turn advanced the hot snapshot. Only collector-owned native
// candidates may use this path. It does not promote the old input to current
// history, extend activity, replay a provider/tool, or retry an uncertain write.
func archiveConcurrentNativeCheckpoint(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, epoch, dispatchedRevision int64, input []byte, sources []ContextSummaryCompletedSource) error {
	if !NativeCheckpointCaptureEnabled() || len(sources) != 1 || sources[0].nativeCheckpoint == nil || !sources[0].Responses || dispatchedRevision < 0 {
		return model.ErrContextSummaryConflict
	}
	current, err := store.Current(ctx, scope, branch)
	if err != nil {
		return err
	}
	if current.LifecycleEpoch != epoch || current.Revision <= dispatchedRevision {
		return model.ErrContextSummaryConflict
	}
	bundle, err := LoadContextSummarySource(cipher, scope, branch, current)
	if err != nil {
		return err
	}
	source := sources[0]
	canonical, err := CanonicalContextSummaryItem(source.CanonicalItem)
	if err != nil || nativeDigest(canonical) != source.Identity.ContentSHA256 || source.Identity.SourceKind != model.ContextSummarySourceAssistant {
		return ErrContextSummaryCompletionInvalid
	}
	// Capture the exact source witnesses still provable in this epoch, including
	// cold completed witnesses. An unknown item remains unknown on restoration.
	records := make(map[string]contextsummary.Source, len(bundle.Sources))
	for _, record := range bundle.Sources {
		records[record.ContentSHA256] = record
	}
	var observed map[string]json.RawMessage
	records, observed, err = nativeCheckpointCaptureEvidence(ctx, store, cipher, scope, branch, epoch, input, records, ContextSummaryHistoryWitnesses(bundle))
	if err != nil {
		return err
	}
	binding, err := nativeCheckpointBinding(scope, branch, epoch, dispatchedRevision+1, input, source)
	if err != nil {
		return err
	}
	binding.ObservedSources, err = captureNativeCheckpointWitnesses(ctx, store, scope, branch, epoch, input, records, observed)
	if err != nil {
		return err
	}
	registration, err := model.NewProtectedSummarySource(source.Identity, 0)
	if err != nil {
		return err
	}
	registration, err = sealCompletedSourceWitness(cipher, scope, branch, epoch, source, registration)
	if err != nil {
		return err
	}
	writes, err := sealNativeCheckpointWrites(cipher, scope, branch, epoch, dispatchedRevision+1, nil, []ContextSummaryNativeCheckpoint{binding})
	if err != nil {
		return err
	}
	// The existing same-digest publication transaction rechecks current revision
	// and epoch, then publishes the protected event and mapping atomically. Its
	// identical source digest leaves all snapshot bytes and timestamps intact.
	_, err = store.PutSourceWithCompletedEventsAndNativeCheckpointsAtEpoch(ctx, scope, branch, epoch, current.Revision, current.SourceDigest, string(current.ExactCiphertext), []model.ContextSummarySourceEventRegistration{registration}, writes)
	return err
}
