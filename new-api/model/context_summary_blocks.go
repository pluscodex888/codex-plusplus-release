package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	ContextSummaryBlockPolicy         = "aiot.context-summary.whole-source-chunk.v1"
	ContextSummaryBlockMaximum        = 64
	ContextSummaryBlockMembersMaximum = 2048
	ContextSummaryBlockResultMaxBytes = 128 << 10
)

var ErrContextSummaryBlockCapacity = errors.New("context_summary_block_capacity")

// A block owns immutable membership and one ordinary job, not another calling
// state machine. Dispatch, unknown results, usage, actual producer and fencing
// remain authoritative in ContextSummaryJob/Invocation. No source text is kept.
// Each admitted block reserves 128 KiB of cold result capacity; at most 64 per
// stable session (all branches/retained epochs combined) bounds results to
// 8 MiB even when expiry cleanup is delayed. Old rows retain their budget until
// the bounded lifecycle sweep removes them; an epoch change cannot reset it.
// Migration and runtime registration are intentionally separate rollout steps.
type ContextSummaryBlock struct {
	ID               string `gorm:"primaryKey;size:64"`
	ScopeKey         string `gorm:"size:64;index:idx_summary_block_scope,priority:1"`
	SnapshotID       string `gorm:"size:64;index"`
	LifecycleEpoch   int64  `gorm:"index:idx_summary_block_scope,priority:2"`
	BlockKey         string `gorm:"size:64"`
	JobID            string `gorm:"size:64;uniqueIndex"`
	SourceRevision   int64
	SourceDigest     string `gorm:"size:64"`
	MemberCount      int
	InvocationID     string `gorm:"size:64"`
	InvocationFence  int64
	ResultDigest     string `gorm:"size:64"`
	ResultCiphertext ContextSummaryCiphertext
	CreatedAt        int64
	CompletedAt      int64
}

// IdentityKey indexes an exact source fingerprint without exposing the ref.
// Multiple historical completed blocks may contain that fingerprint only when
// an older mixed block's dependency set has become invalid. Unknown owners
// always retain their claim, including after their invocation lease expires.
type ContextSummaryBlockMember struct {
	ID             string `gorm:"primaryKey;size:64"`
	BlockID        string `gorm:"size:64;index"`
	ScopeKey       string `gorm:"size:64;index:idx_summary_block_member_scope,priority:1"`
	LifecycleEpoch int64  `gorm:"index:idx_summary_block_member_scope,priority:2"`
	IdentityKey    string `gorm:"size:64;index"`
	SourceKey      string `gorm:"size:64"`
	Fingerprint    string `gorm:"size:64"`
}

// Source fingerprints must be computed from the authenticated cold source and
// positively classified at the service boundary, with every segment dependency
// validated. Neither a request body nor model output may supply this authority.
// The complete map is needed to reject stale mixed blocks as a unit.
type ContextSummaryBlockView struct {
	Branch                    string
	LifecycleEpoch            int64
	SourceRevision            int64
	SourceDigest              string
	CurrentSourceFingerprints map[string]string
}

type ContextSummaryBlockSpec struct {
	View               ContextSummaryBlockView
	BlockKey           string
	JobID              string
	SourceFingerprints map[string]string
}

type ContextSummaryBlockPublication struct {
	View                ContextSummaryBlockView
	JobID               string
	Fence               int64
	InvocationID        string
	BaseSummaryRevision int64
	BlockKeys           []string
	SummaryCiphertext   string
	CoverageCiphertext  string
}

// LegacySourceJob observes an existing pre-block job without creating one.
// Upgrading the implementation must not buy a new call for an unresolved old
// ordinary job that already owns this exact source version.
func (s *ContextSummaryStore) LegacySourceJob(ctx context.Context, scope ContextSummaryScope, view ContextSummaryBlockView) (*ContextSummaryJob, error) {
	if validateContextSummaryBlockView(view) != nil {
		return nil, ErrContextSummaryInvalid
	}
	key, err := s.scopeKey(scope)
	if err != nil {
		return nil, err
	}
	id := contextSummaryKey(contextSummaryKey(key, view.Branch), fmt.Sprint(view.LifecycleEpoch), fmt.Sprint(view.SourceRevision), view.SourceDigest, ContextSummaryOrdinary)
	return s.GetJob(ctx, scope, id)
}

// ContextSummaryBlockKey uses the same canonical whole-source policy as the
// independent planner. It excludes destination and full snapshot revision.
func ContextSummaryBlockKey(scope ContextSummaryScope, branch string, epoch int64, sources map[string]string) (string, error) {
	if scope.OwnerUserID <= 0 || len(scope.SessionID) == 0 || len(scope.SessionID) > 256 || len(branch) == 0 || len(branch) > 256 || epoch <= 0 || validateContextSummaryBlockSources(sources, false) != nil {
		return "", ErrContextSummaryInvalid
	}
	raw, err := common.Marshal(struct {
		Policy  string
		Binding struct {
			Scope          ContextSummaryScope
			Branch         string
			LifecycleEpoch int64
		}
		Sources map[string]string
	}{Policy: ContextSummaryBlockPolicy, Binding: struct {
		Scope          ContextSummaryScope
		Branch         string
		LifecycleEpoch int64
	}{scope, branch, epoch}, Sources: sources})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func validateContextSummaryBlockSources(sources map[string]string, allowEmpty bool) error {
	if (!allowEmpty && len(sources) == 0) || len(sources) > ContextSummarySourceEventMaximum {
		return ErrContextSummaryInvalid
	}
	for ref, fingerprint := range sources {
		if len(ref) == 0 || len(ref) > 256 || !utf8.ValidString(ref) || !validSummaryDigest(fingerprint) {
			return ErrContextSummaryInvalid
		}
	}
	return nil
}

func validateContextSummaryBlockView(view ContextSummaryBlockView) error {
	if len(view.Branch) == 0 || len(view.Branch) > 256 || view.LifecycleEpoch <= 0 || view.SourceRevision <= 0 || !validSummaryDigest(view.SourceDigest) {
		return ErrContextSummaryInvalid
	}
	return validateContextSummaryBlockSources(view.CurrentSourceFingerprints, true)
}

func contextSummaryBlockSnapshot(tx *gorm.DB, session *ContextSummarySession, view ContextSummaryBlockView) (*ContextSummarySnapshot, error) {
	if session.LifecycleEpoch != view.LifecycleEpoch {
		return nil, ErrContextSummaryConflict
	}
	var snapshot ContextSummarySnapshot
	if err := tx.Where("id = ? AND lifecycle_epoch = ?", contextSummaryKey(session.ID, view.Branch), session.LifecycleEpoch).First(&snapshot).Error; err != nil {
		return nil, contextSummaryReadError(err)
	}
	if snapshot.Revision != view.SourceRevision || snapshot.SourceDigest != view.SourceDigest {
		return nil, ErrContextSummaryConflict
	}
	return &snapshot, nil
}

func contextSummaryBlockMembersMatch(tx *gorm.DB, block *ContextSummaryBlock, current map[string]string) (bool, error) {
	var members []ContextSummaryBlockMember
	if err := tx.Where("block_id = ?", block.ID).Limit(ContextSummarySourceEventMaximum + 1).Find(&members).Error; err != nil {
		return false, err
	}
	if len(members) == 0 || len(members) != block.MemberCount || len(members) > ContextSummarySourceEventMaximum {
		return false, ErrContextSummaryConflict
	}
	byKey := make(map[string]string, len(current))
	for ref, fingerprint := range current {
		byKey[contextSummaryKey(ref)] = fingerprint
	}
	for _, member := range members {
		if member.ScopeKey != block.ScopeKey || member.LifecycleEpoch != block.LifecycleEpoch || byKey[member.SourceKey] != member.Fingerprint {
			return false, nil
		}
	}
	return true, nil
}

// BindBlock must run before ReserveInvocation/MarkDispatched. Reentry returns
// the original job binding, never permission for another invocation. A job can
// own only one block. Current job creation/authorization is still required;
// this API cannot create jobs or grant permission to dispatch them.
func (s *ContextSummaryStore) BindBlock(ctx context.Context, scope ContextSummaryScope, spec ContextSummaryBlockSpec) (*ContextSummaryBlock, bool, error) {
	key, err := ContextSummaryBlockKey(scope, spec.View.Branch, spec.View.LifecycleEpoch, spec.SourceFingerprints)
	if err != nil || validateContextSummaryBlockView(spec.View) != nil || key != spec.BlockKey || !validSummaryDigest(spec.JobID) {
		return nil, false, ErrContextSummaryInvalid
	}
	for ref, fingerprint := range spec.SourceFingerprints {
		if spec.View.CurrentSourceFingerprints[ref] != fingerprint {
			return nil, false, ErrContextSummaryConflict
		}
	}
	var block ContextSummaryBlock
	exists := false
	err = s.mutate(ctx, scope, true, func(tx *gorm.DB, session *ContextSummarySession, now int64) error {
		snapshot, err := contextSummaryBlockSnapshot(tx, session, spec.View)
		if err != nil {
			return err
		}
		id := contextSummaryKey(session.ID, spec.BlockKey)
		err = tx.Where("id = ?", id).First(&block).Error
		if err == nil {
			matches, err := contextSummaryBlockMembersMatch(tx, &block, spec.View.CurrentSourceFingerprints)
			if err != nil {
				return err
			}
			if !matches || block.SnapshotID != snapshot.ID || block.LifecycleEpoch != session.LifecycleEpoch {
				return ErrContextSummaryConflict
			}
			exists = true
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		job, err := contextSummaryCurrentJob(tx, session, spec.JobID, now)
		if err != nil {
			return err
		}
		if job.Purpose != ContextSummaryOrdinary || job.SnapshotID != snapshot.ID || job.State != "pending" || job.InvocationCount != 0 || job.Fence != 0 {
			return ErrContextSummaryConflict
		}
		if err := contextSummaryRequireBase(tx, job); err != nil {
			return err
		}
		var bound int64
		if err := tx.Model(&ContextSummaryBlock{}).Where("job_id = ?", job.ID).Count(&bound).Error; err != nil {
			return err
		}
		if bound != 0 {
			return ErrContextSummaryConflict
		}
		identities := make([]string, 0, len(spec.SourceFingerprints))
		for ref, fingerprint := range spec.SourceFingerprints {
			identities = append(identities, contextSummaryKey(snapshot.ID, fmt.Sprint(session.LifecycleEpoch), contextSummaryKey(ref), fingerprint))
		}
		// Inspect owners by exact member identity; changing group membership or
		// a request id cannot escape an unresolved dispatch of the same source.
		var owners []string
		if err := tx.Model(&ContextSummaryBlockMember{}).Distinct("block_id").Where("identity_key IN ?", identities).Limit(ContextSummaryBlockMaximum+1).Pluck("block_id", &owners).Error; err != nil {
			return err
		}
		if len(owners) > ContextSummaryBlockMaximum {
			return ErrContextSummaryBlockCapacity
		}
		for _, owner := range owners {
			previous, err := contextSummaryCompletedBlock(tx, session, snapshot.ID, owner)
			if err != nil {
				return err // unknown/pending/failed owners cannot be repackaged
			}
			matches, err := contextSummaryBlockMembersMatch(tx, previous, spec.View.CurrentSourceFingerprints)
			if err != nil {
				return err
			}
			if matches {
				return ErrContextSummaryConflict // reuse the intact completed block
			}
		}
		var blocks, members int64
		if err := tx.Model(&ContextSummaryBlock{}).Where("scope_key = ?", session.ID).Count(&blocks).Error; err != nil {
			return err
		}
		if err := tx.Model(&ContextSummaryBlockMember{}).Where("scope_key = ?", session.ID).Count(&members).Error; err != nil {
			return err
		}
		if blocks >= ContextSummaryBlockMaximum || members+int64(len(spec.SourceFingerprints)) > ContextSummaryBlockMembersMaximum {
			return ErrContextSummaryBlockCapacity
		}
		block = ContextSummaryBlock{ID: id, ScopeKey: session.ID, SnapshotID: snapshot.ID, LifecycleEpoch: session.LifecycleEpoch, BlockKey: spec.BlockKey, JobID: job.ID, SourceRevision: snapshot.Revision, SourceDigest: snapshot.SourceDigest, MemberCount: len(spec.SourceFingerprints), CreatedAt: now}
		if err := tx.Create(&block).Error; err != nil {
			return err
		}
		rows := make([]ContextSummaryBlockMember, 0, len(spec.SourceFingerprints))
		for ref, fingerprint := range spec.SourceFingerprints {
			sourceKey := contextSummaryKey(ref)
			rows = append(rows, ContextSummaryBlockMember{ID: contextSummaryKey(id, sourceKey), BlockID: id, ScopeKey: session.ID, LifecycleEpoch: session.LifecycleEpoch, SourceKey: sourceKey, Fingerprint: fingerprint, IdentityKey: contextSummaryKey(snapshot.ID, fmt.Sprint(session.LifecycleEpoch), sourceKey, fingerprint)})
		}
		return tx.CreateInBatches(rows, 64).Error
	})
	return &block, exists, err
}

func contextSummaryCompletedBlock(tx *gorm.DB, session *ContextSummarySession, snapshotID, blockID string) (*ContextSummaryBlock, error) {
	var block ContextSummaryBlock
	if err := tx.Where("id = ? AND scope_key = ? AND snapshot_id = ? AND lifecycle_epoch = ?", blockID, session.ID, snapshotID, session.LifecycleEpoch).First(&block).Error; err != nil {
		return nil, contextSummaryReadError(err)
	}
	if len(block.ResultCiphertext) == 0 || !validSummaryDigest(block.ResultDigest) || block.InvocationID == "" {
		return nil, ErrContextSummaryConflict
	}
	var invocation ContextSummaryInvocation
	if err := tx.Where("id = ? AND job_id = ? AND scope_key = ? AND fence = ?", block.InvocationID, block.JobID, session.ID, block.InvocationFence).First(&invocation).Error; err != nil {
		return nil, contextSummaryReadError(err)
	}
	var job ContextSummaryJob
	if err := tx.Where("id = ? AND scope_key = ?", block.JobID, session.ID).First(&job).Error; err != nil {
		return nil, contextSummaryReadError(err)
	}
	if invocation.State != "succeeded" || invocation.Purpose != ContextSummaryOrdinary || job.Purpose != ContextSummaryOrdinary || job.LifecycleEpoch != session.LifecycleEpoch || job.SnapshotID != block.SnapshotID || job.Fence != invocation.Fence || job.SourceRevision != block.SourceRevision || job.SourceDigest != block.SourceDigest {
		return nil, ErrContextSummaryConflict
	}
	return &block, nil
}

// SaveBlockResult preserves validated encrypted output even after a source CAS
// or lease has become stale. It never publishes it or renews a lease. A later
// current job must prove every member again before reuse. The result is sealed
// by the service with block/scope/epoch AAD; the model cannot inspect plaintext.
func (s *ContextSummaryStore) SaveBlockResult(ctx context.Context, scope ContextSummaryScope, blockKey, invocationID string, fence int64, resultDigest, ciphertext string) (*ContextSummaryBlock, error) {
	if !validSummaryDigest(blockKey) || !validSummaryDigest(invocationID) || !validSummaryDigest(resultDigest) || fence < 1 || len(ciphertext) == 0 || len(ciphertext) > ContextSummaryBlockResultMaxBytes {
		return nil, ErrContextSummaryInvalid
	}
	var block ContextSummaryBlock
	err := s.mutate(ctx, scope, true, func(tx *gorm.DB, session *ContextSummarySession, now int64) error {
		if err := tx.Where("id = ? AND lifecycle_epoch = ?", contextSummaryKey(session.ID, blockKey), session.LifecycleEpoch).First(&block).Error; err != nil {
			return contextSummaryReadError(err)
		}
		var inv ContextSummaryInvocation
		if err := tx.Where("id = ? AND job_id = ? AND scope_key = ? AND fence = ?", invocationID, block.JobID, session.ID, fence).First(&inv).Error; err != nil {
			return contextSummaryReadError(err)
		}
		var job ContextSummaryJob
		if err := tx.Where("id = ? AND scope_key = ?", block.JobID, session.ID).First(&job).Error; err != nil {
			return contextSummaryReadError(err)
		}
		if inv.State != "succeeded" || inv.Purpose != ContextSummaryOrdinary || job.Purpose != ContextSummaryOrdinary || job.Fence != fence || job.LifecycleEpoch != session.LifecycleEpoch || job.SnapshotID != block.SnapshotID || job.SourceRevision != block.SourceRevision || job.SourceDigest != block.SourceDigest {
			return ErrContextSummaryConflict
		}
		if len(block.ResultCiphertext) != 0 {
			if block.InvocationID == invocationID && block.InvocationFence == fence && block.ResultDigest == resultDigest && string(block.ResultCiphertext) == ciphertext {
				return nil
			}
			return ErrContextSummaryConflict
		}
		block.InvocationID, block.InvocationFence = invocationID, fence
		block.ResultDigest, block.ResultCiphertext, block.CompletedAt = resultDigest, ContextSummaryCiphertext(ciphertext), now
		return tx.Save(&block).Error
	})
	return &block, err
}

// CompleteBlockResult closes the finish-to-save crash window for a validated
// successful output. The existing FinishInvocation remains the sole receipt
// state transition; both writes commit in one outer transaction. Failed/unknown
// outcomes and accounting after epoch expiry still use FinishInvocation alone.
// A rejected atomic completion grants no new send: the caller must retain the
// received result and record its real receipt through FinishInvocation, then
// retry only the cold save when its rejection is recoverable.
func (s *ContextSummaryStore) CompleteBlockResult(ctx context.Context, scope ContextSummaryScope, blockKey, invocationID string, fence int64, outcome ContextSummaryOutcome, resultDigest, ciphertext string) (*ContextSummaryBlock, error) {
	if s == nil || s.db == nil || outcome.State != "succeeded" {
		return nil, ErrContextSummaryInvalid
	}
	var result *ContextSummaryBlock
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		nested := NewContextSummaryStore(tx, s.now)
		if err := nested.FinishInvocation(ctx, scope, invocationID, fence, outcome); err != nil {
			return err
		}
		var err error
		result, err = nested.SaveBlockResult(ctx, scope, blockKey, invocationID, fence, resultDigest, ciphertext)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ReusableBlock validates the entire block against a current source CAS. It
// does not infer reuse from a similar summary or a subset of surviving refs.
func (s *ContextSummaryStore) ReusableBlock(ctx context.Context, scope ContextSummaryScope, view ContextSummaryBlockView, blockKey string) (*ContextSummaryBlock, error) {
	if validateContextSummaryBlockView(view) != nil || !validSummaryDigest(blockKey) {
		return nil, ErrContextSummaryInvalid
	}
	var block *ContextSummaryBlock
	err := s.mutate(ctx, scope, true, func(tx *gorm.DB, session *ContextSummarySession, _ int64) error {
		snapshot, err := contextSummaryBlockSnapshot(tx, session, view)
		if err != nil {
			return err
		}
		block, err = contextSummaryCompletedBlock(tx, session, snapshot.ID, contextSummaryKey(session.ID, blockKey))
		if err != nil {
			return err
		}
		matches, err := contextSummaryBlockMembersMatch(tx, block, view.CurrentSourceFingerprints)
		if err != nil {
			return err
		}
		if !matches {
			return ErrContextSummaryConflict
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return block, nil
}

// BlockCandidates lists only completed-result identities, not ciphertext. The
// bounded caller must still use ReusableBlock for whole-source validation.
func (s *ContextSummaryStore) BlockCandidates(ctx context.Context, scope ContextSummaryScope, view ContextSummaryBlockView) ([]ContextSummaryBlock, error) {
	if validateContextSummaryBlockView(view) != nil {
		return nil, ErrContextSummaryInvalid
	}
	var blocks []ContextSummaryBlock
	err := s.mutate(ctx, scope, true, func(tx *gorm.DB, session *ContextSummarySession, _ int64) error {
		snapshot, err := contextSummaryBlockSnapshot(tx, session, view)
		if err != nil {
			return err
		}
		return tx.Select("id", "scope_key", "snapshot_id", "lifecycle_epoch", "block_key", "job_id", "source_revision", "source_digest", "invocation_id", "invocation_fence", "result_digest", "completed_at", "member_count").Where("scope_key = ? AND snapshot_id = ? AND lifecycle_epoch = ? AND completed_at > ?", session.ID, snapshot.ID, session.LifecycleEpoch, 0).Order("created_at ASC, id ASC").Limit(ContextSummaryBlockMaximum).Find(&blocks).Error
	})
	return blocks, err
}

// PublishBlockResult accepts only a service-validated encrypted aggregate and
// its complete block reference set. Current ordinary job authority is required:
// either its live succeeded invocation, or a fresh pending zero-invocation job
// projecting durable results. Unknown jobs never transition through this API.
func (s *ContextSummaryStore) PublishBlockResult(ctx context.Context, scope ContextSummaryScope, spec ContextSummaryBlockPublication) (*ContextSummarySnapshot, error) {
	if validateContextSummaryBlockView(spec.View) != nil || !validSummaryDigest(spec.JobID) || spec.BaseSummaryRevision < 0 || len(spec.BlockKeys) == 0 || len(spec.BlockKeys) > ContextSummaryBlockMaximum || len(spec.SummaryCiphertext) == 0 || len(spec.SummaryCiphertext) > 128<<10 || len(spec.CoverageCiphertext) == 0 || len(spec.CoverageCiphertext) > 1<<20 {
		return nil, ErrContextSummaryInvalid
	}
	var result *ContextSummarySnapshot
	err := s.mutate(ctx, scope, true, func(tx *gorm.DB, session *ContextSummarySession, now int64) error {
		snapshot, err := contextSummaryBlockSnapshot(tx, session, spec.View)
		if err != nil {
			return err
		}
		job, err := contextSummaryCurrentJob(tx, session, spec.JobID, now)
		if err != nil {
			return err
		}
		if job.Purpose != ContextSummaryOrdinary || job.SnapshotID != snapshot.ID || job.Fence != spec.Fence || job.BaseSummaryRevision != spec.BaseSummaryRevision {
			return ErrContextSummaryConflict
		}
		alreadyPublished := job.State == "succeeded"
		if alreadyPublished {
			if snapshot.SummaryRevision == spec.BaseSummaryRevision+1 && snapshot.SummarySourceRevision == spec.View.SourceRevision && snapshot.PublishedInvocationID == spec.InvocationID && string(snapshot.SummaryCiphertext) == spec.SummaryCiphertext && string(snapshot.SummaryCoverageCiphertext) == spec.CoverageCiphertext {
				// Still validate every dependency below. A replay is not proof
				// that source classification remains valid at this boundary.
			} else {
				return ErrContextSummaryConflict
			}
		}
		if !alreadyPublished && snapshot.SummaryRevision != spec.BaseSummaryRevision {
			return ErrContextSummaryConflict
		}
		if !alreadyPublished && spec.InvocationID == "" {
			if job.State != "pending" || job.InvocationCount != 0 || job.Fence != 0 {
				return ErrContextSummaryConflict
			}
			var bound int64
			if err := tx.Model(&ContextSummaryBlock{}).Where("job_id = ?", job.ID).Count(&bound).Error; err != nil {
				return err
			}
			if bound != 0 {
				return ErrContextSummaryConflict
			}
		} else if !alreadyPublished {
			var inv ContextSummaryInvocation
			if err := tx.Where("id = ? AND job_id = ? AND scope_key = ? AND fence = ?", spec.InvocationID, job.ID, session.ID, spec.Fence).First(&inv).Error; err != nil {
				return contextSummaryReadError(err)
			}
			validInvocationCount := job.InvocationCount == 1 || (job.InvocationCount == 2 && job.Fence == 2 && job.GenerationPolicy == ContextSummaryOrdinaryInputBudgetPolicy)
			if job.State != "validating" || inv.State != "succeeded" || inv.LeaseUntil <= now || !validInvocationCount {
				return ErrContextSummaryConflict
			}
		}
		seen, ownResult := map[string]bool{}, spec.InvocationID == ""
		for _, key := range spec.BlockKeys {
			if !validSummaryDigest(key) || seen[key] {
				return ErrContextSummaryInvalid
			}
			seen[key] = true
			block, err := contextSummaryCompletedBlock(tx, session, snapshot.ID, contextSummaryKey(session.ID, key))
			if err != nil {
				return err
			}
			matches, err := contextSummaryBlockMembersMatch(tx, block, spec.View.CurrentSourceFingerprints)
			if err != nil {
				return err
			}
			if !matches {
				return ErrContextSummaryConflict
			}
			if block.JobID == job.ID && block.InvocationID == spec.InvocationID {
				ownResult = true
			}
		}
		if !ownResult {
			return ErrContextSummaryConflict
		}
		if alreadyPublished {
			result = snapshot
			return nil
		}
		snapshot.SummaryCiphertext, snapshot.SummaryCoverageCiphertext = ContextSummaryCiphertext(spec.SummaryCiphertext), ContextSummaryCiphertext(spec.CoverageCiphertext)
		snapshot.SummaryRevision++
		snapshot.SummarySourceRevision, snapshot.PublishedInvocationID = snapshot.Revision, spec.InvocationID
		snapshot.UpdatedAt, snapshot.ExpiresAt, snapshot.HasPayload = now, session.ExpiresAt, true
		if err := tx.Save(snapshot).Error; err != nil {
			return err
		}
		updates := map[string]interface{}{"state": "succeeded", "updated_at": now, "last_error": ""}
		if spec.InvocationID == "" {
			updates["reused_summary_revision"] = snapshot.SummaryRevision
		}
		if err := tx.Model(job).Updates(updates).Error; err != nil {
			return err
		}
		result = snapshot
		return nil
	})
	return result, err
}

// ExpireBlockResultsBatch removes at most limit metadata/result rows. It must
// join the existing shared sweeper budget when migration/runtime is enabled.
// Reads and failed maintenance cannot renew user activity. Accounting rows are
// retained; an expired result is not a refund or permission to replay a model.
func (s *ContextSummaryStore) ExpireBlockResultsBatch(ctx context.Context, limit int) (int64, error) {
	if s == nil || s.db == nil || limit < 1 || limit > ContextSummarySourceEventMaximum {
		return 0, ErrContextSummaryInvalid
	}
	var removed int64
	for _, members := range []bool{true, false} {
		remaining := limit - int(removed)
		if remaining <= 0 {
			break
		}
		table := "context_summary_blocks"
		if members {
			table = "context_summary_block_members"
		}
		var candidates []struct {
			ID, ScopeKey   string
			LifecycleEpoch int64
		}
		query := s.db.WithContext(ctx).Table(table+" AS b").Select("b.id, b.scope_key, b.lifecycle_epoch").Joins("JOIN context_summary_sessions AS ss ON ss.id = b.scope_key").Where("ss.expires_at <= ? OR b.lifecycle_epoch <> ss.lifecycle_epoch", s.now().UnixMilli())
		if !members {
			query = query.Where("NOT EXISTS (SELECT 1 FROM context_summary_block_members bm WHERE bm.block_id = b.id)")
		}
		if err := query.Order("b.id ASC").Limit(remaining).Find(&candidates).Error; err != nil {
			return removed, err
		}
		for _, candidate := range candidates {
			var changed int64
			err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				lock := tx.Model(&ContextSummarySession{}).Where("id = ?", candidate.ScopeKey).UpdateColumn("mutation_sequence", gorm.Expr("mutation_sequence + 1"))
				if lock.Error != nil || lock.RowsAffected != 1 {
					return lock.Error
				}
				var session ContextSummarySession
				if err := tx.Where("id = ?", candidate.ScopeKey).First(&session).Error; err != nil {
					return err
				}
				if session.ExpiresAt > s.now().UnixMilli() && session.LifecycleEpoch == candidate.LifecycleEpoch {
					return nil
				}
				query := tx.Table(table).Where("id = ? AND scope_key = ? AND lifecycle_epoch = ?", candidate.ID, candidate.ScopeKey, candidate.LifecycleEpoch)
				if !members {
					query = query.Where("NOT EXISTS (SELECT 1 FROM context_summary_block_members bm WHERE bm.block_id = ?)", candidate.ID)
				}
				result := query.Delete(&ContextSummaryBlock{})
				changed = result.RowsAffected
				return result.Error
			})
			if err != nil {
				return removed, err
			}
			removed += changed
		}
	}
	return removed, nil
}
