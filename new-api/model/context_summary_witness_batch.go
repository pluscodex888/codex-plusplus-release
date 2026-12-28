package model

import (
	"context"

	"gorm.io/gorm"
)

// RegisterCompletedSourceWitnesses atomically retains accepted output provenance
// without replacing a snapshot or extending activity. Only protected assistant
// witnesses are accepted; this is not a second history or summary publication.
func (s *ContextSummaryStore) RegisterCompletedSourceWitnesses(ctx context.Context, scope ContextSummaryScope, branch string, expectedEpoch int64, registrations []ContextSummarySourceEventRegistration) error {
	if s == nil || s.db == nil || len(branch) > 256 || expectedEpoch <= 0 || len(registrations) == 0 || len(registrations) > ContextSummarySourceEventMaximum || !validSourceWitnessBatch(registrations) {
		return ErrContextSummaryInvalid
	}
	for _, registration := range registrations {
		if !validContextSummarySourceRegistration(registration) || registration.classification != ContextSummarySourceProtected ||
			registration.identity.SourceKind != ContextSummarySourceAssistant || registration.witness == nil ||
			registration.expectedEventRevision != 0 || registration.reclassification {
			return ErrContextSummaryInvalid
		}
	}
	return s.mutate(ctx, scope, true, func(tx *gorm.DB, session *ContextSummarySession, now int64) error {
		for _, registration := range registrations {
			if _, err := registerCompletedSourceEventTx(tx, session, now, branch, expectedEpoch, registration); err != nil {
				return err
			}
		}
		return nil
	})
}
