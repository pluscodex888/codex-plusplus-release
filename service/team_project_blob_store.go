package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shirou/gopsutil/disk"
	"gorm.io/gorm"
)

func NewTeamProjectBlobStore(db *gorm.DB, c TeamProjectBlobConfig, codec TeamProjectBlobCodec) (*TeamProjectBlobStore, error) {
	if db == nil || c.Root == "" || filepath.Dir(filepath.Clean(c.Root)) == filepath.Clean(c.Root) || c.MaxObjectBytes <= 0 || c.MaxObjectBytes > 4<<30 || c.ProjectQuotaBytes < c.MaxObjectBytes || c.TotalQuotaBytes < c.ProjectQuotaBytes || c.ReserveBytes <= 0 {
		return nil, errors.New("team_blob_configuration_invalid")
	}
	if c.LeaseDuration == 0 {
		c.LeaseDuration = time.Minute
	}
	if c.LeaseDuration < time.Second || c.LeaseDuration > 10*time.Minute {
		return nil, errors.New("team_blob_lease_configuration_invalid")
	}
	if err := teamGitDirectory(c.Root, true); err != nil {
		return nil, err
	}
	return &TeamProjectBlobStore{db: db, config: c, codec: codec}, nil
}

// WithDB preserves the trusted configuration while joining the caller's
// existing transaction. It does not commit, reopen, or escape that transaction.
func (s *TeamProjectBlobStore) WithDB(db *gorm.DB) *TeamProjectBlobStore {
	if db == nil {
		return nil
	}
	return &TeamProjectBlobStore{db: db, config: s.config, codec: s.codec, writeScope: s.writeScope}
}
func teamBlobID() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
func teamBlobValidID(id string) bool {
	b, e := hex.DecodeString(id)
	return e == nil && len(b) == 24 && id == strings.ToLower(id)
}
func teamBlobSourceValid(s TeamProjectBlobSource) bool {
	if s.OwnerKey == "" || len(s.OwnerKey) > 64 || s.ProjectID == "" || len(s.ProjectID) > 64 || s.BindingID == "" || len(s.BindingID) > 64 || s.BindingRevision < 1 || s.Kind == "" || s.ID == "" || s.Version == "" || s.Bytes < 0 {
		return false
	}
	if len(s.Kind) > 128 || len(s.ID) > 2048 || len(s.Version) > 2048 || len(s.Path) > 1024 {
		return false
	}
	if s.ExpectedSHA256 != "" && (len(s.ExpectedSHA256) != 64 || !teamGitOID(s.ExpectedSHA256)) {
		return false
	}
	if s.BlobOID != "" && (!teamGitOID(s.BlobOID) || !teamGitOID(s.Commit) || !teamGitPath(s.Path) || (s.ObjectFormat != "sha1" && s.ObjectFormat != "sha256")) {
		return false
	}
	return true
}
func (s *TeamProjectBlobStore) lock(ctx context.Context) (func(), error) {
	if s.writeScope != nil {
		return s.writeScope.enter(ctx, s.config.Root)
	}
	if err := teamGitDirectory(s.config.Root, false); err != nil {
		return nil, err
	}
	r, err := os.OpenRoot(s.config.Root)
	if err != nil {
		return nil, err
	}
	if info, checkErr := r.Lstat(".store.lock"); checkErr == nil && (!info.Mode().IsRegular() || teamGitReparse(info)) {
		r.Close()
		return nil, errors.New("team_blob_lock_unsafe")
	} else if checkErr != nil && !os.IsNotExist(checkErr) {
		r.Close()
		return nil, checkErr
	}
	f, err := r.OpenFile(".store.lock", os.O_CREATE|os.O_RDWR, 0600)
	r.Close()
	if err != nil {
		return nil, err
	}
	unlock, err := teamGitLock(ctx, f)
	if err != nil {
		f.Close()
		return nil, err
	}
	return func() { _ = unlock(); _ = f.Close() }, nil
}
func (s *TeamProjectBlobStore) space(ctx context.Context, reserve int64) error {
	u, err := disk.UsageWithContext(ctx, s.config.Root)
	if err != nil {
		return errors.New("team_blob_disk_space_unavailable")
	}
	if reserve < 0 || u.Free < uint64(s.config.ReserveBytes) || uint64(reserve) > u.Free-uint64(s.config.ReserveBytes) {
		return errors.New("team_blob_disk_reserve")
	}
	return nil
}

// The root OS lock serializes quota reservations across service processes.
// Both objects and exact-tree spools are charged to the authenticated project.
func (s *TeamProjectBlobStore) quota(ctx context.Context, owner, project string, additional int64) error {
	var objects, trees, projectObjects, projectTrees int64
	db := s.db.WithContext(ctx)
	if e := db.Model(&model.TeamProjectBlobObject{}).Select("COALESCE(SUM(reserved_bytes),0)").Scan(&objects).Error; e != nil {
		return e
	}
	if e := db.Model(&model.TeamProjectGitTreeSpool{}).Select("COALESCE(SUM(bytes),0)").Scan(&trees).Error; e != nil {
		return e
	}
	if e := db.Model(&model.TeamProjectBlobObject{}).Where("owner_key = ? AND project_id = ?", owner, project).Select("COALESCE(SUM(reserved_bytes),0)").Scan(&projectObjects).Error; e != nil {
		return e
	}
	ids := db.Model(&model.TeamProjectGitInventory{}).Select("id").Where("owner_key = ? AND project_id = ?", owner, project)
	if e := db.Model(&model.TeamProjectGitTreeSpool{}).Where("inventory_id IN (?)", ids).Select("COALESCE(SUM(bytes),0)").Scan(&projectTrees).Error; e != nil {
		return e
	}
	if additional < 0 || objects < 0 || trees < 0 || projectObjects < 0 || projectTrees < 0 || additional > s.config.TotalQuotaBytes-objects-trees || additional > s.config.ProjectQuotaBytes-projectObjects-projectTrees {
		return errors.New("team_blob_quota_exceeded")
	}
	return nil
}
func (s *TeamProjectBlobStore) objectDir(id string, create bool) (string, error) {
	if !teamBlobValidID(id) {
		return "", errors.New("team_blob_reference_invalid")
	}
	p := filepath.Join(s.config.Root, "objects", id)
	if err := teamGitDirectory(p, create); err != nil {
		return "", err
	}
	return p, nil
}
func (s *TeamProjectBlobStore) lookup(ctx context.Context, owner, project, ref string) (*model.TeamProjectBlobObject, TeamProjectBlobIdentity, error) {
	var row model.TeamProjectBlobObject
	if !teamBlobValidID(ref) {
		return nil, TeamProjectBlobIdentity{}, errors.New("team_blob_reference_invalid")
	}
	if err := s.db.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ?", ref, owner, project).First(&row).Error; err != nil {
		return nil, TeamProjectBlobIdentity{}, err
	}
	var src TeamProjectBlobSource
	if teamGitSHA([]byte(row.SourceJSON)) != row.SourceKey || common.Unmarshal([]byte(row.SourceJSON), &src) != nil || src.OwnerKey != owner || src.ProjectID != project || src.Bytes != row.ExpectedBytes || src.BindingID != row.BindingID || src.BindingRevision != row.BindingRevision {
		return nil, TeamProjectBlobIdentity{}, errors.New("team_blob_source_identity_invalid")
	}
	return &row, TeamProjectBlobIdentity{ObjectID: row.ID, Source: src}, nil
}
func teamBlobReceipt(row *model.TeamProjectBlobObject) *TeamProjectBlobReceipt {
	return &TeamProjectBlobReceipt{ObjectRef: row.ID, State: row.State, Encoding: row.Encoding, PlainSHA256: row.PlainSHA256, Bytes: row.ExpectedBytes, ReceivedBytes: row.ReceivedBytes, NextChunk: row.NextChunk, Revision: row.Revision, SealedAt: row.SealedAt}
}
func (s *TeamProjectBlobStore) Status(ctx context.Context, owner, project, ref string) (*TeamProjectBlobReceipt, error) {
	r, _, e := s.lookup(ctx, owner, project, ref)
	if e != nil {
		return nil, e
	}
	return teamBlobReceipt(r), nil
}
func (s *TeamProjectBlobStore) begin(ctx context.Context, src TeamProjectBlobSource) (*model.TeamProjectBlobObject, TeamProjectBlobIdentity, error) {
	if !teamBlobSourceValid(src) || src.Bytes > s.config.MaxObjectBytes {
		return nil, TeamProjectBlobIdentity{}, errors.New("team_blob_source_or_capacity_invalid")
	}
	if src.Protected && s.codec == nil {
		return nil, TeamProjectBlobIdentity{}, errors.New("team_blob_keyring_unconfigured")
	}
	b, _ := common.Marshal(src)
	key := teamGitSHA(b)
	var row model.TeamProjectBlobObject
	err := s.db.WithContext(ctx).Where("source_key = ?", key).First(&row).Error
	if err == nil {
		if string(row.SourceJSON) != string(b) {
			return nil, TeamProjectBlobIdentity{}, errors.New("team_blob_source_conflict")
		}
		return &row, TeamProjectBlobIdentity{ObjectID: row.ID, Source: src}, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, TeamProjectBlobIdentity{}, err
	}
	chunks := (src.Bytes + TeamProjectBlobChunkBytes - 1) / TeamProjectBlobChunkBytes
	// Reserve real bounded per-chunk metadata/tag overhead, not one artificial
	// MiB per tiny document (which would starve large document inventories).
	reserve := src.Bytes + chunks*512 + int64(len(b)) + (8 << 10)
	if e := s.quota(ctx, src.OwnerKey, src.ProjectID, reserve); e != nil {
		return nil, TeamProjectBlobIdentity{}, e
	}
	if e := s.space(ctx, reserve); e != nil {
		return nil, TeamProjectBlobIdentity{}, e
	}
	id, e := teamBlobID()
	if e != nil {
		return nil, TeamProjectBlobIdentity{}, e
	}
	identity := TeamProjectBlobIdentity{ObjectID: id, Source: src}
	encoding := "raw-chunks-v1"
	envelope := ""
	if src.Protected {
		encoding = "encrypted-chunks-v1"
		envelope, e = s.codec.CreateEnvelope(ctx, identity)
		if e != nil {
			return nil, identity, e
		}
	}
	now := time.Now().Unix()
	row = model.TeamProjectBlobObject{ID: id, SourceKey: key, OwnerKey: src.OwnerKey, ProjectID: src.ProjectID, BindingID: src.BindingID, BindingRevision: src.BindingRevision, SourceJSON: model.TeamDocument(b), Encoding: encoding, Envelope: envelope, ExpectedBytes: src.Bytes, ReservedBytes: reserve, State: "receiving", Revision: 1, CreatedAt: now, UpdatedAt: now}
	if e = s.db.WithContext(ctx).Create(&row).Error; e != nil {
		return nil, identity, e
	}
	if _, e = s.objectDir(id, true); e != nil {
		return nil, identity, e
	}
	return &row, identity, nil
}
func teamBlobChunkName(index int64) string { return fmt.Sprintf("chunk-%08d.bin", index) }
func teamBlobReadFile(dir, name string, limit int64) ([]byte, error) {
	if err := teamGitDirectory(dir, false); err != nil {
		return nil, err
	}
	r, e := os.OpenRoot(dir)
	if e != nil {
		return nil, e
	}
	defer r.Close()
	i, e := r.Lstat(name)
	if e != nil {
		return nil, e
	}
	if !i.Mode().IsRegular() || teamGitReparse(i) || i.Size() > limit {
		return nil, errors.New("team_blob_file_unsafe_or_capacity")
	}
	f, e := r.Open(name)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit+1))
}

// Pending bytes are retained on interruption. Retry checks their exact prefix
// and appends only the missing suffix; no file is deleted or blindly replaced.
func teamBlobWriteImmutable(dir, name string, b []byte) error {
	r, e := os.OpenRoot(dir)
	if e != nil {
		return e
	}
	defer r.Close()
	if old, e := teamBlobReadFile(dir, name, int64(len(b))); e == nil {
		if !bytes.Equal(old, b) {
			return errors.New("team_blob_immutable_conflict")
		}
		return nil
	} else if !os.IsNotExist(e) {
		return e
	}
	pending := name + ".pending"
	if info, checkErr := r.Lstat(pending); checkErr == nil && (!info.Mode().IsRegular() || teamGitReparse(info)) {
		return errors.New("team_blob_pending_unsafe")
	} else if checkErr != nil && !os.IsNotExist(checkErr) {
		return checkErr
	}
	f, e := r.OpenFile(pending, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil || !info.Mode().IsRegular() || teamGitReparse(info) || info.Size() > int64(len(b)) {
		return errors.New("team_blob_pending_conflict")
	}
	prefix := make([]byte, int(info.Size()))
	if _, e = io.ReadFull(f, prefix); e != nil {
		return e
	}
	if !bytes.Equal(prefix, b[:len(prefix)]) {
		return errors.New("team_blob_pending_conflict")
	}
	if _, e = f.Write(b[len(prefix):]); e != nil {
		return e
	}
	if e = f.Sync(); e != nil {
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	if e = r.Rename(pending, name); e != nil {
		return e
	}
	if df, e := r.Open("."); e == nil {
		_ = df.Sync()
		_ = df.Close()
	}
	return nil
}
func (s *TeamProjectBlobStore) decode(ctx context.Context, row *model.TeamProjectBlobObject, id TeamProjectBlobIdentity, index int64, b []byte) ([]byte, error) {
	if row.Encoding == "raw-chunks-v1" && !id.Source.Protected {
		return b, nil
	}
	if row.Encoding != "encrypted-chunks-v1" || !id.Source.Protected || s.codec == nil {
		return nil, errors.New("team_blob_encoding_or_keyring_unavailable")
	}
	return s.codec.DecodeChunk(ctx, id, row.Envelope, index, b)
}
func (s *TeamProjectBlobStore) chunk(ctx context.Context, row *model.TeamProjectBlobObject, id TeamProjectBlobIdentity, index int64) ([]byte, model.TeamProjectBlobChunk, error) {
	var c model.TeamProjectBlobChunk
	e := s.db.WithContext(ctx).Where("object_id = ? AND chunk_index = ? AND state = ?", row.ID, index, "received").First(&c).Error
	if e != nil {
		return nil, c, e
	}
	dir, e := s.objectDir(row.ID, false)
	if e != nil {
		return nil, c, e
	}
	b, e := teamBlobReadFile(dir, teamBlobChunkName(index), TeamProjectBlobChunkBytes+65536)
	if e != nil {
		return nil, c, e
	}
	if int64(len(b)) != c.StoredBytes || teamGitSHA(b) != c.StoredSHA256 {
		return nil, c, errors.New("team_blob_chunk_corrupt")
	}
	plain, e := s.decode(ctx, row, id, index, b)
	if e != nil {
		return nil, c, e
	}
	if int64(len(plain)) != c.PlainBytes || teamGitSHA(plain) != c.PlainSHA256 {
		return nil, c, errors.New("team_blob_chunk_length_or_sha_mismatch")
	}
	return plain, c, nil
}
func (s *TeamProjectBlobStore) Receive(ctx context.Context, src TeamProjectBlobSource, reader io.Reader, maxChunks int) (receipt *TeamProjectBlobReceipt, retErr error) {
	if reader == nil || maxChunks < 1 || maxChunks > 32 {
		return nil, errors.New("team_blob_receive_budget_invalid")
	}
	unlock, e := s.lock(ctx)
	if e != nil {
		return nil, e
	}
	defer unlock()
	row, id, e := s.begin(ctx, src)
	if e != nil {
		return nil, e
	}
	if row.State == "sealed" {
		return teamBlobReceipt(row), nil
	}
	lease, e := teamBlobID()
	if e != nil {
		return nil, e
	}
	now := time.Now().Unix()
	claim := s.db.WithContext(ctx).Model(&model.TeamProjectBlobObject{}).Where("id = ? AND revision = ? AND (lease_until <= ? OR lease_owner = '')", row.ID, row.Revision, now).Updates(map[string]any{"lease_owner": lease, "lease_until": now + int64(s.config.LeaseDuration/time.Second), "revision": row.Revision + 1})
	if claim.Error != nil {
		return nil, claim.Error
	}
	if claim.RowsAffected != 1 {
		return nil, errors.New("team_blob_lease_busy")
	}
	row.Revision++
	row.LeaseOwner = lease
	defer func() {
		releaseCtx, releaseCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer releaseCancel()
		updates := map[string]any{"lease_owner": "", "lease_until": 0, "updated_at": time.Now().Unix()}
		if retErr != nil {
			updates["failure_code"] = "team_blob_receive_failed"
			updates["next_retry_at"] = time.Now().Unix() + 60
		}
		_ = s.db.WithContext(releaseCtx).Model(&model.TeamProjectBlobObject{}).Where("id = ? AND lease_owner = ?", row.ID, lease).Updates(updates).Error
	}()
	buf := make([]byte, TeamProjectBlobChunkBytes)
	var offset int64
	for i := int64(0); i < row.NextChunk; i++ {
		plain, _, err := s.chunk(ctx, row, id, i)
		if err != nil {
			return nil, err
		}
		if _, err = io.ReadFull(reader, buf[:len(plain)]); err != nil {
			return nil, err
		}
		if !bytes.Equal(plain, buf[:len(plain)]) {
			return nil, errors.New("team_blob_source_prefix_changed")
		}
		offset += int64(len(plain))
	}
	if offset != row.ReceivedBytes {
		return nil, errors.New("team_blob_checkpoint_invalid")
	}
	for n := 0; n < maxChunks && row.ReceivedBytes < row.ExpectedBytes; n++ {
		if e = ctx.Err(); e != nil {
			return nil, e
		}
		size := int64(TeamProjectBlobChunkBytes)
		if left := row.ExpectedBytes - row.ReceivedBytes; left < size {
			size = left
		}
		plain := buf[:int(size)]
		if _, e = io.ReadFull(reader, plain); e != nil {
			return nil, e
		}
		plainSHA := teamGitSHA(plain)
		chunk := model.TeamProjectBlobChunk{}
		e = s.db.WithContext(ctx).Where("object_id = ? AND chunk_index = ?", row.ID, row.NextChunk).First(&chunk).Error
		if errors.Is(e, gorm.ErrRecordNotFound) {
			chunk = model.TeamProjectBlobChunk{ID: fmt.Sprintf("%s-%08d", row.ID, row.NextChunk), ObjectID: row.ID, ChunkIndex: row.NextChunk, PlainBytes: size, PlainSHA256: plainSHA, State: "reserved", CreatedAt: time.Now().Unix()}
			if e = s.db.WithContext(ctx).Create(&chunk).Error; e != nil {
				return nil, e
			}
		} else if e != nil {
			return nil, e
		} else if chunk.PlainBytes != size || chunk.PlainSHA256 != plainSHA || chunk.State != "reserved" {
			return nil, errors.New("team_blob_chunk_reservation_conflict")
		}
		if e = s.space(ctx, size+65536); e != nil {
			return nil, e
		}
		dir, e := s.objectDir(row.ID, true)
		if e != nil {
			return nil, e
		}
		name := teamBlobChunkName(row.NextChunk)
		stored, e := teamBlobReadFile(dir, name, TeamProjectBlobChunkBytes+65536)
		if e == nil {
			recovered, de := s.decode(ctx, row, id, row.NextChunk, stored)
			if de != nil || !bytes.Equal(recovered, plain) {
				return nil, errors.New("team_blob_unreceipted_chunk_conflict")
			}
		} else if os.IsNotExist(e) {
			stored = plain
			if src.Protected {
				stored, e = s.codec.EncodeChunk(ctx, id, row.Envelope, row.NextChunk, plain)
				if e != nil {
					return nil, e
				}
			}
			if len(stored) > TeamProjectBlobChunkBytes+65536 {
				return nil, errors.New("team_blob_encoded_chunk_capacity")
			}
			if e = teamBlobWriteImmutable(dir, name, stored); e != nil {
				return nil, e
			}
		} else {
			return nil, e
		}
		e = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			cr := tx.Model(&model.TeamProjectBlobChunk{}).Where("id = ? AND state = ? AND plain_sha256 = ?", chunk.ID, "reserved", plainSHA).Updates(map[string]any{"state": "received", "stored_bytes": len(stored), "stored_sha256": teamGitSHA(stored)})
			if cr.Error != nil {
				return cr.Error
			}
			if cr.RowsAffected != 1 {
				return errors.New("team_blob_chunk_cas_conflict")
			}
			r := tx.Model(&model.TeamProjectBlobObject{}).Where("id = ? AND revision = ? AND lease_owner = ?", row.ID, row.Revision, lease).Updates(map[string]any{"received_bytes": row.ReceivedBytes + size, "next_chunk": row.NextChunk + 1, "revision": row.Revision + 1, "lease_until": time.Now().Unix() + int64(s.config.LeaseDuration/time.Second), "failure_code": "", "next_retry_at": 0})
			if r.Error != nil {
				return r.Error
			}
			if r.RowsAffected != 1 {
				return errors.New("team_blob_cas_conflict")
			}
			return nil
		})
		if e != nil {
			return nil, e
		}
		row.ReceivedBytes += size
		row.NextChunk++
		row.Revision++
	}
	if row.ReceivedBytes == row.ExpectedBytes {
		var extra [1]byte
		n, err := reader.Read(extra[:])
		if n != 0 || (err != nil && !errors.Is(err, io.EOF)) {
			return nil, errors.New("team_blob_source_length_mismatch")
		}
		if err == nil {
			return nil, errors.New("team_blob_source_end_unconfirmed")
		}
		if e = s.seal(ctx, row, id); e != nil {
			return nil, e
		}
	}
	return teamBlobReceipt(row), nil
}
func teamBlobHash(format string) hash.Hash {
	if format == "sha256" {
		return sha256.New()
	}
	return sha1.New()
}
func (s *TeamProjectBlobStore) calculate(ctx context.Context, row *model.TeamProjectBlobObject, id TeamProjectBlobIdentity) (*TeamProjectBlobManifest, error) {
	m := &TeamProjectBlobManifest{Schema: "team-project-object/v1", Identity: id, Bytes: row.ExpectedBytes, Chunks: []TeamProjectBlobChunkManifest{}}
	plainHash := sha256.New()
	gitHash := teamBlobHash(id.Source.ObjectFormat)
	fmt.Fprintf(gitHash, "blob %d\x00", row.ExpectedBytes)
	var total int64
	for i := int64(0); i < row.NextChunk; i++ {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		plain, c, e := s.chunk(ctx, row, id, i)
		if e != nil {
			return nil, e
		}
		if len(plain) == 0 || len(plain) > TeamProjectBlobChunkBytes || (i+1 < row.NextChunk && len(plain) != TeamProjectBlobChunkBytes) {
			return nil, errors.New("team_blob_chunk_order_invalid")
		}
		plainHash.Write(plain)
		gitHash.Write(plain)
		total += int64(len(plain))
		m.Chunks = append(m.Chunks, TeamProjectBlobChunkManifest{Index: i, PlainBytes: c.PlainBytes, StoredBytes: c.StoredBytes, StoredSHA256: c.StoredSHA256})
	}
	if total != row.ExpectedBytes {
		return nil, errors.New("team_blob_whole_length_mismatch")
	}
	m.PlainSHA256 = hex.EncodeToString(plainHash.Sum(nil))
	if id.Source.ExpectedSHA256 != "" && m.PlainSHA256 != id.Source.ExpectedSHA256 {
		return nil, errors.New("team_blob_whole_sha_mismatch")
	}
	if id.Source.BlobOID != "" && hex.EncodeToString(gitHash.Sum(nil)) != id.Source.BlobOID {
		return nil, errors.New("team_blob_git_oid_mismatch")
	}
	return m, nil
}
func (s *TeamProjectBlobStore) seal(ctx context.Context, row *model.TeamProjectBlobObject, id TeamProjectBlobIdentity) error {
	m, e := s.calculate(ctx, row, id)
	if e != nil {
		return e
	}
	b, e := common.Marshal(m)
	if e != nil {
		return e
	}
	plainSHA := teamGitSHA(b)
	if row.ManifestPlainSHA256 == "" {
		u := s.db.WithContext(ctx).Model(&model.TeamProjectBlobObject{}).Where("id = ? AND revision = ? AND lease_owner = ? AND manifest_plain_sha256 = ''", row.ID, row.Revision, row.LeaseOwner).Update("manifest_plain_sha256", plainSHA)
		if u.Error != nil {
			return u.Error
		}
		if u.RowsAffected != 1 {
			return errors.New("team_blob_manifest_reservation_conflict")
		}
		row.ManifestPlainSHA256 = plainSHA
	} else if row.ManifestPlainSHA256 != plainSHA {
		return errors.New("team_blob_manifest_reservation_conflict")
	}
	if id.Source.Protected {
		b, e = s.codec.SealManifest(ctx, id, row.Envelope, b)
		if e != nil {
			return e
		}
	}
	if len(b) > 1<<20 {
		return errors.New("team_blob_manifest_capacity")
	}
	dir, e := s.objectDir(row.ID, false)
	if e != nil {
		return e
	}
	if e = teamBlobWriteImmutable(dir, "manifest.bin", b); e != nil {
		return e
	}
	now := time.Now().Unix()
	u := s.db.WithContext(ctx).Model(&model.TeamProjectBlobObject{}).Where("id = ? AND revision = ? AND lease_owner = ?", row.ID, row.Revision, row.LeaseOwner).Updates(map[string]any{"state": "sealed", "plain_sha256": m.PlainSHA256, "manifest_sha256": teamGitSHA(b), "manifest_bytes": len(b), "sealed_at": now, "revision": row.Revision + 1, "failure_code": "", "next_retry_at": 0})
	if u.Error != nil {
		return u.Error
	}
	if u.RowsAffected != 1 {
		return errors.New("team_blob_seal_cas_conflict")
	}
	row.State = "sealed"
	row.PlainSHA256 = m.PlainSHA256
	row.ManifestSHA256 = teamGitSHA(b)
	row.ManifestBytes = int64(len(b))
	row.SealedAt = now
	row.Revision++
	return nil
}
