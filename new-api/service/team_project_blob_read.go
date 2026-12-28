package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

func (s *TeamProjectBlobStore) manifest(ctx context.Context, row *model.TeamProjectBlobObject, id TeamProjectBlobIdentity) (*TeamProjectBlobManifest, error) {
	if row.State != "sealed" || row.SealedAt <= 0 || row.ReceivedBytes != row.ExpectedBytes {
		return nil, errors.New("team_blob_not_sealed")
	}
	dir, e := s.objectDir(row.ID, false)
	if e != nil {
		return nil, e
	}
	b, e := teamBlobReadFile(dir, "manifest.bin", 1<<20)
	if e != nil {
		return nil, e
	}
	if int64(len(b)) != row.ManifestBytes || teamGitSHA(b) != row.ManifestSHA256 {
		return nil, errors.New("team_blob_manifest_corrupt")
	}
	if id.Source.Protected {
		if s.codec == nil || row.Encoding != "encrypted-chunks-v1" {
			return nil, errors.New("team_blob_keyring_unconfigured")
		}
		b, e = s.codec.OpenManifest(ctx, id, row.Envelope, b)
		if e != nil {
			return nil, e
		}
	} else if row.Encoding != "raw-chunks-v1" {
		return nil, errors.New("team_blob_encoding_invalid")
	}
	if teamGitSHA(b) != row.ManifestPlainSHA256 {
		return nil, errors.New("team_blob_manifest_plain_sha_mismatch")
	}
	var m TeamProjectBlobManifest
	if common.Unmarshal(b, &m) != nil || m.Schema != "team-project-object/v1" || m.Identity != id || m.Bytes != row.ExpectedBytes || m.PlainSHA256 != row.PlainSHA256 || int64(len(m.Chunks)) != row.NextChunk {
		return nil, errors.New("team_blob_manifest_identity_invalid")
	}
	var receipts []model.TeamProjectBlobChunk
	if e = s.db.WithContext(ctx).Where("object_id = ? AND state = ?", row.ID, "received").Order("chunk_index").Limit(len(m.Chunks) + 1).Find(&receipts).Error; e != nil {
		return nil, e
	}
	if len(receipts) != len(m.Chunks) {
		return nil, errors.New("team_blob_manifest_receipt_count")
	}
	var total int64
	for i, c := range m.Chunks {
		if c.Index != int64(i) || c.PlainBytes <= 0 || c.PlainBytes > TeamProjectBlobChunkBytes || c.StoredBytes <= 0 || c.StoredBytes > TeamProjectBlobChunkBytes+65536 || len(c.StoredSHA256) != 64 || (i+1 < len(m.Chunks) && c.PlainBytes != TeamProjectBlobChunkBytes) {
			return nil, errors.New("team_blob_manifest_chunks_invalid")
		}
		stored := receipts[i]
		if stored.ChunkIndex != int64(i) || stored.StoredSHA256 != c.StoredSHA256 || stored.StoredBytes != c.StoredBytes || stored.PlainBytes != c.PlainBytes {
			return nil, errors.New("team_blob_manifest_receipt_conflict")
		}
		total += c.PlainBytes
	}
	if total != m.Bytes {
		return nil, errors.New("team_blob_manifest_length_invalid")
	}
	return &m, nil
}

type teamBlobStreamReader struct {
	ctx                 context.Context
	store               *TeamProjectBlobStore
	row                 *model.TeamProjectBlobObject
	id                  TeamProjectBlobIdentity
	offset, left, index int64
	buffer              []byte
	closed              bool
}

func (r *teamBlobStreamReader) Read(p []byte) (int, error) {
	if r.closed {
		return 0, errors.New("team_blob_stream_closed")
	}
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	if len(p) == 0 {
		return 0, nil
	}
	if r.left == 0 {
		return 0, io.EOF
	}
	if len(r.buffer) == 0 {
		b, _, e := r.store.chunk(r.ctx, r.row, r.id, r.index)
		if e != nil {
			return 0, e
		}
		start := r.offset % TeamProjectBlobChunkBytes
		if start > int64(len(b)) {
			return 0, errors.New("team_blob_range_checkpoint_invalid")
		}
		r.buffer = b[start:]
		r.index++
	}
	n := len(p)
	if n > len(r.buffer) {
		n = len(r.buffer)
	}
	if int64(n) > r.left {
		n = int(r.left)
	}
	copy(p, r.buffer[:n])
	r.buffer = r.buffer[n:]
	r.offset += int64(n)
	r.left -= int64(n)
	return n, nil
}
func (r *teamBlobStreamReader) Close() error { r.closed = true; r.buffer = nil; return nil }
func (s *TeamProjectBlobStore) OpenStream(ctx context.Context, owner, project, ref string, offset, length int64) (*TeamProjectBlobReadStream, error) {
	row, id, e := s.lookup(ctx, owner, project, ref)
	if e != nil {
		return nil, e
	}
	if _, e = s.manifest(ctx, row, id); e != nil {
		return nil, e
	}
	if offset < 0 || offset > row.ExpectedBytes || length < -1 {
		return nil, errors.New("team_blob_range_invalid")
	}
	if length == -1 {
		length = row.ExpectedBytes - offset
	}
	if length > row.ExpectedBytes-offset {
		return nil, errors.New("team_blob_range_invalid")
	}
	r := &teamBlobStreamReader{ctx: ctx, store: s, row: row, id: id, offset: offset, left: length, index: offset / TeamProjectBlobChunkBytes}
	return &TeamProjectBlobReadStream{ReadCloser: r, Bytes: row.ExpectedBytes, PlainSHA256: row.PlainSHA256, Encoding: row.Encoding}, nil
}
func (s *TeamProjectBlobStore) VerifyArchive(ctx context.Context, owner, project, ref string) error {
	row, id, e := s.lookup(ctx, owner, project, ref)
	if e != nil {
		return e
	}
	m, e := s.manifest(ctx, row, id)
	if e != nil {
		return e
	}
	got, e := s.calculate(ctx, row, id)
	if e != nil {
		return e
	}
	a, _ := common.Marshal(m)
	b, _ := common.Marshal(got)
	if !bytes.Equal(a, b) {
		return errors.New("team_blob_final_verification_mismatch")
	}
	return nil
}

type teamBlobRecovery struct {
	Schema, ObjectID, Encoding, Envelope, ManifestSHA256 string
	ManifestBytes                                        int64
	Chunks                                               []TeamProjectBlobChunkManifest
}

func (s *TeamProjectBlobStore) archive(ctx context.Context, owner, project, ref string) (*model.TeamProjectBlobObject, *TeamProjectBlobManifest, []byte, error) {
	row, id, e := s.lookup(ctx, owner, project, ref)
	if e != nil {
		return nil, nil, nil, e
	}
	m, e := s.manifest(ctx, row, id)
	if e != nil {
		return nil, nil, nil, e
	}
	if !id.Source.Protected { // Legacy/explicit non-sensitive raw objects retain the archive scanner.
		stream, e := s.OpenStream(ctx, owner, project, ref, 0, -1)
		if e != nil {
			return nil, nil, nil, e
		}
		defer stream.Close()
		protected, e := TeamProjectObjectRequiresProtection(ctx, stream)
		if e != nil {
			return nil, nil, nil, e
		}
		if protected {
			return nil, nil, nil, errors.New("team_blob_raw_sensitive_archive_forbidden")
		}
	}
	b, e := common.Marshal(teamBlobRecovery{Schema: "team-project-object-recovery/v1", ObjectID: row.ID, Encoding: row.Encoding, Envelope: row.Envelope, ManifestSHA256: row.ManifestSHA256, ManifestBytes: row.ManifestBytes, Chunks: m.Chunks})
	if e != nil {
		return nil, nil, nil, e
	}
	return row, m, b, nil
}
func (s *TeamProjectBlobStore) ArchiveManifest(ctx context.Context, owner, project, ref string) (*TeamProjectBlobArchive, error) {
	prepared, e := s.PrepareArchive(ctx, owner, project, ref)
	if e != nil {
		return nil, e
	}
	return &prepared.Descriptor, nil
}

// A bounded archive phase prepares once per object. The descriptor freezes the
// selected envelope/manifest bytes; ReadFile authenticates only its exact file.
// No request can supply a filesystem path, replace the scope, or change this
// immutable selection halfway through a retry.
type TeamProjectBlobArchiveSession struct {
	Descriptor TeamProjectBlobArchive
	ctx        context.Context
	store      *TeamProjectBlobStore
	objectID   string
	recovery   []byte
	files      map[string]TeamProjectBlobArchiveFile
}

func (s *TeamProjectBlobStore) PrepareArchive(ctx context.Context, owner, project, ref string) (*TeamProjectBlobArchiveSession, error) {
	row, m, recovery, e := s.archive(ctx, owner, project, ref)
	if e != nil {
		return nil, e
	}
	out := TeamProjectBlobArchive{ObjectRef: ref, Encoding: row.Encoding, Files: []TeamProjectBlobArchiveFile{{Path: "recovery.json", SHA256: teamGitSHA(recovery), Bytes: int64(len(recovery))}, {Path: "manifest.bin", SHA256: row.ManifestSHA256, Bytes: row.ManifestBytes}}}
	for _, c := range m.Chunks {
		out.Files = append(out.Files, TeamProjectBlobArchiveFile{Path: teamBlobChunkName(c.Index), SHA256: c.StoredSHA256, Bytes: c.StoredBytes})
	}
	prepared := &TeamProjectBlobArchiveSession{Descriptor: out, ctx: ctx, store: s, objectID: ref, recovery: recovery, files: map[string]TeamProjectBlobArchiveFile{}}
	for _, file := range out.Files {
		prepared.files[file.Path] = file
	}
	return prepared, nil
}

// Frozen outbox entries select a recovery envelope by its recorded SHA. A KEK
// rotation must never change the bytes of a queued or previously sent snapshot.
func (s *TeamProjectBlobStore) PrepareArchiveVersion(ctx context.Context, owner, project, ref, recoverySHA string) (*TeamProjectBlobArchiveSession, error) {
	prepared, e := s.PrepareArchive(ctx, owner, project, ref)
	if e != nil {
		return nil, e
	}
	if recoverySHA == "" || teamGitSHA(prepared.recovery) == recoverySHA {
		return prepared, nil
	}
	if len(recoverySHA) != 64 || !teamGitOID(recoverySHA) {
		return nil, errors.New("team_blob_archive_recovery_version_invalid")
	}
	row, id, e := s.lookup(ctx, owner, project, ref)
	if e != nil {
		return nil, e
	}
	if row.Encoding != "encrypted-chunks-v1" || s.codec == nil {
		return nil, errors.New("team_blob_archive_recovery_version_unavailable")
	}
	if len(row.EnvelopeVersionsJSON) > 8<<20 {
		return nil, errors.New("team_blob_envelope_history_capacity")
	}
	var history []string
	if row.EnvelopeVersionsJSON != "" && common.Unmarshal([]byte(row.EnvelopeVersionsJSON), &history) != nil {
		return nil, errors.New("team_blob_envelope_history_invalid")
	}
	if len(history) > 128 {
		return nil, errors.New("team_blob_envelope_history_capacity")
	}
	var recovery teamBlobRecovery
	if common.Unmarshal(prepared.recovery, &recovery) != nil {
		return nil, errors.New("team_blob_recovery_invalid")
	}
	dir, e := s.objectDir(ref, false)
	if e != nil {
		return nil, e
	}
	sealed, e := teamBlobReadFile(dir, "manifest.bin", 1<<20)
	if e != nil {
		return nil, e
	}
	for _, envelope := range history {
		if e = ctx.Err(); e != nil {
			return nil, e
		}
		if len(envelope) > 48<<10 {
			return nil, errors.New("team_blob_envelope_history_invalid")
		}
		candidate := recovery
		candidate.Envelope = envelope
		b, e := common.Marshal(candidate)
		if e != nil {
			return nil, e
		}
		if teamGitSHA(b) != recoverySHA {
			continue
		}
		plain, e := s.codec.OpenManifest(ctx, id, envelope, sealed)
		if e != nil {
			return nil, e
		}
		if teamGitSHA(plain) != row.ManifestPlainSHA256 {
			return nil, errors.New("team_blob_recovery_manifest_identity_mismatch")
		}
		prepared.recovery = b
		file := prepared.files["recovery.json"]
		file.SHA256 = recoverySHA
		file.Bytes = int64(len(b))
		prepared.files[file.Path] = file
		for i := range prepared.Descriptor.Files {
			if prepared.Descriptor.Files[i].Path == file.Path {
				prepared.Descriptor.Files[i] = file
			}
		}
		return prepared, nil
	}
	return nil, errors.New("team_blob_archive_recovery_version_unavailable")
}
func (s *TeamProjectBlobStore) ReadArchiveFile(ctx context.Context, owner, project, ref, name string) ([]byte, error) {
	prepared, e := s.PrepareArchive(ctx, owner, project, ref)
	if e != nil {
		return nil, e
	}
	return prepared.ReadFile(ctx, name)
}
func (p *TeamProjectBlobArchiveSession) ReadFile(ctx context.Context, name string) ([]byte, error) {
	if p == nil || p.store == nil {
		return nil, errors.New("team_blob_archive_session_invalid")
	}
	if e := p.ctx.Err(); e != nil {
		return nil, e
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	file, ok := p.files[name]
	if !ok || strings.ContainsAny(name, "/\\") {
		return nil, errors.New("team_blob_archive_path_invalid")
	}
	if name == "recovery.json" {
		return append([]byte(nil), p.recovery...), nil
	}
	dir, e := p.store.objectDir(p.objectID, false)
	if e != nil {
		return nil, e
	}
	b, e := teamBlobReadFile(dir, name, 8<<20)
	if e != nil {
		return nil, e
	}
	if teamGitSHA(b) != file.SHA256 || int64(len(b)) != file.Bytes {
		return nil, errors.New("team_blob_archive_file_corrupt")
	}
	return b, nil
}
