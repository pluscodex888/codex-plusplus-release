package service

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Reserve at most 3 x 8 MiB for final metadata within the existing 64 MiB
// transport bound; original bodies themselves never exceed 40 MiB per part.
const teamProjectArchivePartBytes = 40 << 20
const teamProjectArchivePartFiles = 256

// References retain the actual previous readback receipt. They never claim
// that an unchanged original was downloaded or verified again this round.
type teamProjectArchiveReference struct {
	SnapshotID           string `json:"snapshot_id"`
	DataVersion          string `json:"data_version"`
	BindingID            string `json:"binding_id"`
	BindingRevision      int64  `json:"binding_revision"`
	PartID               string `json:"part_id,omitempty"`
	Commit               string `json:"commit"`
	ObjectFormat         string `json:"object_format"`
	RemoteRef            string `json:"remote_ref"`
	RemoteCommit         string `json:"remote_commit"`
	VerifiedAt           int64  `json:"verified_at"`
	RelativeGitPath      string `json:"relative_git_path"`
	VerificationBasis    string `json:"verification_basis"`
	SourceManifestSHA256 string `json:"source_manifest_sha256"`
}

type teamProjectArchivedExecution struct {
	Descriptor              TeamProjectExecutionEvidenceDescriptor `json:"descriptor"`
	FrozenDocumentVersionID string                                 `json:"frozen_document_version_id"`
	PartID                  string                                 `json:"part_id,omitempty"`
	RelativeGitPath         string                                 `json:"relative_git_path"`
	Reused                  *teamProjectArchiveReference           `json:"reused,omitempty"`
	ObjectRef               string                                 `json:"object_ref,omitempty"`
}

type teamProjectArchivePart struct {
	ID          string   `json:"id"`
	DataVersion string   `json:"data_version"`
	Root        string   `json:"root"`
	Final       bool     `json:"final"`
	Documents   []string `json:"documents"`
	Execution   []string `json:"execution"`
	Bytes       int64    `json:"bytes"`
}

type teamProjectArchivePartReceipt struct {
	PartID  string                `json:"part_id"`
	Receipt TeamProjectGitReceipt `json:"receipt"`
}

type teamProjectArchiveReuse struct {
	Ref    teamProjectArchiveReference
	SHA256 string
	Bytes  int64
}

func (s TeamProjectArchiveService) freezePartitionedTx(ctx context.Context, tx *gorm.DB, p model.TeamProject, b model.TeamProjectRepositoryBinding, view *dto.TeamDashboardProgress, version, maintainer string, result *model.TeamProjectProgressSnapshot) error {
	prefix := b.EvidencePrefix
	if !validTeamDocumentPath(prefix) {
		prefix = "docs/team-project-records"
	}
	root := path.Join(prefix, teamScopeKey("project-archive", p.OwnerKey, p.ID), version)
	manifest := teamProjectArchiveManifest{SchemaVersion: "team.project.archive.v2", DataVersion: version, Documents: []teamProjectArchivedDocument{}, Evidence: []dto.TeamDashboardEvidence{}, CoverageGaps: append([]string{}, view.CoverageGaps...), Execution: []teamProjectArchivedExecution{}, PartitionReceiptsPath: path.Join(root, "partition-receipts.json")}
	reuse, err := s.archiveReuseIndex(ctx, tx, p, b)
	if err != nil {
		return err
	}
	var docs []model.TeamProjectDocumentVersion
	if len(view.SourceWatermark.DocumentVersionIDs) > 0 {
		if err = tx.WithContext(ctx).Omit("content", "object_ref").Where("owner_key = ? AND project_id = ? AND id IN ?", p.OwnerKey, p.ID, view.SourceWatermark.DocumentVersionIDs).Order("id").Find(&docs).Error; err != nil {
			return err
		}
	}
	valid := map[string]bool{}
	var inventory []byte
	if len(docs) == 0 {
		manifest.CoverageGaps = append(manifest.CoverageGaps, "document_catalog_not_received")
	}
	for _, d := range docs {
		item := teamProjectArchivedDocument{VersionID: d.ID, DocumentID: d.DocumentID, Revision: d.Revision, LogicalPath: d.LogicalPath, Kind: d.Kind, SHA256: d.ContentSHA256, Bytes: d.Bytes, ReceivedAt: d.ReceivedAt, PreviousVersionID: d.PreviousVersionID, SourceGitCommit: d.SourceGitCommit, AdoptedTaskIDs: []string{}}
		if d.AdoptedTaskIDsJSON != "" && common.Unmarshal([]byte(d.AdoptedTaskIDsJSON), &item.AdoptedTaskIDs) != nil {
			return errors.New("team_archive_document_adoption_invalid")
		}
		sort.Strings(item.AdoptedTaskIDs)
		prior, canReuse := reuse["document:"+d.ID]
		canReuse = canReuse && prior.SHA256 == d.ContentSHA256 && prior.Bytes == d.Bytes && d.ReceivedAt > 0
		if canReuse {
			ref := prior.Ref
			item.Reused = &ref
			item.RelativeGitPath = ref.RelativeGitPath
			valid[d.ID] = true
		}
		// Only one raw document is resident at a time. Previously verified bytes
		// already passed the same credential protection boundary; no metadata-only
		// new document is admitted without reading its exact original here.
		if !canReuse || d.ID == p.DocumentInventoryVersionID {
			var stored model.TeamProjectDocumentVersion
			if err = tx.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ?", d.ID, p.OwnerKey, p.ID).First(&stored).Error; err != nil {
				return err
			}
			original, e := TeamProjectDocumentBytes(stored)
			if e != nil || d.ReceivedAt <= 0 {
				manifest.CoverageGaps = append(manifest.CoverageGaps, "document_body_unavailable:"+d.ID)
				continue
			}
			if teamProjectArchiveSecret.Match(original) {
				manifest.CoverageGaps = append(manifest.CoverageGaps, "document_requires_protected_archive:"+d.ID)
				continue
			}
			valid[d.ID] = true
			if d.ID == p.DocumentInventoryVersionID {
				inventory = original
			}
		}
		manifest.Documents = append(manifest.Documents, item)
	}
	if p.DocumentImportPageID != "" || len(inventory) == 0 || !teamProjectInventoryCoveredChecked(model.TeamDocument(inventory), docs, func(d model.TeamProjectDocumentVersion) bool { return valid[d.ID] }) {
		manifest.CoverageGaps = append(manifest.CoverageGaps, "complete_document_inventory_not_received")
	}
	collect := s.CollectExecution
	if collect == nil {
		collect = CollectTeamProjectExecutionEvidence
	}
	collected, err := collect(ctx, tx, p)
	if err != nil {
		return err
	}
	if collected == nil {
		return errors.New("team_archive_execution_collection_missing")
	}
	manifest.CoverageGaps = append(manifest.CoverageGaps, collected.CoverageGaps...)
	for _, descriptor := range collected.Descriptors {
		if descriptor.Availability != "received" {
			continue
		}
		if descriptor.OwnerKey != p.OwnerKey || descriptor.ProjectID != p.ID || descriptor.Bytes < 0 || descriptor.Bytes > TeamProjectStoredDocumentLimit {
			return errors.New("team_archive_execution_descriptor_invalid")
		}
		item := teamProjectArchivedExecution{Descriptor: descriptor}
		frozen, freezeErr := s.freezeExecutionOriginal(ctx, tx, p, b, descriptor)
		if freezeErr != nil {
			return freezeErr
		}
		item.FrozenDocumentVersionID = frozen.ID
		if prior, ok := reuse["execution:"+descriptor.EvidenceID]; ok && prior.SHA256 == descriptor.OriginalSHA256 && prior.Bytes == descriptor.Bytes {
			ref := prior.Ref
			item.Reused = &ref
			item.RelativeGitPath = ref.RelativeGitPath
		}
		manifest.Execution = append(manifest.Execution, item)
	}
	parts := planTeamProjectArchiveParts(root, version, &manifest)
	manifest.Partitions = parts
	script := teamProjectArchiveScript
	for _, d := range manifest.Documents {
		n := d.Bytes
		item := dto.TeamDashboardEvidence{EvidenceID: d.VersionID, SourceKind: "project_document", SourceID: d.DocumentID, SourceVersion: d.VersionID, ContentSHA256: d.SHA256, Bytes: &n, RelativeGitPath: d.RelativeGitPath, Availability: "received", UploaderScript: &script}
		if d.Reused != nil {
			ref := "previously_verified:" + d.Reused.Commit + ":" + d.RelativeGitPath
			item.ReceiptRef = &ref
		}
		manifest.Evidence = append(manifest.Evidence, item)
	}
	for _, e := range manifest.Execution {
		d := e.Descriptor
		n := d.Bytes
		item := dto.TeamDashboardEvidence{EvidenceID: d.EvidenceID, SourceKind: d.SourceKind, SourceID: d.TaskID, SourceVersion: d.SourceVersion, ContentSHA256: d.OriginalSHA256, Bytes: &n, RelativeGitPath: e.RelativeGitPath, Availability: "received", UploaderScript: &script}
		if e.Reused != nil {
			ref := "previously_verified:" + e.Reused.Commit + ":" + e.RelativeGitPath
			item.ReceiptRef = &ref
		}
		manifest.Evidence = append(manifest.Evidence, item)
	}
	view.DataVersion = version
	view.CoverageGaps = append([]string{}, manifest.CoverageGaps...)
	payload, err := common.Marshal(view)
	if err != nil {
		return err
	}
	if len(payload) > teamGitFileLimit {
		return errors.New("team_archive_progress_requires_partitioning")
	}
	if teamProjectArchiveSecret.Match(payload) {
		return errors.New("team_archive_payload_requires_protection")
	}
	n := int64(len(payload))
	manifest.Evidence = append(manifest.Evidence, dto.TeamDashboardEvidence{EvidenceID: version, SourceKind: "project_progress_snapshot", SourceID: p.ID, SourceVersion: version, ContentSHA256: TeamBytesDigest(payload), Bytes: &n, RelativeGitPath: path.Join(root, "progress.json"), Availability: "received", UploaderScript: &script})
	body, err := common.Marshal(manifest)
	if err != nil {
		return err
	}
	if len(body) > teamGitFileLimit {
		return errors.New("team_archive_manifest_requires_partitioning")
	}
	plan, err := common.Marshal(parts)
	if err != nil {
		return err
	}
	watermark, err := common.Marshal(view.SourceWatermark)
	if err != nil {
		return err
	}
	gaps, err := common.Marshal(manifest.CoverageGaps)
	if err != nil {
		return err
	}
	*result = model.TeamProjectProgressSnapshot{ID: common.GetUUID(), OwnerKey: p.OwnerKey, ProjectID: p.ID, DataVersion: version, SchemaVersion: view.SchemaVersion, SourceWatermarkJSON: model.TeamDocument(watermark), SourceDigest: view.SourceWatermark.Digest, PayloadJSON: model.TeamDocument(payload), PayloadSHA256: TeamBytesDigest(payload), ManifestJSON: model.TeamDocument(body), ManifestSHA256: TeamBytesDigest(body), CoverageGapsJSON: model.TeamDocument(gaps), CapturedAt: s.now(), Freshness: "current", MaintainerTaskID: maintainer, BindingID: b.ID, BindingRevision: b.Revision, ArchiveState: "pending", ArchiveRelativePath: root, ArchiveVersion: 2, PartitionPlanJSON: model.TeamDocument(plan), PartitionPlanSHA256: TeamBytesDigest(plan), PartitionReceiptsJSON: "[]", Revision: 1, CreatedAt: s.now(), UpdatedAt: s.now()}
	return tx.Create(result).Error
}

func planTeamProjectArchiveParts(root, version string, m *teamProjectArchiveManifest) []teamProjectArchivePart {
	parts := []teamProjectArchivePart{{Documents: []string{}, Execution: []string{}}}
	add := func(id string, n int64, execution bool) {
		i := len(parts) - 1
		if parts[i].Bytes+n > teamProjectArchivePartBytes || len(parts[i].Documents)+len(parts[i].Execution) >= teamProjectArchivePartFiles {
			parts = append(parts, teamProjectArchivePart{Documents: []string{}, Execution: []string{}})
			i++
		}
		if execution {
			parts[i].Execution = append(parts[i].Execution, id)
		} else {
			parts[i].Documents = append(parts[i].Documents, id)
		}
		parts[i].Bytes += n
	}
	for _, d := range m.Documents {
		if d.Reused == nil {
			add(d.VersionID, d.Bytes, false)
		}
	}
	for _, e := range m.Execution {
		if e.Reused == nil {
			add(e.Descriptor.EvidenceID, e.Descriptor.Bytes, true)
		}
	}
	docPart, executionPart := map[string]int{}, map[string]int{}
	for i := range parts {
		parts[i].Final = i == len(parts)-1
		raw, _ := common.Marshal([]any{version, i, parts[i].Documents, parts[i].Execution, parts[i].Bytes})
		parts[i].ID = fmt.Sprintf("part-%04d-%s", i, TeamBytesDigest(raw)[:16])
		parts[i].DataVersion = version + "-" + parts[i].ID
		// Sibling roots preserve the transport's exact immutable-directory
		// verification. Nesting earlier parts below the final root would make
		// its recursive tree contain files absent from the final file list.
		parts[i].Root = path.Join(path.Dir(root), parts[i].DataVersion)
		if parts[i].Final {
			parts[i].DataVersion = version
			parts[i].Root = root
		}
		for _, id := range parts[i].Documents {
			docPart[id] = i
		}
		for _, id := range parts[i].Execution {
			executionPart[id] = i
		}
	}
	for i := range m.Documents {
		d := &m.Documents[i]
		if d.Reused == nil {
			part := parts[docPart[d.VersionID]]
			d.PartID = part.ID
			d.RelativeGitPath = path.Join(part.Root, "documents", d.VersionID+".txt")
		}
	}
	for i := range m.Execution {
		e := &m.Execution[i]
		if e.Reused == nil {
			part := parts[executionPart[e.Descriptor.EvidenceID]]
			e.PartID = part.ID
			e.RelativeGitPath = path.Join(part.Root, "execution", e.Descriptor.EvidenceID+".json")
		}
	}
	return parts
}

func validTeamProjectArchiveReceipt(r *TeamProjectGitReceipt, branch string) bool {
	return r != nil && r.VerifiedAt > 0 && r.Commit != "" && validTeamSourceGitOID(r.Commit) && r.RemoteCommit != "" && validTeamSourceGitOID(r.RemoteCommit) && r.RemoteRef == "refs/heads/"+branch && ((r.ObjectFormat == "sha1" && len(r.Commit) == 40 && len(r.RemoteCommit) == 40) || (r.ObjectFormat == "sha256" && len(r.Commit) == 64 && len(r.RemoteCommit) == 64))
}

func (s TeamProjectArchiveService) archiveReuseIndex(ctx context.Context, tx *gorm.DB, p model.TeamProject, b model.TeamProjectRepositoryBinding) (map[string]teamProjectArchiveReuse, error) {
	out := map[string]teamProjectArchiveReuse{}
	if b.ID == "" {
		return out, nil
	}
	// A bounded recent index suffices: every new manifest retains direct refs
	// to previous immutable originals. Missing cache history means re-archive,
	// never dropping a source or blocking on cumulative historical bytes.
	var rows []model.TeamProjectProgressSnapshot
	err := tx.WithContext(ctx).Select("id", "owner_key", "project_id", "data_version", "binding_id", "binding_revision", "archive_state", "archive_version", "archive_relative_path", "manifest_json", "manifest_sha256", "partition_plan_json", "partition_plan_sha256", "partition_receipts_json", "git_commit", "git_object_format", "verified_remote_ref", "verified_remote_commit", "verified_at").Where("owner_key = ? AND project_id = ? AND binding_id = ? AND binding_revision = ?", p.OwnerKey, p.ID, b.ID, b.Revision).Order("created_at DESC, id DESC").Limit(2).Find(&rows).Error
	if err != nil {
		return nil, err
	}
	sources := map[string]model.TeamProjectProgressSnapshot{}
	for _, row := range rows {
		sources[row.ID] = row
	}
	validateInherited := func(ref *teamProjectArchiveReference, relative, sha string, size int64) bool {
		if ref.BindingID != b.ID || ref.BindingRevision != b.Revision || ref.RelativeGitPath != relative || ref.SourceManifestSHA256 == "" {
			return false
		}
		source, ok := sources[ref.SnapshotID]
		if !ok {
			if tx.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ? AND binding_id = ? AND binding_revision = ?", ref.SnapshotID, p.OwnerKey, p.ID, b.ID, b.Revision).Omit("payload_json", "source_watermark_json").First(&source).Error != nil {
				return false
			}
		}
		if source.DataVersion != ref.DataVersion || source.ManifestSHA256 != ref.SourceManifestSHA256 || TeamBytesDigest([]byte(source.ManifestJSON)) != ref.SourceManifestSHA256 {
			return false
		}
		var original teamProjectArchiveManifest
		if common.Unmarshal([]byte(source.ManifestJSON), &original) != nil || original.DataVersion != source.DataVersion {
			return false
		}
		found := false
		for _, d := range original.Documents {
			if d.RelativeGitPath == relative && d.SHA256 == sha && d.Bytes == size && d.Reused == nil && d.PartID == ref.PartID {
				found = true
			}
		}
		for _, e := range original.Execution {
			if e.RelativeGitPath == relative && e.Descriptor.OriginalSHA256 == sha && e.Descriptor.Bytes == size && e.Reused == nil && e.PartID == ref.PartID {
				found = true
			}
		}
		if !found {
			return false
		}
		var actual TeamProjectGitReceipt
		if source.ArchiveVersion == 2 {
			if TeamBytesDigest([]byte(source.PartitionPlanJSON)) != source.PartitionPlanSHA256 {
				return false
			}
			var rr []teamProjectArchivePartReceipt
			if common.Unmarshal([]byte(source.PartitionReceiptsJSON), &rr) != nil {
				return false
			}
			for _, r := range rr {
				if r.PartID == ref.PartID {
					actual = r.Receipt
				}
			}
			if actual.Files[relative] != sha {
				return false
			}
		} else {
			if source.ArchiveState != "verified" || ref.PartID != "" {
				return false
			}
			actual = TeamProjectGitReceipt{Commit: source.GitCommit, ObjectFormat: source.GitObjectFormat, RemoteRef: source.VerifiedRemoteRef, RemoteCommit: source.VerifiedRemoteCommit, VerifiedAt: source.VerifiedAt}
		}
		return validTeamProjectArchiveReceipt(&actual, b.Branch) && actual.Commit == ref.Commit && actual.RemoteCommit == ref.RemoteCommit && actual.RemoteRef == ref.RemoteRef && actual.ObjectFormat == ref.ObjectFormat && actual.VerifiedAt == ref.VerifiedAt
	}
	for _, row := range rows {
		if TeamBytesDigest([]byte(row.ManifestJSON)) != row.ManifestSHA256 {
			continue
		}
		var m teamProjectArchiveManifest
		if common.Unmarshal([]byte(row.ManifestJSON), &m) != nil || m.DataVersion != row.DataVersion {
			continue
		}
		receipts := map[string]TeamProjectGitReceipt{}
		if row.ArchiveVersion == 2 {
			var rr []teamProjectArchivePartReceipt
			if common.Unmarshal([]byte(row.PartitionReceiptsJSON), &rr) != nil {
				continue
			}
			for _, r := range rr {
				if validTeamProjectArchiveReceipt(&r.Receipt, b.Branch) {
					receipts[r.PartID] = r.Receipt
				}
			}
		}
		get := func(relative, partID, sha string, size int64, prior *teamProjectArchiveReference) (*teamProjectArchiveReference, bool) {
			if prior != nil {
				if validateInherited(prior, relative, sha, size) && strings.HasPrefix(relative, path.Join(b.EvidencePrefix, teamScopeKey("project-archive", p.OwnerKey, p.ID))+"/") {
					copy := *prior
					return &copy, true
				}
				return nil, false
			}
			var r TeamProjectGitReceipt
			if row.ArchiveVersion == 2 {
				var ok bool
				r, ok = receipts[partID]
				if !ok || r.Files[relative] != sha {
					return nil, false
				}
			} else {
				r = TeamProjectGitReceipt{Commit: row.GitCommit, ObjectFormat: row.GitObjectFormat, RemoteRef: row.VerifiedRemoteRef, RemoteCommit: row.VerifiedRemoteCommit, VerifiedAt: row.VerifiedAt}
				if row.ArchiveState != "verified" || !validTeamProjectArchiveReceipt(&r, b.Branch) || !strings.HasPrefix(relative, row.ArchiveRelativePath+"/") {
					return nil, false
				}
			}
			return &teamProjectArchiveReference{SnapshotID: row.ID, DataVersion: row.DataVersion, BindingID: b.ID, BindingRevision: b.Revision, PartID: partID, Commit: r.Commit, ObjectFormat: r.ObjectFormat, RemoteRef: r.RemoteRef, RemoteCommit: r.RemoteCommit, VerifiedAt: r.VerifiedAt, RelativeGitPath: relative, VerificationBasis: "previous_remote_original_bytes_receipt", SourceManifestSHA256: row.ManifestSHA256}, true
		}
		for _, d := range m.Documents {
			key := "document:" + d.VersionID
			if _, ok := out[key]; ok {
				continue
			}
			if ref, ok := get(d.RelativeGitPath, d.PartID, d.SHA256, d.Bytes, d.Reused); ok {
				out[key] = teamProjectArchiveReuse{Ref: *ref, SHA256: d.SHA256, Bytes: d.Bytes}
			}
		}
		for _, e := range m.Execution {
			key := "execution:" + e.Descriptor.EvidenceID
			if _, ok := out[key]; ok {
				continue
			}
			if ref, ok := get(e.RelativeGitPath, e.PartID, e.Descriptor.OriginalSHA256, e.Descriptor.Bytes, e.Reused); ok {
				out[key] = teamProjectArchiveReuse{Ref: *ref, SHA256: e.Descriptor.OriginalSHA256, Bytes: e.Descriptor.Bytes}
			}
		}
	}
	return out, nil
}

func readTeamProjectArchivePartitions(row model.TeamProjectProgressSnapshot) (teamProjectArchiveManifest, []teamProjectArchivePart, []teamProjectArchivePartReceipt, error) {
	var m teamProjectArchiveManifest
	var parts []teamProjectArchivePart
	var receipts []teamProjectArchivePartReceipt
	invalid := func() (teamProjectArchiveManifest, []teamProjectArchivePart, []teamProjectArchivePartReceipt, error) {
		return m, nil, nil, errors.New("team_archive_partition_integrity")
	}
	if row.ArchiveVersion != 2 || TeamBytesDigest([]byte(row.PayloadJSON)) != row.PayloadSHA256 || TeamBytesDigest([]byte(row.ManifestJSON)) != row.ManifestSHA256 || TeamBytesDigest([]byte(row.PartitionPlanJSON)) != row.PartitionPlanSHA256 {
		return invalid()
	}
	if common.Unmarshal([]byte(row.ManifestJSON), &m) != nil || m.SchemaVersion != "team.project.archive.v2" || m.DataVersion != row.DataVersion || common.Unmarshal([]byte(row.PartitionPlanJSON), &parts) != nil || len(parts) == 0 || len(parts) > 10000 {
		return invalid()
	}
	frozen, _ := common.Marshal(m.Partitions)
	if string(frozen) != string(row.PartitionPlanJSON) {
		return invalid()
	}
	if row.PartitionReceiptsJSON != "" && common.Unmarshal([]byte(row.PartitionReceiptsJSON), &receipts) != nil {
		return invalid()
	}
	if len(receipts) > len(parts) {
		return invalid()
	}
	for i, p := range parts {
		if p.ID == "" || !validTeamDocumentPath(p.ID) || strings.Contains(p.ID, "/") || p.Final != (i == len(parts)-1) || p.Bytes < 0 || p.Bytes > teamProjectArchivePartBytes || len(p.Documents)+len(p.Execution) > teamProjectArchivePartFiles {
			return invalid()
		}
		expectedVersion := row.DataVersion + "-" + p.ID
		expectedRoot := path.Join(path.Dir(row.ArchiveRelativePath), expectedVersion)
		if p.Final {
			expectedVersion = row.DataVersion
			expectedRoot = row.ArchiveRelativePath
		}
		if p.Root != expectedRoot || p.DataVersion != expectedVersion {
			return invalid()
		}
		if i < len(receipts) {
			r := receipts[i]
			if r.PartID != p.ID || r.Receipt.VerifiedAt <= 0 || r.Receipt.Commit == "" || !validTeamSourceGitOID(r.Receipt.Commit) {
				return invalid()
			}
			for _, d := range m.Documents {
				if d.PartID == p.ID && r.Receipt.Files[d.RelativeGitPath] != d.SHA256 {
					return invalid()
				}
			}
			for _, e := range m.Execution {
				if e.PartID == p.ID && r.Receipt.Files[e.RelativeGitPath] != e.Descriptor.OriginalSHA256 {
					return invalid()
				}
			}
			if p.Final && (r.Receipt.Files[path.Join(p.Root, "manifest.json")] != row.ManifestSHA256 || r.Receipt.Files[path.Join(p.Root, "progress.json")] != row.PayloadSHA256) {
				return invalid()
			}
		}
	}
	return m, parts, receipts, nil
}

func (s TeamProjectArchiveService) partitionFiles(ctx context.Context, row model.TeamProjectProgressSnapshot, m teamProjectArchiveManifest, part teamProjectArchivePart, receipts []teamProjectArchivePartReceipt) ([]TeamProjectGitFile, error) {
	files := []TeamProjectGitFile{}
	var p model.TeamProject
	if err := s.DB.WithContext(ctx).Where("id = ? AND owner_key = ?", row.ProjectID, row.OwnerKey).First(&p).Error; err != nil {
		return nil, err
	}
	docIDs, executionIDs := map[string]bool{}, map[string]bool{}
	for _, id := range part.Documents {
		docIDs[id] = true
	}
	for _, id := range part.Execution {
		executionIDs[id] = true
	}
	for _, d := range m.Documents {
		if d.PartID != part.ID {
			continue
		}
		if !docIDs[d.VersionID] || d.Reused != nil || d.RelativeGitPath != path.Join(part.Root, "documents", d.VersionID+".txt") {
			return nil, errors.New("team_archive_document_partition_invalid")
		}
		delete(docIDs, d.VersionID)
		var stored model.TeamProjectDocumentVersion
		if err := s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ?", d.VersionID, row.OwnerKey, row.ProjectID).First(&stored).Error; err != nil {
			return nil, errors.New("team_archive_document_missing")
		}
		original, err := TeamProjectDocumentBytes(stored)
		if err != nil || int64(len(original)) != d.Bytes || TeamBytesDigest(original) != d.SHA256 {
			return nil, errors.New("team_archive_document_integrity")
		}
		if teamProjectArchiveSecret.Match(original) {
			return nil, errors.New("team_archive_document_requires_protection")
		}
		files = append(files, TeamProjectGitFile{Path: d.RelativeGitPath, SHA256: d.SHA256, Content: original})
	}
	for _, e := range m.Execution {
		if e.PartID != part.ID {
			continue
		}
		d := e.Descriptor
		if !executionIDs[d.EvidenceID] || e.Reused != nil || d.OwnerKey != row.OwnerKey || d.ProjectID != row.ProjectID || e.RelativeGitPath != path.Join(part.Root, "execution", d.EvidenceID+".json") {
			return nil, errors.New("team_archive_execution_partition_invalid")
		}
		delete(executionIDs, d.EvidenceID)
		var frozen model.TeamProjectDocumentVersion
		if err := s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ? AND source_kind = ? AND source_id = ?", e.FrozenDocumentVersionID, p.OwnerKey, p.ID, "execution_original_frozen", d.EvidenceID).First(&frozen).Error; err != nil {
			return nil, errors.New("team_archive_execution_original_missing")
		}
		original, err := TeamProjectDocumentBytes(frozen)
		if err != nil {
			return nil, err
		}
		if len(original) > teamGitFileLimit || int64(len(original)) != d.Bytes || TeamBytesDigest(original) != d.OriginalSHA256 {
			return nil, errors.New("team_archive_execution_integrity")
		}
		if teamProjectArchiveSecret.Match(original) {
			return nil, errors.New("team_archive_execution_requires_protection")
		}
		files = append(files, TeamProjectGitFile{Path: e.RelativeGitPath, SHA256: d.OriginalSHA256, Content: original})
	}
	if len(docIDs) > 0 || len(executionIDs) > 0 {
		return nil, errors.New("team_archive_partition_source_missing")
	}
	if part.Final {
		prior := []teamProjectArchivePartReceipt{}
		for _, r := range receipts {
			if r.PartID != part.ID {
				prior = append(prior, r)
			}
		}
		raw, err := common.Marshal(map[string]any{"schema_version": "team.project.archive-part-receipts.v1", "data_version": row.DataVersion, "binding_id": row.BindingID, "binding_revision": row.BindingRevision, "receipts": prior})
		if err != nil {
			return nil, err
		}
		if len(raw) > teamGitFileLimit {
			return nil, errors.New("team_archive_receipts_require_partitioning")
		}
		files = append(files, TeamProjectGitFile{Path: path.Join(part.Root, "manifest.json"), SHA256: row.ManifestSHA256, Content: []byte(row.ManifestJSON)}, TeamProjectGitFile{Path: path.Join(part.Root, "progress.json"), SHA256: row.PayloadSHA256, Content: []byte(row.PayloadJSON)}, TeamProjectGitFile{Path: path.Join(part.Root, "partition-receipts.json"), SHA256: TeamBytesDigest(raw), Content: raw})
	} else {
		entries := []map[string]any{}
		for _, file := range files {
			entries = append(entries, map[string]any{"path": file.Path, "sha256": file.SHA256, "bytes": len(file.Content)})
		}
		raw, err := common.Marshal(map[string]any{"schema_version": "team.project.archive-part.v1", "data_version": row.DataVersion, "part": part, "files": entries})
		if err != nil {
			return nil, err
		}
		if len(raw) > teamGitFileLimit {
			return nil, errors.New("team_archive_part_manifest_requires_partitioning")
		}
		files = append(files, TeamProjectGitFile{Path: path.Join(part.Root, "manifest.json"), SHA256: TeamBytesDigest(raw), Content: raw})
	}
	if _, err := teamGitValidateInput(TeamProjectGitArchiveInput{DataVersion: part.DataVersion, Files: files}); err != nil {
		return nil, err
	}
	return files, nil
}

func (s TeamProjectArchiveService) freezeExecutionOriginal(ctx context.Context, tx *gorm.DB, p model.TeamProject, b model.TeamProjectRepositoryBinding, d TeamProjectExecutionEvidenceDescriptor) (*model.TeamProjectDocumentVersion, error) {
	var row model.TeamProjectDocumentVersion
	err := tx.WithContext(ctx).Where("owner_key = ? AND project_id = ? AND source_kind = ? AND source_id = ?", p.OwnerKey, p.ID, "execution_original_frozen", d.EvidenceID).First(&row).Error
	if err == nil {
		body, e := TeamProjectDocumentBytes(row)
		if e != nil || row.ContentSHA256 != d.OriginalSHA256 || int64(len(body)) != d.Bytes {
			return nil, errors.New("team_archive_execution_frozen_integrity")
		}
		return &row, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	reader := s.ReadExecution
	if reader == nil {
		reader = ReadTeamProjectExecutionEvidence
	}
	original, err := reader(ctx, tx, p, d)
	if err != nil {
		return nil, err
	}
	if len(original) > teamGitFileLimit || int64(len(original)) != d.Bytes || TeamBytesDigest(original) != d.OriginalSHA256 {
		return nil, errors.New("team_archive_execution_integrity")
	}
	if teamProjectArchiveSecret.Match(original) {
		return nil, errors.New("team_archive_execution_requires_protection")
	}
	encoded := model.TeamDocument(base64.StdEncoding.EncodeToString(original))
	row = model.TeamProjectDocumentVersion{ID: common.GetUUID(), OwnerKey: p.OwnerKey, ProjectID: p.ID, DocumentID: teamScopeKey("execution-original/v1", p.OwnerKey, p.ID, d.EvidenceID), Revision: 1, BindingID: b.ID, BindingRevision: b.Revision, LogicalPath: ".team-execution-originals/" + d.EvidenceID + ".json", Kind: "execution_original", ContentSHA256: d.OriginalSHA256, Bytes: d.Bytes, ContentType: "application/json", ContentEncoding: "base64", Content: &encoded, Availability: "received", ReceivedAt: s.now(), SourceKind: "execution_original_frozen", SourceID: d.EvidenceID, SourceVersion: d.SourceVersion, AdoptedTaskIDsJSON: "[]", CreatedAt: s.now()}
	return &row, tx.Create(&row).Error
}

func (s TeamProjectArchiveService) publishPartition(ctx context.Context, row *model.TeamProjectProgressSnapshot, worker string, p model.TeamProject, b model.TeamProjectRepositoryBinding, entry TeamProjectRepositoryEntry) error {
	m, parts, receipts, err := readTeamProjectArchivePartitions(*row)
	if err != nil {
		return err
	}
	for _, prior := range receipts {
		if !validTeamProjectArchiveReceipt(&prior.Receipt, b.Branch) {
			return errors.New("team_archive_prior_receipt_invalid")
		}
	}
	if len(receipts) == len(parts) {
		return errors.New("team_archive_partition_completion_receipt_pending")
	}
	part := parts[len(receipts)]
	files, err := s.partitionFiles(ctx, *row, m, part, receipts)
	if err != nil {
		return err
	}
	archive := s.Archive
	if archive == nil {
		archive = ArchiveTeamProjectSnapshotGit
	}
	window, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	receipt, err := archive(window, TeamProjectGitRepository{RepositoryID: entry.ID, Remote: entry.Remote, Branch: entry.Branch, CacheRoot: entry.CacheRoot, GitExecutable: entry.GitExecutable, CredentialHelper: entry.CredentialHelper, ExcludePrefix: entry.EvidencePrefix}, TeamProjectGitArchiveInput{DataVersion: part.DataVersion, Files: files})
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
		// Record progress time without delaying eligibility. Other untouched or
		// older outboxes sort first, so one large project cannot monopolize the
		// existing one-part-per-maintenance publishing slot.
		updates := map[string]any{"partition_receipts_json": model.TeamDocument(serialized), "archive_state": "pending", "archive_error_code": "", "next_retry_at": s.now(), "lease_owner": "", "lease_until": 0, "updated_at": s.now()}
		if part.Final {
			updates["next_retry_at"] = 0
			updates["archive_state"] = "verified"
			updates["git_commit"] = receipt.Commit
			updates["git_object_format"] = receipt.ObjectFormat
			updates["verified_remote_ref"] = receipt.RemoteRef
			updates["verified_remote_commit"] = receipt.RemoteCommit
			updates["verified_at"] = receipt.VerifiedAt
		}
		written := tx.Model(&model.TeamProjectProgressSnapshot{}).Where("id = ? AND revision = ? AND lease_owner = ?", row.ID, row.Revision, worker).Updates(updates)
		if written.Error != nil {
			return written.Error
		}
		if written.RowsAffected != 1 {
			return errors.New("team_archive_lease_lost")
		}
		if part.Final {
			if err := tx.Model(&model.TeamProjectRepositoryBinding{}).Where("id = ? AND revision = ?", b.ID, b.Revision).Updates(map[string]any{"state": "verified", "verified_commit": receipt.Commit, "verified_at": receipt.VerifiedAt, "git_object_format": receipt.ObjectFormat, "updated_at": s.now()}).Error; err != nil {
				return err
			}
		}
		for _, id := range part.Documents {
			if err := tx.Model(&model.TeamProjectDocumentVersion{}).Where("id = ? AND owner_key = ? AND project_id = ? AND (archive_git_commit = '' OR archive_git_commit IS NULL)", id, row.OwnerKey, row.ProjectID).Updates(map[string]any{"archive_git_commit": receipt.Commit, "data_version": row.DataVersion}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

func teamProjectArchiveFailureHistory(row model.TeamProjectProgressSnapshot, operationErr error, now int64) (model.TeamDocument, error) {
	type failure struct {
		Revision int64  `json:"revision"`
		PartID   string `json:"part_id"`
		Code     string `json:"code"`
		At       int64  `json:"at"`
	}
	history := []failure{}
	if row.PartitionFailuresJSON != "" && common.Unmarshal([]byte(row.PartitionFailuresJSON), &history) != nil {
		return "", errors.New("team_archive_failure_history_invalid")
	}
	id := "unknown"
	_, parts, receipts, err := readTeamProjectArchivePartitions(row)
	if err == nil && len(receipts) < len(parts) {
		id = parts[len(receipts)].ID
	}
	if row.ArchiveVersion == 3 {
		env, receipts, e := readTeamProjectObjectArchive(row)
		if e == nil && len(receipts) < len(env.Projection.Parts) {
			id = env.Projection.Parts[len(receipts)].ID
		}
	}
	if teamProjectArchiveIsPreparing(row.ArchiveState) {
		id = "preparation"
		var preparation *teamProjectArchivePreparationFailure
		if errors.As(operationErr, &preparation) {
			id += ":" + preparation.Stage
			if preparation.ItemID != "" {
				id += ":" + preparation.ItemID
			}
		}
	}
	history = append(history, failure{Revision: row.Revision, PartID: id, Code: teamProjectArchiveErrorCode(operationErr), At: now})
	raw, err := common.Marshal(history)
	return model.TeamDocument(raw), err
}
