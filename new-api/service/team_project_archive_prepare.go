package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"path"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func teamProjectArchiveIsPreparing(state string) bool {
	return state == "preparing" || state == "preparation_retry_pending"
}

type teamProjectArchivePreparationFailure struct {
	ItemID string
	Stage  string
	Cause  error
}

func (e *teamProjectArchivePreparationFailure) Error() string { return e.Cause.Error() }
func (e *teamProjectArchivePreparationFailure) Unwrap() error { return e.Cause }

// PrepareOne advances one committed source, with at most four new body chunks.
// Object writes never run inside the snapshot/item database transaction. A
// later CAS failure therefore cannot roll back its envelope or nonce ledger.
func (s TeamProjectArchiveService) PrepareOne(ctx context.Context, snapshotID, worker string) error {
	if worker == "" {
		return errors.New("team_archive_worker_required")
	}
	var row model.TeamProjectProgressSnapshot
	if err := s.DB.WithContext(ctx).First(&row, "id = ?", snapshotID).Error; err != nil {
		return err
	}
	if !teamProjectArchiveIsPreparing(row.ArchiveState) {
		return nil
	}
	now := s.now()
	claim := s.DB.WithContext(ctx).Model(&model.TeamProjectProgressSnapshot{}).
		Where("id = ? AND revision = ? AND archive_state IN ? AND lease_until <= ? AND next_retry_at <= ?", row.ID, row.Revision, []string{"preparing", "preparation_retry_pending"}, now, now).
		Updates(map[string]any{"lease_owner": worker, "lease_until": now + 90, "revision": row.Revision + 1, "archive_state": "preparing", "updated_at": now})
	if claim.Error != nil {
		return claim.Error
	}
	if claim.RowsAffected != 1 {
		return errors.New("team_archive_busy")
	}
	row.Revision++
	row.ArchiveState = "preparing"
	row.LeaseOwner = worker
	err := s.prepareArchiveClaimed(ctx, row, worker)
	if err == nil {
		return nil
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	code := teamProjectArchiveErrorCode(err)
	delay := int64(60) << min(row.Revision-1, 6)
	if delay > 3600 {
		delay = 3600
	}
	history, historyErr := teamProjectArchiveFailureHistory(row, err, s.now())
	if historyErr != nil {
		return historyErr
	}
	u := s.DB.WithContext(finish).Model(&model.TeamProjectProgressSnapshot{}).
		Where("id = ? AND revision = ? AND lease_owner = ?", row.ID, row.Revision, worker).
		Updates(map[string]any{"archive_state": "preparation_retry_pending", "archive_error_code": code, "partition_failures_json": history, "next_retry_at": s.now() + delay, "lease_owner": "", "lease_until": 0, "updated_at": s.now()})
	if u.Error != nil || u.RowsAffected != 1 {
		return errors.New("team_archive_preparation_failure_receipt_pending")
	}
	return err
}

func (s TeamProjectArchiveService) preparationScope(ctx context.Context, db *gorm.DB, row model.TeamProjectProgressSnapshot) (model.TeamProject, model.TeamProjectRepositoryBinding, error) {
	var p model.TeamProject
	var b model.TeamProjectRepositoryBinding
	if err := db.WithContext(ctx).First(&p, "id = ? AND owner_key = ?", row.ProjectID, row.OwnerKey).Error; err != nil {
		return p, b, err
	}
	if p.RepositoryBindingID != row.BindingID {
		return p, b, errors.New("team_archive_authorization_changed")
	}
	if err := db.WithContext(ctx).First(&b, "id = ? AND owner_key = ? AND project_id = ? AND revision = ?", row.BindingID, row.OwnerKey, row.ProjectID, row.BindingRevision).Error; err != nil {
		return p, b, err
	}
	e, allowed := s.Registry.ForUser(p.UserID, b.RepositoryID)
	if !allowed || !b.Private || b.AuthorizationRef == "" || (b.State != "authorized" && b.State != "verified") || b.NormalizedRemote != e.Remote || b.Branch != e.Branch || b.EvidencePrefix != e.EvidencePrefix {
		return p, b, errors.New("team_archive_repository_unavailable")
	}
	return p, b, nil
}

func (s TeamProjectArchiveService) prepareArchiveClaimed(ctx context.Context, row model.TeamProjectProgressSnapshot, worker string) (retErr error) {
	if row.ArchiveVersion != 3 || TeamBytesDigest([]byte(row.PayloadJSON)) != row.PayloadSHA256 || TeamBytesDigest([]byte(row.PreparationManifestJSON)) != row.PreparationManifestSHA256 {
		return errors.New("team_archive_preparation_source_integrity")
	}
	if _, _, err := s.preparationScope(ctx, s.DB, row); err != nil {
		return err
	}
	var item model.TeamProjectArchivePreparationItem
	err := s.DB.WithContext(ctx).Where("snapshot_id = ? AND owner_key = ? AND project_id = ? AND state <> ?", row.ID, row.OwnerKey, row.ProjectID, "sealed").Order("ordinal").First(&item).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if err = s.finishArchivePreparation(ctx, row, worker); err != nil {
			return &teamProjectArchivePreparationFailure{Stage: "finalize", Cause: err}
		}
		return nil
	}
	if err != nil {
		return err
	}
	defer func() {
		if retErr != nil {
			retErr = &teamProjectArchivePreparationFailure{ItemID: item.ID, Stage: "item", Cause: retErr}
		}
	}()
	source, err := teamProjectPreparationSource(row, item)
	if err != nil {
		return err
	}
	store, err := s.objectStore(s.DB)
	if err != nil {
		return err
	}
	ref := item.ExistingObjectRef
	if ref == "" {
		body, e := base64.StdEncoding.Strict().DecodeString(string(item.BodyBase64))
		if e != nil || int64(len(body)) != item.Bytes || TeamBytesDigest(body) != item.BodySHA256 {
			return errors.New("team_archive_preparation_body_integrity")
		}
		receipt, e := store.Receive(ctx, source, bytes.NewReader(body), 4)
		if e != nil {
			return s.recordPreparationItemFailure(ctx, row, item, worker, e)
		}
		if receipt == nil || receipt.Encoding != "encrypted-chunks-v1" || receipt.Bytes != item.Bytes {
			return errors.New("team_archive_preparation_object_integrity")
		}
		ref = receipt.ObjectRef
		if receipt.State != "sealed" {
			return s.savePreparationItem(ctx, row, item, worker, map[string]any{"object_ref": ref, "state": "receiving", "failure_code": "", "next_retry_at": s.now()})
		}
		if receipt.PlainSHA256 != item.BodySHA256 {
			return errors.New("team_archive_preparation_object_integrity")
		}
	}
	// Existing objects still require exact source identity and authenticated
	// bytes. No metadata-only 'sealed' assertion can bypass this readback.
	var object model.TeamProjectBlobObject
	if err = s.DB.WithContext(ctx).First(&object, "id = ? AND owner_key = ? AND project_id = ? AND binding_id = ? AND binding_revision = ? AND state = ?", ref, row.OwnerKey, row.ProjectID, row.BindingID, row.BindingRevision, "sealed").Error; err != nil {
		return err
	}
	var actual TeamProjectBlobSource
	if common.Unmarshal([]byte(object.SourceJSON), &actual) != nil || actual != source || object.PlainSHA256 != item.BodySHA256 || object.ExpectedBytes != item.Bytes || object.Encoding != "encrypted-chunks-v1" {
		return errors.New("team_archive_preparation_object_identity")
	}
	prepared, err := store.PrepareArchive(ctx, row.OwnerKey, row.ProjectID, ref)
	if err != nil {
		return s.recordPreparationItemFailure(ctx, row, item, worker, err)
	}
	if prepared.Descriptor.ObjectRef != ref || prepared.Descriptor.Encoding != "encrypted-chunks-v1" {
		return errors.New("team_archive_preparation_archive_integrity")
	}
	files, err := common.Marshal(prepared.Descriptor)
	if err != nil {
		return err
	}
	return s.savePreparationItem(ctx, row, item, worker, map[string]any{"object_ref": ref, "archive_files_json": model.TeamDocument(files), "archive_files_sha256": TeamBytesDigest(files), "state": "sealed", "failure_code": "", "next_retry_at": 0})
}

func teamProjectPreparationSource(row model.TeamProjectProgressSnapshot, item model.TeamProjectArchivePreparationItem) (TeamProjectBlobSource, error) {
	var source TeamProjectBlobSource
	if item.SnapshotID != row.ID || item.OwnerKey != row.OwnerKey || item.ProjectID != row.ProjectID || item.TargetID == "" || item.Bytes < 0 || len(item.BodySHA256) != 64 || common.Unmarshal([]byte(item.SourceJSON), &source) != nil || source.OwnerKey != row.OwnerKey || source.ProjectID != row.ProjectID || source.BindingID != row.BindingID || source.BindingRevision != row.BindingRevision || !source.Protected || source.Kind == "" || source.ID == "" || source.Version == "" || source.Bytes != item.Bytes || (source.ExpectedSHA256 != "" && source.ExpectedSHA256 != item.BodySHA256) {
		return source, errors.New("team_archive_preparation_item_identity")
	}
	switch item.Kind {
	case "document", "inventory", "execution":
	case "progress":
		if item.TargetID != row.ID || source.ID != row.ID || source.Kind != "project_progress_snapshot" || source.Version != row.PayloadSHA256 || item.BodySHA256 != row.PayloadSHA256 || item.Bytes != int64(len(row.PayloadJSON)) {
			return source, errors.New("team_archive_preparation_progress_identity")
		}
	case "manifest":
		if item.TargetID != row.ID || source.ID != row.ID || source.Kind != "project_archive_manifest" || source.Version != item.BodySHA256 {
			return source, errors.New("team_archive_preparation_manifest_identity")
		}
	default:
		return source, errors.New("team_archive_preparation_kind_invalid")
	}
	return source, nil
}

func (s TeamProjectArchiveService) recordPreparationItemFailure(ctx context.Context, row model.TeamProjectProgressSnapshot, item model.TeamProjectArchivePreparationItem, worker string, cause error) error {
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if err := s.savePreparationItem(finish, row, item, worker, map[string]any{"state": "retry_pending", "failure_code": teamProjectArchiveErrorCode(cause), "next_retry_at": s.now() + 60}, false); err != nil {
		return err
	}
	return cause
}

func (s TeamProjectArchiveService) savePreparationItem(ctx context.Context, row model.TeamProjectProgressSnapshot, item model.TeamProjectArchivePreparationItem, worker string, updates map[string]any, release ...bool) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, _, err := s.preparationScope(ctx, tx, row); err != nil {
			return err
		}
		updates["revision"] = item.Revision + 1
		updates["updated_at"] = s.now()
		u := tx.Model(&model.TeamProjectArchivePreparationItem{}).Where("id = ? AND snapshot_id = ? AND revision = ?", item.ID, row.ID, item.Revision).Updates(updates)
		if u.Error != nil {
			return u.Error
		}
		if u.RowsAffected != 1 {
			return errors.New("team_archive_preparation_item_cas")
		}
		if len(release) > 0 && !release[0] {
			var claimed int64
			if err := tx.Model(&model.TeamProjectProgressSnapshot{}).Where("id = ? AND revision = ? AND lease_owner = ? AND archive_state = ?", row.ID, row.Revision, worker, "preparing").Count(&claimed).Error; err != nil {
				return err
			}
			if claimed != 1 {
				return errors.New("team_archive_preparation_lease_lost")
			}
			return nil
		}
		return s.releasePreparationTx(tx, row, worker, nil)
	})
}

func (s TeamProjectArchiveService) releasePreparationTx(tx *gorm.DB, row model.TeamProjectProgressSnapshot, worker string, updates map[string]any) error {
	if updates == nil {
		updates = map[string]any{}
	}
	updates["lease_owner"], updates["lease_until"] = "", 0
	updates["next_retry_at"], updates["updated_at"], updates["archive_error_code"] = s.now(), s.now(), ""
	u := tx.Model(&model.TeamProjectProgressSnapshot{}).Where("id = ? AND revision = ? AND lease_owner = ? AND archive_state = ?", row.ID, row.Revision, worker, "preparing").Updates(updates)
	if u.Error != nil {
		return u.Error
	}
	if u.RowsAffected != 1 {
		return errors.New("team_archive_preparation_lease_lost")
	}
	return nil
}

// Finalization reads only the immutable F1 template and sealed receipts. It
// does not fetch current task/document bodies or perform any filesystem I/O.
func (s TeamProjectArchiveService) finishArchivePreparation(ctx context.Context, row model.TeamProjectProgressSnapshot, worker string) error {
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current model.TeamProjectProgressSnapshot
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, "id = ? AND revision = ? AND lease_owner = ? AND archive_state = ?", row.ID, row.Revision, worker, "preparing").Error; err != nil {
			return err
		}
		p, b, err := s.preparationScope(ctx, tx, row)
		if err != nil {
			return err
		}
		var items []model.TeamProjectArchivePreparationItem
		if err = tx.Omit("body_base64").Where("snapshot_id = ? AND owner_key = ? AND project_id = ?", row.ID, row.OwnerKey, row.ProjectID).Order("ordinal").Find(&items).Error; err != nil {
			return err
		}
		var manifest teamProjectArchiveManifest
		if common.Unmarshal([]byte(row.PreparationManifestJSON), &manifest) != nil || manifest.SchemaVersion != "team.project.archive.v3" || manifest.DataVersion != row.DataVersion {
			return errors.New("team_archive_preparation_manifest_integrity")
		}
		projection := teamProjectObjectArchiveProjection{Schema: "team.project.object-archive.v1", DataVersion: "archive-" + row.ID, Artifacts: []teamProjectObjectArchiveArtifact{}, PartitionReceiptsPath: path.Join(row.ArchiveRelativePath, "partition-receipts.json")}
		seenObjects, seenTargets := map[string]bool{}, map[string]bool{}
		var manifestItem *model.TeamProjectArchivePreparationItem
		var ordinal int64
		for i := range items {
			item := &items[i]
			if item.State != "sealed" {
				return errors.New("team_archive_preparation_incomplete")
			}
			if _, err = teamProjectPreparationSource(row, *item); err != nil {
				return err
			}
			if item.Ordinal > ordinal {
				ordinal = item.Ordinal
			}
			key := item.Kind + ":" + item.TargetID
			if seenTargets[key] {
				return errors.New("team_archive_preparation_duplicate_target")
			}
			seenTargets[key] = true
			if err = teamProjectApplyPreparedReference(&manifest, &projection, *item); err != nil {
				return err
			}
			if item.Kind == "manifest" {
				manifestItem = item
			}
			if !seenObjects[item.ObjectRef] {
				if err = teamProjectAppendPreparedArtifacts(&projection, *item); err != nil {
					return err
				}
				seenObjects[item.ObjectRef] = true
			}
		}
		if projection.ProgressObjectRef == "" {
			return errors.New("team_archive_preparation_progress_missing")
		}
		if err = teamProjectVerifyPreparedCoverage(manifest, seenTargets); err != nil {
			return err
		}
		body, err := common.Marshal(manifest)
		if err != nil {
			return err
		}
		sha := TeamBytesDigest(body)
		if manifestItem == nil {
			source := TeamProjectBlobSource{OwnerKey: row.OwnerKey, ProjectID: row.ProjectID, BindingID: row.BindingID, BindingRevision: row.BindingRevision, Kind: "project_archive_manifest", ID: row.ID, Version: sha, Bytes: int64(len(body)), ExpectedSHA256: sha, Protected: true}
			sourceJSON, e := common.Marshal(source)
			if e != nil {
				return e
			}
			item := model.TeamProjectArchivePreparationItem{ID: teamScopeKey("archive-preparation-item", row.ID, "manifest"), SnapshotID: row.ID, OwnerKey: row.OwnerKey, ProjectID: row.ProjectID, Ordinal: ordinal + 1, Kind: "manifest", TargetID: row.ID, SourceJSON: model.TeamDocument(sourceJSON), BodyBase64: model.TeamDocument(base64.StdEncoding.EncodeToString(body)), BodySHA256: sha, Bytes: int64(len(body)), State: "pending", Revision: 1, CreatedAt: s.now(), UpdatedAt: s.now()}
			if err = tx.Create(&item).Error; err != nil {
				return err
			}
			return s.releasePreparationTx(tx, row, worker, nil)
		}
		if manifestItem.BodySHA256 != sha || manifestItem.Bytes != int64(len(body)) {
			return errors.New("team_archive_preparation_manifest_changed")
		}
		reuse, err := s.objectArchiveReuseIndex(ctx, tx, p, b)
		if err != nil {
			return err
		}
		for i := range projection.Artifacts {
			a := &projection.Artifacts[i]
			if prior, ok := reuse[a.ID]; ok && prior.SHA256 == a.SHA256 && prior.Bytes == a.Bytes {
				ref := prior.Ref
				a.Reused, a.RelativeGitPath = &ref, ref.RelativeGitPath
			}
		}
		projection.Parts = planTeamProjectObjectParts(row.ArchiveRelativePath, projection.DataVersion, projection.Artifacts, s.ObjectPartByteBudget)
		outer, err := common.Marshal(projection)
		if err != nil {
			return err
		}
		if len(outer) > teamGitFileLimit {
			return errors.New("team_archive_object_manifest_requires_pagination")
		}
		progressIndex, err := TeamProjectProtectedArchiveProjection(row.ProjectID, projection.DataVersion, projection.ProgressObjectRef)
		if err != nil {
			return err
		}
		envelope := teamProjectObjectArchiveEnvelope{Schema: "team.project.archive-projection.v1", Projection: projection, ProgressJSON: model.TeamDocument(progressIndex), ProgressSHA256: TeamBytesDigest(progressIndex), ManifestJSON: model.TeamDocument(outer), ManifestSHA256: TeamBytesDigest(outer)}
		projectionJSON, err := common.Marshal(envelope)
		if err != nil {
			return err
		}
		plan, err := common.Marshal(projection.Parts)
		if err != nil {
			return err
		}
		return s.releasePreparationTx(tx, row, worker, map[string]any{"manifest_json": model.TeamDocument(body), "manifest_sha256": sha, "archive_projection_json": model.TeamDocument(projectionJSON), "partition_plan_json": model.TeamDocument(plan), "partition_plan_sha256": TeamBytesDigest(plan), "partition_receipts_json": model.TeamDocument("[]"), "archive_state": "pending"})
	})
}

func teamProjectApplyPreparedReference(m *teamProjectArchiveManifest, p *teamProjectObjectArchiveProjection, item model.TeamProjectArchivePreparationItem) error {
	if !teamBlobValidID(item.ObjectRef) {
		return errors.New("team_archive_preparation_object_reference")
	}
	switch item.Kind {
	case "document":
		for i := range m.Documents {
			if m.Documents[i].VersionID == item.TargetID && m.Documents[i].SHA256 == item.BodySHA256 && m.Documents[i].Bytes == item.Bytes {
				m.Documents[i].ObjectRef = item.ObjectRef
				return nil
			}
		}
	case "inventory":
		for i := range m.InventoryObjects {
			if m.InventoryObjects[i].PageID == item.TargetID && m.InventoryObjects[i].SHA256 == item.BodySHA256 {
				m.InventoryObjects[i].ObjectRef = item.ObjectRef
				return nil
			}
		}
	case "execution":
		for i := range m.Execution {
			if m.Execution[i].Descriptor.EvidenceID == item.TargetID && m.Execution[i].Descriptor.OriginalSHA256 == item.BodySHA256 && m.Execution[i].Descriptor.Bytes == item.Bytes {
				m.Execution[i].ObjectRef = item.ObjectRef
				return nil
			}
		}
	case "progress":
		p.ProgressObjectRef = item.ObjectRef
		return nil
	case "manifest":
		p.ManifestObjectRef = item.ObjectRef
		return nil
	}
	return errors.New("team_archive_preparation_target_missing")
}

func teamProjectAppendPreparedArtifacts(p *teamProjectObjectArchiveProjection, item model.TeamProjectArchivePreparationItem) error {
	var descriptor TeamProjectBlobArchive
	if item.ArchiveFilesSHA256 == "" || TeamBytesDigest([]byte(item.ArchiveFilesJSON)) != item.ArchiveFilesSHA256 || common.Unmarshal([]byte(item.ArchiveFilesJSON), &descriptor) != nil || descriptor.ObjectRef != item.ObjectRef || descriptor.Encoding != "encrypted-chunks-v1" || len(descriptor.Files) == 0 {
		return errors.New("team_archive_preparation_files_integrity")
	}
	seen := map[string]bool{}
	for _, file := range descriptor.Files {
		if seen[file.Path] || !validTeamDocumentPath(file.Path) || file.Bytes < 0 || file.Bytes > teamGitFileLimit || len(file.SHA256) != 64 {
			return errors.New("team_archive_preparation_files_integrity")
		}
		seen[file.Path] = true
		p.Artifacts = append(p.Artifacts, teamProjectObjectArchiveArtifact{ID: teamScopeKey("project-object-archive-file/v1", item.ObjectRef, file.Path, file.SHA256), ObjectRef: item.ObjectRef, FileName: file.Path, SHA256: file.SHA256, Bytes: file.Bytes})
	}
	if !seen["recovery.json"] {
		return errors.New("team_archive_preparation_recovery_missing")
	}
	return nil
}

// F1's evidence list is the received-body ledger. Missing/pending documents
// retain their original gaps; a received original cannot silently disappear
// just because its preparation row is missing from the later query.
func teamProjectVerifyPreparedCoverage(m teamProjectArchiveManifest, targets map[string]bool) error {
	documents := map[string]teamProjectArchivedDocument{}
	for _, document := range m.Documents {
		documents[document.VersionID] = document
	}
	for _, evidence := range m.Evidence {
		if evidence.SourceKind != "project_document" {
			continue
		}
		document, found := documents[evidence.EvidenceID]
		if !found || evidence.SourceVersion != document.VersionID || evidence.ContentSHA256 != document.SHA256 || evidence.Bytes == nil || *evidence.Bytes != document.Bytes || !targets["document:"+document.VersionID] || !teamBlobValidID(document.ObjectRef) {
			return errors.New("team_archive_preparation_document_missing")
		}
	}
	for _, execution := range m.Execution {
		if !targets["execution:"+execution.Descriptor.EvidenceID] || !teamBlobValidID(execution.ObjectRef) {
			return errors.New("team_archive_preparation_execution_missing")
		}
	}
	for _, inventory := range m.InventoryObjects {
		if !targets["inventory:"+inventory.PageID] || !teamBlobValidID(inventory.ObjectRef) {
			return errors.New("team_archive_preparation_inventory_missing")
		}
	}
	return nil
}
