package service

import (
	"bytes"
	"context"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const teamExecutionArchiveSchema = "team-execution-archive-page/v1"
const teamExecutionArchiveImplementation = "execution-page-r486.1"
const teamExecutionArchiveMetadataLimit = 2 << 20

type teamExecutionArchiveItem struct {
	Ordinal    int64                  `json:"ordinal"`
	EvidenceID string                 `json:"evidence_id"`
	Archive    TeamProjectBlobArchive `json:"archive"`
}

type teamExecutionArchiveMetadata struct {
	Schema         string                     `json:"schema"`
	CaptureID      string                     `json:"capture_id"`
	PageNo         int64                      `json:"page_no"`
	SourcePageRoot string                     `json:"source_page_root"`
	Source         TeamCapturedExecutionPage  `json:"source"`
	Items          []teamExecutionArchiveItem `json:"items"`
}

func executionArchiveBodySource(row model.TeamProjectExecutionArchivePage, d TeamProjectExecutionEvidenceDescriptor) TeamProjectBlobSource {
	return TeamProjectBlobSource{OwnerKey: row.OwnerKey, ProjectID: row.ProjectID, BindingID: row.BindingID, BindingRevision: row.BindingRevision, Kind: "execution_original", ID: d.EvidenceID, Version: d.SourceVersion, Bytes: d.Bytes, ExpectedSHA256: d.OriginalSHA256, Protected: true}
}

func executionArchiveMetadataSource(row model.TeamProjectExecutionArchivePage, body []byte) TeamProjectBlobSource {
	sha := TeamBytesDigest(body)
	return TeamProjectBlobSource{OwnerKey: row.OwnerKey, ProjectID: row.ProjectID, BindingID: row.BindingID, BindingRevision: row.BindingRevision, Kind: "project_execution_index_page", ID: row.ID, Version: sha, Bytes: int64(len(body)), ExpectedSHA256: sha, Protected: true}
}

func executionArchiveRecoverySHA(archive TeamProjectBlobArchive) (string, error) {
	if !teamBlobValidID(archive.ObjectRef) || archive.Encoding != "encrypted-chunks-v1" || len(archive.Files) < 3 || len(archive.Files) > 4 {
		return "", errors.New("team_execution_archive_object_invalid")
	}
	seen := map[string]bool{}
	recovery := ""
	for _, file := range archive.Files {
		if seen[file.Path] || file.Bytes <= 0 || file.Bytes > TeamProjectBlobChunkBytes+65536 || len(file.SHA256) != 64 || !teamGitOID(file.SHA256) {
			return "", errors.New("team_execution_archive_object_invalid")
		}
		seen[file.Path] = true
		switch file.Path {
		case "recovery.json":
			recovery = file.SHA256
		case "manifest.bin", teamBlobChunkName(0), teamBlobChunkName(1):
		default:
			return "", errors.New("team_execution_archive_object_invalid")
		}
	}
	if recovery == "" || !seen["manifest.bin"] || !seen[teamBlobChunkName(0)] {
		return "", errors.New("team_execution_archive_object_invalid")
	}
	return recovery, nil
}

func executionArchiveItems(row model.TeamProjectExecutionArchivePage, page TeamCapturedExecutionPage, sourceSHA, sourceRoot string) ([]teamExecutionArchiveItem, error) {
	if row.SchemaVersion != teamExecutionArchiveSchema || row.CaptureID != page.CaptureID || row.SourcePageSHA256 != sourceSHA || row.SourcePageRoot != sourceRoot || row.DescriptorCount != int64(len(page.Descriptors)) || row.NextOrdinal < 0 || row.NextOrdinal > row.DescriptorCount || row.Revision < 1 || row.Revision > math.MaxInt64-2 || row.FailureCount < 0 || row.FailureCount == math.MaxInt64 || row.ConsecutiveFailures < 0 || row.ConsecutiveFailures > row.FailureCount || len(row.ItemsJSON) > teamExecutionArchiveMetadataLimit || TeamBytesDigest([]byte(row.ItemsJSON)) != row.ItemsSHA256 {
		return nil, errors.New("team_execution_archive_page_identity")
	}
	switch row.State {
	case "pending", "retry_pending", "needs_review", "prepared":
	default:
		return nil, errors.New("team_execution_archive_state_invalid")
	}
	var items []teamExecutionArchiveItem
	if common.DecodeJsonStrict([]byte(row.ItemsJSON), &items) != nil || len(items) > 128 {
		return nil, errors.New("team_execution_archive_item_list_invalid")
	}
	position := 0
	for i := int64(0); i < row.NextOrdinal; i++ {
		d := page.Descriptors[i]
		if d.Availability != "received" && d.Availability != "received_protected" {
			continue
		}
		if position >= len(items) || items[position].Ordinal != i || items[position].EvidenceID != d.EvidenceID {
			return nil, errors.New("team_execution_archive_item_list_incomplete")
		}
		if _, err := executionArchiveRecoverySHA(items[position].Archive); err != nil {
			return nil, err
		}
		position++
	}
	if position != len(items) || (row.State == "prepared" && (row.NextOrdinal != row.DescriptorCount || row.PreparedAt <= 0)) {
		return nil, errors.New("team_execution_archive_item_list_incomplete")
	}
	return items, nil
}

func (s TeamProjectArchiveService) executionArchiveScope(ctx context.Context, db *gorm.DB, row model.TeamProjectExecutionArchivePage) (model.TeamProject, error) {
	p, _, err := s.preparationScope(ctx, db, model.TeamProjectProgressSnapshot{OwnerKey: row.OwnerKey, ProjectID: row.ProjectID, BindingID: row.BindingID, BindingRevision: row.BindingRevision})
	return p, err
}

func preparedExecutionObject(ctx context.Context, store *TeamProjectBlobStore, source TeamProjectBlobSource, ref, recoverySHA string) (TeamProjectBlobArchive, error) {
	var object model.TeamProjectBlobObject
	err := store.db.WithContext(ctx).First(&object, "id = ? AND owner_key = ? AND project_id = ? AND binding_id = ? AND binding_revision = ? AND state = ?", ref, source.OwnerKey, source.ProjectID, source.BindingID, source.BindingRevision, "sealed").Error
	if err != nil {
		return TeamProjectBlobArchive{}, err
	}
	var actual TeamProjectBlobSource
	if common.DecodeJsonStrict([]byte(object.SourceJSON), &actual) != nil || actual != source || object.ExpectedBytes != source.Bytes || object.PlainSHA256 != source.ExpectedSHA256 || object.Encoding != "encrypted-chunks-v1" {
		return TeamProjectBlobArchive{}, errors.New("team_execution_archive_object_source_mismatch")
	}
	session, err := store.PrepareArchiveVersion(ctx, source.OwnerKey, source.ProjectID, ref, recoverySHA)
	if err != nil {
		return TeamProjectBlobArchive{}, err
	}
	if _, err = executionArchiveRecoverySHA(session.Descriptor); err != nil {
		return TeamProjectBlobArchive{}, err
	}
	return session.Descriptor, nil
}

// PrepareExecutionArchivePage is an internal bounded preparation step. It
// persists the page identity BEFORE writing any object. Blob envelope/nonce
// transactions are independent of the later page receipt CAS.
func (s TeamProjectArchiveService) PrepareExecutionArchivePage(ctx context.Context, userID int, projectID, captureID string, pageNo int64, worker string) (*model.TeamProjectExecutionArchivePage, error) {
	if s.DB == nil || worker == "" || len(worker) > 128 {
		return nil, errors.New("team_execution_archive_worker_required")
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	page, err := s.ReadExecutionIndexPage(ctx, userID, projectID, captureID, pageNo)
	if err != nil {
		return nil, err
	}
	p, _, err := authorizeCapturedExecution(ctx, s.DB, userID, projectID, captureID)
	if err != nil {
		return nil, err
	}
	binding, err := teamFactCurrentBinding(ctx, s.DB, *p, nil)
	if err != nil {
		return nil, err
	}
	var index model.TeamProjectExecutionIndexPage
	if err = s.DB.WithContext(ctx).Select("page_root", "payload_sha256").First(&index, "capture_id = ? AND page_no = ?", captureID, pageNo).Error; err != nil {
		return nil, err
	}
	raw, err := common.Marshal(page)
	if err != nil {
		return nil, err
	}
	if TeamBytesDigest(raw) != index.PayloadSHA256 {
		return nil, errors.New("team_execution_archive_source_changed")
	}
	now := s.now()
	initial := model.TeamProjectExecutionArchivePage{ID: common.GetUUID(), SourceKey: teamScopeKey(teamExecutionArchiveSchema, p.OwnerKey, p.ID, captureID, pageNo, binding.ID, binding.Revision), OwnerKey: p.OwnerKey, ProjectID: p.ID, CaptureID: captureID, PageNo: pageNo, BindingID: binding.ID, BindingRevision: binding.Revision, SchemaVersion: teamExecutionArchiveSchema, SourcePageSHA256: index.PayloadSHA256, SourcePageRoot: index.PageRoot, DescriptorCount: int64(len(page.Descriptors)), ItemsJSON: "[]", ItemsSHA256: TeamBytesDigest([]byte("[]")), State: "pending", Revision: 1, CreatedAt: now, UpdatedAt: now}
	if _, err = s.executionArchiveScope(ctx, s.DB, initial); err != nil {
		return nil, err
	}
	if err = s.DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&initial).Error; err != nil {
		return nil, err
	}
	var row model.TeamProjectExecutionArchivePage
	if err = s.DB.WithContext(ctx).First(&row, "source_key = ?", initial.SourceKey).Error; err != nil {
		return nil, err
	}
	if row.OwnerKey != p.OwnerKey || row.ProjectID != p.ID || row.BindingID != binding.ID || row.BindingRevision != binding.Revision || row.PageNo != pageNo {
		return nil, errors.New("team_execution_archive_page_identity")
	}
	items, err := executionArchiveItems(row, *page, index.PayloadSHA256, index.PageRoot)
	if err != nil {
		return nil, err
	}
	if row.State == "prepared" {
		store, e := s.objectStore(s.DB)
		if e != nil {
			return nil, e
		}
		return &row, s.verifyPreparedExecutionMetadata(ctx, store, row, *page, items)
	}
	if row.State == "needs_review" && row.FailedImplementation == teamExecutionArchiveImplementation {
		return &row, errors.New("team_execution_archive_repair_required")
	}
	if row.NextRetryAt > now {
		return &row, errors.New("team_execution_archive_not_due")
	}
	claim := s.DB.WithContext(ctx).Model(&model.TeamProjectExecutionArchivePage{}).Where("id = ? AND revision = ? AND lease_until <= ?", row.ID, row.Revision, now).Updates(map[string]any{"revision": row.Revision + 1, "lease_owner": worker, "lease_until": now + 90, "state": "pending", "updated_at": now})
	if claim.Error != nil {
		return nil, claim.Error
	}
	if claim.RowsAffected != 1 {
		return &row, errors.New("team_execution_archive_busy")
	}
	row.Revision++
	row.LeaseOwner = worker
	row.State = "pending"
	phase := "store"
	next := row
	store, err := s.objectStore(s.DB)
	if err == nil {
		phase = "original"
		if row.NextOrdinal == row.DescriptorCount {
			phase = "metadata"
		}
		next, err = s.prepareExecutionArchiveClaimed(ctx, store, row, *page, items)
	}
	if err == nil {
		phase = "receipt_" + phase
		err = s.saveExecutionArchivePage(ctx, row, next, worker)
	}
	if err == nil {
		return &next, nil
	}
	finish, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer finishCancel()
	// The write may have committed even if its response was lost. Match the
	// exact target receipt; never erase an independently sealed blob on error.
	if next.Revision > row.Revision {
		var current model.TeamProjectExecutionArchivePage
		if e := s.DB.WithContext(finish).First(&current, "id = ?", row.ID).Error; e == nil && current.Revision >= next.Revision && current.NextOrdinal == next.NextOrdinal && current.ItemsSHA256 == next.ItemsSHA256 && current.MetadataArchiveSHA256 == next.MetadataArchiveSHA256 && current.MetadataObjectRef == next.MetadataObjectRef && current.MetadataSHA256 == next.MetadataSHA256 && current.State == next.State {
			if _, e = s.executionArchiveScope(finish, s.DB, current); e == nil {
				if _, e = executionArchiveItems(current, *page, index.PayloadSHA256, index.PageRoot); e == nil {
					return &current, nil
				}
			}
		}
	}
	if e := s.recordExecutionArchiveFailure(finish, row, worker, phase, err); e != nil {
		return nil, e
	}
	return nil, err
}

func (s TeamProjectArchiveService) prepareExecutionArchiveClaimed(ctx context.Context, store *TeamProjectBlobStore, row model.TeamProjectExecutionArchivePage, page TeamCapturedExecutionPage, items []teamExecutionArchiveItem) (model.TeamProjectExecutionArchivePage, error) {
	next := row
	p, err := s.executionArchiveScope(ctx, s.DB, row)
	if err != nil {
		return next, err
	}
	if row.NextOrdinal < row.DescriptorCount {
		d := page.Descriptors[row.NextOrdinal]
		if d.Availability == "received" || d.Availability == "received_protected" {
			body, e := readTeamProjectExecutionEvidence(ctx, s.DB, p, d, d.ProtectionRequired)
			if e != nil {
				return next, e
			}
			if int64(len(body)) != d.Bytes || TeamBytesDigest(body) != d.OriginalSHA256 {
				return next, errors.New("team_execution_archive_original_changed")
			}
			source := executionArchiveBodySource(row, d)
			if _, e = s.executionArchiveScope(ctx, s.DB, row); e != nil {
				return next, e
			}
			receipt, e := store.Receive(ctx, source, bytes.NewReader(body), 2)
			if e != nil {
				return next, e
			}
			if receipt == nil || receipt.State != "sealed" || receipt.Encoding != "encrypted-chunks-v1" || receipt.PlainSHA256 != source.ExpectedSHA256 {
				return next, errors.New("team_execution_archive_original_pending")
			}
			archive, e := preparedExecutionObject(ctx, store, source, receipt.ObjectRef, "")
			if e != nil {
				return next, e
			}
			items = append(items, teamExecutionArchiveItem{Ordinal: row.NextOrdinal, EvidenceID: d.EvidenceID, Archive: archive})
		}
		next.NextOrdinal++
		raw, e := common.Marshal(items)
		if e != nil {
			return next, e
		}
		if len(raw) > teamExecutionArchiveMetadataLimit {
			return next, errors.New("team_execution_archive_page_capacity")
		}
		next.ItemsJSON = model.TeamDocument(raw)
		next.ItemsSHA256 = TeamBytesDigest(raw)
	} else {
		body, e := common.Marshal(teamExecutionArchiveMetadata{Schema: teamExecutionArchiveSchema, CaptureID: row.CaptureID, PageNo: row.PageNo, SourcePageRoot: row.SourcePageRoot, Source: page, Items: items})
		if e != nil {
			return next, e
		}
		if len(body) > teamExecutionArchiveMetadataLimit {
			return next, errors.New("team_execution_archive_page_capacity")
		}
		source := executionArchiveMetadataSource(row, body)
		receipt, e := store.Receive(ctx, source, bytes.NewReader(body), 1)
		if e != nil {
			return next, e
		}
		if receipt == nil || receipt.State != "sealed" || receipt.Encoding != "encrypted-chunks-v1" || receipt.PlainSHA256 != source.ExpectedSHA256 {
			return next, errors.New("team_execution_archive_metadata_pending")
		}
		archive, e := preparedExecutionObject(ctx, store, source, receipt.ObjectRef, "")
		if e != nil {
			return next, e
		}
		raw, e := common.Marshal(archive)
		if e != nil {
			return next, e
		}
		next.MetadataObjectRef = receipt.ObjectRef
		next.MetadataSHA256 = source.ExpectedSHA256
		next.MetadataArchiveJSON = model.TeamDocument(raw)
		next.MetadataArchiveSHA256 = TeamBytesDigest(raw)
		next.State = "prepared"
		next.PreparedAt = s.now()
	}
	next.Revision++
	next.LeaseOwner = ""
	next.LeaseUntil = 0
	next.NextRetryAt = 0
	next.FailureCode = ""
	next.FailedImplementation = ""
	next.ConsecutiveFailures = 0
	next.UpdatedAt = s.now()
	return next, nil
}

func (s TeamProjectArchiveService) saveExecutionArchivePage(ctx context.Context, before, next model.TeamProjectExecutionArchivePage, worker string) error {
	transaction := s.executionArchiveTransaction
	if transaction == nil {
		transaction = func(db *gorm.DB, work func(*gorm.DB) error) error { return db.Transaction(work) }
	}
	return transaction(s.DB.WithContext(ctx), func(tx *gorm.DB) error {
		u := tx.Model(&model.TeamProjectExecutionArchivePage{}).Where("id = ? AND revision = ? AND lease_owner = ?", before.ID, before.Revision, worker).Select("*").Updates(&next)
		if u.Error != nil {
			return u.Error
		}
		if u.RowsAffected != 1 {
			return errors.New("team_execution_archive_claim_lost")
		}
		_, err := s.executionArchiveScope(ctx, tx, next)
		return err
	})
}

func (s TeamProjectArchiveService) verifyPreparedExecutionMetadata(ctx context.Context, store *TeamProjectBlobStore, row model.TeamProjectExecutionArchivePage, page TeamCapturedExecutionPage, items []teamExecutionArchiveItem) error {
	if len(row.MetadataArchiveJSON) > 65536 || TeamBytesDigest([]byte(row.MetadataArchiveJSON)) != row.MetadataArchiveSHA256 {
		return errors.New("team_execution_archive_metadata_integrity")
	}
	var frozen TeamProjectBlobArchive
	if common.DecodeJsonStrict([]byte(row.MetadataArchiveJSON), &frozen) != nil || frozen.ObjectRef != row.MetadataObjectRef {
		return errors.New("team_execution_archive_metadata_integrity")
	}
	recovery, err := executionArchiveRecoverySHA(frozen)
	if err != nil {
		return err
	}
	body, err := common.Marshal(teamExecutionArchiveMetadata{Schema: teamExecutionArchiveSchema, CaptureID: row.CaptureID, PageNo: row.PageNo, SourcePageRoot: row.SourcePageRoot, Source: page, Items: items})
	if err != nil {
		return err
	}
	if len(body) > teamExecutionArchiveMetadataLimit || TeamBytesDigest(body) != row.MetadataSHA256 {
		return errors.New("team_execution_archive_metadata_integrity")
	}
	actual, err := preparedExecutionObject(ctx, store, executionArchiveMetadataSource(row, body), row.MetadataObjectRef, recovery)
	if err != nil {
		return err
	}
	raw, err := common.Marshal(actual)
	if err != nil {
		return err
	}
	if TeamBytesDigest(raw) != row.MetadataArchiveSHA256 {
		return errors.New("team_execution_archive_metadata_integrity")
	}
	return nil
}

func (s TeamProjectArchiveService) recordExecutionArchiveFailure(ctx context.Context, row model.TeamProjectExecutionArchivePage, worker, phase string, cause error) error {
	code := "team_execution_archive_storage" + teamFactSQLFailureClass(cause)
	if strings.HasPrefix(cause.Error(), "team_") && teamExecutionIndexSafeCode.MatchString(cause.Error()) {
		code = cause.Error()
	}
	consecutive := int64(1)
	if row.FailureCode == code && row.FailedImplementation == teamExecutionArchiveImplementation {
		consecutive += row.ConsecutiveFailures
	}
	state := "retry_pending"
	retryAt := s.now() + min(int64(60)<<min(consecutive-1, 6), int64(3600))
	if consecutive >= 3 || (strings.HasPrefix(code, "team_execution_archive_") && !strings.HasPrefix(code, "team_execution_archive_storage_") && code != "team_execution_archive_claim_lost") || strings.HasPrefix(code, "team_execution_evidence_") || strings.HasPrefix(code, "team_captured_execution_") {
		state = "needs_review"
		retryAt = 0
	}
	failure := model.TeamProjectExecutionArchiveFailure{PageID: row.ID, AttemptRevision: row.Revision, Ordinal: row.NextOrdinal, Phase: phase, Code: code, Implementation: teamExecutionArchiveImplementation, OccurredAt: s.now()}
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		u := tx.Model(&model.TeamProjectExecutionArchivePage{}).Where("id = ? AND revision = ? AND lease_owner = ?", row.ID, row.Revision, worker).Updates(map[string]any{"revision": row.Revision + 1, "lease_owner": "", "lease_until": 0, "state": state, "next_retry_at": retryAt, "failure_code": code, "failed_implementation": teamExecutionArchiveImplementation, "failure_count": row.FailureCount + 1, "consecutive_failures": consecutive, "updated_at": s.now()})
		if u.Error != nil {
			return u.Error
		}
		if u.RowsAffected != 1 {
			return errors.New("team_execution_archive_claim_lost")
		}
		return tx.Create(&failure).Error
	})
	if err != nil {
		return errors.New("team_execution_archive_failure_receipt_pending")
	}
	return nil
}
