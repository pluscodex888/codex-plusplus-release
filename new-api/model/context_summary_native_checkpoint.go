package model

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"gorm.io/gorm"
)

// This bounds one publication or indexed lookup, not the number of accepted
// checkpoints retained on cold storage during the existing session lifecycle.
const (
	ContextSummaryNativeCheckpointBatchMaximum = 8
	// A cold binding contains both an accepted input and its replacement.
	// Bound the whole indexed closure, not each of eight entries independently.
	ContextSummaryNativeCheckpointMaxBytes       = 4 << 20
	ContextSummaryNativeCheckpointCipherMaxBytes = 6 << 20
	// Publication merges two existing bounded sets: the previous hot closure
	// and this completion's accepted bindings. Readers still resolve at most 8.
	ContextSummaryNativeCheckpointWriteMaximum = 2 * ContextSummaryNativeCheckpointBatchMaximum
)

// Native mappings must outlive omission from a later request's exact view.
// Only authenticated service code supplies AEAD ciphertext; this layer never
// handles original history, provider ciphertext, or plaintext binding bytes.
type ContextSummaryNativeCheckpoint struct {
	ID                           string `gorm:"primaryKey;size:64"`
	ScopeKey                     string `gorm:"size:64;index:idx_summary_native_scope,priority:1"`
	BranchKey                    string `gorm:"size:64;index:idx_summary_native_scope,priority:2"`
	LifecycleEpoch               int64  `gorm:"index:idx_summary_native_scope,priority:3"`
	CheckpointSHA256             string `gorm:"size:64"`
	BindingSHA256                string `gorm:"size:64"`
	BindingBytes                 int
	SourceRevision               int64
	SourceEventKey               string `gorm:"size:64"`
	SourceEventRevision          int64
	SourceContentSHA256          string                   `gorm:"size:64"`
	SourceKind                   ContextSummarySourceKind `gorm:"size:32"`
	SourceClassificationRevision int64
	BindingCiphertext            ContextSummaryCiphertext
	CreatedAt                    int64
}

type ContextSummaryNativeCheckpointWrite struct {
	CheckpointSHA256, BindingSHA256, BindingCiphertext string
	SourceRevision                                     int64
	BindingBytes                                       int
	Source                                             ContextSummarySourceIdentity
}

func (row ContextSummaryNativeCheckpoint) MatchesSource(source ContextSummarySourceIdentity) bool {
	return row.SourceEventKey == contextSummaryKey(source.EventID) &&
		row.SourceEventRevision == source.EventRevision && row.SourceContentSHA256 == source.ContentSHA256 &&
		row.SourceKind == source.SourceKind && row.SourceClassificationRevision == source.ClassificationRevision
}

func nativeCheckpointKey(scopeKey, branch string, epoch int64, checkpoint string) string {
	return contextSummaryKey("aiot.context-summary.native-checkpoint.v1", scopeKey, branch, fmt.Sprint(epoch), checkpoint)
}

func validNativeCheckpointWrites(writes []ContextSummaryNativeCheckpointWrite, nextRevision int64) bool {
	if len(writes) > ContextSummaryNativeCheckpointWriteMaximum {
		return false
	}
	seen := make(map[string]bool, len(writes))
	plainBudget, cipherBudget := 2*ContextSummaryNativeCheckpointMaxBytes, 2*ContextSummaryNativeCheckpointCipherMaxBytes
	for _, write := range writes {
		if !validSummaryDigest(write.CheckpointSHA256) || !validSummaryDigest(write.BindingSHA256) || seen[write.CheckpointSHA256] ||
			write.SourceRevision < 1 || write.SourceRevision > nextRevision || write.BindingBytes < 1 || write.BindingBytes > ContextSummaryNativeCheckpointMaxBytes || !validContextSummarySourceIdentity(write.Source) ||
			write.Source.SourceKind != ContextSummarySourceAssistant || !strings.HasPrefix(write.BindingCiphertext, "css2:") ||
			len(write.BindingCiphertext) <= 5 || len(write.BindingCiphertext) > ContextSummaryNativeCheckpointCipherMaxBytes {
			return false
		}
		plainBudget -= write.BindingBytes
		cipherBudget -= len(write.BindingCiphertext)
		if plainBudget < 0 || cipherBudget < 0 {
			return false
		}
		seen[write.CheckpointSHA256] = true
	}
	return true
}

// The caller holds the session mutation lock and has published the matching
// source/event batch in this transaction. Any failure rolls all three back.
func putNativeCheckpointsTx(tx *gorm.DB, session *ContextSummarySession, branch string, revision, now int64, writes []ContextSummaryNativeCheckpointWrite) error {
	for _, write := range writes {
		if write.SourceRevision > revision {
			return ErrContextSummaryConflict
		}
		identity := write.Source
		eventKey := contextSummaryKey(identity.EventID)
		branchKey := contextSummaryKey(branch)
		var event ContextSummarySourceEvent
		err := tx.Where("id = ? AND scope_key = ? AND branch_key = ? AND lifecycle_epoch = ?",
			contextSummaryKey(session.ID, branchKey, eventKey), session.ID, branchKey, session.LifecycleEpoch).First(&event).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrContextSummaryConflict
		}
		if err != nil {
			return err
		}
		if event.EventRevision != identity.EventRevision || event.ContentSHA256 != identity.ContentSHA256 ||
			event.SourceKind != identity.SourceKind || event.ClassificationRevision != identity.ClassificationRevision || event.CompletedAt <= 0 ||
			(event.Classification != ContextSummarySourceProtected && event.Classification != ContextSummarySourceVerifiedBackground) {
			return ErrContextSummaryConflict
		}
		key := nativeCheckpointKey(session.ID, branch, session.LifecycleEpoch, write.CheckpointSHA256)
		var existing ContextSummaryNativeCheckpoint
		err = tx.Where("id = ?", key).First(&existing).Error
		if err == nil {
			if existing.ScopeKey != session.ID || existing.BranchKey != branchKey || existing.LifecycleEpoch != session.LifecycleEpoch ||
				existing.CheckpointSHA256 != write.CheckpointSHA256 || existing.BindingSHA256 != write.BindingSHA256 ||
				existing.SourceRevision != write.SourceRevision || existing.BindingBytes != write.BindingBytes || !existing.MatchesSource(identity) {
				return ErrContextSummaryConflict
			}
			// A second AEAD nonce does not change the plaintext identity. Preserve
			// the first valid ciphertext and its immutable creation time.
			continue
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		row := ContextSummaryNativeCheckpoint{ID: key, ScopeKey: session.ID, BranchKey: branchKey,
			LifecycleEpoch: session.LifecycleEpoch, CheckpointSHA256: write.CheckpointSHA256, BindingSHA256: write.BindingSHA256,
			SourceRevision: write.SourceRevision, BindingBytes: write.BindingBytes, SourceEventKey: eventKey, SourceEventRevision: identity.EventRevision,
			SourceContentSHA256: identity.ContentSHA256, SourceKind: identity.SourceKind, SourceClassificationRevision: identity.ClassificationRevision,
			BindingCiphertext: ContextSummaryCiphertext(write.BindingCiphertext), CreatedAt: now}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
	}
	return nil
}

// NativeCheckpoints retrieves only requested hashes under the current session
// lifecycle. Missing keys are omitted; a read never renews user activity.
func (s *ContextSummaryStore) NativeCheckpoints(ctx context.Context, scope ContextSummaryScope, branch string, expectedEpoch int64, hashes []string) ([]ContextSummaryNativeCheckpoint, error) {
	if s == nil || s.db == nil || len(branch) > 256 || expectedEpoch < 1 || len(hashes) > ContextSummaryNativeCheckpointBatchMaximum {
		return nil, ErrContextSummaryInvalid
	}
	scopeKey, err := s.scopeKey(scope)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(hashes))
	seen := make(map[string]bool, len(hashes))
	for _, hash := range hashes {
		if !validSummaryDigest(hash) || seen[hash] {
			return nil, ErrContextSummaryInvalid
		}
		seen[hash] = true
		keys = append(keys, nativeCheckpointKey(scopeKey, branch, expectedEpoch, hash))
	}
	session, err := s.Session(ctx, scope)
	if err != nil {
		return nil, err
	}
	if session.LifecycleEpoch != expectedEpoch {
		return nil, ErrContextSummaryConflict
	}
	rows := []ContextSummaryNativeCheckpoint{}
	if len(keys) > 0 {
		err = s.db.WithContext(ctx).Where("id IN ? AND scope_key = ? AND branch_key = ? AND lifecycle_epoch = ?",
			keys, scopeKey, contextSummaryKey(branch), expectedEpoch).Order("id").Limit(ContextSummaryNativeCheckpointBatchMaximum).Find(&rows).Error
		if err != nil {
			return nil, err
		}
	}
	// An epoch rollover during the query must not return the old payloads.
	current, err := s.Session(ctx, scope)
	if err != nil {
		return nil, err
	}
	if current.LifecycleEpoch != expectedEpoch {
		return nil, ErrContextSummaryConflict
	}
	return rows, nil
}

// Expiry shares the ordinary maintenance row budget and rechecks the lifecycle
// under the same session lock as publication. It cannot remove live bindings.
func (s *ContextSummaryStore) expireNativeCheckpointsBatch(ctx context.Context, limit int) (int64, error) {
	if limit <= 0 {
		return 0, nil
	}
	var candidates []ContextSummaryNativeCheckpoint
	if err := s.db.WithContext(ctx).Table("context_summary_native_checkpoints AS nc").
		Select("nc.id, nc.scope_key, nc.lifecycle_epoch, nc.binding_sha256").
		Joins("JOIN context_summary_sessions AS ss ON ss.id = nc.scope_key").
		Where("ss.expires_at <= ? OR nc.lifecycle_epoch <> ss.lifecycle_epoch", s.now().UnixMilli()).
		Order("nc.id").Limit(limit).Find(&candidates).Error; err != nil {
		return 0, err
	}
	var count int64
	for _, candidate := range candidates {
		var changed int64
		err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			lock := tx.Model(&ContextSummarySession{}).Where("id = ?", candidate.ScopeKey).UpdateColumn("mutation_sequence", gorm.Expr("mutation_sequence + 1"))
			if lock.Error != nil {
				return lock.Error
			}
			if lock.RowsAffected == 0 {
				return nil
			}
			var session ContextSummarySession
			if err := tx.Where("id = ?", candidate.ScopeKey).First(&session).Error; err != nil {
				return err
			}
			if session.ExpiresAt > s.now().UnixMilli() && session.LifecycleEpoch == candidate.LifecycleEpoch {
				return nil
			}
			result := tx.Where("id = ? AND scope_key = ? AND lifecycle_epoch = ? AND binding_sha256 = ?",
				candidate.ID, candidate.ScopeKey, candidate.LifecycleEpoch, candidate.BindingSHA256).Delete(&ContextSummaryNativeCheckpoint{})
			changed = result.RowsAffected
			return result.Error
		})
		count += changed
		if err != nil {
			return count, err
		}
	}
	return count, nil
}
