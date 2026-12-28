package service

import (
	"context"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// This is the complete outer Git projection. It contains opaque identities,
// ciphertext/recovery hashes and actual receipts, never source fingerprints.
type teamProjectObjectArchiveArtifact struct {
	ID              string                       `json:"id"`
	ObjectRef       string                       `json:"object_ref"`
	FileName        string                       `json:"file_name"`
	SHA256          string                       `json:"sha256"`
	Bytes           int64                        `json:"bytes"`
	PartID          string                       `json:"part_id,omitempty"`
	RelativeGitPath string                       `json:"relative_git_path"`
	Reused          *teamProjectArchiveReference `json:"reused,omitempty"`
}

type teamProjectObjectArchivePart struct {
	ID          string   `json:"id"`
	DataVersion string   `json:"data_version"`
	Root        string   `json:"root"`
	Final       bool     `json:"final"`
	Artifacts   []string `json:"artifacts"`
	Bytes       int64    `json:"bytes"`
}

type teamProjectObjectArchiveProjection struct {
	Schema                string                             `json:"schema_version"`
	DataVersion           string                             `json:"data_version"`
	ProgressObjectRef     string                             `json:"progress_object_ref"`
	ManifestObjectRef     string                             `json:"manifest_object_ref"`
	Artifacts             []teamProjectObjectArchiveArtifact `json:"artifacts"`
	Parts                 []teamProjectObjectArchivePart     `json:"parts"`
	PartitionReceiptsPath string                             `json:"partition_receipts_path"`
}

type teamProjectObjectArchiveEnvelope struct {
	Schema         string                             `json:"schema_version"`
	Projection     teamProjectObjectArchiveProjection `json:"projection"`
	ProgressJSON   model.TeamDocument                 `json:"progress_json"`
	ProgressSHA256 string                             `json:"progress_sha256"`
	ManifestJSON   model.TeamDocument                 `json:"manifest_json"`
	ManifestSHA256 string                             `json:"manifest_sha256"`
}

type TeamProjectArchivedObjectFileLocation struct {
	FileName, RelativePath, SHA256, Commit, ObjectFormat, RemoteRef, RemoteCommit string
	Bytes                                                                         int64
}
type TeamProjectArchivedObjectLocation struct {
	BindingID, RepositoryID string
	BindingRevision         int64
	Files                   []TeamProjectArchivedObjectFileLocation
}

func (s TeamProjectArchiveService) objectStore(tx *gorm.DB) (*TeamProjectBlobStore, error) {
	store := s.BlobStore
	var err error
	if store == nil {
		if s.blobStoreResolved {
			if s.blobStoreError != nil {
				return nil, s.blobStoreError
			}
			return nil, errors.New("team_blob_configuration_unavailable")
		}
		store, err = ConfiguredTeamProjectBlobStore(s.DB)
		if err != nil {
			return nil, err
		}
	}
	return store.WithDB(tx), nil
}

func (s TeamProjectArchiveService) objectArchiveRequired(ctx context.Context, tx *gorm.DB, p model.TeamProject, view *dto.TeamDashboardProgress) (bool, *TeamProjectExecutionEvidenceCollection, error) {
	var count int64
	if len(view.SourceWatermark.DocumentVersionIDs) > 0 {
		if err := tx.WithContext(ctx).Model(&model.TeamProjectDocumentVersion{}).Where("owner_key = ? AND project_id = ? AND id IN ? AND (content_encoding = ? OR source_kind IN ?)", p.OwnerKey, p.ID, view.SourceWatermark.DocumentVersionIDs, "object-v1", []string{"git_document_inventory_root", "git_document_receipts", "git_document_pending_resolution"}).Count(&count).Error; err != nil {
			return false, nil, err
		}
	}
	collect := s.CollectExecution
	if collect == nil {
		collect = CollectTeamProjectExecutionEvidence
	}
	execution, err := collect(ctx, tx, p)
	if err != nil {
		return false, nil, err
	}
	if execution == nil {
		return false, nil, errors.New("team_archive_execution_collection_missing")
	}
	for _, d := range execution.Descriptors {
		if d.ProtectionRequired || d.Availability == "received_protected" {
			count++
		}
	}
	return count > 0, execution, nil
}

func planTeamProjectObjectParts(root, version string, artifacts []teamProjectObjectArchiveArtifact, requestedBudget int64) []teamProjectObjectArchivePart {
	budget := int64(teamProjectArchivePartBytes)
	if requestedBudget > 0 && requestedBudget < budget {
		budget = requestedBudget
	}
	parts := []teamProjectObjectArchivePart{{Artifacts: []string{}}}
	for i := range artifacts {
		a := &artifacts[i]
		if a.Reused != nil {
			continue
		}
		n := len(parts) - 1
		if (parts[n].Bytes+a.Bytes > budget && len(parts[n].Artifacts) > 0) || len(parts[n].Artifacts) >= teamProjectArchivePartFiles {
			parts = append(parts, teamProjectObjectArchivePart{Artifacts: []string{}})
			n++
		}
		parts[n].Artifacts = append(parts[n].Artifacts, a.ID)
		parts[n].Bytes += a.Bytes
	}
	byID := map[string]int{}
	for i := range artifacts {
		byID[artifacts[i].ID] = i
	}
	for i := range parts {
		part := &parts[i]
		part.ID = fmt.Sprintf("part-%06d", i)
		part.DataVersion = version + "-" + part.ID
		part.Root = path.Join(path.Dir(root), part.DataVersion)
		part.Final = i == len(parts)-1
		if part.Final {
			part.DataVersion = version
			part.Root = root
		}
		for _, id := range part.Artifacts {
			a := &artifacts[byID[id]]
			a.PartID = part.ID
			a.RelativeGitPath = path.Join(part.Root, "objects", a.ObjectRef, a.FileName)
		}
	}
	return parts
}

func readTeamProjectObjectArchive(row model.TeamProjectProgressSnapshot) (teamProjectObjectArchiveEnvelope, []teamProjectArchivePartReceipt, error) {
	var env teamProjectObjectArchiveEnvelope
	var receipts []teamProjectArchivePartReceipt
	invalid := func() (teamProjectObjectArchiveEnvelope, []teamProjectArchivePartReceipt, error) {
		return env, nil, errors.New("team_archive_object_projection_integrity")
	}
	if row.ArchiveVersion != 3 || TeamBytesDigest([]byte(row.PayloadJSON)) != row.PayloadSHA256 || TeamBytesDigest([]byte(row.ManifestJSON)) != row.ManifestSHA256 || TeamBytesDigest([]byte(row.PartitionPlanJSON)) != row.PartitionPlanSHA256 || common.Unmarshal([]byte(row.ArchiveProjectionJSON), &env) != nil {
		return invalid()
	}
	if env.Schema != "team.project.archive-projection.v1" || env.Projection.Schema != "team.project.object-archive.v1" || env.Projection.DataVersion != "archive-"+row.ID || TeamBytesDigest([]byte(env.ProgressJSON)) != env.ProgressSHA256 || TeamBytesDigest([]byte(env.ManifestJSON)) != env.ManifestSHA256 {
		return invalid()
	}
	outer, e := common.Marshal(env.Projection)
	if e != nil || string(outer) != string(env.ManifestJSON) {
		return invalid()
	}
	plan, e := common.Marshal(env.Projection.Parts)
	if e != nil || string(plan) != string(row.PartitionPlanJSON) || len(env.Projection.Parts) == 0 {
		return invalid()
	}
	if row.PartitionReceiptsJSON != "" && common.Unmarshal([]byte(row.PartitionReceiptsJSON), &receipts) != nil {
		return invalid()
	}
	if len(receipts) > len(env.Projection.Parts) {
		return invalid()
	}
	artifacts := map[string]teamProjectObjectArchiveArtifact{}
	for _, a := range env.Projection.Artifacts {
		if a.ID == "" || artifacts[a.ID].ID != "" || a.Bytes < 0 || a.Bytes > teamGitFileLimit || len(a.SHA256) != 64 || !teamBlobValidID(a.ObjectRef) || !validTeamDocumentPath(a.FileName) {
			return invalid()
		}
		artifacts[a.ID] = a
	}
	seen := map[string]bool{}
	for i, part := range env.Projection.Parts {
		if part.ID != fmt.Sprintf("part-%06d", i) || part.Final != (i == len(env.Projection.Parts)-1) || part.Bytes < 0 || part.Bytes > teamProjectArchivePartBytes || len(part.Artifacts) > teamProjectArchivePartFiles {
			return invalid()
		}
		v := env.Projection.DataVersion + "-" + part.ID
		r := path.Join(path.Dir(row.ArchiveRelativePath), v)
		if part.Final {
			v = env.Projection.DataVersion
			r = row.ArchiveRelativePath
		}
		if part.DataVersion != v || part.Root != r {
			return invalid()
		}
		var sum int64
		for _, id := range part.Artifacts {
			a, ok := artifacts[id]
			if !ok || seen[id] || a.Reused != nil || a.PartID != part.ID || a.RelativeGitPath != path.Join(part.Root, "objects", a.ObjectRef, a.FileName) {
				return invalid()
			}
			sum += a.Bytes
			seen[id] = true
			if i < len(receipts) && receipts[i].Receipt.Files[a.RelativeGitPath] != a.SHA256 {
				return invalid()
			}
		}
		if sum != part.Bytes {
			return invalid()
		}
		if i < len(receipts) {
			receipt := receipts[i]
			if receipt.PartID != part.ID || receipt.Receipt.VerifiedAt <= 0 {
				return invalid()
			}
			if part.Final && (receipt.Receipt.Files[path.Join(part.Root, "progress.json")] != env.ProgressSHA256 || receipt.Receipt.Files[path.Join(part.Root, "manifest.json")] != env.ManifestSHA256) {
				return invalid()
			}
		}
	}
	for _, a := range artifacts {
		if !seen[a.ID] && a.Reused == nil {
			return invalid()
		}
	}
	return env, receipts, nil
}

func (s TeamProjectArchiveService) objectArchiveReuseIndex(ctx context.Context, tx *gorm.DB, p model.TeamProject, b model.TeamProjectRepositoryBinding) (map[string]teamProjectArchiveReuse, error) {
	out := map[string]teamProjectArchiveReuse{}
	var rows []model.TeamProjectProgressSnapshot
	if err := tx.WithContext(ctx).Where("owner_key = ? AND project_id = ? AND binding_id = ? AND binding_revision = ? AND archive_version = ?", p.OwnerKey, p.ID, b.ID, b.Revision, 3).Order("created_at DESC,id DESC").Limit(2).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, row := range rows {
		env, rr, err := readTeamProjectObjectArchive(row)
		if err != nil {
			continue
		}
		for _, a := range env.Projection.Artifacts {
			if _, ok := out[a.ID]; ok {
				continue
			}
			ref, e := s.objectArtifactReceipt(ctx, tx, p, b, row, env, rr, a)
			if e != nil {
				continue
			}
			out[a.ID] = teamProjectArchiveReuse{Ref: *ref, SHA256: a.SHA256, Bytes: a.Bytes}
		}
	}
	return out, nil
}

func (s TeamProjectArchiveService) objectArtifactReceipt(ctx context.Context, tx *gorm.DB, p model.TeamProject, b model.TeamProjectRepositoryBinding, row model.TeamProjectProgressSnapshot, env teamProjectObjectArchiveEnvelope, receipts []teamProjectArchivePartReceipt, a teamProjectObjectArchiveArtifact) (*teamProjectArchiveReference, error) {
	if a.Reused != nil {
		ref := a.Reused
		if ref.BindingID != b.ID || ref.BindingRevision != b.Revision || ref.RelativeGitPath != a.RelativeGitPath {
			return nil, errors.New("team_archive_object_reference_scope")
		}
		var origin model.TeamProjectProgressSnapshot
		if err := tx.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ? AND binding_id = ? AND binding_revision = ?", ref.SnapshotID, p.OwnerKey, p.ID, b.ID, b.Revision).First(&origin).Error; err != nil {
			return nil, err
		}
		o, rr, err := readTeamProjectObjectArchive(origin)
		if err != nil {
			return nil, err
		}
		if o.Projection.DataVersion != ref.DataVersion || o.ManifestSHA256 != ref.SourceManifestSHA256 {
			return nil, errors.New("team_archive_object_reference_manifest")
		}
		for _, original := range o.Projection.Artifacts {
			if original.ID == a.ID && original.ObjectRef == a.ObjectRef && original.FileName == a.FileName && original.SHA256 == a.SHA256 && original.Bytes == a.Bytes && original.RelativeGitPath == a.RelativeGitPath && original.Reused == nil && original.PartID == ref.PartID {
				actual, e := s.objectArtifactReceipt(ctx, tx, p, b, origin, o, rr, original)
				if e != nil {
					return nil, e
				}
				if *actual != *ref {
					return nil, errors.New("team_archive_object_reference_receipt")
				}
				copy := *ref
				return &copy, nil
			}
		}
		return nil, errors.New("team_archive_object_reference_original_missing")
	}
	for _, r := range receipts {
		if r.PartID == a.PartID {
			if !validTeamProjectArchiveReceipt(&r.Receipt, b.Branch) || r.Receipt.Files[a.RelativeGitPath] != a.SHA256 {
				return nil, errors.New("team_archive_object_receipt_invalid")
			}
			return &teamProjectArchiveReference{SnapshotID: row.ID, DataVersion: env.Projection.DataVersion, BindingID: b.ID, BindingRevision: b.Revision, PartID: a.PartID, Commit: r.Receipt.Commit, ObjectFormat: r.Receipt.ObjectFormat, RemoteRef: r.Receipt.RemoteRef, RemoteCommit: r.Receipt.RemoteCommit, VerifiedAt: r.Receipt.VerifiedAt, RelativeGitPath: a.RelativeGitPath, VerificationBasis: "previous_remote_original_bytes_receipt", SourceManifestSHA256: env.ManifestSHA256}, nil
		}
	}
	return nil, errors.New("team_archive_object_receipt_missing")
}

func (s TeamProjectArchiveService) ResolveArchivedObject(ctx context.Context, userID int, projectID, snapshotID, objectRef string) (*TeamProjectArchivedObjectLocation, error) {
	var p model.TeamProject
	if s.DB == nil || s.DB.WithContext(ctx).Where("id = ? AND user_id = ?", projectID, userID).First(&p).Error != nil || p.OwnerKey != teamScopeKey(userID, p.AnswerUserID) {
		return nil, model.ErrTeamNotFound
	}
	var row model.TeamProjectProgressSnapshot
	if err := s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ?", snapshotID, p.OwnerKey, p.ID).First(&row).Error; err != nil {
		return nil, model.ErrTeamNotFound
	}
	_, b, err := teamProjectImportBinding(s.DB.WithContext(ctx), userID, p.ID, row.BindingRevision)
	if err != nil {
		return nil, err
	}
	if b.ID != row.BindingID {
		return nil, errors.New("team_archive_authorization_changed")
	}
	entry, ok := s.Registry.ForUser(userID, b.RepositoryID)
	if !ok || entry.Remote != b.NormalizedRemote || entry.Branch != b.Branch || entry.EvidencePrefix != b.EvidencePrefix {
		return nil, errors.New("team_archive_repository_unavailable")
	}
	env, rr, err := readTeamProjectObjectArchive(row)
	if err != nil {
		return nil, err
	}
	result := &TeamProjectArchivedObjectLocation{BindingID: b.ID, BindingRevision: b.Revision, RepositoryID: b.RepositoryID, Files: []TeamProjectArchivedObjectFileLocation{}}
	for _, a := range env.Projection.Artifacts {
		if a.ObjectRef != objectRef {
			continue
		}
		ref, e := s.objectArtifactReceipt(ctx, s.DB, p, b, row, env, rr, a)
		if e != nil {
			return nil, e
		}
		if !strings.HasPrefix(ref.RelativeGitPath, path.Join(b.EvidencePrefix, teamScopeKey("project-archive", p.OwnerKey, p.ID))+"/") {
			return nil, errors.New("team_archive_object_reference_path")
		}
		result.Files = append(result.Files, TeamProjectArchivedObjectFileLocation{FileName: a.FileName, RelativePath: ref.RelativeGitPath, SHA256: a.SHA256, Bytes: a.Bytes, Commit: ref.Commit, ObjectFormat: ref.ObjectFormat, RemoteRef: ref.RemoteRef, RemoteCommit: ref.RemoteCommit})
	}
	if len(result.Files) == 0 {
		return nil, model.ErrTeamNotFound
	}
	sort.Slice(result.Files, func(i, j int) bool { return result.Files[i].FileName < result.Files[j].FileName })
	return result, nil
}
