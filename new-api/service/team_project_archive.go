package service

import (
	"context"
	"database/sql"
	"errors"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const teamProjectArchiveScript = "service/team_project_git_transport.go:ArchiveTeamProjectSnapshotGit"

// Never publish credential-shaped bytes as a side effect of maintenance. A
// protected source remains stored on the server; the Git coverage gap must be
// resolved with an approved redacted/encrypted artifact, not silent rewriting.
var teamProjectArchiveSecret = regexp.MustCompile(`(?i)-----BEGIN [A-Z ]*PRIVATE KEY-----|\b(?:sk-[a-z0-9_-]{24,}|ghp_[a-z0-9]{30,}|github_pat_[a-z0-9_]{40,})\b|(?:password|passwd|api[_-]?key|access[_-]?token|refresh[_-]?token)\s*[=:]\s*["']?[a-z0-9+/_.=-]{12,}`)

type teamProjectArchivedDocument struct {
	VersionID         string                       `json:"version_id"`
	DocumentID        string                       `json:"document_id"`
	Revision          int64                        `json:"revision"`
	LogicalPath       string                       `json:"logical_path"`
	Kind              string                       `json:"kind"`
	SHA256            string                       `json:"sha256"`
	Bytes             int64                        `json:"bytes"`
	ReceivedAt        int64                        `json:"received_at"`
	PreviousVersionID string                       `json:"previous_version_id"`
	SourceGitCommit   string                       `json:"source_git_commit"`
	AdoptedTaskIDs    []string                     `json:"adopted_task_ids"`
	RelativeGitPath   string                       `json:"relative_git_path"`
	PartID            string                       `json:"part_id,omitempty"`
	Reused            *teamProjectArchiveReference `json:"reused,omitempty"`
	ObjectRef         string                       `json:"object_ref,omitempty"`
	Availability      string                       `json:"availability,omitempty"`
}

type teamProjectArchiveManifest struct {
	SchemaVersion         string                              `json:"schema_version"`
	DataVersion           string                              `json:"data_version"`
	Documents             []teamProjectArchivedDocument       `json:"documents"`
	Evidence              []dto.TeamDashboardEvidence         `json:"evidence"`
	CoverageGaps          []string                            `json:"coverage_gaps"`
	Execution             []teamProjectArchivedExecution      `json:"execution,omitempty"`
	Partitions            []teamProjectArchivePart            `json:"partitions,omitempty"`
	PartitionReceiptsPath string                              `json:"partition_receipts_path,omitempty"`
	InventoryObjects      []teamProjectArchiveInventoryObject `json:"inventory_objects,omitempty"`
}

type TeamProjectArchiveService struct {
	DB               *gorm.DB
	Now              func() time.Time
	Registry         TeamProjectRepositoryRegistry
	Archive          func(context.Context, TeamProjectGitRepository, TeamProjectGitArchiveInput) (*TeamProjectGitReceipt, error)
	CollectExecution func(context.Context, *gorm.DB, model.TeamProject) (*TeamProjectExecutionEvidenceCollection, error)
	ReadExecution    func(context.Context, *gorm.DB, model.TeamProject, TeamProjectExecutionEvidenceDescriptor) ([]byte, error)
	BlobStore        *TeamProjectBlobStore
	// A lower budget is useful for controlled providers/tests; it can never
	// increase the existing 40 MiB transport-original budget.
	ObjectPartByteBudget int64
	blobStoreResolved    bool
	blobStoreError       error
	// Fault seams for exact database commit reconciliation tests. No external
	// request can supply these implementation details.
	executionIndexTransaction    func(*gorm.DB, func(*gorm.DB) error) error
	executionIndexReaderRevision string
	executionArchiveTransaction  func(*gorm.DB, func(*gorm.DB) error) error
	executionGitTransaction      func(*gorm.DB, func(*gorm.DB) error) error
	recordGitTransaction         func(*gorm.DB, func(*gorm.DB) error) error
}

func (s TeamProjectArchiveService) now() int64 {
	if s.Now != nil {
		return s.Now().Unix()
	}
	return time.Now().Unix()
}

// Freeze observes the real DB in the project write transaction. Repeated
// maintenance of unchanged facts returns the SAME immutable version; it never
// creates a task or refreshes that task's result clock.
func (s TeamProjectArchiveService) Freeze(ctx context.Context, userID int, projectID, maintainerTaskID string) (*model.TeamProjectProgressSnapshot, error) {
	// Freeze has no filesystem or keyring dependency. The committed original
	// survives any later Receive/plan failure and does not hold a DB transaction
	// while waiting for a file lock.
	return s.freezeDatabaseSnapshot(ctx, userID, projectID, maintainerTaskID)
}

func (s TeamProjectArchiveService) freezeDatabaseSnapshot(ctx context.Context, userID int, projectID, maintainerTaskID string) (*model.TeamProjectProgressSnapshot, error) {
	var result model.TeamProjectProgressSnapshot
	var options *sql.TxOptions
	if s.DB.Dialector.Name() != "sqlite" {
		options = &sql.TxOptions{Isolation: sql.LevelRepeatableRead}
	}
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var p model.TeamProject
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND user_id = ?", projectID, userID).First(&p).Error; err != nil {
			return err
		}
		reader := TeamDashboardService{DB: tx, Now: s.Now}
		view, err := reader.captureProject(ctx, p)
		if err != nil {
			return err
		}
		version := "project-" + view.SourceWatermark.Digest
		err = tx.Where("owner_key = ? AND project_id = ? AND data_version = ?", p.OwnerKey, p.ID, version).First(&result).Error
		if err == nil {
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var binding model.TeamProjectRepositoryBinding
		if p.RepositoryBindingID != "" {
			if err = tx.Where("id = ? AND owner_key = ? AND project_id = ?", p.RepositoryBindingID, p.OwnerKey, p.ID).First(&binding).Error; err != nil {
				return err
			}
		}
		objects, execution, e := s.objectArchiveRequired(ctx, tx, p, view)
		if e != nil {
			return e
		}
		if objects {
			return s.freezeObjectPreparationTx(ctx, tx, p, binding, view, version, maintainerTaskID, execution, &result)
		}
		return s.freezePartitionedTx(ctx, tx, p, binding, view, version, maintainerTaskID, &result)
	}, options)
	if err != nil {
		return nil, err
	}
	return &result, nil
}

// Only the server's completed, exact-commit inventory proves discovery. A
// browser-uploaded list cannot declare itself complete or forge adoption.
func teamProjectInventoryCovered(raw model.TeamDocument, docs []model.TeamProjectDocumentVersion) bool {
	return teamProjectInventoryCoveredChecked(raw, docs, func(d model.TeamProjectDocumentVersion) bool {
		body, err := TeamProjectDocumentBytes(d)
		return err == nil && !teamProjectArchiveSecret.Match(body)
	})
}

func teamProjectInventoryCoveredChecked(raw model.TeamDocument, docs []model.TeamProjectDocumentVersion, verified func(model.TeamProjectDocumentVersion) bool) bool {
	var inventory teamProjectGitInventory
	if common.Unmarshal([]byte(raw), &inventory) != nil || inventory.Schema != teamProjectGitInventorySchema || !inventory.Complete || inventory.Scope != teamProjectGitDocumentScope || inventory.SourceGitCommit == "" || !validTeamSourceGitOID(inventory.SourceGitCommit) || len(inventory.TreeDigest) != 64 || len(inventory.Entries) > 4096 || len(inventory.PageIDs) == 0 || len(inventory.CoverageGaps) != 0 {
		return false
	}
	trusted := false
	byID := make(map[string]model.TeamProjectDocumentVersion, len(docs))
	for _, d := range docs {
		byID[d.ID] = d
		if d.SourceKind == "git_document_inventory" && d.BindingID == inventory.BindingID && d.BindingRevision == inventory.BindingRevision && d.SourceVersion == inventory.TreeDigest && d.SourceGitCommit == inventory.SourceGitCommit && d.ReceivedAt > 0 {
			trusted = trusted || (d.ContentSHA256 == TeamBytesDigest([]byte(raw)) && verified(d))
		}
	}
	if !trusted {
		return false
	}
	// Preserve the chain originals as well as its flattened inventory.
	for _, id := range inventory.PageIDs {
		d, ok := byID[id]
		if !ok || d.SourceKind != "git_document_inventory_page" || d.BindingID != inventory.BindingID || d.BindingRevision != inventory.BindingRevision || d.SourceGitCommit != inventory.SourceGitCommit || d.SourceVersion != inventory.TreeDigest {
			return false
		}
		if !verified(d) {
			return false
		}
	}
	seen := map[string]bool{}
	for _, entry := range inventory.Entries {
		if !validTeamDocumentPath(entry.Path) || len(entry.SHA256) != 64 || seen[entry.Path] || entry.UnavailableReason != "" || entry.VersionID == "" {
			return false
		}
		seen[entry.Path] = true
		d, ok := byID[entry.VersionID]
		if !ok || d.LogicalPath != entry.Path || d.ContentSHA256 != entry.SHA256 || d.Bytes != entry.Bytes || d.SourceKind != "git_document_blob" || d.BindingID != inventory.BindingID || d.BindingRevision != inventory.BindingRevision || d.SourceGitCommit != entry.SourceGitCommit || d.SourceVersion != entry.BlobOID || d.ReceivedAt <= 0 {
			return false
		}
		if !verified(d) {
			return false
		}
	}
	return true
}

// File bytes must match the frozen manifest even if a storage row is later
// damaged. Never reconstruct a missing original from prose or a digest.
func (s TeamProjectArchiveService) files(ctx context.Context, row model.TeamProjectProgressSnapshot) ([]TeamProjectGitFile, error) {
	if row.ArchiveVersion == 3 {
		env, receipts, e := readTeamProjectObjectArchive(row)
		if e != nil {
			return nil, e
		}
		index := len(receipts)
		if index == len(env.Projection.Parts) {
			index--
		}
		return s.objectPartitionFiles(ctx, row, env, env.Projection.Parts[index], receipts)
	}
	if row.ArchiveVersion == 2 {
		m, parts, receipts, err := readTeamProjectArchivePartitions(row)
		if err != nil {
			return nil, err
		}
		index := len(receipts)
		if index == len(parts) {
			index--
		}
		return s.partitionFiles(ctx, row, m, parts[index], receipts)
	}
	if TeamBytesDigest([]byte(row.PayloadJSON)) != row.PayloadSHA256 || TeamBytesDigest([]byte(row.ManifestJSON)) != row.ManifestSHA256 {
		return nil, errors.New("team_archive_snapshot_integrity")
	}
	var manifest teamProjectArchiveManifest
	if common.Unmarshal([]byte(row.ManifestJSON), &manifest) != nil || manifest.DataVersion != row.DataVersion {
		return nil, errors.New("team_archive_manifest_invalid")
	}
	files := []TeamProjectGitFile{{Path: path.Join(row.ArchiveRelativePath, "progress.json"), SHA256: row.PayloadSHA256, Content: []byte(row.PayloadJSON)}, {Path: path.Join(row.ArchiveRelativePath, "manifest.json"), SHA256: row.ManifestSHA256, Content: []byte(row.ManifestJSON)}}
	for _, d := range manifest.Documents {
		var stored model.TeamProjectDocumentVersion
		if err := s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ?", d.VersionID, row.OwnerKey, row.ProjectID).First(&stored).Error; err != nil {
			return nil, errors.New("team_archive_document_missing")
		}
		original, err := TeamProjectDocumentBytes(stored)
		if err != nil || int64(len(original)) != d.Bytes || TeamBytesDigest(original) != d.SHA256 {
			return nil, errors.New("team_archive_document_integrity")
		}
		if d.RelativeGitPath != path.Join(row.ArchiveRelativePath, "documents", d.VersionID+".txt") {
			return nil, errors.New("team_archive_document_path_invalid")
		}
		files = append(files, TeamProjectGitFile{Path: d.RelativeGitPath, SHA256: d.SHA256, Content: original})
	}
	return files, nil
}

// Publish claims only the archive outbox. A timeout or Git failure cannot
// change a Run/task, budget, acceptance or no-result clock.
func (s TeamProjectArchiveService) Publish(ctx context.Context, snapshotID, worker string) error {
	if worker == "" {
		return errors.New("team_archive_worker_required")
	}
	now := s.now()
	var row model.TeamProjectProgressSnapshot
	err := s.DB.WithContext(ctx).Where("id = ?", snapshotID).First(&row).Error
	if err != nil {
		return err
	}
	if row.ArchiveState == "verified" {
		return nil
	}
	if teamProjectArchiveIsPreparing(row.ArchiveState) {
		return s.PrepareOne(ctx, snapshotID, worker)
	}
	if row.ArchiveVersion == 3 && (row.ManifestJSON == "" || row.ArchiveProjectionJSON == "") {
		return errors.New("team_archive_preparation_incomplete")
	}
	claim := s.DB.WithContext(ctx).Model(&model.TeamProjectProgressSnapshot{}).Where("id = ? AND revision = ? AND lease_until <= ? AND next_retry_at <= ?", row.ID, row.Revision, now, now).Updates(map[string]any{"lease_owner": worker, "lease_until": now + 90, "revision": row.Revision + 1, "archive_state": "archiving", "updated_at": now})
	if claim.Error != nil {
		return claim.Error
	}
	if claim.RowsAffected != 1 {
		return errors.New("team_archive_busy")
	}
	row.Revision++
	operationErr := s.publishClaimed(ctx, &row, worker)
	if operationErr != nil {
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		defer cancel()
		delay := int64(60) << min(row.Revision-1, 6)
		if delay > 3600 {
			delay = 3600
		}
		// Expose a stable error code; stderr may contain a remote/helper secret.
		updates := map[string]any{"archive_state": "retry_pending", "archive_error_code": teamProjectArchiveErrorCode(operationErr), "lease_owner": "", "lease_until": 0, "next_retry_at": s.now() + delay, "updated_at": s.now()}
		if row.ArchiveVersion >= 2 {
			history, e := teamProjectArchiveFailureHistory(row, operationErr, s.now())
			if e != nil {
				return e
			}
			updates["partition_failures_json"] = history
		}
		persist := s.DB.WithContext(finish).Model(&model.TeamProjectProgressSnapshot{}).Where("id = ? AND revision = ? AND lease_owner = ?", row.ID, row.Revision, worker).Updates(updates)
		if persist.Error != nil {
			return errors.New("team_archive_failure_receipt_pending")
		}
		if persist.RowsAffected != 1 {
			return errors.New("team_archive_failure_receipt_lease_lost")
		}
	}
	return operationErr
}

func teamProjectArchiveErrorCode(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "team_archive_deadline_exceeded"
	}
	if errors.Is(err, context.Canceled) {
		return "team_archive_canceled_reconcile_required"
	}
	if err == nil {
		return ""
	}
	code, _, _ := strings.Cut(err.Error(), ":")
	var protocol *dto.TeamProtocolError
	if errors.As(err, &protocol) {
		code = protocol.Code
	}
	if len(code) <= 120 && (strings.HasPrefix(code, "team_archive_") || strings.HasPrefix(code, "team_git_") || strings.HasPrefix(code, "team_repository_") || strings.HasPrefix(code, "team_document_") || strings.HasPrefix(code, "team_project_") || strings.HasPrefix(code, "team_blob_") || strings.HasPrefix(code, "team_object_") || strings.HasPrefix(code, "team_protected_")) {
		valid := true
		for _, c := range code {
			if c != '_' && (c < 'a' || c > 'z') && (c < '0' || c > '9') {
				valid = false
				break
			}
		}
		if valid {
			return code
		}
	}
	return "archive_not_verified"
}

func (s TeamProjectArchiveService) publishClaimed(ctx context.Context, row *model.TeamProjectProgressSnapshot, worker string) error {
	var p model.TeamProject
	var binding model.TeamProjectRepositoryBinding
	if err := s.DB.WithContext(ctx).Where("id = ? AND owner_key = ?", row.ProjectID, row.OwnerKey).First(&p).Error; err != nil {
		return err
	}
	if p.RepositoryBindingID != row.BindingID {
		return errors.New("team_archive_authorization_changed")
	}
	if err := s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ? AND revision = ?", row.BindingID, row.OwnerKey, row.ProjectID, row.BindingRevision).First(&binding).Error; err != nil {
		return err
	}
	entry, allowed := s.Registry.ForUser(p.UserID, binding.RepositoryID)
	if !allowed || !binding.Private || binding.AuthorizationRef == "" || (binding.State != "authorized" && binding.State != "verified") || binding.NormalizedRemote != entry.Remote || binding.Branch != entry.Branch || binding.EvidencePrefix != entry.EvidencePrefix {
		return errors.New("team_archive_repository_unavailable")
	}
	if row.ArchiveVersion == 2 {
		return s.publishPartition(ctx, row, worker, p, binding, entry)
	}
	if row.ArchiveVersion == 3 {
		return s.publishObjectPartition(ctx, row, worker, p, binding, entry)
	}
	files, err := s.files(ctx, *row)
	if err != nil {
		return err
	}
	archive := s.Archive
	if archive == nil {
		archive = ArchiveTeamProjectSnapshotGit
	}
	// One bounded attempt; unknown push is reconciled by transport on re-entry.
	window, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	receipt, err := archive(window, TeamProjectGitRepository{RepositoryID: entry.ID, Remote: entry.Remote, Branch: entry.Branch, CacheRoot: entry.CacheRoot, GitExecutable: entry.GitExecutable, CredentialHelper: entry.CredentialHelper, ExcludePrefix: entry.EvidencePrefix}, TeamProjectGitArchiveInput{DataVersion: row.DataVersion, Files: files})
	if err != nil {
		return err
	}
	if receipt == nil || receipt.VerifiedAt <= 0 || receipt.Commit == "" || !validTeamSourceGitOID(receipt.Commit) || receipt.RemoteCommit == "" || !validTeamSourceGitOID(receipt.RemoteCommit) || receipt.RemoteRef != "refs/heads/"+binding.Branch || (receipt.ObjectFormat != "sha1" && receipt.ObjectFormat != "sha256") {
		return errors.New("team_archive_receipt_invalid")
	}
	for _, f := range files {
		if receipt.Files[f.Path] != f.SHA256 {
			return errors.New("team_archive_remote_bytes_unverified")
		}
	}
	finish, cancelFinish := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancelFinish()
	return s.DB.WithContext(finish).Transaction(func(tx *gorm.DB) error {
		var current model.TeamProject
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", p.ID, p.OwnerKey).First(&current).Error; err != nil {
			return err
		}
		if current.RepositoryBindingID != binding.ID {
			return errors.New("team_archive_authorization_changed_after_send")
		}
		updated := tx.Model(&model.TeamProjectProgressSnapshot{}).Where("id = ? AND revision = ? AND lease_owner = ?", row.ID, row.Revision, worker).Updates(map[string]any{"archive_state": "verified", "git_commit": receipt.Commit, "git_object_format": receipt.ObjectFormat, "verified_remote_ref": receipt.RemoteRef, "verified_remote_commit": receipt.RemoteCommit, "verified_at": receipt.VerifiedAt, "archive_error_code": "", "next_retry_at": 0, "lease_owner": "", "lease_until": 0, "updated_at": s.now()})
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return errors.New("team_archive_lease_lost")
		}
		if err := tx.Model(&model.TeamProjectRepositoryBinding{}).Where("id = ? AND revision = ?", binding.ID, binding.Revision).Updates(map[string]any{"state": "verified", "verified_commit": receipt.Commit, "verified_at": receipt.VerifiedAt, "git_object_format": receipt.ObjectFormat, "updated_at": s.now()}).Error; err != nil {
			return err
		}
		var manifest teamProjectArchiveManifest
		if err := common.Unmarshal([]byte(row.ManifestJSON), &manifest); err != nil {
			return err
		}
		for _, d := range manifest.Documents {
			if err := tx.Model(&model.TeamProjectDocumentVersion{}).Where("id = ? AND owner_key = ? AND project_id = ? AND (archive_git_commit = '' OR archive_git_commit IS NULL)", d.VersionID, row.OwnerKey, row.ProjectID).Updates(map[string]any{"archive_git_commit": receipt.Commit, "data_version": row.DataVersion}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}
