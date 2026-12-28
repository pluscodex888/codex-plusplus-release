package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

const (
	ContextSummaryOrdinary     = "ordinary_summary"
	ContextSummaryAdvanced     = "advanced_summary"
	ContextSummaryAstraModel   = "gpt-6-astra"
	ContextSummaryQuotaWindow  = 3 * time.Hour
	ContextSummaryQuotaMaximum = 5
	ContextSummaryRetention    = 72 * time.Hour
)

var (
	ErrContextSummaryInvalid  = errors.New("context_summary_invalid")
	ErrContextSummaryExpired  = errors.New("context_summary_expired")
	ErrContextSummaryConflict = errors.New("context_summary_conflict")
	ErrContextSummaryQuota    = errors.New("context_summary_quota_exhausted")
	ErrContextSummaryNotFound = errors.New("context_summary_not_found")
)

// Scope must come from authenticated, server-resolved conversation ownership.
// A branch, model, channel, or client continuation epoch never changes this key.
type ContextSummaryScope struct {
	OwnerUserID int
	SessionID   string
}

// Payloads have already been encrypted by the service. This layer never parses
// source text, credentials, or summaries, and suppresses interpolated SQL logs.
type ContextSummaryCiphertext string

func (ContextSummaryCiphertext) GormDataType() string { return "string" }
func (ContextSummaryCiphertext) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db.Dialector.Name() == "mysql" {
		return "longtext"
	}
	return "text"
}

// All persisted timestamps are Unix milliseconds, including rolling quotas.
type ContextSummarySession struct {
	ID                 string `gorm:"primaryKey;size:64"`
	OwnerUserID        int    `gorm:"index"`
	SessionID          string `gorm:"size:256"`
	MutationSequence   int64
	LifecycleEpoch     int64
	LastUserActivityAt int64
	ExpiresAt          int64 `gorm:"index"`
}

type ContextSummarySnapshot struct {
	ID                        string `gorm:"primaryKey;size:64"`
	ScopeKey                  string `gorm:"size:64;index"`
	BranchKey                 string `gorm:"size:64"`
	BranchID                  string `gorm:"size:256"`
	LifecycleEpoch            int64
	Revision                  int64
	SourceDigest              string `gorm:"size:64"`
	ExactCiphertext           ContextSummaryCiphertext
	SummaryCiphertext         ContextSummaryCiphertext
	SummaryCoverageCiphertext ContextSummaryCiphertext
	SummaryRevision           int64
	SummarySourceRevision     int64
	PublishedInvocationID     string `gorm:"size:64"`
	UpdatedAt                 int64  `gorm:"autoUpdateTime:false"`
	ExpiresAt                 int64  `gorm:"-"`
	HasPayload                bool   `gorm:"index"`
}

type ContextSummaryJob struct {
	ID                    string `gorm:"primaryKey;size:64"`
	ScopeKey              string `gorm:"size:64;index"`
	SnapshotID            string `gorm:"size:64;index"`
	LifecycleEpoch        int64
	SourceRevision        int64
	BaseSummaryRevision   int64
	ReusedSummaryRevision int64
	SourceDigest          string `gorm:"size:64"`
	BlockKey              string `gorm:"size:64"`
	GenerationPolicy      string `gorm:"size:64"`
	Purpose               string `gorm:"size:32"`
	BillingOwner          string `gorm:"size:16"`
	OriginalModel         string `gorm:"size:128"`
	OriginalProvider      string `gorm:"size:128"`
	OriginalEffort        string `gorm:"size:32"`
	State                 string `gorm:"size:32"`
	Fence                 int64
	InvocationCount       int
	FallbackAuthorized    bool
	FallbackUsed          bool
	Deadline              int64
	CreatedAt             int64
	UpdatedAt             int64  `gorm:"autoUpdateTime:false"`
	LastError             string `gorm:"size:64"`
	NextAttemptAt         int64  `gorm:"index"`
}

type ContextSummaryInvocation struct {
	ID                 string `gorm:"primaryKey;size:64"`
	ScopeKey           string `gorm:"size:64;index:idx_summary_invocation_quota,priority:1"`
	JobID              string `gorm:"size:64;index"`
	Fence              int64
	Model              string `gorm:"size:128"`
	ActualModel        string `gorm:"size:128"`
	Provider           string `gorm:"size:128"`
	Effort             string `gorm:"size:32"`
	Purpose            string `gorm:"size:32"`
	BillingOwner       string `gorm:"size:16"`
	AstraQuota         bool   `gorm:"index:idx_summary_invocation_quota,priority:2"`
	IsFallback         bool
	State              string `gorm:"size:32"`
	ReservedAt         int64
	LeaseUntil         int64
	DispatchedAt       int64 `gorm:"index:idx_summary_invocation_quota,priority:3"`
	FinishedAt         int64
	ErrorCode          string `gorm:"size:64"`
	InputTokens        int64
	OutputTokens       int64
	CacheReadTokens    int64
	CacheWriteTokens   int64
	ReasoningTokens    int64
	UpstreamCostMicros int64
	CostKnown          bool
	Producer           ContextSummaryProducerIdentity `gorm:"embedded;embeddedPrefix:producer_"`
}

// Configured route identity is separate from the final, signed pool producer.
// Empty physical fields mean unknown, never an inferred provider from a brand.
type ContextSummaryProducerIdentity struct {
	Kind          string `gorm:"size:32" json:"kind"`
	RequestID     string `gorm:"size:128" json:"request_id,omitempty"`
	ProviderID    string `gorm:"size:128" json:"provider_id,omitempty"`
	ActualModel   string `gorm:"size:128" json:"actual_model,omitempty"`
	UpstreamModel string `gorm:"size:128" json:"upstream_model,omitempty"`
	ReceiptDigest string `gorm:"size:64" json:"receipt_digest,omitempty"`
	StageIndex    int    `json:"stage_index"`
}

type ContextSummaryJobSpec struct {
	GenerationPolicy                                string
	Branch, IdempotencyKey, SourceDigest            string
	BlockKey                                        string
	OriginalModel, OriginalProvider, OriginalEffort string
	SourceRevision                                  int64
	SourceEpoch                                     int64
	Purpose                                         string
	Deadline                                        time.Time
	// ReusePublished creates an ordinary observation job whose base revision
	// precedes the already published same-source summary. It is set only by
	// the authenticated ordinary runner when no matching job exists, so a
	// recipient switch cannot manufacture another compression invocation.
	ReusePublished bool
}

type ContextSummaryInvocationSpec struct {
	Model, Provider, Effort string
	IsFallback              bool
	LeaseUntil              time.Time
}

type ContextSummaryUsage struct {
	InputTokens, OutputTokens, CacheReadTokens, CacheWriteTokens, ReasoningTokens int64
	UpstreamCostMicros                                                            int64
	CostKnown                                                                     bool
}

type ContextSummaryOutcome struct {
	State, ErrorCode string
	ActualModel      string
	Usage            ContextSummaryUsage
	Producer         ContextSummaryProducerIdentity
}

type ContextSummaryQuota struct {
	Used, Reserved, Remaining int
	NextEligibleAt            int64
}

type ContextSummaryStore struct {
	db  *gorm.DB
	now func() time.Time
}

func NewContextSummaryStore(db *gorm.DB, now func() time.Time) *ContextSummaryStore {
	if now == nil {
		now = time.Now
	}
	if db != nil {
		db = db.Session(&gorm.Session{Logger: logger.Discard})
	}
	return &ContextSummaryStore{db: db, now: now}
}

func contextSummaryKey(parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		fmt.Fprintf(h, "%d:", len(part))
		_, _ = h.Write([]byte(part))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (s *ContextSummaryStore) scopeKey(scope ContextSummaryScope) (string, error) {
	if s == nil || s.db == nil || scope.OwnerUserID <= 0 || len(scope.SessionID) == 0 || len(scope.SessionID) > 256 {
		return "", ErrContextSummaryInvalid
	}
	return contextSummaryKey(fmt.Sprint(scope.OwnerUserID), scope.SessionID), nil
}

// Writing the per-session row before any read serializes this short transaction
// across replicas on SQLite/MySQL/PostgreSQL. No process-global lock or network
// call is held here. SQLite busy errors fail closed and can be retried upstream.
func (s *ContextSummaryStore) mutate(ctx context.Context, scope ContextSummaryScope, active bool, fn func(*gorm.DB, *ContextSummarySession, int64) error) error {
	key, err := s.scopeKey(scope)
	if err != nil {
		return err
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&ContextSummarySession{}).Where("id = ? AND owner_user_id = ?", key, scope.OwnerUserID).UpdateColumn("mutation_sequence", gorm.Expr("mutation_sequence + 1"))
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrContextSummaryNotFound
		}
		var session ContextSummarySession
		if err := tx.Where("id = ?", key).First(&session).Error; err != nil {
			return err
		}
		now := s.now().UnixMilli()
		if active && session.ExpiresAt <= now {
			return ErrContextSummaryExpired
		}
		return fn(tx, &session, now)
	})
}

// TouchSession is only for a real authenticated user event. Reads, background
// summaries, retries, and sweeps must never extend the 72-hour lifetime.
func (s *ContextSummaryStore) TouchSession(ctx context.Context, scope ContextSummaryScope, activityAt time.Time) error {
	key, err := s.scopeKey(scope)
	if err != nil {
		return err
	}
	stamp, now := activityAt.UnixMilli(), s.now().UnixMilli()
	if stamp <= 0 || stamp > now || stamp+ContextSummaryRetention.Milliseconds() <= now {
		return ErrContextSummaryInvalid
	}
	initial := ContextSummarySession{ID: key, OwnerUserID: scope.OwnerUserID, SessionID: scope.SessionID, LifecycleEpoch: 1, LastUserActivityAt: stamp, ExpiresAt: stamp + ContextSummaryRetention.Milliseconds()}
	if err := s.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&initial).Error; err != nil {
		return err
	}
	return s.mutate(ctx, scope, false, func(tx *gorm.DB, session *ContextSummarySession, now int64) error {
		if stamp <= session.LastUserActivityAt {
			if session.ExpiresAt <= now {
				return ErrContextSummaryExpired
			}
			return nil
		}
		updates := map[string]interface{}{"last_user_activity_at": stamp, "expires_at": stamp + ContextSummaryRetention.Milliseconds()}
		if session.ExpiresAt <= now {
			updates["lifecycle_epoch"] = session.LifecycleEpoch + 1
			// Old payloads are immediately inaccessible through the epoch fence.
			// The bounded sweeper clears bytes; do not update every branch/job in
			// a user request while holding this session's row lock.
		}
		return tx.Model(session).Updates(updates).Error
	})
}

func validSummaryDigest(value string) bool {
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func (s *ContextSummaryStore) PutSource(ctx context.Context, scope ContextSummaryScope, branch string, expectedRevision int64, digest string, exactCiphertext string) (*ContextSummarySnapshot, error) {
	return s.putSource(ctx, scope, branch, 0, expectedRevision, digest, exactCiphertext)
}

// PutSourceAtEpoch binds encryption AAD to the same authoritative lifecycle as
// the CAS write. A concurrent expiry/new user event must force the caller to
// rebuild its encrypted payload, never import an old generation into a new one.
func (s *ContextSummaryStore) PutSourceAtEpoch(ctx context.Context, scope ContextSummaryScope, branch string, expectedEpoch, expectedRevision int64, digest string, exactCiphertext string) (*ContextSummarySnapshot, error) {
	if expectedEpoch < 1 {
		return nil, ErrContextSummaryInvalid
	}
	return s.putSource(ctx, scope, branch, expectedEpoch, expectedRevision, digest, exactCiphertext)
}

func (s *ContextSummaryStore) putSource(ctx context.Context, scope ContextSummaryScope, branch string, expectedEpoch, expectedRevision int64, digest string, exactCiphertext string) (*ContextSummarySnapshot, error) {
	if !validContextSummarySourceWrite(branch, expectedRevision, digest, exactCiphertext) {
		return nil, ErrContextSummaryInvalid
	}
	var snapshot ContextSummarySnapshot
	err := s.mutate(ctx, scope, true, func(tx *gorm.DB, session *ContextSummarySession, now int64) error {
		return putContextSummarySourceTx(tx, session, now, branch, expectedEpoch, expectedRevision, digest, exactCiphertext, &snapshot)
	})
	if err == nil {
		key, _ := s.scopeKey(scope)
		var session ContextSummarySession
		if e := s.db.WithContext(ctx).Where("id = ?", key).First(&session).Error; e == nil {
			snapshot.ExpiresAt = session.ExpiresAt
		}
	}
	return &snapshot, err
}

func validContextSummarySourceWrite(branch string, expectedRevision int64, digest, exactCiphertext string) bool {
	return len(branch) <= 256 && expectedRevision >= 0 && validSummaryDigest(digest) && len(exactCiphertext) <= 4<<20
}

// The caller owns the session mutation transaction. Completion publication uses
// this same CAS operation together with its completed-source registrations.
func putContextSummarySourceTx(tx *gorm.DB, session *ContextSummarySession, now int64, branch string, expectedEpoch, expectedRevision int64, digest, exactCiphertext string, snapshot *ContextSummarySnapshot) error {
	if expectedEpoch != 0 && expectedEpoch != session.LifecycleEpoch {
		return ErrContextSummaryConflict
	}
	id := contextSummaryKey(session.ID, branch)
	err := tx.Where("id = ?", id).First(snapshot).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if expectedRevision != 0 {
			return ErrContextSummaryConflict
		}
		*snapshot = ContextSummarySnapshot{ID: id, ScopeKey: session.ID, BranchKey: contextSummaryKey(branch), BranchID: branch, LifecycleEpoch: session.LifecycleEpoch, Revision: 1, SourceDigest: digest, ExactCiphertext: ContextSummaryCiphertext(exactCiphertext), UpdatedAt: now, HasPayload: len(exactCiphertext) > 0}
		return tx.Create(snapshot).Error
	}
	if err != nil {
		return err
	}
	if snapshot.LifecycleEpoch != session.LifecycleEpoch {
		if expectedRevision != 0 {
			return ErrContextSummaryConflict
		}
		*snapshot = ContextSummarySnapshot{ID: id, ScopeKey: session.ID, BranchKey: contextSummaryKey(branch), BranchID: branch, LifecycleEpoch: session.LifecycleEpoch, Revision: 1, SourceDigest: digest, ExactCiphertext: ContextSummaryCiphertext(exactCiphertext), UpdatedAt: now, HasPayload: len(exactCiphertext) > 0}
		return tx.Save(snapshot).Error
	}
	if snapshot.Revision != expectedRevision {
		return ErrContextSummaryConflict
	}
	if snapshot.SourceDigest == digest {
		return nil
	}
	snapshot.Revision++
	snapshot.SourceDigest, snapshot.ExactCiphertext, snapshot.UpdatedAt = digest, ContextSummaryCiphertext(exactCiphertext), now
	snapshot.HasPayload = len(snapshot.ExactCiphertext) > 0 || len(snapshot.SummaryCiphertext) > 0
	return tx.Save(snapshot).Error
}

func (s *ContextSummaryStore) Session(ctx context.Context, scope ContextSummaryScope) (*ContextSummarySession, error) {
	key, err := s.scopeKey(scope)
	if err != nil {
		return nil, err
	}
	var session ContextSummarySession
	if err := s.db.WithContext(ctx).Where("id = ? AND owner_user_id = ?", key, scope.OwnerUserID).First(&session).Error; err != nil {
		return nil, contextSummaryReadError(err)
	}
	if session.ExpiresAt <= s.now().UnixMilli() {
		return nil, ErrContextSummaryExpired
	}
	return &session, nil
}

func (s *ContextSummaryStore) Current(ctx context.Context, scope ContextSummaryScope, branch string) (*ContextSummarySnapshot, error) {
	return s.current(ctx, scope, branch, true, true)
}

// CurrentSummary excludes the potentially multi-megabyte exact source at SQL
// selection time, rather than allocating it and clearing it after the read.
func (s *ContextSummaryStore) CurrentSummary(ctx context.Context, scope ContextSummaryScope, branch string) (*ContextSummarySnapshot, error) {
	return s.current(ctx, scope, branch, true, false)
}

// Metadata performs the authoritative epoch/version check without loading cold
// ciphertext. A cache hit is usable only after this check, never in place of it.
func (s *ContextSummaryStore) Metadata(ctx context.Context, scope ContextSummaryScope, branch string) (*ContextSummarySnapshot, error) {
	return s.current(ctx, scope, branch, false, false)
}

func (s *ContextSummaryStore) current(ctx context.Context, scope ContextSummaryScope, branch string, includeSummary, includeExact bool) (*ContextSummarySnapshot, error) {
	key, err := s.scopeKey(scope)
	if err != nil || len(branch) > 256 {
		return nil, ErrContextSummaryInvalid
	}
	var row struct {
		ContextSummarySnapshot
		CurrentExpiresAt int64
	}
	columns := "summary_snapshot.id, summary_snapshot.scope_key, summary_snapshot.branch_key, summary_snapshot.branch_id, summary_snapshot.lifecycle_epoch, summary_snapshot.revision, summary_snapshot.source_digest, summary_snapshot.summary_revision, summary_snapshot.summary_source_revision, summary_snapshot.published_invocation_id, summary_snapshot.updated_at, summary_snapshot.has_payload, summary_session.expires_at AS current_expires_at"
	if includeSummary {
		columns += ", summary_snapshot.summary_ciphertext"
	}
	if includeExact {
		columns += ", summary_snapshot.exact_ciphertext, summary_snapshot.summary_coverage_ciphertext"
	}
	result := s.db.WithContext(ctx).Table("context_summary_snapshots AS summary_snapshot").
		Select(columns).
		Joins("JOIN context_summary_sessions AS summary_session ON summary_session.id = summary_snapshot.scope_key AND summary_session.lifecycle_epoch = summary_snapshot.lifecycle_epoch").
		Where("summary_snapshot.id = ? AND summary_session.id = ? AND summary_session.owner_user_id = ? AND summary_session.expires_at > ?", contextSummaryKey(key, branch), key, scope.OwnerUserID, s.now().UnixMilli()).Take(&row)
	if result.Error != nil {
		if !errors.Is(result.Error, gorm.ErrRecordNotFound) {
			return nil, result.Error
		}
		var session ContextSummarySession
		if err := s.db.WithContext(ctx).Where("id = ?", key).First(&session).Error; err != nil {
			return nil, contextSummaryReadError(err)
		}
		if session.ExpiresAt <= s.now().UnixMilli() {
			return nil, ErrContextSummaryExpired
		}
		return nil, ErrContextSummaryNotFound
	}
	row.ContextSummarySnapshot.ExpiresAt = row.CurrentExpiresAt
	return &row.ContextSummarySnapshot, nil
}

func contextSummaryReadError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrContextSummaryNotFound
	}
	return err
}

func (s *ContextSummaryStore) BeginJob(ctx context.Context, scope ContextSummaryScope, spec ContextSummaryJobSpec) (*ContextSummaryJob, bool, error) {
	if spec.BlockKey != "" && (!validSummaryDigest(spec.BlockKey) || spec.Purpose != ContextSummaryOrdinary) {
		return nil, false, ErrContextSummaryInvalid
	}
	if spec.GenerationPolicy != "" && (spec.GenerationPolicy != ContextSummaryOrdinaryInputBudgetPolicy || spec.Purpose != ContextSummaryOrdinary || spec.BlockKey == "") {
		return nil, false, ErrContextSummaryInvalid
	}
	if len(spec.Branch) > 256 || len(spec.IdempotencyKey) == 0 || len(spec.IdempotencyKey) > 256 || !validSummaryDigest(spec.SourceDigest) || spec.SourceRevision < 1 || len(spec.OriginalModel) == 0 || len(spec.OriginalModel) > 128 || len(spec.OriginalProvider) > 128 || len(spec.OriginalEffort) > 32 || (spec.Purpose != ContextSummaryOrdinary && spec.Purpose != ContextSummaryAdvanced) {
		return nil, false, ErrContextSummaryInvalid
	}
	var job ContextSummaryJob
	exists := false
	err := s.mutate(ctx, scope, true, func(tx *gorm.DB, session *ContextSummarySession, now int64) error {
		if spec.Deadline.UnixMilli() <= now {
			return ErrContextSummaryInvalid
		}
		if spec.SourceEpoch != 0 && spec.SourceEpoch != session.LifecycleEpoch {
			return ErrContextSummaryConflict
		}
		var snapshot ContextSummarySnapshot
		if err := tx.Select("id", "lifecycle_epoch", "revision", "source_digest", "summary_revision", "summary_source_revision").Where("id = ? AND lifecycle_epoch = ?", contextSummaryKey(session.ID, spec.Branch), session.LifecycleEpoch).First(&snapshot).Error; err != nil {
			return contextSummaryReadError(err)
		}
		if snapshot.Revision != spec.SourceRevision || snapshot.SourceDigest != spec.SourceDigest {
			return ErrContextSummaryConflict
		}
		// Epoch is deliberately absent from the quota identity but present in job
		// identity, so an expired generation cannot resurrect a retained result.
		// Coalesce the same source even when a retransmitted HTTP request gets a
		// different request ID. Client idempotency strings cannot buy new calls.
		id := contextSummaryKey(snapshot.ID, fmt.Sprint(session.LifecycleEpoch), fmt.Sprint(spec.SourceRevision), spec.SourceDigest, spec.Purpose)
		if spec.BlockKey != "" {
			id = contextSummaryKey(id, "block", spec.BlockKey)
		}
		err := tx.Where("id = ?", id).First(&job).Error
		if err == nil {
			if job.Purpose != spec.Purpose || job.SourceRevision != spec.SourceRevision || job.SourceDigest != spec.SourceDigest {
				return ErrContextSummaryConflict
			}
			exists = true
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		billing := "user"
		if spec.Purpose == ContextSummaryAdvanced {
			billing = "platform"
		}
		baseSummaryRevision := snapshot.SummaryRevision
		if spec.ReusePublished && spec.Purpose == ContextSummaryOrdinary && spec.BlockKey == "" && snapshot.SummaryRevision > 0 && snapshot.SummarySourceRevision == snapshot.Revision {
			baseSummaryRevision--
		}
		job = ContextSummaryJob{ID: id, ScopeKey: session.ID, SnapshotID: snapshot.ID, LifecycleEpoch: session.LifecycleEpoch, SourceRevision: spec.SourceRevision, BaseSummaryRevision: baseSummaryRevision, SourceDigest: spec.SourceDigest, BlockKey: spec.BlockKey, Purpose: spec.Purpose, BillingOwner: billing, OriginalModel: spec.OriginalModel, OriginalProvider: spec.OriginalProvider, OriginalEffort: spec.OriginalEffort, State: "pending", Deadline: spec.Deadline.UnixMilli(), NextAttemptAt: spec.Deadline.UnixMilli(), CreatedAt: now, UpdatedAt: now}
		job.GenerationPolicy = spec.GenerationPolicy
		return tx.Create(&job).Error
	})
	return &job, exists, err
}

func contextSummaryCurrentJob(tx *gorm.DB, session *ContextSummarySession, jobID string, now int64) (*ContextSummaryJob, error) {
	var job ContextSummaryJob
	if err := tx.Where("id = ? AND scope_key = ?", jobID, session.ID).First(&job).Error; err != nil {
		return nil, contextSummaryReadError(err)
	}
	if job.LifecycleEpoch != session.LifecycleEpoch || job.Deadline <= now {
		return nil, ErrContextSummaryExpired
	}
	var snapshot ContextSummarySnapshot
	if err := tx.Select("id", "lifecycle_epoch", "revision", "source_digest").Where("id = ? AND lifecycle_epoch = ?", job.SnapshotID, session.LifecycleEpoch).First(&snapshot).Error; err != nil {
		return nil, contextSummaryReadError(err)
	}
	if snapshot.Revision != job.SourceRevision || snapshot.SourceDigest != job.SourceDigest {
		return nil, ErrContextSummaryConflict
	}
	return &job, nil
}

// A valid source can acquire a newer completed summary without changing its
// revision. Check this separately before reservation/dispatch; successful
// Publish retries must still be able to observe their own incremented version.
func contextSummaryRequireBase(tx *gorm.DB, job *ContextSummaryJob) error {
	var snapshot ContextSummarySnapshot
	if err := tx.Select("summary_revision").Where("id = ?", job.SnapshotID).First(&snapshot).Error; err != nil {
		return contextSummaryReadError(err)
	}
	if snapshot.SummaryRevision != job.BaseSummaryRevision {
		return ErrContextSummaryConflict
	}
	return nil
}

func contextSummaryQuota(tx *gorm.DB, key string, now int64, exclude string) (*ContextSummaryQuota, error) {
	var invocations []ContextSummaryInvocation
	query := tx.Select("id", "state", "dispatched_at", "lease_until").Where("scope_key = ? AND astra_quota = ? AND NOT (state = ? AND error_code = ?) AND ((dispatched_at > ?) OR (state = ? AND lease_until > ?))", key, true, "released", "verified_not_dispatched", now-ContextSummaryQuotaWindow.Milliseconds(), "reserved", now)
	if exclude != "" {
		query = query.Where("id <> ?", exclude)
	}
	if err := query.Find(&invocations).Error; err != nil {
		return nil, err
	}
	q := &ContextSummaryQuota{Remaining: ContextSummaryQuotaMaximum}
	for _, invocation := range invocations {
		expires := invocation.DispatchedAt + ContextSummaryQuotaWindow.Milliseconds()
		if invocation.State == "reserved" {
			q.Reserved++
			expires = invocation.LeaseUntil
		} else {
			q.Used++
		}
		if q.NextEligibleAt == 0 || expires < q.NextEligibleAt {
			q.NextEligibleAt = expires
		}
	}
	q.Remaining -= q.Used + q.Reserved
	if q.Remaining < 0 {
		q.Remaining = 0
	}
	if q.Remaining > 0 {
		q.NextEligibleAt = 0
	}
	return q, nil
}

func (s *ContextSummaryStore) Quota(ctx context.Context, scope ContextSummaryScope) (*ContextSummaryQuota, error) {
	key, err := s.scopeKey(scope)
	if err != nil {
		return nil, err
	}
	return contextSummaryQuota(s.db.WithContext(ctx), key, s.now().UnixMilli(), "")
}

func (s *ContextSummaryStore) ReserveInvocation(ctx context.Context, scope ContextSummaryScope, jobID string, expectedFence int64, spec ContextSummaryInvocationSpec) (*ContextSummaryInvocation, error) {
	if len(spec.Model) == 0 || len(spec.Model) > 128 || len(spec.Provider) > 128 || len(spec.Effort) > 32 || expectedFence < 0 {
		return nil, ErrContextSummaryInvalid
	}
	var invocation ContextSummaryInvocation
	quotaDenied := false
	err := s.mutate(ctx, scope, true, func(tx *gorm.DB, session *ContextSummarySession, now int64) error {
		job, err := contextSummaryCurrentJob(tx, session, jobID, now)
		if err != nil {
			return err
		}
		if err := contextSummaryRequireBase(tx, job); err != nil {
			return err
		}
		if job.Fence != expectedFence || job.State == "succeeded" || job.State == "expired" || job.State == "failed" || spec.LeaseUntil.UnixMilli() <= now || spec.LeaseUntil.UnixMilli() > job.Deadline {
			return ErrContextSummaryConflict
		}
		if job.Purpose == ContextSummaryOrdinary {
			if spec.IsFallback || job.InvocationCount != 0 || spec.Model != job.OriginalModel || spec.Provider != job.OriginalProvider || spec.Effort != job.OriginalEffort {
				return ErrContextSummaryConflict
			}
		} else if spec.IsFallback {
			if !job.FallbackAuthorized || job.FallbackUsed || job.InvocationCount >= 2 || spec.Model != job.OriginalModel || spec.Provider != job.OriginalProvider || spec.Effort != job.OriginalEffort {
				return ErrContextSummaryConflict
			}
		} else if job.FallbackAuthorized || job.InvocationCount != 0 || spec.Model != ContextSummaryAstraModel || spec.Effort != "high" {
			return ErrContextSummaryConflict
		}
		astra := job.Purpose == ContextSummaryAdvanced && strings.EqualFold(spec.Model, ContextSummaryAstraModel)
		if astra {
			quota, err := contextSummaryQuota(tx, session.ID, now, "")
			if err != nil {
				return err
			}
			if quota.Remaining == 0 {
				quotaDenied = true
				return tx.Model(job).Updates(map[string]interface{}{"state": "deferred_quota", "updated_at": now, "last_error": "quota_exhausted", "next_attempt_at": quota.NextEligibleAt}).Error
			}
		}
		job.Fence++
		job.InvocationCount++
		job.FallbackUsed = job.FallbackUsed || spec.IsFallback
		job.State, job.UpdatedAt, job.LastError = "running", now, ""
		job.NextAttemptAt = spec.LeaseUntil.UnixMilli()
		invocation = ContextSummaryInvocation{ID: contextSummaryKey(job.ID, fmt.Sprint(job.Fence)), ScopeKey: session.ID, JobID: job.ID, Fence: job.Fence, Model: spec.Model, Provider: spec.Provider, Effort: spec.Effort, Purpose: job.Purpose, BillingOwner: job.BillingOwner, AstraQuota: astra, IsFallback: spec.IsFallback, State: "reserved", ReservedAt: now, LeaseUntil: spec.LeaseUntil.UnixMilli()}
		if err := tx.Create(&invocation).Error; err != nil {
			return err
		}
		return tx.Save(job).Error
	})
	if err == nil && quotaDenied {
		return nil, ErrContextSummaryQuota
	}
	return &invocation, err
}

// MarkDispatched must succeed immediately before the single network send. An
// ambiguous DB acknowledgement is NOT permission to send or retry this method.
func (s *ContextSummaryStore) MarkDispatched(ctx context.Context, scope ContextSummaryScope, id string, fence int64) error {
	return s.mutate(ctx, scope, true, func(tx *gorm.DB, session *ContextSummarySession, now int64) error {
		var inv ContextSummaryInvocation
		if err := tx.Where("id = ? AND scope_key = ?", id, session.ID).First(&inv).Error; err != nil {
			return contextSummaryReadError(err)
		}
		job, err := contextSummaryCurrentJob(tx, session, inv.JobID, now)
		if err != nil {
			return err
		}
		if err := contextSummaryRequireBase(tx, job); err != nil {
			return err
		}
		if inv.State != "reserved" || inv.Fence != fence || job.Fence != fence || inv.LeaseUntil <= now {
			return ErrContextSummaryConflict
		}
		if inv.AstraQuota {
			q, err := contextSummaryQuota(tx, session.ID, now, id)
			if err != nil {
				return err
			}
			if q.Remaining == 0 {
				return ErrContextSummaryQuota
			}
		}
		return tx.Model(&inv).Updates(map[string]interface{}{"state": "dispatched", "dispatched_at": now}).Error
	})
}

func validSummaryErrorCode(code string) bool {
	if len(code) > 64 {
		return false
	}
	for _, c := range code {
		if !(c >= 'a' && c <= 'z') && !(c >= '0' && c <= '9') && c != '_' {
			return false
		}
	}
	return true
}

// FinishInvocation is an accounting receipt, so late results can record usage
// after a fence change. They still cannot publish over the winning generation.
func (s *ContextSummaryStore) FinishInvocation(ctx context.Context, scope ContextSummaryScope, id string, fence int64, outcome ContextSummaryOutcome) error {
	u := outcome.Usage
	if (outcome.State != "succeeded" && outcome.State != "failed" && outcome.State != "unknown") || !validSummaryErrorCode(outcome.ErrorCode) || len(outcome.ActualModel) > 128 || u.InputTokens < 0 || u.OutputTokens < 0 || u.CacheReadTokens < 0 || u.CacheWriteTokens < 0 || u.ReasoningTokens < 0 || u.UpstreamCostMicros < 0 {
		return ErrContextSummaryInvalid
	}
	return s.mutate(ctx, scope, false, func(tx *gorm.DB, session *ContextSummarySession, now int64) error {
		var inv ContextSummaryInvocation
		if err := tx.Where("id = ? AND scope_key = ? AND fence = ?", id, session.ID, fence).First(&inv).Error; err != nil {
			return contextSummaryReadError(err)
		}
		actualModel := outcome.ActualModel
		if actualModel == "" {
			actualModel = inv.Model
		}
		if inv.State == "succeeded" || inv.State == "failed" {
			if inv.State == outcome.State && inv.ErrorCode == outcome.ErrorCode && inv.ActualModel == actualModel && inv.Producer == outcome.Producer && inv.InputTokens == u.InputTokens && inv.OutputTokens == u.OutputTokens && inv.CacheReadTokens == u.CacheReadTokens && inv.CacheWriteTokens == u.CacheWriteTokens && inv.ReasoningTokens == u.ReasoningTokens && inv.UpstreamCostMicros == u.UpstreamCostMicros && inv.CostKnown == u.CostKnown {
				return nil
			}
			return ErrContextSummaryConflict
		}
		if inv.State != "dispatched" && inv.State != "unknown" {
			return ErrContextSummaryConflict
		}
		inv.State, inv.ErrorCode, inv.FinishedAt = outcome.State, outcome.ErrorCode, now
		inv.ActualModel = actualModel
		inv.Producer = outcome.Producer
		inv.InputTokens, inv.OutputTokens, inv.CacheReadTokens, inv.CacheWriteTokens, inv.ReasoningTokens, inv.UpstreamCostMicros = u.InputTokens, u.OutputTokens, u.CacheReadTokens, u.CacheWriteTokens, u.ReasoningTokens, u.UpstreamCostMicros
		inv.CostKnown = u.CostKnown
		if err := tx.Save(&inv).Error; err != nil {
			return err
		}
		jobState := outcome.State
		if jobState == "succeeded" {
			jobState = "validating"
		} else if jobState == "failed" && !inv.IsFallback && inv.Purpose == ContextSummaryAdvanced {
			jobState = "primary_failed"
		}
		next := now
		if outcome.State == "unknown" && inv.LeaseUntil > next {
			next = inv.LeaseUntil
		}
		return tx.Model(&ContextSummaryJob{}).Where("id = ? AND fence = ? AND state NOT IN ?", inv.JobID, fence, []string{"succeeded", "expired"}).Updates(map[string]interface{}{"state": jobState, "last_error": outcome.ErrorCode, "updated_at": now, "next_attempt_at": next}).Error
	})
}

func (s *ContextSummaryStore) ReleaseUnsent(ctx context.Context, scope ContextSummaryScope, id string, fence int64) error {
	return s.mutate(ctx, scope, false, func(tx *gorm.DB, session *ContextSummarySession, now int64) error {
		var inv ContextSummaryInvocation
		if err := tx.Where("id = ? AND scope_key = ? AND fence = ?", id, session.ID, fence).First(&inv).Error; err != nil {
			return contextSummaryReadError(err)
		}
		if inv.State == "released" {
			return nil
		}
		if inv.State != "reserved" {
			return ErrContextSummaryConflict
		}
		if err := tx.Model(&inv).Updates(map[string]interface{}{"state": "released", "finished_at": now}).Error; err != nil {
			return err
		}
		state := "failed"
		if inv.Purpose == ContextSummaryAdvanced && !inv.IsFallback {
			state = "primary_failed"
		}
		return tx.Model(&ContextSummaryJob{}).Where("id = ? AND fence = ?", inv.JobID, fence).Updates(map[string]interface{}{"state": state, "updated_at": now, "last_error": "not_dispatched", "next_attempt_at": now}).Error
	})
}

// Only the orchestration service authorizes fallback after checking current
// permissions. Unknown results require a finite observation deadline first.
func (s *ContextSummaryStore) AuthorizeFallback(ctx context.Context, scope ContextSummaryScope, jobID string, expectedFence int64, reason string) error {
	if reason != "unavailable" && reason != "failed" && reason != "unknown_deadline" && reason != "invalid_result" {
		return ErrContextSummaryInvalid
	}
	return s.mutate(ctx, scope, true, func(tx *gorm.DB, session *ContextSummarySession, now int64) error {
		job, err := contextSummaryCurrentJob(tx, session, jobID, now)
		if err != nil {
			return err
		}
		if job.Purpose != ContextSummaryAdvanced || job.Fence != expectedFence || job.FallbackUsed || job.State == "succeeded" || job.State == "deferred_quota" {
			return ErrContextSummaryConflict
		}
		if job.InvocationCount == 0 {
			if reason != "unavailable" {
				return ErrContextSummaryConflict
			}
		} else {
			var inv ContextSummaryInvocation
			if err := tx.Where("job_id = ? AND fence = ?", job.ID, job.Fence).First(&inv).Error; err != nil {
				return err
			}
			switch reason {
			case "unknown_deadline":
				if (inv.State != "unknown" && inv.State != "dispatched") || inv.LeaseUntil > now {
					return ErrContextSummaryConflict
				}
				if inv.State == "dispatched" {
					if err := tx.Model(&inv).Update("state", "unknown").Error; err != nil {
						return err
					}
				}
			case "invalid_result":
				if inv.State != "succeeded" {
					return ErrContextSummaryConflict
				}
			case "failed", "unavailable":
				if inv.State != "failed" && inv.State != "released" {
					return ErrContextSummaryConflict
				}
			}
		}
		// Immediately fence the old publisher, even before reserving a fallback.
		return tx.Model(job).Updates(map[string]interface{}{"fallback_authorized": true, "fence": job.Fence + 1, "state": "fallback_ready", "updated_at": now, "last_error": reason, "next_attempt_at": job.Deadline}).Error
	})
}

func (s *ContextSummaryStore) Publish(ctx context.Context, scope ContextSummaryScope, invocationID string, fence int64, ciphertext string, coverage ...string) (*ContextSummarySnapshot, error) {
	if len(ciphertext) == 0 || len(ciphertext) > 4<<20 {
		return nil, ErrContextSummaryInvalid
	}
	if len(coverage) > 1 || len(coverage) == 1 && len(coverage[0]) > 1<<20 {
		return nil, ErrContextSummaryInvalid
	}
	var snapshot ContextSummarySnapshot
	err := s.mutate(ctx, scope, true, func(tx *gorm.DB, session *ContextSummarySession, now int64) error {
		var inv ContextSummaryInvocation
		if err := tx.Where("id = ? AND scope_key = ?", invocationID, session.ID).First(&inv).Error; err != nil {
			return contextSummaryReadError(err)
		}
		job, err := contextSummaryCurrentJob(tx, session, inv.JobID, now)
		if err != nil {
			return err
		}
		if inv.State != "succeeded" || inv.Fence != fence || job.Fence != fence {
			return ErrContextSummaryConflict
		}
		if err := tx.Where("id = ?", job.SnapshotID).First(&snapshot).Error; err != nil {
			return err
		}
		if job.State == "succeeded" {
			if snapshot.PublishedInvocationID == invocationID && string(snapshot.SummaryCiphertext) == ciphertext {
				return nil
			}
			return ErrContextSummaryConflict
		}
		if inv.LeaseUntil <= now {
			return ErrContextSummaryExpired
		}
		if snapshot.SummaryRevision != job.BaseSummaryRevision {
			return ErrContextSummaryConflict
		}
		snapshot.SummaryCiphertext = ContextSummaryCiphertext(ciphertext)
		snapshot.SummaryCoverageCiphertext = ""
		if len(coverage) == 1 {
			snapshot.SummaryCoverageCiphertext = ContextSummaryCiphertext(coverage[0])
		}
		snapshot.ExpiresAt = session.ExpiresAt
		snapshot.HasPayload = true
		snapshot.SummaryRevision++
		snapshot.SummarySourceRevision = job.SourceRevision
		snapshot.PublishedInvocationID, snapshot.UpdatedAt = invocationID, now
		if err := tx.Save(&snapshot).Error; err != nil {
			return err
		}
		return tx.Model(job).Updates(map[string]interface{}{"state": "succeeded", "updated_at": now, "last_error": ""}).Error
	})
	return &snapshot, err
}

func (s *ContextSummaryStore) GetJob(ctx context.Context, scope ContextSummaryScope, id string) (*ContextSummaryJob, error) {
	key, err := s.scopeKey(scope)
	if err != nil {
		return nil, err
	}
	var job ContextSummaryJob
	if err := s.db.WithContext(ctx).Where("id = ? AND scope_key = ?", id, key).First(&job).Error; err != nil {
		return nil, contextSummaryReadError(err)
	}
	session, err := s.Session(ctx, scope)
	if errors.Is(err, ErrContextSummaryExpired) || err == nil && session.LifecycleEpoch != job.LifecycleEpoch {
		job.State = "expired"
	} else if err != nil {
		return nil, err
	}
	return &job, nil
}

func (s *ContextSummaryStore) Invocations(ctx context.Context, scope ContextSummaryScope, jobID string) ([]ContextSummaryInvocation, error) {
	key, err := s.scopeKey(scope)
	if err != nil {
		return nil, err
	}
	var invocations []ContextSummaryInvocation
	err = s.db.WithContext(ctx).Where("scope_key = ? AND job_id = ?", key, jobID).Order("fence ASC").Limit(2).Find(&invocations).Error
	return invocations, err
}

func (s *ContextSummaryStore) GetInvocations(ctx context.Context, scope ContextSummaryScope, jobID string) ([]ContextSummaryInvocation, error) {
	return s.Invocations(ctx, scope, jobID)
}

// Invocation reads the exact producer receipt linked from a published
// summary. The link is metadata only; it never authorizes a new dispatch.
func (s *ContextSummaryStore) Invocation(ctx context.Context, scope ContextSummaryScope, id string) (*ContextSummaryInvocation, error) {
	key, err := s.scopeKey(scope)
	if err != nil || strings.TrimSpace(id) == "" {
		return nil, ErrContextSummaryInvalid
	}
	var invocation ContextSummaryInvocation
	if err := s.db.WithContext(ctx).Where("id = ? AND scope_key = ?", id, key).First(&invocation).Error; err != nil {
		return nil, contextSummaryReadError(err)
	}
	return &invocation, nil
}

// ResumeJob is a server-only recovery claim, after rechecking current user
// authorization. It cannot alter the original source, model, billing purpose,
// or invocation count. Unknown primary calls are fenced and handed to exactly
// one fallback; no replay of the original network request is permitted.
func (s *ContextSummaryStore) ResumeJob(ctx context.Context, scope ContextSummaryScope, jobID string, expectedFence int64, deadline time.Time) (*ContextSummaryJob, error) {
	var job ContextSummaryJob
	err := s.mutate(ctx, scope, true, func(tx *gorm.DB, session *ContextSummarySession, now int64) error {
		if deadline.UnixMilli() <= now || deadline.UnixMilli() > now+(180*time.Second).Milliseconds() {
			return ErrContextSummaryInvalid
		}
		if err := tx.Where("id = ? AND scope_key = ?", jobID, session.ID).First(&job).Error; err != nil {
			return contextSummaryReadError(err)
		}
		if job.LifecycleEpoch != session.LifecycleEpoch {
			return ErrContextSummaryExpired
		}
		if job.Fence != expectedFence || job.Purpose != ContextSummaryAdvanced || job.State == "succeeded" || job.State == "expired" || job.State == "failed" && !contextSummaryPreflightError(job.LastError) || job.FallbackUsed {
			return ErrContextSummaryConflict
		}
		var snapshot ContextSummarySnapshot
		if err := tx.Select("id", "lifecycle_epoch", "revision", "source_digest", "summary_revision").Where("id = ? AND lifecycle_epoch = ?", job.SnapshotID, session.LifecycleEpoch).First(&snapshot).Error; err != nil {
			return contextSummaryReadError(err)
		}
		if snapshot.Revision != job.SourceRevision || snapshot.SourceDigest != job.SourceDigest || snapshot.SummaryRevision != job.BaseSummaryRevision {
			return ErrContextSummaryConflict
		}
		switch job.State {
		case "failed":
			// Only an explicit authenticated recovery call reaches this branch.
			// Recheck real receipts; a local error label alone is not proof that
			// another request can be sent, and never replays a charged primary.
			resumeState, err := contextSummaryPreflightResumeState(tx, &job)
			if err != nil {
				return err
			}
			job.State, job.LastError = resumeState, ""
		case "deferred_quota":
			quota, err := contextSummaryQuota(tx, session.ID, now, "")
			if err != nil {
				return err
			}
			if quota.Remaining == 0 {
				return ErrContextSummaryQuota
			}
			if job.InvocationCount == 0 && !job.FallbackAuthorized {
				job.State = "pending"
			} else if job.FallbackAuthorized && job.InvocationCount < 2 {
				job.State = "fallback_ready"
			} else {
				return ErrContextSummaryConflict
			}
		case "unknown", "running":
			if job.InvocationCount != 1 {
				return ErrContextSummaryConflict
			}
			var latest ContextSummaryInvocation
			if err := tx.Where("job_id = ?", job.ID).Order("fence DESC").First(&latest).Error; err != nil {
				return err
			}
			if latest.IsFallback || latest.LeaseUntil > now {
				return ErrContextSummaryConflict
			}
			if latest.State == "reserved" {
				// The dispatch fence was never committed; releasing this expired
				// reservation cannot release a possibly-sent invocation.
				if err := tx.Model(&latest).Updates(map[string]interface{}{"state": "released", "finished_at": now}).Error; err != nil {
					return err
				}
			} else if latest.State == "dispatched" || latest.State == "unknown" {
				if err := tx.Model(&latest).Update("state", "unknown").Error; err != nil {
					return err
				}
			} else {
				return ErrContextSummaryConflict
			}
			job.FallbackAuthorized, job.State = true, "fallback_ready"
		case "primary_failed":
			if job.InvocationCount > 1 {
				return ErrContextSummaryConflict
			}
			job.FallbackAuthorized, job.State = true, "fallback_ready"
		case "fallback_ready":
			if !job.FallbackAuthorized || job.Deadline > now {
				return ErrContextSummaryConflict
			}
		case "pending":
			if job.InvocationCount != 0 || job.Deadline > now {
				return ErrContextSummaryConflict
			}
		default:
			return ErrContextSummaryConflict
		}
		job.Fence++
		job.Deadline, job.NextAttemptAt, job.UpdatedAt = deadline.UnixMilli(), deadline.UnixMilli(), now
		return tx.Save(&job).Error
	})
	return &job, err
}

type ContextSummaryDueJob struct {
	ContextSummaryJob
	OwnerUserID int
	SessionID   string
	Branch      string
}

// Each scan is bounded; the caller must authenticate/recheck each scope before
// invoking ResumeJob. This is a scheduling index, never an authorization grant.
func (s *ContextSummaryStore) ListDueJobs(ctx context.Context, limit int) ([]ContextSummaryDueJob, error) {
	if s == nil || s.db == nil || limit < 1 || limit > 100 {
		return nil, ErrContextSummaryInvalid
	}
	var jobs []ContextSummaryDueJob
	now := s.now().UnixMilli()
	err := s.db.WithContext(ctx).Table("context_summary_jobs AS summary_job").Select("summary_job.*, summary_session.owner_user_id, summary_session.session_id, summary_snapshot.branch_id AS branch").
		Joins("JOIN context_summary_sessions AS summary_session ON summary_session.id = summary_job.scope_key AND summary_session.lifecycle_epoch = summary_job.lifecycle_epoch").
		Joins("JOIN context_summary_snapshots AS summary_snapshot ON summary_snapshot.id = summary_job.snapshot_id AND summary_snapshot.lifecycle_epoch = summary_job.lifecycle_epoch AND summary_snapshot.revision = summary_job.source_revision AND summary_snapshot.source_digest = summary_job.source_digest AND summary_snapshot.summary_revision = summary_job.base_summary_revision").
		Where("summary_session.expires_at > ? AND summary_job.purpose = ? AND summary_job.fallback_used = ? AND summary_job.state IN ? AND summary_job.next_attempt_at <= ?", now, ContextSummaryAdvanced, false, []string{"deferred_quota", "unknown", "primary_failed", "fallback_ready", "running", "pending"}, now).
		Order("summary_job.next_attempt_at ASC").Limit(limit).Find(&jobs).Error
	return jobs, err
}

// ExpireBatch removes payloads in a bounded batch. Minimal scope/job/quota
// metadata remains so a stale worker cannot resurrect content or regain quota.
func (s *ContextSummaryStore) ExpireBatch(ctx context.Context, limit int) (int64, error) {
	if s == nil || s.db == nil || limit < 1 || limit > 1000 {
		return 0, ErrContextSummaryInvalid
	}
	var candidates []ContextSummarySnapshot
	if err := s.db.WithContext(ctx).Table("context_summary_snapshots AS summary_snapshot").Select("summary_snapshot.id, summary_snapshot.scope_key, summary_snapshot.lifecycle_epoch").
		Joins("JOIN context_summary_sessions AS summary_session ON summary_session.id = summary_snapshot.scope_key").
		Where("summary_snapshot.has_payload = ? AND (summary_session.expires_at <= ? OR summary_snapshot.lifecycle_epoch <> summary_session.lifecycle_epoch)", true, s.now().UnixMilli()).Order("summary_snapshot.id ASC").Limit(limit).Find(&candidates).Error; err != nil {
		return 0, err
	}
	var count int64
	for _, candidate := range candidates {
		var changed int64
		err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			now := s.now().UnixMilli()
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
			if session.ExpiresAt > now && session.LifecycleEpoch == candidate.LifecycleEpoch {
				return nil
			}
			result := tx.Model(&ContextSummarySnapshot{}).Where("id = ? AND lifecycle_epoch = ? AND has_payload = ?", candidate.ID, candidate.LifecycleEpoch, true).Updates(map[string]interface{}{"exact_ciphertext": "", "summary_ciphertext": "", "summary_coverage_ciphertext": "", "published_invocation_id": "", "has_payload": false, "updated_at": now})
			if result.Error != nil {
				return result.Error
			}
			changed = result.RowsAffected
			// Destination projections are derived payloads bound to the same
			// lifecycle epoch. Expire them with the snapshot so a later request
			// cannot recover a stale provider view after the 72-hour cutoff.
			projections := tx.Where("scope_key = ? AND lifecycle_epoch = ?", candidate.ScopeKey, candidate.LifecycleEpoch).Delete(&ContextSummaryProjection{})
			if projections.Error != nil {
				return projections.Error
			}
			changed += projections.RowsAffected
			return nil
		})
		if err != nil {
			return count, err
		}
		count += changed
	}
	// Payload rows and provenance-index rows share one caller-provided budget.
	// Expiry never touches user activity or drops still-current classifications.
	removed, err := s.expireSourceEventsBatch(ctx, limit-int(count))
	count += removed
	if err != nil || int(count) >= limit {
		return count, err
	}
	removed, err = s.ExpireBlockResultsBatch(ctx, min(ContextSummarySourceEventMaximum, limit-int(count)))
	count += removed
	if err != nil || int(count) >= limit {
		return count, err
	}
	removed, err = s.ExpireCheckpointImportsBatch(ctx, limit-int(count))
	count += removed
	if err != nil || int(count) >= limit {
		return count, err
	}
	removed, err = s.expireNativeCheckpointsBatch(ctx, limit-int(count))
	return count + removed, err
}
