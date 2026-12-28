package service

import (
	"context"
	"encoding/base64"
	"errors"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const teamExecutionIndexSchema = "team-execution-index/v1"

// Change only with an applicable, validated reader/index implementation fix;
// application releases and report timestamps never reset a failed page.
const teamExecutionIndexReaderRevision = "execution-index-r485.1"
const teamExecutionIndexPageLimit = 2 << 20

type teamExecutionIndexSource struct {
	Kind     string `json:"kind"`
	Expected int64  `json:"expected"`
	Scanned  int64  `json:"scanned"`
	Complete bool   `json:"complete"`
}

var teamExecutionIndexSafeCode = regexp.MustCompile(`^[a-z][a-z0-9_]{0,127}$`)

func (s TeamProjectArchiveService) executionReaderRevision() string {
	if s.executionIndexReaderRevision != "" {
		return s.executionIndexReaderRevision
	}
	return teamExecutionIndexReaderRevision
}

func executionIndexSources(cut model.TeamProjectFactCapture) ([]teamExecutionIndexSource, error) {
	counts := map[string]int64{}
	if len(cut.SourceCountsJSON) > 16384 || common.Unmarshal([]byte(cut.SourceCountsJSON), &counts) != nil {
		return nil, errors.New("team_execution_index_source_receipt_invalid")
	}
	byTable := map[string]string{}
	for _, spec := range model.TeamProjectFactSourceSpecs() {
		byTable[spec.SourceTable] = spec.Kind
	}
	result := make([]teamExecutionIndexSource, 0, len(teamExecutionEvidenceSources))
	for _, source := range teamExecutionEvidenceSources {
		n, ok := counts[byTable[source.table]]
		if !ok || n < 0 {
			return nil, errors.New("team_execution_index_source_receipt_invalid")
		}
		result = append(result, teamExecutionIndexSource{Kind: source.kind, Expected: n})
	}
	return result, nil
}

func executionIndexCursor(captureID, ownerKey, projectID string, userID int, answerUserID, raw string) (teamCapturedExecutionCursor, error) {
	c := teamCapturedExecutionCursor{Schema: teamCapturedExecutionSchema, Scope: teamScopeKey(ownerKey, projectID, userID, answerUserID), CaptureID: captureID}
	if raw != "" {
		b, err := base64.RawURLEncoding.DecodeString(raw)
		if len(raw) > 2048 || err != nil || common.DecodeJsonStrict(b, &c) != nil || c.Schema != teamCapturedExecutionSchema || c.Scope != teamScopeKey(ownerKey, projectID, userID, answerUserID) || c.CaptureID != captureID || c.Source < 0 || c.Source >= len(teamExecutionEvidenceSources) || len(c.After) > 256 {
			return c, errors.New("team_execution_index_cursor_invalid")
		}
	}
	return c, nil
}

// Validate the bounded head, including all eight source EOF counts. It never
// loads the full descriptor set or restarts collection to infer completeness.
func executionIndexState(row model.TeamProjectExecutionIndex, p model.TeamProject, cut model.TeamProjectFactCapture) ([]teamExecutionIndexSource, error) {
	if row.CaptureID != cut.ID || row.OwnerKey != p.OwnerKey || row.ProjectID != p.ID || row.SchemaVersion != teamExecutionIndexSchema || row.Revision < 1 || row.Revision > math.MaxInt64-2 || row.FailureCount < 0 || row.FailureCount == math.MaxInt64 || row.ConsecutiveFailures < 0 || row.ConsecutiveFailures > row.FailureCount || row.PageCount < 0 || row.PageCount == math.MaxInt64 || row.ScannedCount < 0 || row.DescriptorCount < 0 || row.CoverageGapCount < 0 || len(row.PageRoot) != 64 || len(row.SourcesJSON) > 16384 {
		return nil, errors.New("team_execution_index_head_invalid")
	}
	switch row.State {
	case "indexing", "retry_pending", "needs_review", "indexed":
	default:
		return nil, errors.New("team_execution_index_state_invalid")
	}
	expected, err := executionIndexSources(cut)
	if err != nil {
		return nil, err
	}
	var sources []teamExecutionIndexSource
	if common.DecodeJsonStrict([]byte(row.SourcesJSON), &sources) != nil || len(sources) != len(expected) {
		return nil, errors.New("team_execution_index_counts_invalid")
	}
	cursor, err := executionIndexCursor(cut.ID, p.OwnerKey, p.ID, p.UserID, p.AnswerUserID, row.NextCursor)
	if err != nil {
		return nil, err
	}
	if row.State == "indexed" {
		if row.NextCursor != "" {
			return nil, errors.New("team_execution_index_cursor_invalid")
		}
		cursor.Source = len(sources)
	}
	var scanned int64
	for i, source := range sources {
		if source.Kind != expected[i].Kind || source.Expected != expected[i].Expected || source.Scanned < 0 || source.Scanned > source.Expected || scanned > math.MaxInt64-source.Scanned || source.Complete != (i < cursor.Source) || (source.Complete && source.Scanned != source.Expected) || (i > cursor.Source && source.Scanned != 0) {
			return nil, errors.New("team_execution_index_counts_invalid")
		}
		scanned += source.Scanned
	}
	if scanned != row.ScannedCount || (row.PageCount == 0 && (row.NextCursor != "" || row.PageRoot != teamScopeKey(teamExecutionIndexSchema, cut.ID) || row.ScannedCount != 0 || row.DescriptorCount != 0 || row.CoverageGapCount != 0)) {
		return nil, errors.New("team_execution_index_counts_invalid")
	}
	return sources, nil
}

func executionIndexPageRoot(page model.TeamProjectExecutionIndexPage) string {
	return teamScopeKey(teamExecutionIndexSchema, page.CaptureID, page.PageNo, page.PreviousRoot, page.PayloadSHA256)
}

func decodeExecutionIndexPage(page model.TeamProjectExecutionIndexPage) (*TeamCapturedExecutionPage, error) {
	if len(page.PayloadJSON) > teamExecutionIndexPageLimit || TeamBytesDigest([]byte(page.PayloadJSON)) != page.PayloadSHA256 || page.PageRoot != executionIndexPageRoot(page) || len(page.PreviousRoot) != 64 || page.PageNo < 1 {
		return nil, errors.New("team_execution_index_page_integrity")
	}
	var body TeamCapturedExecutionPage
	if common.DecodeJsonStrict([]byte(page.PayloadJSON), &body) != nil || body.CaptureID != page.CaptureID || body.SourceKind != page.SourceKind || int64(body.Scanned) != page.ScannedCount || int64(len(body.Descriptors)) != page.DescriptorCount || int64(len(body.CoverageGaps)) != page.CoverageGapCount || body.Scanned < 0 || body.Scanned > 128 || len(body.Descriptors) > body.Scanned || len(body.CoverageGaps) > 3*body.Scanned || (body.Complete != (body.NextCursor == "")) {
		return nil, errors.New("team_execution_index_page_integrity")
	}
	digest := body.PageDigest
	body.PageDigest = ""
	b, err := common.Marshal(body)
	body.PageDigest = digest
	if err != nil || TeamBytesDigest(b) != digest {
		return nil, errors.New("team_execution_index_page_integrity")
	}
	return &body, nil
}

func loadExecutionIndexPage(ctx context.Context, db *gorm.DB, captureID string, pageNo int64) (model.TeamProjectExecutionIndexPage, error) {
	var row model.TeamProjectExecutionIndexPage
	length := "OCTET_LENGTH(payload_json)"
	if db.Dialector.Name() == "sqlite" {
		length = "LENGTH(CAST(payload_json AS BLOB))"
	}
	err := db.WithContext(ctx).Where("capture_id = ? AND page_no = ? AND "+length+" <= ?", captureID, pageNo, teamExecutionIndexPageLimit).First(&row).Error
	if err != nil {
		return row, errors.New("team_execution_index_page_unavailable")
	}
	_, err = decodeExecutionIndexPage(row)
	return row, err
}

func verifyExecutionIndexPages(ctx context.Context, db *gorm.DB, row model.TeamProjectExecutionIndex) error {
	var totals struct{ PageCount, ScannedCount, DescriptorCount, CoverageGapCount int64 }
	err := db.WithContext(ctx).Model(&model.TeamProjectExecutionIndexPage{}).Select("COUNT(*) AS page_count, COALESCE(SUM(scanned_count),0) AS scanned_count, COALESCE(SUM(descriptor_count),0) AS descriptor_count, COALESCE(SUM(coverage_gap_count),0) AS coverage_gap_count").Where("capture_id = ?", row.CaptureID).Scan(&totals).Error
	if err != nil {
		return err
	}
	if totals.PageCount != row.PageCount || totals.ScannedCount != row.ScannedCount || totals.DescriptorCount != row.DescriptorCount || totals.CoverageGapCount != row.CoverageGapCount {
		return errors.New("team_execution_index_page_set_incomplete")
	}
	return verifyExecutionIndexTail(ctx, db, row)
}

// Only the fixed-size tail is checked on each normal page commit. Scanning
// every preceding receipt on every page would make a large project quadratic.
func verifyExecutionIndexTail(ctx context.Context, db *gorm.DB, row model.TeamProjectExecutionIndex) error {
	if row.PageCount == 0 {
		return nil
	}
	last, err := loadExecutionIndexPage(ctx, db, row.CaptureID, row.PageCount)
	if err != nil {
		return err
	}
	body, err := decodeExecutionIndexPage(last)
	if err != nil {
		return err
	}
	if last.PageRoot != row.PageRoot || body.NextCursor != row.NextCursor || body.Complete != (row.State == "indexed") {
		return errors.New("team_execution_index_head_page_mismatch")
	}
	return nil
}

// AdvanceExecutionIndex is the archive consumer's durable, single-page input
// step. It does not publish, claim Git coverage, or execute business tools.
func (s TeamProjectArchiveService) AdvanceExecutionIndex(ctx context.Context, userID int, projectID, captureID, worker string) (*model.TeamProjectExecutionIndex, error) {
	if s.DB == nil || worker == "" || len(worker) > 128 {
		return nil, errors.New("team_execution_index_worker_required")
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	p, cut, err := authorizeCapturedExecution(ctx, s.DB, userID, projectID, captureID)
	if err != nil {
		return nil, err
	}
	sources, err := executionIndexSources(*cut)
	if err != nil {
		return nil, err
	}
	b, err := common.Marshal(sources)
	if err != nil {
		return nil, err
	}
	now := s.now()
	initial := model.TeamProjectExecutionIndex{CaptureID: captureID, OwnerKey: p.OwnerKey, ProjectID: p.ID, SchemaVersion: teamExecutionIndexSchema, State: "indexing", SourcesJSON: model.TeamDocument(b), PageRoot: teamScopeKey(teamExecutionIndexSchema, captureID), Revision: 1, CreatedAt: now, UpdatedAt: now}
	if err = s.DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&initial).Error; err != nil {
		return nil, err
	}
	var head model.TeamProjectExecutionIndex
	if err = s.DB.WithContext(ctx).First(&head, "capture_id = ?", captureID).Error; err != nil {
		return nil, err
	}
	if _, err = executionIndexState(head, *p, *cut); err != nil {
		return nil, err
	}
	if head.State == "indexed" {
		return &head, verifyExecutionIndexPages(ctx, s.DB, head)
	}
	if head.State == "needs_review" && head.FailedReaderRevision == s.executionReaderRevision() {
		return &head, errors.New("team_execution_index_repair_required")
	}
	if head.NextRetryAt > now {
		return &head, errors.New("team_execution_index_not_due")
	}
	claim := s.DB.WithContext(ctx).Model(&model.TeamProjectExecutionIndex{}).Where("capture_id = ? AND revision = ? AND lease_until <= ?", captureID, head.Revision, now).Updates(map[string]any{"revision": head.Revision + 1, "lease_owner": worker, "lease_until": now + 90, "state": "indexing", "updated_at": now})
	if claim.Error != nil {
		return nil, claim.Error
	}
	if claim.RowsAffected != 1 {
		return &head, errors.New("team_execution_index_busy")
	}
	head.Revision++
	head.LeaseOwner = worker
	head.State = "indexing"
	page, err := CollectCapturedExecutionPage(ctx, s.DB, userID, projectID, captureID, head.NextCursor, 128)
	phase := "collect"
	var stored model.TeamProjectExecutionIndexPage
	var result model.TeamProjectExecutionIndex
	if err == nil {
		phase = "commit"
		result, stored, err = s.commitExecutionIndexPage(ctx, *p, *cut, head, *page, worker)
	}
	if err == nil {
		return &result, nil
	}
	finish, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finishCancel()
	// A lost COMMIT response is not evidence that the page failed. Reconcile
	// this exact expected page before recording failure or any later replay.
	if stored.PageNo > 0 {
		if current, ok := s.reconcileExecutionIndexCommit(finish, userID, projectID, stored); ok {
			return current, nil
		}
	}
	if recordErr := s.recordExecutionIndexFailure(finish, head, worker, phase, err); recordErr != nil {
		return nil, recordErr
	}
	return nil, err
}

func (s TeamProjectArchiveService) commitExecutionIndexPage(ctx context.Context, p model.TeamProject, cut model.TeamProjectFactCapture, head model.TeamProjectExecutionIndex, page TeamCapturedExecutionPage, worker string) (model.TeamProjectExecutionIndex, model.TeamProjectExecutionIndexPage, error) {
	var stored model.TeamProjectExecutionIndexPage
	next := head
	sources, err := executionIndexState(head, p, cut)
	if err != nil {
		return next, stored, err
	}
	cursor, err := executionIndexCursor(cut.ID, p.OwnerKey, p.ID, p.UserID, p.AnswerUserID, head.NextCursor)
	if err != nil {
		return next, stored, err
	}
	if page.CaptureID != cut.ID || page.SourceKind != sources[cursor.Source].Kind || page.After != cursor.After || page.Scanned < 0 || page.Scanned > 128 || len(page.Descriptors) > page.Scanned || len(page.CoverageGaps) > 3*page.Scanned {
		return next, stored, errors.New("team_execution_index_page_transition_invalid")
	}
	source := &sources[cursor.Source]
	if int64(page.Scanned) > source.Expected-source.Scanned {
		return next, stored, errors.New("team_execution_index_source_count_mismatch")
	}
	source.Scanned += int64(page.Scanned)
	if page.Complete {
		if cursor.Source != len(sources)-1 || page.NextCursor != "" {
			return next, stored, errors.New("team_execution_index_page_transition_invalid")
		}
		source.Complete = true
		next.State = "indexed"
	} else {
		nextCursor, e := executionIndexCursor(cut.ID, p.OwnerKey, p.ID, p.UserID, p.AnswerUserID, page.NextCursor)
		if e != nil || page.NextCursor == "" || nextCursor.Source < cursor.Source || nextCursor.Source > cursor.Source+1 {
			return next, stored, errors.New("team_execution_index_page_transition_invalid")
		}
		source.Complete = nextCursor.Source == cursor.Source+1
		if (source.Complete && nextCursor.After != "") || (!source.Complete && (page.Scanned == 0 || page.LastID <= cursor.After || nextCursor.After != page.LastID)) {
			return next, stored, errors.New("team_execution_index_page_transition_invalid")
		}
	}
	if source.Complete && source.Scanned != source.Expected {
		return next, stored, errors.New("team_execution_index_source_count_mismatch")
	}
	if head.ScannedCount > math.MaxInt64-int64(page.Scanned) || head.DescriptorCount > math.MaxInt64-int64(len(page.Descriptors)) || head.CoverageGapCount > math.MaxInt64-int64(len(page.CoverageGaps)) {
		return next, stored, errors.New("team_execution_index_count_overflow")
	}
	payload, err := common.Marshal(page)
	if err != nil {
		return next, stored, err
	}
	if len(payload) > teamExecutionIndexPageLimit {
		return next, stored, errors.New("team_execution_index_page_capacity")
	}
	stored = model.TeamProjectExecutionIndexPage{CaptureID: cut.ID, PageNo: head.PageCount + 1, InputCursor: head.NextCursor, SourceKind: page.SourceKind, ScannedCount: int64(page.Scanned), DescriptorCount: int64(len(page.Descriptors)), CoverageGapCount: int64(len(page.CoverageGaps)), PayloadJSON: model.TeamDocument(payload), PayloadSHA256: TeamBytesDigest(payload), PreviousRoot: head.PageRoot, CreatedAt: s.now()}
	stored.PageRoot = executionIndexPageRoot(stored)
	if _, err = decodeExecutionIndexPage(stored); err != nil {
		return next, stored, err
	}
	next.PageCount = stored.PageNo
	next.PageRoot = stored.PageRoot
	next.NextCursor = page.NextCursor
	next.ScannedCount += stored.ScannedCount
	next.DescriptorCount += stored.DescriptorCount
	next.CoverageGapCount += stored.CoverageGapCount
	next.Revision++
	next.LeaseOwner = ""
	next.LeaseUntil = 0
	next.NextRetryAt = 0
	next.FailureCode = ""
	next.FailedReaderRevision = ""
	next.ConsecutiveFailures = 0
	next.UpdatedAt = s.now()
	b, err := common.Marshal(sources)
	if err != nil {
		return next, stored, err
	}
	next.SourcesJSON = model.TeamDocument(b)
	if _, err = executionIndexState(next, p, cut); err != nil {
		return next, stored, err
	}
	transaction := s.executionIndexTransaction
	if transaction == nil {
		transaction = func(db *gorm.DB, work func(*gorm.DB) error) error { return db.Transaction(work) }
	}
	err = transaction(s.DB.WithContext(ctx), func(tx *gorm.DB) error {
		// CAS first also acquires SQLite's writer before reading authorization.
		u := tx.Model(&model.TeamProjectExecutionIndex{}).Where("capture_id = ? AND revision = ? AND lease_owner = ? AND next_cursor = ?", head.CaptureID, head.Revision, worker, head.NextCursor).Select("*").Updates(&next)
		if u.Error != nil {
			return u.Error
		}
		if u.RowsAffected != 1 {
			return errors.New("team_execution_index_claim_lost")
		}
		if _, _, e := authorizeCapturedExecution(ctx, tx, p.UserID, p.ID, cut.ID); e != nil {
			return e
		}
		if e := verifyExecutionIndexTail(ctx, tx, head); e != nil {
			return e
		}
		if e := tx.Create(&stored).Error; e != nil {
			return e
		}
		if next.State == "indexed" {
			return verifyExecutionIndexPages(ctx, tx, next)
		}
		return verifyExecutionIndexTail(ctx, tx, next)
	})
	return next, stored, err
}

func (s TeamProjectArchiveService) reconcileExecutionIndexCommit(ctx context.Context, userID int, projectID string, want model.TeamProjectExecutionIndexPage) (*model.TeamProjectExecutionIndex, bool) {
	var head model.TeamProjectExecutionIndex
	err := (TeamDashboardService{DB: s.DB}).readSnapshot(ctx, func(reader TeamDashboardService) error {
		p, cut, e := authorizeCapturedExecution(ctx, reader.DB, userID, projectID, want.CaptureID)
		if e != nil {
			return e
		}
		if e = reader.DB.First(&head, "capture_id = ?", want.CaptureID).Error; e != nil {
			return e
		}
		if _, e = executionIndexState(head, *p, *cut); e != nil {
			return e
		}
		page, e := loadExecutionIndexPage(ctx, reader.DB, want.CaptureID, want.PageNo)
		if e != nil {
			return e
		}
		if head.PageCount < want.PageNo || page.InputCursor != want.InputCursor || page.PayloadSHA256 != want.PayloadSHA256 || page.PageRoot != want.PageRoot {
			return errors.New("team_execution_index_commit_unconfirmed")
		}
		return verifyExecutionIndexPages(ctx, reader.DB, head)
	})
	return &head, err == nil
}

func (s TeamProjectArchiveService) recordExecutionIndexFailure(ctx context.Context, head model.TeamProjectExecutionIndex, worker, phase string, cause error) error {
	code := "team_execution_index_storage" + teamFactSQLFailureClass(cause)
	if strings.HasPrefix(cause.Error(), "team_") && teamExecutionIndexSafeCode.MatchString(cause.Error()) {
		code = cause.Error()
	}
	state := "retry_pending"
	consecutive := int64(1)
	if head.FailureCode == code && head.FailedReaderRevision == s.executionReaderRevision() {
		consecutive += head.ConsecutiveFailures
	}
	delay := int64(60) << min(consecutive-1, 6)
	if delay > 3600 {
		delay = 3600
	}
	nextRetry := s.now() + delay
	// Known deterministic reader/coverage failures do not become automatic
	// minute retries of the same immutable source and same implementation.
	if consecutive >= 3 || strings.HasPrefix(code, "team_captured_execution_") || (strings.HasPrefix(code, "team_execution_index_") && !strings.HasPrefix(code, "team_execution_index_storage_") && code != "team_execution_index_claim_lost") || strings.HasPrefix(code, "team_fact_staged_") {
		state = "needs_review"
		nextRetry = 0
	}
	failure := model.TeamProjectExecutionIndexFailure{CaptureID: head.CaptureID, AttemptRevision: head.Revision, PageNo: head.PageCount + 1, CursorSHA256: TeamBytesDigest([]byte(head.NextCursor)), Phase: phase, Code: code, ReaderRevision: s.executionReaderRevision(), OccurredAt: s.now()}
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		u := tx.Model(&model.TeamProjectExecutionIndex{}).Where("capture_id = ? AND revision = ? AND lease_owner = ?", head.CaptureID, head.Revision, worker).Updates(map[string]any{"state": state, "next_retry_at": nextRetry, "failure_code": code, "failed_reader_revision": s.executionReaderRevision(), "failure_count": head.FailureCount + 1, "consecutive_failures": consecutive, "lease_owner": "", "lease_until": 0, "revision": head.Revision + 1, "updated_at": s.now()})
		if u.Error != nil {
			return u.Error
		}
		if u.RowsAffected != 1 {
			return errors.New("team_execution_index_claim_lost")
		}
		return tx.Create(&failure).Error
	})
	if err != nil {
		return errors.New("team_execution_index_failure_receipt_pending")
	}
	return nil
}

// ReadExecutionIndexPage returns one verified private page. Callers must keep
// its continuous page/root order when producing encrypted Git archive parts.
func (s TeamProjectArchiveService) ReadExecutionIndexPage(ctx context.Context, userID int, projectID, captureID string, pageNo int64) (*TeamCapturedExecutionPage, error) {
	if pageNo < 1 {
		return nil, errors.New("team_execution_index_page_invalid")
	}
	var body *TeamCapturedExecutionPage
	err := (TeamDashboardService{DB: s.DB}).readSnapshot(ctx, func(reader TeamDashboardService) error {
		p, cut, e := authorizeCapturedExecution(ctx, reader.DB, userID, projectID, captureID)
		if e != nil {
			return e
		}
		var head model.TeamProjectExecutionIndex
		if e = reader.DB.First(&head, "capture_id = ?", captureID).Error; e != nil {
			return e
		}
		if _, e = executionIndexState(head, *p, *cut); e != nil {
			return e
		}
		if pageNo > head.PageCount {
			return errors.New("team_execution_index_page_not_committed")
		}
		page, e := loadExecutionIndexPage(ctx, reader.DB, captureID, pageNo)
		if e != nil {
			return e
		}
		previous := teamScopeKey(teamExecutionIndexSchema, captureID)
		input := ""
		if pageNo > 1 {
			prior, e := loadExecutionIndexPage(ctx, reader.DB, captureID, pageNo-1)
			if e != nil {
				return e
			}
			previous = prior.PageRoot
			priorBody, e := decodeExecutionIndexPage(prior)
			if e != nil {
				return e
			}
			input = priorBody.NextCursor
		}
		if page.PreviousRoot != previous || page.InputCursor != input {
			return errors.New("team_execution_index_page_chain_invalid")
		}
		if pageNo == head.PageCount && page.PageRoot != head.PageRoot {
			return errors.New("team_execution_index_head_page_mismatch")
		}
		if pageNo < head.PageCount {
			var next model.TeamProjectExecutionIndexPage
			if e = reader.DB.Select("previous_root").First(&next, "capture_id = ? AND page_no = ?", captureID, pageNo+1).Error; e != nil || next.PreviousRoot != page.PageRoot {
				return errors.New("team_execution_index_page_chain_invalid")
			}
		}
		body, e = decodeExecutionIndexPage(page)
		return e
	})
	return body, err
}
