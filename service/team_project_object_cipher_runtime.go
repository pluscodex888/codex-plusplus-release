package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Maintenance-only service. Public inputs choose existing project/snapshot/
// object IDs; they cannot provide a path, reader, repository or "verified" flag.
// Production reads always use the server registry and durable archive receipts.
type TeamProjectObjectRecoveryService struct {
	Store       *TeamProjectBlobStore
	Archive     TeamProjectArchiveService
	readGitFile func(context.Context, TeamProjectGitRepository, string, string, string, int64) ([]byte, error)
}

type TeamProjectObjectRewrapResult struct {
	ObjectRef               string `json:"object_ref"`
	Changed                 bool   `json:"changed"`
	PreviousEnvelopeSHA256  string `json:"previous_envelope_sha256"`
	EnvelopeSHA256          string `json:"envelope_sha256"`
	WrappingVersions        int    `json:"wrapping_versions"`
	ManifestOpened          bool   `json:"manifest_opened"`
	WholeObjectRevalidated  bool   `json:"whole_object_revalidated"`
	ArchiveEnvelopeVerified bool   `json:"archive_envelope_verified"`
}

type teamObjectRestoreProof struct {
	Schema     string                            `json:"schema"`
	SnapshotID string                            `json:"snapshot_id"`
	Location   TeamProjectArchivedObjectLocation `json:"location"`
}

func ConfiguredTeamProjectObjectRecoveryService(db *gorm.DB) (*TeamProjectObjectRecoveryService, error) {
	store, err := ConfiguredTeamProjectBlobStore(db)
	if err != nil {
		return nil, err
	}
	registry, err := LoadTeamProjectRepositoryRegistry()
	if err != nil {
		return nil, err
	}
	return &TeamProjectObjectRecoveryService{Store: store, Archive: TeamProjectArchiveService{DB: db, Registry: registry}}, nil
}

func (s TeamProjectObjectRecoveryService) project(ctx context.Context, userID int, projectID string) (model.TeamProject, error) {
	var p model.TeamProject
	if s.Store == nil || s.Store.db == nil || userID <= 0 || !validTeamIdentifier(projectID) {
		return p, model.ErrTeamNotFound
	}
	if err := s.Store.db.WithContext(ctx).Where("id = ? AND user_id = ?", projectID, userID).First(&p).Error; err != nil {
		return p, model.ErrTeamNotFound
	}
	if p.OwnerKey != teamScopeKey(userID, p.AnswerUserID) {
		return p, model.ErrTeamNotFound
	}
	return p, nil
}

func (s TeamProjectObjectRecoveryService) RewrapObject(ctx context.Context, userID int, projectID, objectRef string) (*TeamProjectObjectRewrapResult, error) {
	p, err := s.project(ctx, userID, projectID)
	if err != nil {
		return nil, err
	}
	unlock, err := s.Store.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()
	row, id, err := s.Store.lookup(ctx, p.OwnerKey, p.ID, objectRef)
	if err != nil {
		return nil, err
	}
	if row.Encoding != "encrypted-chunks-v1" || s.Store.codec == nil {
		return nil, errors.New("team_blob_rotation_requires_encrypted_object")
	}
	if _, err = s.Store.manifest(ctx, row, id); err != nil {
		return nil, err
	}
	if len(row.EnvelopeVersionsJSON) > 8<<20 {
		return nil, errors.New("team_blob_wrapping_history_capacity")
	}
	versions := []string{}
	if row.EnvelopeVersionsJSON != "" && common.DecodeJsonStrict([]byte(row.EnvelopeVersionsJSON), &versions) != nil {
		return nil, errors.New("team_blob_wrapping_history_invalid")
	}
	if len(versions) > 128 {
		return nil, errors.New("team_blob_wrapping_history_capacity")
	}
	newEnvelope, err := s.Store.codec.RewrapEnvelope(ctx, id, row.Envelope)
	if err != nil {
		return nil, err
	}
	result := &TeamProjectObjectRewrapResult{ObjectRef: row.ID, Changed: newEnvelope != row.Envelope, PreviousEnvelopeSHA256: TeamBytesDigest([]byte(row.Envelope)), EnvelopeSHA256: TeamBytesDigest([]byte(newEnvelope)), WrappingVersions: len(versions), ManifestOpened: true}
	if !result.Changed {
		return result, nil
	}
	dir, err := s.Store.objectDir(row.ID, false)
	if err != nil {
		return nil, err
	}
	sealed, err := teamBlobReadFile(dir, "manifest.bin", teamObjectManifestLimit+16)
	if err != nil {
		return nil, err
	}
	oldPlain, err := s.Store.codec.OpenManifest(ctx, id, row.Envelope, sealed)
	if err != nil {
		return nil, err
	}
	newPlain, err := s.Store.codec.OpenManifest(ctx, id, newEnvelope, sealed)
	if err != nil || !bytes.Equal(oldPlain, newPlain) {
		return nil, errors.New("team_blob_rotated_envelope_recovery_failed")
	}
	for _, candidate := range []string{row.Envelope, newEnvelope} {
		found := false
		for _, old := range versions {
			found = found || old == candidate
		}
		if !found {
			versions = append(versions, candidate)
		}
	}
	history, err := common.Marshal(versions)
	if err != nil || len(history) > 8<<20 || len(versions) > 128 {
		return nil, errors.New("team_blob_wrapping_history_capacity")
	}
	u := s.Store.db.WithContext(ctx).Model(&model.TeamProjectBlobObject{}).Where("id = ? AND owner_key = ? AND project_id = ? AND state = ? AND revision = ? AND envelope = ?", row.ID, p.OwnerKey, p.ID, "sealed", row.Revision, row.Envelope).Updates(map[string]any{"envelope": newEnvelope, "envelope_versions_json": model.TeamDocument(history), "revision": row.Revision + 1, "updated_at": time.Now().Unix()})
	if u.Error != nil {
		return nil, u.Error
	}
	if u.RowsAffected != 1 {
		return nil, errors.New("team_blob_rotation_cas_conflict")
	}
	result.WrappingVersions = len(versions)
	return result, nil
}

type teamObjectManifestRecoverer interface {
	RecoverManifest(context.Context, string, string, string, string, []byte) (TeamProjectBlobIdentity, []byte, error)
}

// RestoreArchive is a bounded maintenance step. Resolution happens against the
// server's stored, verified snapshot/part receipts even when ALL object index
// rows are gone. ReadGitFile is unexported and injectable only by trusted Go
// tests; production uses the exact registry/commit/blob reader.
func (s TeamProjectObjectRecoveryService) RestoreArchive(ctx context.Context, userID int, projectID, snapshotID, objectRef string, maxChunks int) (receipt *TeamProjectBlobReceipt, retErr error) {
	return s.restoreArchiveSource(ctx, userID, projectID, snapshotID, snapshotID, objectRef, maxChunks, s.Archive.ResolveArchivedObject)
}

// RestoreExecutionArchive consumes only a server-verified execution root.
// Its proof is namespaced separately from the older snapshot protocol.
func (s TeamProjectObjectRecoveryService) RestoreExecutionArchive(ctx context.Context, userID int, projectID, publicationID, objectRef string, maxChunks int) (*TeamProjectBlobReceipt, error) {
	return s.restoreArchiveSource(ctx, userID, projectID, publicationID, "execution-git:"+publicationID, objectRef, maxChunks, s.Archive.ResolveExecutionGitObject)
}

func (s TeamProjectObjectRecoveryService) restoreArchiveSource(ctx context.Context, userID int, projectID, sourceID, snapshotID, objectRef string, maxChunks int, resolve func(context.Context, int, string, string, string) (*TeamProjectArchivedObjectLocation, error)) (receipt *TeamProjectBlobReceipt, retErr error) {
	p, err := s.project(ctx, userID, projectID)
	if err != nil {
		return nil, err
	}
	if maxChunks < 1 || maxChunks > 32 || !teamBlobValidID(objectRef) {
		return nil, errors.New("team_blob_restore_request_invalid")
	}
	if s.Archive.DB == nil {
		return nil, errors.New("team_blob_restore_archive_unavailable")
	}
	location, err := resolve(ctx, userID, projectID, sourceID, objectRef)
	if err != nil {
		return nil, err
	}
	if location == nil {
		return nil, errors.New("team_blob_restore_archive_unavailable")
	}
	entry, allowed := s.Archive.Registry.ForUser(userID, location.RepositoryID)
	if !allowed {
		return nil, errors.New("team_blob_restore_repository_unavailable")
	}
	repo := TeamProjectGitRepository{RepositoryID: entry.ID, Remote: entry.Remote, Branch: entry.Branch, CacheRoot: entry.CacheRoot, GitExecutable: entry.GitExecutable, CredentialHelper: entry.CredentialHelper, ExcludePrefix: entry.EvidencePrefix}
	files := map[string]TeamProjectArchivedObjectFileLocation{}
	for _, f := range location.Files {
		if f.Bytes < 0 || f.Bytes > 8<<20 || !teamObjectSHA(f.SHA256) || files[f.FileName].FileName != "" {
			return nil, errors.New("team_blob_restore_file_receipt_invalid")
		}
		files[f.FileName] = f
	}
	readFile := s.readGitFile
	if readFile == nil {
		readFile = ReadTeamProjectGitArchiveFile
	}
	read := func(name string) ([]byte, error) {
		f, ok := files[name]
		if !ok {
			return nil, errors.New("team_blob_restore_file_not_archived")
		}
		b, e := readFile(ctx, repo, f.Commit, f.RelativePath, f.SHA256, f.Bytes)
		if e != nil {
			return nil, e
		}
		if int64(len(b)) != f.Bytes || TeamBytesDigest(b) != f.SHA256 {
			return nil, errors.New("team_blob_restore_git_readback_mismatch")
		}
		return b, nil
	}
	recoveryRaw, err := read("recovery.json")
	if err != nil {
		return nil, err
	}
	var recovery teamBlobRecovery
	if common.DecodeJsonStrict(recoveryRaw, &recovery) != nil || recovery.Schema != "team-project-object-recovery/v1" || recovery.ObjectID != objectRef || recovery.ManifestBytes <= 0 || recovery.ManifestBytes > teamObjectManifestLimit+16 || !teamObjectSHA(recovery.ManifestSHA256) {
		return nil, errors.New("team_blob_restore_recovery_invalid")
	}
	manifestStored, err := read("manifest.bin")
	if err != nil {
		return nil, err
	}
	if int64(len(manifestStored)) != recovery.ManifestBytes || TeamBytesDigest(manifestStored) != recovery.ManifestSHA256 {
		return nil, errors.New("team_blob_restore_manifest_mismatch")
	}
	manifestPlain := manifestStored
	var identity TeamProjectBlobIdentity
	switch recovery.Encoding {
	case "encrypted-chunks-v1":
		codec, ok := s.Store.codec.(teamObjectManifestRecoverer)
		if !ok {
			return nil, errors.New("team_blob_keyring_unconfigured")
		}
		identity, manifestPlain, err = codec.RecoverManifest(ctx, p.OwnerKey, p.ID, objectRef, recovery.Envelope, manifestStored)
		if err != nil {
			return nil, err
		}
	case "raw-chunks-v1":
		if recovery.Envelope != "" {
			return nil, errors.New("team_blob_restore_encoding_invalid")
		}
	default:
		return nil, errors.New("team_blob_restore_encoding_invalid")
	}
	var manifest TeamProjectBlobManifest
	if common.DecodeJsonStrict(manifestPlain, &manifest) != nil || manifest.Schema != "team-project-object/v1" {
		return nil, errors.New("team_blob_restore_manifest_invalid")
	}
	if recovery.Encoding == "raw-chunks-v1" {
		identity = manifest.Identity
	}
	if identity != manifest.Identity || identity.ObjectID != objectRef || identity.Source.OwnerKey != p.OwnerKey || identity.Source.ProjectID != p.ID || !teamBlobSourceValid(identity.Source) || identity.Source.Protected != (recovery.Encoding == "encrypted-chunks-v1") || manifest.Bytes != identity.Source.Bytes || manifest.Bytes > s.Store.config.MaxObjectBytes || !teamObjectSHA(manifest.PlainSHA256) {
		return nil, errors.New("team_blob_restore_scope_or_source_invalid")
	}
	if identity.Source.ExpectedSHA256 != "" && identity.Source.ExpectedSHA256 != manifest.PlainSHA256 {
		return nil, errors.New("team_blob_restore_source_sha_mismatch")
	}
	a, _ := common.Marshal(manifest.Chunks)
	b, _ := common.Marshal(recovery.Chunks)
	expected := int64(0)
	if manifest.Bytes > 0 {
		expected = (manifest.Bytes-1)/TeamProjectBlobChunkBytes + 1
	}
	if !bytes.Equal(a, b) || int64(len(manifest.Chunks)) != expected || len(files) != len(manifest.Chunks)+2 {
		return nil, errors.New("team_blob_restore_chunk_manifest_invalid")
	}
	for i, c := range manifest.Chunks {
		size := int64(TeamProjectBlobChunkBytes)
		if left := manifest.Bytes - int64(i)*TeamProjectBlobChunkBytes; left < size {
			size = left
		}
		stored := size
		if identity.Source.Protected {
			stored += 16
		}
		f, ok := files[teamBlobChunkName(int64(i))]
		if c.Index != int64(i) || c.PlainBytes != size || c.StoredBytes != stored || !teamObjectSHA(c.StoredSHA256) || !ok || f.SHA256 != c.StoredSHA256 || f.Bytes != c.StoredBytes {
			return nil, errors.New("team_blob_restore_chunk_receipt_invalid")
		}
	}
	proofFiles := append([]TeamProjectArchivedObjectFileLocation(nil), location.Files...)
	sort.Slice(proofFiles, func(i, j int) bool { return proofFiles[i].FileName < proofFiles[j].FileName })
	proofLocation := *location
	proofLocation.Files = proofFiles
	proof, err := common.Marshal(teamObjectRestoreProof{Schema: "team.project.object.restore-source.v1", SnapshotID: snapshotID, Location: proofLocation})
	if err != nil {
		return nil, err
	}
	row, lease, err := s.claimRestore(ctx, identity, recovery, manifestPlain, proof)
	if err != nil {
		return nil, err
	}
	if row.State == "sealed" {
		if err = s.Store.VerifyArchive(ctx, p.OwnerKey, p.ID, objectRef); err != nil {
			return nil, err
		}
		return teamBlobReceipt(row), nil
	}
	stage := "chunk_fetch"
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		updates := map[string]any{"lease_owner": "", "lease_until": 0, "updated_at": time.Now().Unix()}
		if retErr != nil {
			updates["failure_code"] = "team_blob_restore_" + stage + "_failed"
			updates["next_retry_at"] = time.Now().Unix() + 60
		}
		_ = s.Store.db.WithContext(cleanup).Model(&model.TeamProjectBlobObject{}).Where("id = ? AND lease_owner = ?", row.ID, lease).Updates(updates).Error
	}()
	for n := 0; n < maxChunks && row.NextChunk < int64(len(manifest.Chunks)); n++ {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		c := manifest.Chunks[row.NextChunk]
		stage = "chunk_fetch"
		stored, e := read(teamBlobChunkName(c.Index))
		if e != nil {
			return nil, e
		}
		stage = "chunk_verify"
		plain := stored
		if identity.Source.Protected {
			plain, e = s.Store.codec.DecodeChunk(ctx, identity, row.Envelope, c.Index, stored)
			if e != nil {
				return nil, e
			}
		}
		if int64(len(plain)) != c.PlainBytes {
			return nil, errors.New("team_blob_restore_plain_length_mismatch")
		}
		plainSHA := TeamBytesDigest(plain)
		stage = "chunk_persist"
		if err = s.persistRestoredChunk(ctx, row, lease, c, plainSHA, stored); err != nil {
			return nil, err
		}
		row.NextChunk++
		row.ReceivedBytes += c.PlainBytes
		row.Revision++
	}
	if row.ReceivedBytes == row.ExpectedBytes {
		stage = "whole_verify"
		calculated, e := s.Store.calculate(ctx, row, identity)
		if e != nil {
			return nil, e
		}
		actual, _ := common.Marshal(calculated)
		wanted, _ := common.Marshal(manifest)
		if !bytes.Equal(actual, wanted) {
			return nil, errors.New("team_blob_restore_whole_original_mismatch")
		}
		stage = "seal"
		unlock, e := s.Store.lock(ctx)
		if e != nil {
			return nil, e
		}
		defer unlock()
		dir, e := s.Store.objectDir(row.ID, false)
		if e != nil {
			return nil, e
		}
		if e = teamBlobWriteImmutable(dir, "manifest.bin", manifestStored); e != nil {
			return nil, e
		}
		now := time.Now().Unix()
		u := s.Store.db.WithContext(ctx).Model(&model.TeamProjectBlobObject{}).Where("id = ? AND revision = ? AND lease_owner = ?", row.ID, row.Revision, lease).Updates(map[string]any{"state": "sealed", "plain_sha256": manifest.PlainSHA256, "manifest_sha256": recovery.ManifestSHA256, "manifest_bytes": recovery.ManifestBytes, "sealed_at": now, "revision": row.Revision + 1, "failure_code": "", "next_retry_at": 0})
		if u.Error != nil {
			return nil, u.Error
		}
		if u.RowsAffected != 1 {
			return nil, errors.New("team_blob_restore_seal_cas_conflict")
		}
		row.State = "sealed"
		row.PlainSHA256 = manifest.PlainSHA256
		row.SealedAt = now
		row.Revision++
	}
	return teamBlobReceipt(row), nil
}

func (s TeamProjectObjectRecoveryService) claimRestore(ctx context.Context, id TeamProjectBlobIdentity, recovery teamBlobRecovery, manifestPlain, proof []byte) (*model.TeamProjectBlobObject, string, error) {
	unlock, err := s.Store.lock(ctx)
	if err != nil {
		return nil, "", err
	}
	defer unlock()
	source, err := common.Marshal(id.Source)
	if err != nil {
		return nil, "", err
	}
	sourceKey := TeamBytesDigest(source)
	var row model.TeamProjectBlobObject
	err = s.Store.db.WithContext(ctx).Where("id = ?", id.ObjectID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		reserve := id.Source.Bytes + int64(len(recovery.Chunks))*4096 + 1<<20
		var total, project int64
		if e := s.Store.db.WithContext(ctx).Model(&model.TeamProjectBlobObject{}).Select("COALESCE(SUM(reserved_bytes),0)").Scan(&total).Error; e != nil {
			return nil, "", e
		}
		if e := s.Store.db.WithContext(ctx).Model(&model.TeamProjectBlobObject{}).Where("owner_key = ? AND project_id = ?", id.Source.OwnerKey, id.Source.ProjectID).Select("COALESCE(SUM(reserved_bytes),0)").Scan(&project).Error; e != nil {
			return nil, "", e
		}
		if reserve > s.Store.config.TotalQuotaBytes-total || reserve > s.Store.config.ProjectQuotaBytes-project {
			return nil, "", errors.New("team_blob_quota_exceeded")
		}
		if e := s.Store.space(ctx, 1<<20); e != nil {
			return nil, "", e
		}
		history, _ := common.Marshal([]string{recovery.Envelope})
		if recovery.Envelope == "" {
			history = []byte("[]")
		}
		now := time.Now().Unix()
		row = model.TeamProjectBlobObject{ID: id.ObjectID, SourceKey: sourceKey, OwnerKey: id.Source.OwnerKey, ProjectID: id.Source.ProjectID, BindingID: id.Source.BindingID, BindingRevision: id.Source.BindingRevision, SourceJSON: model.TeamDocument(source), Encoding: recovery.Encoding, Envelope: recovery.Envelope, EnvelopeVersionsJSON: model.TeamDocument(history), RestoreSourceJSON: model.TeamDocument(proof), ExpectedBytes: id.Source.Bytes, ReservedBytes: reserve, State: "receiving", ManifestPlainSHA256: TeamBytesDigest(manifestPlain), ManifestSHA256: recovery.ManifestSHA256, ManifestBytes: recovery.ManifestBytes, Revision: 1, CreatedAt: now, UpdatedAt: now}
		if e := s.Store.db.WithContext(ctx).Create(&row).Error; e != nil {
			return nil, "", e
		}
		if _, e := s.Store.objectDir(row.ID, true); e != nil {
			return nil, "", e
		}
	} else if err != nil {
		return nil, "", err
	}
	if row.OwnerKey != id.Source.OwnerKey || row.ProjectID != id.Source.ProjectID || row.SourceKey != sourceKey || string(row.SourceJSON) != string(source) || row.Encoding != recovery.Encoding || row.ExpectedBytes != id.Source.Bytes {
		return nil, "", errors.New("team_blob_restore_existing_identity_conflict")
	}
	expectedReceived := row.NextChunk * TeamProjectBlobChunkBytes
	if expectedReceived > row.ExpectedBytes {
		expectedReceived = row.ExpectedBytes
	}
	if row.NextChunk < 0 || row.NextChunk > int64(len(recovery.Chunks)) || row.ReceivedBytes != expectedReceived {
		return nil, "", errors.New("team_blob_restore_checkpoint_invalid")
	}
	if row.State == "sealed" {
		if row.ManifestSHA256 != recovery.ManifestSHA256 {
			return nil, "", errors.New("team_blob_restore_existing_manifest_conflict")
		}
		return &row, "", nil
	}
	if row.State != "receiving" {
		return nil, "", errors.New("team_blob_restore_existing_state_invalid")
	}
	if row.Envelope != recovery.Envelope || row.ManifestPlainSHA256 != TeamBytesDigest(manifestPlain) || row.ManifestSHA256 != recovery.ManifestSHA256 || row.ManifestBytes != recovery.ManifestBytes {
		return nil, "", errors.New("team_blob_restore_checkpoint_conflict")
	}
	if row.NextRetryAt > time.Now().Unix() {
		return nil, "", errors.New("team_blob_restore_backoff")
	}
	lease, err := teamBlobID()
	if err != nil {
		return nil, "", err
	}
	now := time.Now().Unix()
	u := s.Store.db.WithContext(ctx).Model(&model.TeamProjectBlobObject{}).Where("id = ? AND revision = ? AND (lease_until <= ? OR lease_owner = '')", row.ID, row.Revision, now).Updates(map[string]any{"lease_owner": lease, "lease_until": now + int64(s.Store.config.LeaseDuration/time.Second), "revision": row.Revision + 1})
	if u.Error != nil {
		return nil, "", u.Error
	}
	if u.RowsAffected != 1 {
		return nil, "", errors.New("team_blob_restore_busy")
	}
	row.Revision++
	row.LeaseOwner = lease
	return &row, lease, nil
}

func (s TeamProjectObjectRecoveryService) persistRestoredChunk(ctx context.Context, row *model.TeamProjectBlobObject, lease string, c TeamProjectBlobChunkManifest, plainSHA string, stored []byte) error {
	unlock, err := s.Store.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	var current model.TeamProjectBlobObject
	if err = s.Store.db.WithContext(ctx).Where("id = ? AND revision = ? AND lease_owner = ?", row.ID, row.Revision, lease).First(&current).Error; err != nil {
		return errors.New("team_blob_restore_lease_changed")
	}
	chunk := model.TeamProjectBlobChunk{}
	err = s.Store.db.WithContext(ctx).Where("object_id = ? AND chunk_index = ?", row.ID, c.Index).First(&chunk).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		chunk = model.TeamProjectBlobChunk{ID: fmt.Sprintf("%s-%08d", row.ID, c.Index), ObjectID: row.ID, ChunkIndex: c.Index, PlainBytes: c.PlainBytes, PlainSHA256: plainSHA, State: "reserved", CreatedAt: time.Now().Unix()}
		if err = s.Store.db.WithContext(ctx).Create(&chunk).Error; err != nil {
			return err
		}
	} else if err != nil {
		return err
	} else if chunk.State != "reserved" || chunk.PlainBytes != c.PlainBytes || chunk.PlainSHA256 != plainSHA {
		return errors.New("team_blob_restore_chunk_reservation_conflict")
	}
	dir, err := s.Store.objectDir(row.ID, true)
	if err != nil {
		return err
	}
	if old, checkErr := teamBlobReadFile(dir, teamBlobChunkName(c.Index), c.StoredBytes); checkErr == nil {
		if !bytes.Equal(old, stored) {
			return errors.New("team_blob_restore_existing_cipher_conflict")
		}
	} else if !os.IsNotExist(checkErr) {
		return checkErr
	} else if err = s.Store.space(ctx, c.StoredBytes+65536); err != nil {
		return err
	}
	if err = teamBlobWriteImmutable(dir, teamBlobChunkName(c.Index), stored); err != nil {
		return err
	}
	return s.Store.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		written := tx.Model(&model.TeamProjectBlobChunk{}).Where("id = ? AND state = ? AND plain_sha256 = ?", chunk.ID, "reserved", plainSHA).Updates(map[string]any{"state": "received", "stored_sha256": c.StoredSHA256, "stored_bytes": c.StoredBytes})
		if written.Error != nil {
			return written.Error
		}
		if written.RowsAffected != 1 {
			return errors.New("team_blob_restore_chunk_cas_conflict")
		}
		u := tx.Model(&model.TeamProjectBlobObject{}).Where("id = ? AND revision = ? AND lease_owner = ?", row.ID, row.Revision, lease).Updates(map[string]any{"next_chunk": row.NextChunk + 1, "received_bytes": row.ReceivedBytes + c.PlainBytes, "revision": row.Revision + 1, "lease_until": time.Now().Unix() + int64(s.Store.config.LeaseDuration/time.Second), "failure_code": "", "next_retry_at": 0})
		if u.Error != nil {
			return u.Error
		}
		if u.RowsAffected != 1 {
			return errors.New("team_blob_restore_checkpoint_cas_conflict")
		}
		return nil
	})
}
