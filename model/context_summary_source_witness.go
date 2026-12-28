package model

import (
	"context"
	"strings"

	"gorm.io/gorm"
)

// A write carries AEAD ciphertext only. Identity and canonical-item validation
// belong to the accepted-completion service, not to client DTOs or the database.
type ContextSummarySourceWitnessWrite struct {
	ComparableSHA256, SHA256, Ciphertext string
	Bytes                                int
}

// Service AEAD must bind the same length-delimited event key stored in the row.
func ContextSummarySourceEventKey(eventID string) string {
	return contextSummaryKey(eventID)
}

func WithContextSummarySourceWitness(registration ContextSummarySourceEventRegistration, witness ContextSummarySourceWitnessWrite) (ContextSummarySourceEventRegistration, error) {
	if !validContextSummarySourceRegistration(registration) || registration.identity.SourceKind != ContextSummarySourceAssistant || !validSourceWitnessWrite(&witness) {
		return ContextSummarySourceEventRegistration{}, ErrContextSummaryInvalid
	}
	registration.witness = &witness
	return registration, nil
}

func validSourceWitnessWrite(witness *ContextSummarySourceWitnessWrite) bool {
	return witness == nil || (validSummaryDigest(witness.ComparableSHA256) && validSummaryDigest(witness.SHA256) && witness.Bytes > 0 && witness.Bytes <= 2<<20 &&
		strings.HasPrefix(witness.Ciphertext, "css2:") && len(witness.Ciphertext) > 5 && len(witness.Ciphertext) <= 3<<20)
}

func validSourceWitnessBatch(registrations []ContextSummarySourceEventRegistration) bool {
	plainBudget, cipherBudget := 2<<20, 3<<20
	for _, registration := range registrations {
		if registration.witness != nil {
			plainBudget -= registration.witness.Bytes
			cipherBudget -= len(registration.witness.Ciphertext)
		}
	}
	return plainBudget >= 0 && cipherBudget >= 0
}

func setSourceWitness(row *ContextSummarySourceEvent, witness *ContextSummarySourceWitnessWrite) {
	if witness != nil {
		row.WitnessComparableSHA256, row.WitnessSHA256 = witness.ComparableSHA256, witness.SHA256
		row.WitnessBytes, row.WitnessCiphertext = witness.Bytes, ContextSummaryCiphertext(witness.Ciphertext)
	}
}

func attachSourceWitness(tx *gorm.DB, row *ContextSummarySourceEvent, witness *ContextSummarySourceWitnessWrite) error {
	if witness == nil {
		return nil
	}
	if row.WitnessSHA256 != "" || row.WitnessComparableSHA256 != "" || row.WitnessBytes != 0 || len(row.WitnessCiphertext) != 0 {
		if row.WitnessSHA256 != witness.SHA256 || row.WitnessComparableSHA256 != witness.ComparableSHA256 || row.WitnessBytes != witness.Bytes || len(row.WitnessCiphertext) == 0 {
			return ErrContextSummaryConflict
		}
		return nil // Same plaintext keeps the first nonce and ciphertext.
	}
	setSourceWitness(row, witness)
	return tx.Model(row).Select("WitnessComparableSHA256", "WitnessSHA256", "WitnessBytes", "WitnessCiphertext").Updates(row).Error
}

// SourceWitnesses is an exact indexed lookup, never a history scan. Its first
// query reads metadata only so the aggregate plaintext budget is checked before
// loading ciphertext. A concurrent replacement cannot substitute a new digest.
func (s *ContextSummaryStore) SourceWitnesses(ctx context.Context, scope ContextSummaryScope, branch string, expectedEpoch int64, hashes []string) ([]ContextSummarySourceEvent, error) {
	if s == nil || s.db == nil || len(branch) > 256 || expectedEpoch < 1 || len(hashes) > ContextSummarySourceEventMaximum {
		return nil, ErrContextSummaryInvalid
	}
	seen := map[string]bool{}
	for _, hash := range hashes {
		if !validSummaryDigest(hash) || seen[hash] {
			return nil, ErrContextSummaryInvalid
		}
		seen[hash] = true
	}
	session, err := s.Session(ctx, scope)
	if err != nil {
		return nil, err
	}
	if session.LifecycleEpoch != expectedEpoch {
		return nil, ErrContextSummaryConflict
	}
	if len(hashes) == 0 {
		return nil, nil
	}
	base := s.db.WithContext(ctx).Model(&ContextSummarySourceEvent{}).
		Where("scope_key = ? AND branch_key = ? AND lifecycle_epoch = ? AND witness_comparable_sha256 IN ?", session.ID, contextSummaryKey(branch), expectedEpoch, hashes).
		Where("source_kind = ? AND completed_at > 0 AND classification IN ?", ContextSummarySourceAssistant, []ContextSummarySourceClassification{ContextSummarySourceProtected, ContextSummarySourceVerifiedBackground})
	var metadata []ContextSummarySourceEvent
	if err := base.Select("id, witness_sha256, witness_bytes").Limit(ContextSummarySourceEventMaximum + 1).Find(&metadata).Error; err != nil {
		return nil, err
	}
	if len(metadata) > ContextSummarySourceEventMaximum {
		return nil, ErrContextSummaryConflict
	}
	remaining := 2 << 20
	query := s.db.WithContext(ctx).Model(&ContextSummarySourceEvent{})
	for _, row := range metadata {
		if !validSummaryDigest(row.WitnessSHA256) || row.WitnessBytes <= 0 || row.WitnessBytes > remaining {
			return nil, ErrContextSummaryConflict
		}
		remaining -= row.WitnessBytes
		query = query.Or("(id = ? AND witness_sha256 = ? AND witness_bytes = ?)", row.ID, row.WitnessSHA256, row.WitnessBytes)
	}
	var rows []ContextSummarySourceEvent
	if len(metadata) != 0 {
		if err := query.Order("id ASC").Limit(ContextSummarySourceEventMaximum + 1).Find(&rows).Error; err != nil {
			return nil, err
		}
		if len(rows) != len(metadata) {
			return nil, ErrContextSummaryConflict
		}
	}
	cipherBudget := 3 << 20
	for _, row := range rows {
		cipherBudget -= len(row.WitnessCiphertext)
		if row.ScopeKey != session.ID || row.BranchKey != contextSummaryKey(branch) || row.LifecycleEpoch != expectedEpoch || !seen[row.WitnessComparableSHA256] || len(row.WitnessCiphertext) <= 5 || cipherBudget < 0 {
			return nil, ErrContextSummaryConflict
		}
	}
	after, err := s.Session(ctx, scope)
	if err != nil {
		return nil, err
	}
	if after.LifecycleEpoch != expectedEpoch {
		return nil, ErrContextSummaryConflict
	}
	return rows, nil
}

func (row ContextSummarySourceEvent) MatchesWitnessSource(source ContextSummarySourceIdentity) bool {
	return row.EventKey == contextSummaryKey(source.EventID) && row.EventRevision == source.EventRevision && row.ContentSHA256 == source.ContentSHA256 &&
		row.SourceKind == source.SourceKind && row.ClassificationRevision == source.ClassificationRevision
}
