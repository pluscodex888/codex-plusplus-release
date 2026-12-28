package model

import (
	"context"
	"errors"
	"strings"

	"gorm.io/gorm"
)

// This is a per-query/batch bound, not the lifetime size of cold provenance.
// Live source identities must survive later completions until epoch expiry.
const ContextSummarySourceEventMaximum = 256

type ContextSummarySourceKind string

const (
	ContextSummarySourceUser      ContextSummarySourceKind = "user_message"
	ContextSummarySourceAssistant ContextSummarySourceKind = "assistant_response"
	ContextSummarySourceTool      ContextSummarySourceKind = "tool_result"
	ContextSummarySourceServer    ContextSummarySourceKind = "server_event"
)

type ContextSummarySourceClassification string

const (
	ContextSummarySourceProtected          ContextSummarySourceClassification = "protected"
	ContextSummarySourceVerifiedBackground ContextSummarySourceClassification = "verified_background"
)

// Cold provenance survives omission from the current history. Optional witnesses
// contain only service-encrypted accepted canonical items, never plaintext.
type ContextSummarySourceEvent struct {
	ID                      string `gorm:"primaryKey;size:64"`
	ScopeKey                string `gorm:"size:64;index:idx_summary_source_branch,priority:1;index:idx_summary_source_witness,priority:1"`
	BranchKey               string `gorm:"size:64;index:idx_summary_source_branch,priority:2;index:idx_summary_source_witness,priority:2"`
	EventKey                string `gorm:"size:64"`
	LifecycleEpoch          int64  `gorm:"index:idx_summary_source_witness,priority:3"`
	EventRevision           int64
	ContentSHA256           string                             `gorm:"size:64"`
	SourceKind              ContextSummarySourceKind           `gorm:"size:32"`
	Classification          ContextSummarySourceClassification `gorm:"size:32"`
	ClassificationRevision  int64
	CompletedAt             int64
	RegisteredSequence      int64                    `gorm:"index:idx_summary_source_branch,priority:3"`
	WitnessComparableSHA256 string                   `gorm:"size:64;index:idx_summary_source_witness,priority:4" json:"-"`
	WitnessSHA256           string                   `gorm:"size:64" json:"-"`
	WitnessBytes            int                      `json:"-"`
	WitnessCiphertext       ContextSummaryCiphertext `json:"-"`
}

type ContextSummarySourceIdentity struct {
	EventID                string
	EventRevision          int64
	ContentSHA256          string
	SourceKind             ContextSummarySourceKind
	ClassificationRevision int64
}

// ContentSHA256 must be computed by the server from the actual canonical input
// bytes. A client-supplied hash or classification is not trusted evidence.
type ContextSummarySourceReference struct {
	EventID       string
	ContentSHA256 string
}

// Only server-side completion/classification code may construct a registration.
// In particular, a public JSON flag, assistant role or successful model status
// alone does not establish that the contents are credential-free background.
type ContextSummarySourceEventRegistration struct {
	identity              ContextSummarySourceIdentity
	expectedEventRevision int64
	classification        ContextSummarySourceClassification
	witness               *ContextSummarySourceWitnessWrite
	reclassification      bool
}

// Reject even decoding into an already constructed registration: otherwise a
// DTO binder could accidentally retain its trusted classification capability.
func (*ContextSummarySourceEventRegistration) UnmarshalJSON([]byte) error {
	return ErrContextSummaryInvalid
}

func NewProtectedSummarySource(identity ContextSummarySourceIdentity, expectedEventRevision int64) (ContextSummarySourceEventRegistration, error) {
	return newContextSummarySourceRegistration(identity, expectedEventRevision, ContextSummarySourceProtected)
}

// Caller must positively classify this completed event using trusted server
// records. This constructor deliberately does not infer trust from SourceKind.
func NewVerifiedBackgroundSummarySource(identity ContextSummarySourceIdentity, expectedEventRevision int64) (ContextSummarySourceEventRegistration, error) {
	return newContextSummarySourceRegistration(identity, expectedEventRevision, ContextSummarySourceVerifiedBackground)
}

// Reclassification updates existing, unchanged completed bytes. Unlike an
// ordinary source revision it cannot invalidate a retained native mapping.
// The native-mapping absence check runs under the publication session lock.
func NewReclassifiedBackgroundSummarySource(identity ContextSummarySourceIdentity, expectedEventRevision int64) (ContextSummarySourceEventRegistration, error) {
	registration, err := NewVerifiedBackgroundSummarySource(identity, expectedEventRevision)
	if err != nil || expectedEventRevision < 1 {
		return ContextSummarySourceEventRegistration{}, ErrContextSummaryInvalid
	}
	registration.reclassification = true
	return registration, nil
}

func newContextSummarySourceRegistration(identity ContextSummarySourceIdentity, expectedEventRevision int64, classification ContextSummarySourceClassification) (ContextSummarySourceEventRegistration, error) {
	if !validContextSummarySourceIdentity(identity) || expectedEventRevision < 0 || identity.EventRevision <= expectedEventRevision {
		return ContextSummarySourceEventRegistration{}, ErrContextSummaryInvalid
	}
	return ContextSummarySourceEventRegistration{identity: identity, expectedEventRevision: expectedEventRevision, classification: classification}, nil
}

func validContextSummarySourceIdentity(identity ContextSummarySourceIdentity) bool {
	if strings.TrimSpace(identity.EventID) == "" || len(identity.EventID) > 256 || identity.EventRevision <= 0 || identity.ClassificationRevision <= 0 || !validSummaryDigest(identity.ContentSHA256) {
		return false
	}
	switch identity.SourceKind {
	case ContextSummarySourceUser, ContextSummarySourceAssistant, ContextSummarySourceTool, ContextSummarySourceServer:
		return true
	default:
		return false
	}
}

// RegisterCompletedSourceEvent is an internal server API. First registration
// requires expected revision zero; updates require an exact prior revision and
// a greater new revision. Byte-identical duplicate completion is idempotent.
// The short session transaction serializes replicas and never performs network
// calls, loads source payloads or extends the user-activity deadline.
func (s *ContextSummaryStore) RegisterCompletedSourceEvent(ctx context.Context, scope ContextSummaryScope, branch string, expectedEpoch int64, registration ContextSummarySourceEventRegistration) (*ContextSummarySourceEvent, error) {
	if len(branch) > 256 || expectedEpoch <= 0 || !validContextSummarySourceRegistration(registration) {
		return nil, ErrContextSummaryInvalid
	}
	var result *ContextSummarySourceEvent
	err := s.mutate(ctx, scope, true, func(tx *gorm.DB, session *ContextSummarySession, now int64) error {
		var err error
		result, err = registerCompletedSourceEventTx(tx, session, now, branch, expectedEpoch, registration)
		return err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// PutSourceWithCompletedEventsAtEpoch publishes a completion and its provenance
// together. Readers see either the prior snapshot or the complete new one; a
// rejected event rolls back the source CAS and every event in this batch.
func (s *ContextSummaryStore) PutSourceWithCompletedEventsAtEpoch(ctx context.Context, scope ContextSummaryScope, branch string, expectedEpoch, expectedRevision int64, digest, exactCiphertext string, registrations []ContextSummarySourceEventRegistration) (*ContextSummarySnapshot, error) {
	return s.PutSourceWithCompletedEventsAndNativeCheckpointsAtEpoch(ctx, scope, branch, expectedEpoch, expectedRevision, digest, exactCiphertext, registrations, nil)
}

// Accepted native mappings and their source/event authority become visible in
// one transaction. The same digest permits scoped restoration of an archived
// mapping without rewriting the current source snapshot.
func (s *ContextSummaryStore) PutSourceWithCompletedEventsAndNativeCheckpointsAtEpoch(ctx context.Context, scope ContextSummaryScope, branch string, expectedEpoch, expectedRevision int64, digest, exactCiphertext string, registrations []ContextSummarySourceEventRegistration, native []ContextSummaryNativeCheckpointWrite) (*ContextSummarySnapshot, error) {
	if expectedEpoch <= 0 || !validContextSummarySourceWrite(branch, expectedRevision, digest, exactCiphertext) || len(registrations) > ContextSummarySourceEventMaximum || !validNativeCheckpointWrites(native, expectedRevision+1) {
		return nil, ErrContextSummaryInvalid
	}
	for _, registration := range registrations {
		if !validContextSummarySourceRegistration(registration) {
			return nil, ErrContextSummaryInvalid
		}
	}
	if !validSourceWitnessBatch(registrations) {
		return nil, ErrContextSummaryInvalid
	}
	var snapshot ContextSummarySnapshot
	err := s.mutate(ctx, scope, true, func(tx *gorm.DB, session *ContextSummarySession, now int64) error {
		if err := putContextSummarySourceTx(tx, session, now, branch, expectedEpoch, expectedRevision, digest, exactCiphertext, &snapshot); err != nil {
			return err
		}
		for _, registration := range registrations {
			if _, err := registerCompletedSourceEventTx(tx, session, now, branch, expectedEpoch, registration); err != nil {
				return err
			}
		}
		if err := putNativeCheckpointsTx(tx, session, branch, snapshot.Revision, now, native); err != nil {
			return err
		}
		snapshot.ExpiresAt = session.ExpiresAt
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &snapshot, nil
}

func validContextSummarySourceRegistration(registration ContextSummarySourceEventRegistration) bool {
	return validContextSummarySourceIdentity(registration.identity) && registration.expectedEventRevision >= 0 && registration.identity.EventRevision > registration.expectedEventRevision &&
		(registration.classification == ContextSummarySourceProtected || registration.classification == ContextSummarySourceVerifiedBackground) && validSourceWitnessWrite(registration.witness) && (registration.witness == nil || registration.identity.SourceKind == ContextSummarySourceAssistant)
}

func registerCompletedSourceEventTx(tx *gorm.DB, session *ContextSummarySession, now int64, branch string, expectedEpoch int64, registration ContextSummarySourceEventRegistration) (*ContextSummarySourceEvent, error) {
	if session.LifecycleEpoch != expectedEpoch {
		return nil, ErrContextSummaryConflict
	}
	identity := registration.identity
	branchKey, eventKey := contextSummaryKey(branch), contextSummaryKey(identity.EventID)
	id := contextSummaryKey(session.ID, branchKey, eventKey)
	var existing ContextSummarySourceEvent
	err := tx.Where("id = ?", id).First(&existing).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if registration.reclassification {
		if err != nil || existing.LifecycleEpoch != expectedEpoch || existing.EventRevision != registration.expectedEventRevision ||
			existing.ContentSHA256 != identity.ContentSHA256 || existing.SourceKind != ContextSummarySourceAssistant ||
			identity.SourceKind != ContextSummarySourceAssistant || existing.Classification != ContextSummarySourceProtected ||
			identity.ClassificationRevision <= existing.ClassificationRevision || existing.CompletedAt <= 0 {
			return nil, ErrContextSummaryConflict
		}
		var native ContextSummaryNativeCheckpoint
		nativeErr := tx.Select("id").Where("scope_key = ? AND branch_key = ? AND lifecycle_epoch = ?", session.ID, branchKey, expectedEpoch).Take(&native).Error
		if nativeErr == nil {
			return nil, ErrContextSummaryConflict
		}
		if !errors.Is(nativeErr, gorm.ErrRecordNotFound) {
			return nil, nativeErr
		}
	}
	if err == nil && existing.LifecycleEpoch == expectedEpoch {
		if existing.EventRevision == identity.EventRevision {
			if existing.ContentSHA256 != identity.ContentSHA256 || existing.SourceKind != identity.SourceKind || existing.ClassificationRevision != identity.ClassificationRevision || existing.Classification != registration.classification || existing.CompletedAt <= 0 {
				return nil, ErrContextSummaryConflict
			}
			if err := attachSourceWitness(tx, &existing, registration.witness); err != nil {
				return nil, err
			}
			return &existing, nil
		}
		if existing.EventRevision != registration.expectedEventRevision || identity.ClassificationRevision < existing.ClassificationRevision {
			return nil, ErrContextSummaryConflict
		}
	} else if registration.expectedEventRevision != 0 {
		return nil, ErrContextSummaryConflict
	}
	result := ContextSummarySourceEvent{ID: id, ScopeKey: session.ID, BranchKey: branchKey, EventKey: eventKey, LifecycleEpoch: expectedEpoch, EventRevision: identity.EventRevision, ContentSHA256: identity.ContentSHA256, SourceKind: identity.SourceKind, Classification: registration.classification, ClassificationRevision: identity.ClassificationRevision, CompletedAt: now, RegisteredSequence: session.MutationSequence}
	if registration.reclassification {
		result.CompletedAt = existing.CompletedAt
	}
	setSourceWitness(&result, registration.witness)
	if err := tx.Save(&result).Error; err != nil {
		return nil, err
	}
	// ExpireBatch owns lifecycle cleanup; a batch bound is not a limit on the
	// live identities required by a still-current summary or checkpoint.
	return &result, nil
}

// The cursor is internal pagination state, never a client classification proof.
// A session mutation between pages requires a fresh scan instead of silently
// skipping an edited row or mixing two authoritative source versions.
type ContextSummarySourcePageCursor struct {
	ScopeKey, BranchKey string
	LifecycleEpoch      int64
	MutationSequence    int64
	RegisteredSequence  int64
	ID                  string
}

type ContextSummarySourcePage struct {
	Events []ContextSummarySourceEvent
	Next   *ContextSummarySourcePageCursor
}

// SourceEventsPage enumerates metadata only, in stable indexed order, at most
// 256 rows per call. It grants no compression rights; callers must still use
// the exact source hash/revision and live classification at the send boundary.
// A full final page may be followed by one empty page. No read renews activity.
func (s *ContextSummaryStore) SourceEventsPage(ctx context.Context, scope ContextSummaryScope, branch string, expectedEpoch int64, cursor *ContextSummarySourcePageCursor, limit int) (ContextSummarySourcePage, error) {
	page := ContextSummarySourcePage{Events: []ContextSummarySourceEvent{}}
	key, err := s.scopeKey(scope)
	if err != nil || len(branch) > 256 || expectedEpoch <= 0 || limit < 1 || limit > ContextSummarySourceEventMaximum {
		return page, ErrContextSummaryInvalid
	}
	branchKey := contextSummaryKey(branch)
	session, err := s.Session(ctx, scope)
	if err != nil {
		return page, err
	}
	if session.LifecycleEpoch != expectedEpoch {
		return page, ErrContextSummaryConflict
	}
	fence := session.MutationSequence
	if cursor != nil {
		if cursor.ScopeKey != key || cursor.BranchKey != branchKey || cursor.LifecycleEpoch != expectedEpoch || cursor.MutationSequence < 1 || cursor.RegisteredSequence < 1 || cursor.RegisteredSequence > cursor.MutationSequence || !validSummaryDigest(cursor.ID) {
			return page, ErrContextSummaryInvalid
		}
		if cursor.MutationSequence != fence {
			return page, ErrContextSummaryConflict
		}
	}
	query := s.db.WithContext(ctx).Where("scope_key = ? AND branch_key = ? AND lifecycle_epoch = ? AND registered_sequence <= ?", key, branchKey, expectedEpoch, fence)
	if cursor != nil {
		query = query.Where("(registered_sequence > ? OR (registered_sequence = ? AND id > ?))", cursor.RegisteredSequence, cursor.RegisteredSequence, cursor.ID)
	}
	if err = query.Omit("WitnessCiphertext").Order("registered_sequence ASC").Order("id ASC").Limit(limit).Find(&page.Events).Error; err != nil {
		return ContextSummarySourcePage{}, err
	}
	// A change between the metadata fence and row query must not be mistaken
	// for an empty/complete page. This is read-only and uses no global lock.
	current, err := s.Session(ctx, scope)
	if err != nil {
		return ContextSummarySourcePage{}, err
	}
	if current.LifecycleEpoch != expectedEpoch || current.MutationSequence != fence {
		return ContextSummarySourcePage{}, ErrContextSummaryConflict
	}
	if len(page.Events) == limit {
		last := page.Events[len(page.Events)-1]
		page.Next = &ContextSummarySourcePageCursor{ScopeKey: key, BranchKey: branchKey, LifecycleEpoch: expectedEpoch, MutationSequence: fence, RegisteredSequence: last.RegisteredSequence, ID: last.ID}
	}
	return page, nil
}

// The single-record API shares the batch boundary so identity validation cannot
// diverge between ordinary and bulk admission.
func (s *ContextSummaryStore) MatchVerifiedBackgroundSource(ctx context.Context, scope ContextSummaryScope, branch string, expectedEpoch int64, identity ContextSummarySourceIdentity) (bool, error) {
	matched, err := s.MatchVerifiedBackgroundSources(ctx, scope, branch, expectedEpoch, []ContextSummarySourceIdentity{identity})
	if err != nil {
		return false, err
	}
	return matched[0], nil
}

// MatchVerifiedBackgroundSources returns one result per input identity, in the
// original order. A nonempty batch uses one metadata-only SQL statement, with
// at most 256 identities/rows. Missing, stale, protected, incomplete and unknown
// events grant no compression rights. Caller-provided classification is never
// accepted; only the persisted server classification can grant a match.
func (s *ContextSummaryStore) MatchVerifiedBackgroundSources(ctx context.Context, scope ContextSummaryScope, branch string, expectedEpoch int64, identities []ContextSummarySourceIdentity) ([]bool, error) {
	return s.matchCompletedSources(ctx, scope, branch, expectedEpoch, identities, false)
}

// MatchCompletedSources verifies provenance for lossless history projection.
// Protected events can match here, but this grants no compression permission.
func (s *ContextSummaryStore) MatchCompletedSources(ctx context.Context, scope ContextSummaryScope, branch string, expectedEpoch int64, identities []ContextSummarySourceIdentity) ([]bool, error) {
	return s.matchCompletedSources(ctx, scope, branch, expectedEpoch, identities, true)
}

func (s *ContextSummaryStore) matchCompletedSources(ctx context.Context, scope ContextSummaryScope, branch string, expectedEpoch int64, identities []ContextSummarySourceIdentity, includeProtected bool) ([]bool, error) {
	key, err := s.scopeKey(scope)
	if err != nil {
		return nil, err
	}
	if len(branch) > 256 || expectedEpoch <= 0 || len(identities) > ContextSummarySourceEventMaximum {
		return nil, ErrContextSummaryInvalid
	}
	branchKey := contextSummaryKey(branch)
	ids := make([]string, 0, len(identities))
	seen := make(map[string]bool, len(identities))
	for _, identity := range identities {
		if !validContextSummarySourceIdentity(identity) {
			return nil, ErrContextSummaryInvalid
		}
		id := contextSummaryKey(key, branchKey, contextSummaryKey(identity.EventID))
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	matched := make([]bool, len(identities))
	if len(ids) == 0 {
		return matched, nil
	}
	byID, err := s.completedSourceEvents(ctx, scope.OwnerUserID, key, branchKey, expectedEpoch, ids, includeProtected)
	if err != nil {
		return nil, err
	}
	for i, identity := range identities {
		event, ok := byID[contextSummaryKey(key, branchKey, contextSummaryKey(identity.EventID))]
		matched[i] = ok && event.EventKey == contextSummaryKey(identity.EventID) && event.EventRevision == identity.EventRevision && event.ContentSHA256 == identity.ContentSHA256 && event.SourceKind == identity.SourceKind && event.ClassificationRevision == identity.ClassificationRevision
	}
	return matched, nil
}

// ResolveVerifiedBackgroundSources resolves server-owned revision/classification
// facts for at most 256 exact event ID/content-hash references in one query.
// Results preserve input order; unknown or changed bytes remain nil and must
// remain protected. This is not an enumeration or a classification endpoint.
// Call MatchVerifiedBackgroundSources again at the send boundary if admission
// and actual dispatch are separated by other work.
func (s *ContextSummaryStore) ResolveVerifiedBackgroundSources(ctx context.Context, scope ContextSummaryScope, branch string, expectedEpoch int64, references []ContextSummarySourceReference) ([]*ContextSummarySourceIdentity, error) {
	key, err := s.scopeKey(scope)
	if err != nil {
		return nil, err
	}
	if len(branch) > 256 || expectedEpoch <= 0 || len(references) > ContextSummarySourceEventMaximum {
		return nil, ErrContextSummaryInvalid
	}
	branchKey := contextSummaryKey(branch)
	ids := make([]string, 0, len(references))
	seen := make(map[string]bool, len(references))
	for _, reference := range references {
		if strings.TrimSpace(reference.EventID) == "" || len(reference.EventID) > 256 || !validSummaryDigest(reference.ContentSHA256) {
			return nil, ErrContextSummaryInvalid
		}
		id := contextSummaryKey(key, branchKey, contextSummaryKey(reference.EventID))
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	resolved := make([]*ContextSummarySourceIdentity, len(references))
	if len(ids) == 0 {
		return resolved, nil
	}
	byID, err := s.verifiedSourceEvents(ctx, scope.OwnerUserID, key, branchKey, expectedEpoch, ids)
	if err != nil {
		return nil, err
	}
	for i, reference := range references {
		event, ok := byID[contextSummaryKey(key, branchKey, contextSummaryKey(reference.EventID))]
		if !ok || event.EventKey != contextSummaryKey(reference.EventID) || event.ContentSHA256 != reference.ContentSHA256 {
			continue
		}
		identity := ContextSummarySourceIdentity{EventID: reference.EventID, EventRevision: event.EventRevision, ContentSHA256: event.ContentSHA256, SourceKind: event.SourceKind, ClassificationRevision: event.ClassificationRevision}
		if validContextSummarySourceIdentity(identity) {
			resolved[i] = &identity
		}
	}
	return resolved, nil
}

func (s *ContextSummaryStore) verifiedSourceEvents(ctx context.Context, ownerUserID int, key, branchKey string, expectedEpoch int64, ids []string) (map[string]ContextSummarySourceEvent, error) {
	return s.completedSourceEvents(ctx, ownerUserID, key, branchKey, expectedEpoch, ids, false)
}

func (s *ContextSummaryStore) completedSourceEvents(ctx context.Context, ownerUserID int, key, branchKey string, expectedEpoch int64, ids []string, includeProtected bool) (map[string]ContextSummarySourceEvent, error) {
	var found []ContextSummarySourceEvent
	classifications := []ContextSummarySourceClassification{ContextSummarySourceVerifiedBackground}
	if includeProtected {
		classifications = append(classifications, ContextSummarySourceProtected)
	}
	err := s.db.WithContext(ctx).Table("context_summary_source_events AS se").
		Select("se.id, se.event_key, se.event_revision, se.content_sha256, se.source_kind, se.classification_revision").
		Joins("JOIN context_summary_sessions AS ss ON ss.id = se.scope_key AND ss.lifecycle_epoch = se.lifecycle_epoch").
		Where("se.id IN ? AND se.scope_key = ? AND se.branch_key = ? AND se.lifecycle_epoch = ?", ids, key, branchKey, expectedEpoch).
		Where("ss.owner_user_id = ? AND ss.expires_at > ?", ownerUserID, s.now().UnixMilli()).
		Where("se.classification IN ? AND se.completed_at > ?", classifications, 0).
		Limit(ContextSummarySourceEventMaximum).Find(&found).Error
	if err != nil {
		return nil, err
	}
	byID := make(map[string]ContextSummarySourceEvent, len(found))
	for _, event := range found {
		byID[event.ID] = event
	}
	return byID, nil
}

// Called only with the remaining shared ExpireBatch row budget. Selection is
// bounded and contains no payload columns. Deletion rechecks current lifecycle
// under the same per-session database lock used by trusted event registration.
func (s *ContextSummaryStore) expireSourceEventsBatch(ctx context.Context, limit int) (int64, error) {
	if limit <= 0 {
		return 0, nil
	}
	var candidates []ContextSummarySourceEvent
	if err := s.db.WithContext(ctx).Table("context_summary_source_events AS se").
		Select("se.id, se.scope_key, se.lifecycle_epoch, se.event_revision, se.registered_sequence").
		Joins("JOIN context_summary_sessions AS ss ON ss.id = se.scope_key").
		Where("ss.expires_at <= ? OR se.lifecycle_epoch <> ss.lifecycle_epoch", s.now().UnixMilli()).
		Order("se.id ASC").Limit(limit).Find(&candidates).Error; err != nil {
		return 0, err
	}
	var count int64
	for _, candidate := range candidates {
		changed, err := s.expireSourceEvent(ctx, candidate)
		count += changed
		if err != nil {
			return count, err
		}
	}
	return count, nil
}

func (s *ContextSummaryStore) expireSourceEvent(ctx context.Context, candidate ContextSummarySourceEvent) (int64, error) {
	var count int64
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
		result := tx.Where("id = ? AND scope_key = ? AND lifecycle_epoch = ? AND event_revision = ? AND registered_sequence = ?", candidate.ID, candidate.ScopeKey, candidate.LifecycleEpoch, candidate.EventRevision, candidate.RegisteredSequence).Delete(&ContextSummarySourceEvent{})
		if result.Error != nil {
			return result.Error
		}
		count = result.RowsAffected
		return nil
	})
	if err != nil {
		return 0, err
	}
	return count, nil
}
