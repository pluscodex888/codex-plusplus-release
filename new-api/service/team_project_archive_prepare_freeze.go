package service

import (
	"context"
	"encoding/base64"
	"errors"
	"path"
	"sort"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// F1 performs database work only. No object reservation, nonce, encrypted file,
// or filesystem quota can escape a rolled-back source snapshot transaction.
func (s TeamProjectArchiveService) freezeObjectPreparationTx(ctx context.Context, tx *gorm.DB, p model.TeamProject, b model.TeamProjectRepositoryBinding, view *dto.TeamDashboardProgress, version, maintainer string, execution *TeamProjectExecutionEvidenceCollection, result *model.TeamProjectProgressSnapshot) error {
	if !validTeamDocumentPath(b.EvidencePrefix) || b.ID == "" || b.Revision < 1 {
		return errors.New("team_archive_repository_unavailable")
	}
	id, now := common.GetUUID(), s.now()
	root := path.Join(b.EvidencePrefix, teamScopeKey("project-archive", p.OwnerKey, p.ID), "archive-"+id)
	m := teamProjectArchiveManifest{SchemaVersion: "team.project.archive.v3", DataVersion: version, Documents: []teamProjectArchivedDocument{}, Evidence: []dto.TeamDashboardEvidence{}, CoverageGaps: append([]string{}, view.CoverageGaps...), Execution: []teamProjectArchivedExecution{}}
	ordinal := int64(0)
	add := func(kind, target string, source TeamProjectBlobSource, body []byte, existing string, sha string, size int64) error {
		if source.OwnerKey != p.OwnerKey || source.ProjectID != p.ID || source.BindingID != b.ID || source.BindingRevision != b.Revision || !source.Protected || source.Bytes != size || len(sha) != 64 {
			return errors.New("team_archive_preparation_source_invalid")
		}
		if existing == "" && (int64(len(body)) != size || TeamBytesDigest(body) != sha) {
			return errors.New("team_archive_preparation_body_invalid")
		}
		raw, err := common.Marshal(source)
		if err != nil {
			return err
		}
		item := model.TeamProjectArchivePreparationItem{ID: teamScopeKey("archive-preparation-item", id, kind, target), SnapshotID: id, OwnerKey: p.OwnerKey, ProjectID: p.ID, Ordinal: ordinal, Kind: kind, TargetID: target, SourceJSON: model.TeamDocument(raw), BodyBase64: model.TeamDocument(base64.StdEncoding.EncodeToString(body)), BodySHA256: sha, Bytes: size, ExistingObjectRef: existing, State: "pending", Revision: 1, CreatedAt: now, UpdatedAt: now}
		if err = tx.WithContext(ctx).Create(&item).Error; err != nil {
			return err
		}
		ordinal++
		return nil
	}
	stage := func(kind, target, sourceKind, sourceID, sourceVersion string, body []byte) error {
		sha := TeamBytesDigest(body)
		source := TeamProjectBlobSource{OwnerKey: p.OwnerKey, ProjectID: p.ID, BindingID: b.ID, BindingRevision: b.Revision, Kind: sourceKind, ID: sourceID, Version: sourceVersion, Bytes: int64(len(body)), ExpectedSHA256: sha, Protected: true}
		return add(kind, target, source, body, "", sha, int64(len(body)))
	}
	var docs []model.TeamProjectDocumentVersion
	if len(view.SourceWatermark.DocumentVersionIDs) > 0 {
		if err := tx.WithContext(ctx).Omit("content").Where("owner_key = ? AND project_id = ? AND id IN ?", p.OwnerKey, p.ID, view.SourceWatermark.DocumentVersionIDs).Order("id").Find(&docs).Error; err != nil {
			return err
		}
	}
	valid := map[string]bool{}
	var inventoryBody []byte
	for _, d := range docs {
		item := teamProjectArchivedDocument{VersionID: d.ID, DocumentID: d.DocumentID, Revision: d.Revision, LogicalPath: d.LogicalPath, Kind: d.Kind, SHA256: d.ContentSHA256, Bytes: d.Bytes, ReceivedAt: d.ReceivedAt, PreviousVersionID: d.PreviousVersionID, SourceGitCommit: d.SourceGitCommit, AdoptedTaskIDs: []string{}, Availability: d.Availability}
		if d.AdoptedTaskIDsJSON != "" && common.Unmarshal([]byte(d.AdoptedTaskIDsJSON), &item.AdoptedTaskIDs) != nil {
			return errors.New("team_archive_document_adoption_invalid")
		}
		sort.Strings(item.AdoptedTaskIDs)
		if d.SourceKind == "git_document_pending" || d.ReceivedAt <= 0 {
			if d.SourceKind != "git_document_pending" {
				m.CoverageGaps = append(m.CoverageGaps, "document_body_unavailable:"+d.ID)
			}
			m.Documents = append(m.Documents, item)
			continue
		}
		if d.ContentEncoding == "object-v1" {
			var object model.TeamProjectBlobObject
			if err := tx.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ? AND binding_id = ? AND binding_revision = ? AND state = ?", d.ObjectRef, p.OwnerKey, p.ID, b.ID, b.Revision, "sealed").First(&object).Error; err != nil {
				return err
			}
			var source TeamProjectBlobSource
			if common.Unmarshal([]byte(object.SourceJSON), &source) != nil || object.PlainSHA256 != d.ContentSHA256 || object.ExpectedBytes != d.Bytes || object.Encoding != "encrypted-chunks-v1" {
				return errors.New("team_archive_document_object_integrity")
			}
			if err := add("document", d.ID, source, nil, d.ObjectRef, d.ContentSHA256, d.Bytes); err != nil {
				return err
			}
		} else {
			var full model.TeamProjectDocumentVersion
			if err := tx.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ?", d.ID, p.OwnerKey, p.ID).First(&full).Error; err != nil {
				return err
			}
			body, err := TeamProjectDocumentBytes(full)
			if err != nil {
				return err
			}
			if err = stage("document", d.ID, "project_document_original", d.ID, d.ContentSHA256, body); err != nil {
				return err
			}
			if d.ID == p.DocumentInventoryVersionID {
				inventoryBody = body
			}
		}
		valid[d.ID] = true
		m.Documents = append(m.Documents, item)
		n := d.Bytes
		m.Evidence = append(m.Evidence, dto.TeamDashboardEvidence{EvidenceID: d.ID, SourceKind: "project_document", SourceID: d.DocumentID, SourceVersion: d.ID, ContentSHA256: d.ContentSHA256, Bytes: &n, Availability: "received"})
	}
	covered := false
	if len(inventoryBody) > 0 {
		var catalog teamProjectDocumentInventoryRoot
		if common.Unmarshal(inventoryBody, &catalog) == nil && catalog.Schema == teamProjectInventoryRootV2Schema {
			var err error
			covered, err = s.freezeNativeInventoryObjects(ctx, tx, p, b, catalog, valid, func(kind, sourceID, sourceVersion string, body []byte) (string, error) {
				return "", stage("inventory", sourceID, kind, sourceID, sourceVersion, body)
			}, &m)
			if err != nil {
				return err
			}
		} else {
			covered = teamProjectInventoryCoveredChecked(model.TeamDocument(inventoryBody), docs, func(d model.TeamProjectDocumentVersion) bool { return valid[d.ID] })
		}
	}
	if !covered {
		m.CoverageGaps = append(m.CoverageGaps, "complete_document_inventory_not_received")
	}
	m.CoverageGaps = append(m.CoverageGaps, execution.CoverageGaps...)
	for _, descriptor := range execution.Descriptors {
		if descriptor.Availability != "received" && descriptor.Availability != "received_protected" {
			continue
		}
		var body []byte
		var err error
		if descriptor.ProtectionRequired || descriptor.Availability == "received_protected" {
			body, err = readTeamProjectExecutionEvidence(ctx, tx, p, descriptor, true)
		} else if s.ReadExecution != nil {
			body, err = s.ReadExecution(ctx, tx, p, descriptor)
		} else {
			body, err = ReadTeamProjectExecutionEvidence(ctx, tx, p, descriptor)
		}
		if err != nil {
			return err
		}
		if int64(len(body)) != descriptor.Bytes || TeamBytesDigest(body) != descriptor.OriginalSHA256 {
			return errors.New("team_archive_execution_integrity")
		}
		if err = stage("execution", descriptor.EvidenceID, "execution_original", descriptor.EvidenceID, descriptor.SourceVersion, body); err != nil {
			return err
		}
		m.Execution = append(m.Execution, teamProjectArchivedExecution{Descriptor: descriptor})
		n := descriptor.Bytes
		m.Evidence = append(m.Evidence, dto.TeamDashboardEvidence{EvidenceID: descriptor.EvidenceID, SourceKind: descriptor.SourceKind, SourceID: descriptor.TaskID, SourceVersion: descriptor.SourceVersion, ContentSHA256: descriptor.OriginalSHA256, Bytes: &n, Availability: "received"})
	}
	view.DataVersion = version
	view.CoverageGaps = append([]string{}, m.CoverageGaps...)
	payload, err := common.Marshal(view)
	if err != nil {
		return err
	}
	if err = stage("progress", id, "project_progress_snapshot", id, TeamBytesDigest(payload), payload); err != nil {
		return err
	}
	manifest, err := common.Marshal(m)
	if err != nil {
		return err
	}
	watermark, err := common.Marshal(view.SourceWatermark)
	if err != nil {
		return err
	}
	gaps, err := common.Marshal(m.CoverageGaps)
	if err != nil {
		return err
	}
	*result = model.TeamProjectProgressSnapshot{ID: id, OwnerKey: p.OwnerKey, ProjectID: p.ID, DataVersion: version, SchemaVersion: view.SchemaVersion, SourceWatermarkJSON: model.TeamDocument(watermark), SourceDigest: view.SourceWatermark.Digest, PayloadJSON: model.TeamDocument(payload), PayloadSHA256: TeamBytesDigest(payload), PreparationManifestJSON: model.TeamDocument(manifest), PreparationManifestSHA256: TeamBytesDigest(manifest), CoverageGapsJSON: model.TeamDocument(gaps), CapturedAt: now, Freshness: "current", MaintainerTaskID: maintainer, BindingID: b.ID, BindingRevision: b.Revision, ArchiveState: "preparing", ArchiveRelativePath: root, ArchiveVersion: 3, PartitionReceiptsJSON: "[]", Revision: 1, CreatedAt: now, UpdatedAt: now}
	return tx.WithContext(ctx).Create(result).Error
}
