package service

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"path"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const executionGitImplementation = "execution-git-local-candidate-v2"
const executionGitMetadataLimit = 2 << 20

// This pointer contains ciphertext identities only. Source hashes remain in
// authenticated encrypted metadata, not in the public Git index.
type executionGitPointer struct {
	Version      string                       `json:"version"`
	Commit       string                       `json:"commit"`
	ObjectFormat string                       `json:"object_format"`
	RemoteRef    string                       `json:"remote_ref"`
	Files        []TeamProjectBlobArchiveFile `json:"files"`
}

type executionGitManifest struct {
	Schema      string                       `json:"schema"`
	Publication string                       `json:"publication"`
	Kind        string                       `json:"kind"`
	Page        int64                        `json:"page,omitempty"`
	Pages       int64                        `json:"pages,omitempty"`
	Objects     int64                        `json:"objects,omitempty"`
	ObjectRef   string                       `json:"object_ref,omitempty"`
	CipherFiles []TeamProjectBlobArchiveFile `json:"cipher_files,omitempty"`
	Previous    *executionGitPointer         `json:"previous,omitempty"`
	Entries     []executionGitPointer        `json:"entries,omitempty"`
}

func executionGitIndexSHA(index model.TeamProjectExecutionIndex) string {
	return teamScopeKey(index.CaptureID, index.PageRoot, index.PageCount, index.ScannedCount, index.DescriptorCount, index.CoverageGapCount, string(index.SourcesJSON))
}

func executionGitValidPublicationID(id string) bool {
	b, err := hex.DecodeString(id)
	return err == nil && len(b) == 16 && id == strings.ToLower(id)
}

func (s TeamProjectArchiveService) executionGitScope(ctx context.Context, db *gorm.DB, h model.TeamProjectExecutionGit) (model.TeamProjectRepositoryBinding, TeamProjectRepositoryEntry, error) {
	p, b, err := s.preparationScope(ctx, db, model.TeamProjectProgressSnapshot{OwnerKey: h.OwnerKey, ProjectID: h.ProjectID, BindingID: h.BindingID, BindingRevision: h.BindingRevision})
	if err != nil {
		return b, TeamProjectRepositoryEntry{}, err
	}
	entry, ok := s.Registry.ForUser(p.UserID, b.RepositoryID)
	if !ok {
		return b, entry, errors.New("team_execution_git_repository_unavailable")
	}
	return b, entry, nil
}

func executionGitDecodePointer(raw model.TeamDocument, sha, branch string) (*executionGitPointer, error) {
	if len(raw) > executionGitMetadataLimit || TeamBytesDigest([]byte(raw)) != sha {
		return nil, errors.New("team_execution_git_pointer_integrity")
	}
	if string(raw) == "null" {
		return nil, nil
	}
	var pointer executionGitPointer
	if common.DecodeJsonStrict([]byte(raw), &pointer) != nil || !teamGitOID(pointer.Commit) || (pointer.ObjectFormat != "sha1" && pointer.ObjectFormat != "sha256") || (pointer.ObjectFormat == "sha1" && len(pointer.Commit) != 40) || (pointer.ObjectFormat == "sha256" && len(pointer.Commit) != 64) || pointer.RemoteRef != "refs/heads/"+branch || !teamGitPath(pointer.Version) || strings.Contains(pointer.Version, "/") || len(pointer.Files) < 1 || len(pointer.Files) > 5 {
		return nil, errors.New("team_execution_git_pointer_invalid")
	}
	seen := map[string]bool{}
	for _, f := range pointer.Files {
		if !teamGitPath(f.Path) || seen[f.Path] || f.Bytes <= 0 || f.Bytes > teamGitFileLimit || len(f.SHA256) != 64 || !teamGitOID(f.SHA256) {
			return nil, errors.New("team_execution_git_pointer_invalid")
		}
		seen[f.Path] = true
	}
	return &pointer, nil
}

func executionGitReadStep(step model.TeamProjectExecutionGitStep, branch string) (*executionGitPointer, error) {
	pointer, err := executionGitDecodePointer(step.PointerJSON, step.PointerSHA256, branch)
	if err != nil || pointer == nil {
		return nil, errors.New("team_execution_git_step_pointer_invalid")
	}
	var receipt TeamProjectGitReceipt
	if len(step.ReceiptJSON) > executionGitMetadataLimit || TeamBytesDigest([]byte(step.ReceiptJSON)) != step.ReceiptSHA256 || common.DecodeJsonStrict([]byte(step.ReceiptJSON), &receipt) != nil || !validTeamProjectArchiveReceipt(&receipt, branch) || receipt.Commit != pointer.Commit || receipt.ObjectFormat != pointer.ObjectFormat || receipt.RemoteRef != pointer.RemoteRef || len(receipt.Files) != len(pointer.Files) {
		return nil, errors.New("team_execution_git_receipt_integrity")
	}
	for _, f := range pointer.Files {
		if receipt.Files[f.Path] != f.SHA256 {
			return nil, errors.New("team_execution_git_receipt_integrity")
		}
	}
	return pointer, nil
}

func (s TeamProjectArchiveService) executionGitHeadCheck(ctx context.Context, h model.TeamProjectExecutionGit, index model.TeamProjectExecutionIndex, b model.TeamProjectRepositoryBinding) error {
	if !executionGitValidPublicationID(h.ID) || h.IndexSHA256 != executionGitIndexSHA(index) || h.PageCount != index.PageCount || h.NextPage < 1 || h.NextPage > h.PageCount+1 || h.NextObject < 0 || h.NextObject > 129 || h.Revision < 1 || h.Revision > math.MaxInt64-2 || h.StepCount < 0 || h.StepCount > math.MaxInt64-2 || h.ObjectCount < 0 || h.ObjectCount > h.StepCount || h.FailureCount < 0 || h.FailureCount == math.MaxInt64 || h.ConsecutiveFailures < 0 || h.ConsecutiveFailures > h.FailureCount {
		return errors.New("team_execution_git_head_invalid")
	}
	if h.State != "pending" && h.State != "retry_pending" && h.State != "needs_review" && h.State != "verified" {
		return errors.New("team_execution_git_state_invalid")
	}
	tail, err := executionGitDecodePointer(h.TailJSON, h.TailSHA256, b.Branch)
	if err != nil {
		return err
	}
	if (h.NextPage == 1) != (tail == nil) {
		return errors.New("team_execution_git_tail_invalid")
	}
	if h.NextPage > 1 {
		var step model.TeamProjectExecutionGitStep
		if err = s.DB.WithContext(ctx).Where("scope_id = ? AND page_no = ? AND kind = ?", h.ID, h.NextPage-1, "page").First(&step).Error; err != nil {
			return err
		}
		if step.HeadID != h.ID || step.PointerSHA256 != h.TailSHA256 || step.PointerJSON != h.TailJSON {
			return errors.New("team_execution_git_tail_invalid")
		}
		if _, err = executionGitReadStep(step, b.Branch); err != nil {
			return err
		}
	}
	return nil
}

// AdvanceExecutionGit consumes a completed immutable execution index. Each
// invocation prepares at most one source or publishes one bounded Git step.
// It does not mark task acceptance or the whole project's documents complete.
func (s TeamProjectArchiveService) AdvanceExecutionGit(ctx context.Context, userID int, projectID, captureID, worker string) (*model.TeamProjectExecutionGit, error) {
	if s.DB == nil || worker == "" || len(worker) > 128 {
		return nil, errors.New("team_execution_git_worker_required")
	}
	ctx, cancel := context.WithTimeout(ctx, 70*time.Second)
	defer cancel()
	p, cut, err := authorizeCapturedExecution(ctx, s.DB, userID, projectID, captureID)
	if err != nil {
		return nil, err
	}
	var index model.TeamProjectExecutionIndex
	if err = s.DB.WithContext(ctx).First(&index, "capture_id = ?", captureID).Error; err != nil {
		return nil, err
	}
	if _, err = executionIndexState(index, *p, *cut); err != nil {
		return nil, err
	}
	if index.State != "indexed" {
		return nil, errors.New("team_execution_git_index_incomplete")
	}
	b, err := teamFactCurrentBinding(ctx, s.DB, *p, nil)
	if err != nil {
		return nil, err
	}
	now := s.now()
	initial := model.TeamProjectExecutionGit{ID: common.GetUUID(), SourceKey: teamScopeKey("execution-git/v1", p.OwnerKey, p.ID, captureID, b.ID, b.Revision), OwnerKey: p.OwnerKey, ProjectID: p.ID, CaptureID: captureID, BindingID: b.ID, BindingRevision: b.Revision, IndexSHA256: executionGitIndexSHA(index), PageCount: index.PageCount, NextPage: 1, State: "pending", Revision: 1, TailJSON: "null", TailSHA256: TeamBytesDigest([]byte("null")), CreatedAt: now, UpdatedAt: now}
	if _, _, err = s.executionGitScope(ctx, s.DB, initial); err != nil {
		return nil, err
	}
	if err = s.DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&initial).Error; err != nil {
		return nil, err
	}
	var h model.TeamProjectExecutionGit
	if err = s.DB.WithContext(ctx).First(&h, "source_key = ?", initial.SourceKey).Error; err != nil {
		return nil, err
	}
	if h.OwnerKey != p.OwnerKey || h.ProjectID != p.ID || h.CaptureID != captureID || h.BindingID != b.ID || h.BindingRevision != b.Revision {
		return nil, errors.New("team_execution_git_identity")
	}
	if err = s.executionGitHeadCheck(ctx, h, index, b); err != nil {
		return &h, err
	}
	if h.State == "verified" {
		return &h, s.executionGitVerifyCompletion(ctx, h, b)
	}
	if h.State == "needs_review" && h.FailedImplementation == executionGitImplementation {
		return &h, errors.New("team_execution_git_repair_required")
	}
	if h.NextRetryAt > now {
		return &h, errors.New("team_execution_git_not_due")
	}
	if h.LeaseUntil > now {
		return &h, errors.New("team_execution_git_busy")
	}
	var prepared *model.TeamProjectExecutionArchivePage
	if h.NextPage <= h.PageCount {
		prepared, err = s.PrepareExecutionArchivePage(ctx, userID, projectID, captureID, h.NextPage, worker)
		if err != nil {
			return &h, err
		}
		if prepared.State != "prepared" {
			return &h, nil
		}
	}
	claim := s.DB.WithContext(ctx).Model(&model.TeamProjectExecutionGit{}).Where("id = ? AND revision = ? AND lease_until <= ?", h.ID, h.Revision, now).Updates(map[string]any{"revision": h.Revision + 1, "lease_owner": worker, "lease_until": now + 90, "state": "pending", "updated_at": now})
	if claim.Error != nil {
		return &h, claim.Error
	}
	if claim.RowsAffected != 1 {
		return &h, errors.New("team_execution_git_busy")
	}
	h.Revision++
	h.LeaseOwner = worker
	h.State = "pending"
	next, step, err := s.executionGitPublishClaimed(ctx, h, index, b, prepared)
	if err == nil {
		err = s.executionGitSave(ctx, h, next, step, worker)
	}
	if err == nil {
		return &next, nil
	}
	finish, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer done()
	if step.Sequence > 0 {
		var saved model.TeamProjectExecutionGitStep
		var current model.TeamProjectExecutionGit
		if s.DB.WithContext(finish).First(&saved, "head_id = ? AND sequence = ?", h.ID, step.Sequence).Error == nil && saved.InputSHA256 == step.InputSHA256 && saved.ReceiptSHA256 == step.ReceiptSHA256 && saved.PointerSHA256 == step.PointerSHA256 && s.DB.WithContext(finish).First(&current, "id = ?", h.ID).Error == nil && current.StepCount >= step.Sequence {
			if _, _, e := s.executionGitScope(finish, s.DB, current); e == nil {
				if _, e = executionGitReadStep(saved, b.Branch); e == nil {
					return &current, nil
				}
			}
		}
	}
	if e := s.executionGitFailure(finish, h, worker, err); e != nil {
		return &h, e
	}
	return &h, err
}

func (s TeamProjectArchiveService) executionGitPublishClaimed(ctx context.Context, h model.TeamProjectExecutionGit, index model.TeamProjectExecutionIndex, b model.TeamProjectRepositoryBinding, prepared *model.TeamProjectExecutionArchivePage) (model.TeamProjectExecutionGit, model.TeamProjectExecutionGitStep, error) {
	next := h
	step := model.TeamProjectExecutionGitStep{}
	_, entry, err := s.executionGitScope(ctx, s.DB, h)
	if err != nil {
		return next, step, err
	}
	manifest := executionGitManifest{Schema: "team.execution.git/v1", Publication: h.ID, Page: h.NextPage}
	tail, err := executionGitDecodePointer(h.TailJSON, h.TailSHA256, b.Branch)
	if err != nil {
		return next, step, err
	}
	var archive *TeamProjectBlobArchive
	kind := "root"
	if prepared != nil {
		var items []teamExecutionArchiveItem
		if len(prepared.ItemsJSON) > executionGitMetadataLimit || common.DecodeJsonStrict([]byte(prepared.ItemsJSON), &items) != nil || len(items) > 128 {
			return next, step, errors.New("team_execution_git_preparation_invalid")
		}
		var metadata TeamProjectBlobArchive
		if common.DecodeJsonStrict([]byte(prepared.MetadataArchiveJSON), &metadata) != nil {
			return next, step, errors.New("team_execution_git_metadata_invalid")
		}
		objects := make([]TeamProjectBlobArchive, 0, len(items)+1)
		for _, item := range items {
			objects = append(objects, item.Archive)
		}
		objects = append(objects, metadata)
		if h.NextObject > int64(len(objects)) {
			return next, step, errors.New("team_execution_git_object_cursor_invalid")
		}
		if h.NextObject < int64(len(objects)) {
			kind = "object"
			archive = &objects[h.NextObject]
			manifest.ObjectRef = archive.ObjectRef
		} else {
			kind = "page"
			manifest.Previous = tail
			var rows []model.TeamProjectExecutionGitStep
			if err = s.DB.WithContext(ctx).Where("scope_id = ? AND page_no = ? AND kind = ?", h.ID, h.NextPage, "object").Order("sequence ASC").Limit(130).Find(&rows).Error; err != nil {
				return next, step, err
			}
			if len(rows) != len(objects) {
				return next, step, errors.New("team_execution_git_page_receipts_incomplete")
			}
			for i, row := range rows {
				if row.HeadID != h.ID || row.Ordinal != int64(i) {
					return next, step, errors.New("team_execution_git_page_receipts_invalid")
				}
				pointer, e := executionGitReadStep(row, b.Branch)
				if e != nil {
					return next, step, e
				}
				// Bind each receipt back to this frozen object's ciphertext descriptors.
				version := executionGitVersion(h, h.NextPage, int64(i), "object")
				if pointer.Version != version || len(pointer.Files) != len(objects[i].Files)+1 {
					return next, step, errors.New("team_execution_git_object_receipt_mismatch")
				}
				for _, file := range objects[i].Files {
					found := false
					for _, actual := range pointer.Files {
						if actual.Path == path.Join(entry.EvidencePrefix, "execution", h.ID, version, file.Path) && actual.SHA256 == file.SHA256 && actual.Bytes == file.Bytes {
							found = true
						}
					}
					if !found {
						return next, step, errors.New("team_execution_git_object_receipt_mismatch")
					}
				}
				manifest.Entries = append(manifest.Entries, *pointer)
			}
		}
	} else {
		if h.NextPage != h.PageCount+1 || h.NextObject != 0 {
			return next, step, errors.New("team_execution_git_root_cursor_invalid")
		}
		if err = verifyExecutionIndexPages(ctx, s.DB, index); err != nil {
			return next, step, err
		}
		if err = s.executionGitCount(ctx, h, false); err != nil {
			return next, step, err
		}
		manifest.Page = 0
		manifest.Pages = h.PageCount
		manifest.Objects = h.ObjectCount
		manifest.Previous = tail
	}
	manifest.Kind = kind
	version := executionGitVersion(h, h.NextPage, h.NextObject, kind)
	root := path.Join(entry.EvidencePrefix, "execution", h.ID, version)
	files := []TeamProjectGitFile{}
	if archive != nil {
		recovery, e := executionArchiveRecoverySHA(*archive)
		if e != nil {
			return next, step, e
		}
		store, e := s.objectStore(s.DB)
		if e != nil {
			return next, step, e
		}
		session, e := store.PrepareArchiveVersion(ctx, h.OwnerKey, h.ProjectID, archive.ObjectRef, recovery)
		if e != nil {
			return next, step, e
		}
		for _, file := range archive.Files {
			raw, e := session.ReadFile(ctx, file.Path)
			if e != nil {
				return next, step, e
			}
			if int64(len(raw)) != file.Bytes || TeamBytesDigest(raw) != file.SHA256 {
				return next, step, errors.New("team_execution_git_cipher_integrity")
			}
			files = append(files, TeamProjectGitFile{Path: path.Join(root, file.Path), SHA256: file.SHA256, Content: raw})
			manifest.CipherFiles = append(manifest.CipherFiles, file)
		}
	}
	raw, err := common.Marshal(manifest)
	if err != nil {
		return next, step, err
	}
	if len(raw) > executionGitMetadataLimit {
		return next, step, errors.New("team_execution_git_manifest_capacity")
	}
	files = append(files, TeamProjectGitFile{Path: path.Join(root, "manifest.json"), SHA256: TeamBytesDigest(raw), Content: raw})
	input := TeamProjectGitArchiveInput{DataVersion: version, Files: files}
	if _, err = teamGitValidateInput(input); err != nil {
		return next, step, err
	}
	pointer := executionGitPointer{Version: version}
	for _, file := range files {
		pointer.Files = append(pointer.Files, TeamProjectBlobArchiveFile{Path: file.Path, SHA256: file.SHA256, Bytes: int64(len(file.Content))})
	}
	inputRaw, _ := common.Marshal(pointer)
	if _, _, err = s.executionGitScope(ctx, s.DB, h); err != nil {
		return next, step, err
	}
	publish := s.Archive
	if publish == nil {
		publish = ArchiveTeamProjectSnapshotGit
	}
	receipt, err := publish(ctx, teamProjectImportRepository(entry, nil), input)
	if err != nil {
		return next, step, err
	}
	if !validTeamProjectArchiveReceipt(receipt, b.Branch) || len(receipt.Files) != len(files) {
		return next, step, errors.New("team_execution_git_receipt_invalid")
	}
	for _, file := range files {
		if receipt.Files[file.Path] != file.SHA256 {
			return next, step, errors.New("team_execution_git_remote_bytes_unverified")
		}
	}
	pointer.Commit = receipt.Commit
	pointer.ObjectFormat = receipt.ObjectFormat
	pointer.RemoteRef = receipt.RemoteRef
	ptrRaw, err := common.Marshal(pointer)
	if err != nil {
		return next, step, err
	}
	receiptRaw, err := common.Marshal(receipt)
	if err != nil {
		return next, step, err
	}
	step = model.TeamProjectExecutionGitStep{HeadID: h.ID, Sequence: h.StepCount + 1, ScopeID: h.ID, PageNo: h.NextPage, Ordinal: h.NextObject, Kind: kind, InputSHA256: TeamBytesDigest(inputRaw), ReceiptJSON: model.TeamDocument(receiptRaw), ReceiptSHA256: TeamBytesDigest(receiptRaw), PointerJSON: model.TeamDocument(ptrRaw), PointerSHA256: TeamBytesDigest(ptrRaw), CreatedAt: s.now()}
	if archive != nil {
		step.ObjectRef = archive.ObjectRef
	}
	next.StepCount++
	next.Revision++
	next.LeaseOwner = ""
	next.LeaseUntil = 0
	next.NextRetryAt = 0
	next.FailureCode = ""
	next.ConsecutiveFailures = 0
	next.FailedImplementation = ""
	next.UpdatedAt = s.now()
	switch kind {
	case "object":
		next.NextObject++
		next.ObjectCount++
	case "page":
		next.NextPage++
		next.NextObject = 0
		next.TailJSON = step.PointerJSON
		next.TailSHA256 = step.PointerSHA256
	case "root":
		next.State = "verified"
		next.GitCommit = receipt.Commit
		next.VerifiedAt = receipt.VerifiedAt
	}
	return next, step, nil
}

func executionGitVersion(h model.TeamProjectExecutionGit, page, ordinal int64, kind string) string {
	return fmt.Sprintf("%s-%s-%d-%d", h.ID, kind, page, ordinal)
}

func (s TeamProjectArchiveService) executionGitSave(ctx context.Context, h, next model.TeamProjectExecutionGit, step model.TeamProjectExecutionGitStep, worker string) error {
	work := func(tx *gorm.DB) error {
		// Serialize the receipt with repository revocation/rebinding. SQLite
		// obtains its writer reservation at Create below; a concurrent snapshot
		// promotion fails instead of accepting a stale authorization.
		var project model.TeamProject
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&project, "id = ? AND owner_key = ?", h.ProjectID, h.OwnerKey).Error; err != nil {
			return err
		}
		var binding model.TeamProjectRepositoryBinding
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&binding, "id = ? AND revision = ?", h.BindingID, h.BindingRevision).Error; err != nil {
			return err
		}
		if err := tx.Create(&step).Error; err != nil {
			return err
		}
		if _, _, err := s.executionGitScope(ctx, tx, h); err != nil {
			return err
		}
		update := tx.Model(&model.TeamProjectExecutionGit{}).Where("id = ? AND revision = ? AND lease_owner = ?", h.ID, h.Revision, worker).Select("next_page", "next_object", "step_count", "object_count", "tail_json", "tail_sha256", "state", "revision", "lease_owner", "lease_until", "next_retry_at", "failure_code", "consecutive_failures", "failed_implementation", "git_commit", "verified_at", "updated_at").Updates(next)
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return errors.New("team_execution_git_lease_lost")
		}
		return nil
	}
	db := s.DB.WithContext(ctx)
	if s.executionGitTransaction != nil {
		return s.executionGitTransaction(db, work)
	}
	return db.Transaction(work)
}

func (s TeamProjectArchiveService) executionGitCount(ctx context.Context, h model.TeamProjectExecutionGit, complete bool) error {
	var stats struct{ N, First, Last, Objects, Pages, Roots int64 }
	err := s.DB.WithContext(ctx).Model(&model.TeamProjectExecutionGitStep{}).Select("COUNT(*) AS n, COALESCE(MIN(sequence),0) AS first, COALESCE(MAX(sequence),0) AS last, COALESCE(SUM(CASE WHEN kind = 'object' THEN 1 ELSE 0 END),0) AS objects, COALESCE(SUM(CASE WHEN kind = 'page' THEN 1 ELSE 0 END),0) AS pages, COALESCE(SUM(CASE WHEN kind = 'root' THEN 1 ELSE 0 END),0) AS roots").Where("head_id = ?", h.ID).Scan(&stats).Error
	if err != nil {
		return err
	}
	wantRoots := int64(0)
	if complete {
		wantRoots = 1
	}
	if stats.N != h.StepCount || stats.Last != h.StepCount || (stats.N > 0 && stats.First != 1) || stats.Objects != h.ObjectCount || stats.Pages != h.PageCount || stats.Roots != wantRoots || stats.N != stats.Objects+stats.Pages+stats.Roots {
		return errors.New("team_execution_git_steps_incomplete")
	}
	return nil
}

func (s TeamProjectArchiveService) executionGitVerifyCompletion(ctx context.Context, h model.TeamProjectExecutionGit, b model.TeamProjectRepositoryBinding) error {
	if h.NextPage != h.PageCount+1 || h.NextObject != 0 || h.VerifiedAt <= 0 {
		return errors.New("team_execution_git_completion_invalid")
	}
	if err := s.executionGitCount(ctx, h, true); err != nil {
		return err
	}
	var root model.TeamProjectExecutionGitStep
	if err := s.DB.WithContext(ctx).First(&root, "head_id = ? AND sequence = ?", h.ID, h.StepCount).Error; err != nil {
		return err
	}
	pointer, err := executionGitReadStep(root, b.Branch)
	if err != nil {
		return err
	}
	if root.Kind != "root" || pointer.Commit != h.GitCommit {
		return errors.New("team_execution_git_completion_invalid")
	}
	return nil
}

func (s TeamProjectArchiveService) executionGitFailure(ctx context.Context, h model.TeamProjectExecutionGit, worker string, cause error) error {
	code := teamFactSQLFailureClass(cause)
	if protocol := teamRecordProtocolErrorCode(cause); protocol != "" {
		code = protocol
	}
	consecutive := int64(1)
	if code == h.FailureCode && h.FailedImplementation == executionGitImplementation {
		consecutive = h.ConsecutiveFailures + 1
	}
	state := "retry_pending"
	if consecutive >= 3 {
		state = "needs_review"
	}
	delay := int64(60) << min(consecutive-1, 5)
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		failure := model.TeamProjectExecutionGitFailure{HeadID: h.ID, AttemptRevision: h.Revision, Step: h.StepCount + 1, Code: code, Implementation: executionGitImplementation, OccurredAt: s.now()}
		if err := tx.Create(&failure).Error; err != nil {
			return err
		}
		u := tx.Model(&model.TeamProjectExecutionGit{}).Where("id = ? AND revision = ? AND lease_owner = ?", h.ID, h.Revision, worker).Updates(map[string]any{"state": state, "next_retry_at": s.now() + delay, "lease_owner": "", "lease_until": 0, "failure_count": h.FailureCount + 1, "consecutive_failures": consecutive, "failure_code": code, "failed_implementation": executionGitImplementation, "updated_at": s.now()})
		if u.Error != nil {
			return u.Error
		}
		if u.RowsAffected != 1 {
			return errors.New("team_execution_git_failure_receipt_pending")
		}
		return nil
	})
	return err
}
