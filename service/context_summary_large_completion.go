package service

import (
	"context"

	"github.com/QuantumNous/new-api/model"
)

// ArchiveContextSummaryCompletionWitnesses retains only the accepted bounded
// completion when the request is too large for the exact-history snapshot.
// It never reads/copies input, changes the snapshot, or claims to have captured
// a native checkpoint mapping. Entries remain protected and expire with scope.
func ArchiveContextSummaryCompletionWitnesses(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, expectedEpoch int64, sources []ContextSummaryCompletedSource) error {
	if store == nil || cipher == nil || scope.OwnerUserID <= 0 || expectedEpoch <= 0 || len(sources) == 0 || len(sources) > ContextSummaryCompletionMaxItems {
		return ErrContextSummaryCompletionInvalid
	}
	remaining := ContextSummaryCompletionMaxBytes
	registrations := make([]model.ContextSummarySourceEventRegistration, 0, len(sources))
	for _, source := range sources {
		if len(source.CanonicalItem) == 0 || len(source.CanonicalItem) > remaining {
			return ErrContextSummaryCompletionInvalid
		}
		remaining -= len(source.CanonicalItem)
		registration, err := source.ProtectedRegistration()
		if err != nil {
			return err
		}
		registration, err = sealCompletedSourceWitness(cipher, scope, branch, expectedEpoch, source, registration)
		if err != nil {
			return err
		}
		registrations = append(registrations, registration)
	}
	return store.RegisterCompletedSourceWitnesses(ctx, scope, branch, expectedEpoch, registrations)
}
