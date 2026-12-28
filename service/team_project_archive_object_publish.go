package service

import (
	"context"
	"errors"
	"path"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s TeamProjectArchiveService) objectPartitionFiles(ctx context.Context, row model.TeamProjectProgressSnapshot, env teamProjectObjectArchiveEnvelope, part teamProjectObjectArchivePart, receipts []teamProjectArchivePartReceipt) ([]TeamProjectGitFile, error) {
	store, err := s.objectStore(s.DB)
	if err != nil {
		return nil, err
	}
	sessions := map[string]*TeamProjectBlobArchiveSession{}
	recoveries := map[string]string{}
	for _, a := range env.Projection.Artifacts {
		if a.FileName == "recovery.json" {
			if old := recoveries[a.ObjectRef]; old != "" && old != a.SHA256 {
				return nil, errors.New("team_archive_object_recovery_conflict")
			}
			recoveries[a.ObjectRef] = a.SHA256
		}
	}
	byID := map[string]teamProjectObjectArchiveArtifact{}
	for _, a := range env.Projection.Artifacts {
		byID[a.ID] = a
	}
	files := []TeamProjectGitFile{}
	for _, id := range part.Artifacts {
		a, ok := byID[id]
		if !ok || a.Reused != nil || a.PartID != part.ID || a.RelativeGitPath != path.Join(part.Root, "objects", a.ObjectRef, a.FileName) {
			return nil, errors.New("team_archive_object_partition_identity")
		}
		prepared := sessions[a.ObjectRef]
		if prepared == nil {
			recoverySHA := recoveries[a.ObjectRef]
			if recoverySHA == "" {
				return nil, errors.New("team_archive_object_recovery_missing")
			}
			prepared, err = store.PrepareArchiveVersion(ctx, row.OwnerKey, row.ProjectID, a.ObjectRef, recoverySHA)
			if err != nil {
				return nil, err
			}
			sessions[a.ObjectRef] = prepared
		}
		body, e := prepared.ReadFile(ctx, a.FileName)
		if e != nil {
			return nil, e
		}
		if int64(len(body)) != a.Bytes || TeamBytesDigest(body) != a.SHA256 {
			return nil, errors.New("team_archive_object_file_integrity")
		}
		files = append(files, TeamProjectGitFile{Path: a.RelativeGitPath, SHA256: a.SHA256, Content: body})
	}
	if part.Final {
		prior := []teamProjectArchivePartReceipt{}
		for _, receipt := range receipts {
			if receipt.PartID != part.ID {
				prior = append(prior, receipt)
			}
		}
		raw, e := common.Marshal(map[string]any{"schema_version": "team.project.object-part-receipts.v1", "data_version": env.Projection.DataVersion, "receipts": prior})
		if e != nil {
			return nil, e
		}
		if len(raw) > teamGitFileLimit {
			return nil, errors.New("team_archive_receipts_require_partitioning")
		}
		files = append(files, TeamProjectGitFile{Path: path.Join(part.Root, "progress.json"), SHA256: env.ProgressSHA256, Content: []byte(env.ProgressJSON)}, TeamProjectGitFile{Path: path.Join(part.Root, "manifest.json"), SHA256: env.ManifestSHA256, Content: []byte(env.ManifestJSON)}, TeamProjectGitFile{Path: path.Join(part.Root, "partition-receipts.json"), SHA256: TeamBytesDigest(raw), Content: raw})
	} else {
		entries := []map[string]any{}
		for _, file := range files {
			entries = append(entries, map[string]any{"path": file.Path, "sha256": file.SHA256, "bytes": len(file.Content)})
		}
		raw, e := common.Marshal(map[string]any{"schema_version": "team.project.object-part.v1", "data_version": env.Projection.DataVersion, "part": part, "files": entries})
		if e != nil {
			return nil, e
		}
		if len(raw) > teamGitFileLimit {
			return nil, errors.New("team_archive_part_manifest_requires_partitioning")
		}
		files = append(files, TeamProjectGitFile{Path: path.Join(part.Root, "manifest.json"), SHA256: TeamBytesDigest(raw), Content: raw})
	}
	if _, err = teamGitValidateInput(TeamProjectGitArchiveInput{DataVersion: part.DataVersion, Files: files}); err != nil {
		return nil, err
	}
	return files, nil
}

func (s TeamProjectArchiveService) publishObjectPartition(ctx context.Context, row *model.TeamProjectProgressSnapshot, worker string, p model.TeamProject, b model.TeamProjectRepositoryBinding, entry TeamProjectRepositoryEntry) error {
	env, receipts, err := readTeamProjectObjectArchive(*row)
	if err != nil {
		return err
	}
	for _, prior := range receipts {
		if !validTeamProjectArchiveReceipt(&prior.Receipt, b.Branch) {
			return errors.New("team_archive_prior_receipt_invalid")
		}
	}
	if len(receipts) >= len(env.Projection.Parts) {
		return errors.New("team_archive_partition_completion_receipt_pending")
	}
	part := env.Projection.Parts[len(receipts)]
	files, err := s.objectPartitionFiles(ctx, *row, env, part, receipts)
	if err != nil {
		return err
	}
	archive := s.Archive
	if archive == nil {
		archive = ArchiveTeamProjectSnapshotGit
	}
	window, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	receipt, err := archive(window, teamProjectImportRepository(entry, nil), TeamProjectGitArchiveInput{DataVersion: part.DataVersion, Files: files})
	if err != nil {
		return err
	}
	if !validTeamProjectArchiveReceipt(receipt, b.Branch) {
		return errors.New("team_archive_receipt_invalid")
	}
	for _, file := range files {
		if receipt.Files[file.Path] != file.SHA256 {
			return errors.New("team_archive_remote_bytes_unverified")
		}
	}
	receipts = append(receipts, teamProjectArchivePartReceipt{PartID: part.ID, Receipt: *receipt})
	serialized, err := common.Marshal(receipts)
	if err != nil {
		return err
	}
	finish, cancelFinish := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancelFinish()
	return s.DB.WithContext(finish).Transaction(func(tx *gorm.DB) error {
		var current model.TeamProject
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", p.ID, p.OwnerKey).First(&current).Error; err != nil {
			return err
		}
		if current.RepositoryBindingID != b.ID {
			return errors.New("team_archive_authorization_changed_after_send")
		}
		var currentBinding model.TeamProjectRepositoryBinding
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ? AND project_id = ? AND revision = ?", b.ID, p.OwnerKey, p.ID, b.Revision).First(&currentBinding).Error; err != nil {
			return err
		}
		if !currentBinding.Private || currentBinding.AuthorizationRef == "" || (currentBinding.State != "authorized" && currentBinding.State != "verified") {
			return errors.New("team_archive_authorization_changed_after_send")
		}
		updates := map[string]any{"partition_receipts_json": model.TeamDocument(serialized), "archive_state": "pending", "archive_error_code": "", "next_retry_at": s.now(), "lease_owner": "", "lease_until": 0, "updated_at": s.now()}
		if part.Final {
			updates["archive_state"] = "verified"
			updates["next_retry_at"] = 0
			updates["git_commit"] = receipt.Commit
			updates["git_object_format"] = receipt.ObjectFormat
			updates["verified_remote_ref"] = receipt.RemoteRef
			updates["verified_remote_commit"] = receipt.RemoteCommit
			updates["verified_at"] = receipt.VerifiedAt
		}
		changed := tx.Model(&model.TeamProjectProgressSnapshot{}).Where("id = ? AND revision = ? AND lease_owner = ?", row.ID, row.Revision, worker).Updates(updates)
		if changed.Error != nil {
			return changed.Error
		}
		if changed.RowsAffected != 1 {
			return errors.New("team_archive_lease_lost")
		}
		if !part.Final {
			return nil
		}
		if err := tx.Model(&model.TeamProjectRepositoryBinding{}).Where("id = ? AND revision = ?", b.ID, b.Revision).Updates(map[string]any{"state": "verified", "verified_commit": receipt.Commit, "verified_at": receipt.VerifiedAt, "git_object_format": receipt.ObjectFormat, "updated_at": s.now()}).Error; err != nil {
			return err
		}
		var manifest teamProjectArchiveManifest
		if common.Unmarshal([]byte(row.ManifestJSON), &manifest) != nil {
			return errors.New("team_archive_manifest_invalid")
		}
		for _, document := range manifest.Documents {
			if document.ObjectRef == "" {
				continue
			}
			if err := tx.Model(&model.TeamProjectDocumentVersion{}).Where("id = ? AND owner_key = ? AND project_id = ? AND (archive_git_commit = '' OR archive_git_commit IS NULL)", document.VersionID, row.OwnerKey, row.ProjectID).Updates(map[string]any{"archive_git_commit": receipt.Commit, "data_version": row.DataVersion}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}
