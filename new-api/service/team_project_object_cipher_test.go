package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func teamObjectCipherFixture(t *testing.T, active byte, includeOld bool) (*TeamProjectObjectKeyringCodec, string, string) {
	t.Helper()
	root := t.TempDir()
	keys := map[string]string{}
	for _, letter := range []byte{'A', active} {
		if letter == 'A' && !includeOld && active != 'A' {
			continue
		}
		key := bytes.Repeat([]byte{letter}, 32)
		id := TeamBytesDigest(key)
		filename := filepath.Join(root, id+".key")
		require.NoError(t, os.WriteFile(filename, key, 0600))
		keys[id] = filename
	}
	id := TeamBytesDigest(bytes.Repeat([]byte{active}, 32))
	config := teamObjectKeyringConfig{Schema: teamObjectKeyringSchema, Active: id, Keys: keys}
	raw, err := common.Marshal(config)
	require.NoError(t, err)
	filename := filepath.Join(root, "keyring.json")
	require.NoError(t, os.WriteFile(filename, raw, 0600))
	codec, err := LoadTeamProjectObjectKeyringCodecFile(filename)
	require.NoError(t, err)
	return codec, filename, id
}

func teamObjectCipherIdentity(body []byte) TeamProjectBlobIdentity {
	return TeamProjectBlobIdentity{ObjectID: strings.Repeat("a", 48), Source: TeamProjectBlobSource{OwnerKey: "owner-a", ProjectID: "project-a", BindingID: "binding-a", BindingRevision: 1, Kind: "execution_original", ID: "tool-a", Version: TeamBytesDigest(body), Bytes: int64(len(body)), ExpectedSHA256: TeamBytesDigest(body), Protected: true}}
}

func TestTeamProjectObjectCipherRecoverRotateAndKeepPlaintextOutOfEnvelope(t *testing.T) {
	ctx := context.Background()
	old, oldFile, _ := teamObjectCipherFixture(t, 'A', true)
	body := []byte(`{"password":"synthetic-test-only"}`)
	identity := teamObjectCipherIdentity(body)
	envelope, err := old.CreateEnvelope(ctx, identity)
	require.NoError(t, err)
	require.NotContains(t, envelope, string(body))
	require.NotContains(t, envelope, identity.Source.Version)
	require.NotContains(t, envelope, "owner-a")
	sealed, err := old.EncodeChunk(ctx, identity, envelope, 0, body)
	require.NoError(t, err)
	require.Len(t, sealed, len(body)+16)
	replayed, err := old.EncodeChunk(ctx, identity, envelope, 0, body)
	require.NoError(t, err)
	require.Equal(t, sealed, replayed, "same reserved chunk bytes survive restart/partial-write recovery")
	fresh, err := LoadTeamProjectObjectKeyringCodecFile(oldFile)
	require.NoError(t, err)
	plain, err := fresh.DecodeChunk(ctx, identity, envelope, 0, sealed)
	require.NoError(t, err)
	require.Equal(t, body, plain)
	m := TeamProjectBlobManifest{Schema: "team-project-object/v1", Identity: identity, PlainSHA256: TeamBytesDigest(body), Bytes: int64(len(body)), Chunks: []TeamProjectBlobChunkManifest{{Index: 0, PlainBytes: int64(len(body)), StoredBytes: int64(len(sealed)), StoredSHA256: TeamBytesDigest(sealed)}}}
	raw, err := common.Marshal(m)
	require.NoError(t, err)
	manifest, err := old.SealManifest(ctx, identity, envelope, raw)
	require.NoError(t, err)
	require.NotContains(t, string(manifest), identity.Source.Version)
	recovered, opened, err := fresh.RecoverManifest(ctx, "owner-a", "project-a", identity.ObjectID, envelope, manifest)
	require.NoError(t, err)
	require.Equal(t, identity, recovered)
	require.Equal(t, raw, opened)
	_, _, err = fresh.RecoverManifest(ctx, "another-owner", "project-a", identity.ObjectID, envelope, manifest)
	require.ErrorContains(t, err, "scope_mismatch")
	for _, changed := range []TeamProjectBlobIdentity{{ObjectID: identity.ObjectID, Source: func() TeamProjectBlobSource { s := identity.Source; s.ProjectID = "other-project"; return s }()}, {ObjectID: identity.ObjectID, Source: func() TeamProjectBlobSource { s := identity.Source; s.Version = "other-version"; return s }()}} {
		_, err = fresh.DecodeChunk(ctx, changed, envelope, 0, sealed)
		require.ErrorContains(t, err, "scope_mismatch")
	}
	rotated, _, newID := teamObjectCipherFixture(t, 'B', true)
	newEnvelope, err := rotated.RewrapEnvelope(ctx, identity, envelope)
	require.NoError(t, err)
	require.NotEqual(t, envelope, newEnvelope)
	require.Contains(t, newEnvelope, newID)
	newOnly, _, _ := teamObjectCipherFixture(t, 'B', false)
	opened, err = newOnly.OpenManifest(ctx, identity, newEnvelope, manifest)
	require.NoError(t, err)
	require.Equal(t, raw, opened)
	plain, err = newOnly.DecodeChunk(ctx, identity, newEnvelope, 0, sealed)
	require.NoError(t, err)
	require.Equal(t, body, plain)
	_, err = newOnly.OpenManifest(ctx, identity, envelope, manifest)
	require.ErrorContains(t, err, "key_unavailable")
	unchanged, err := newOnly.RewrapEnvelope(ctx, identity, newEnvelope)
	require.NoError(t, err)
	require.Equal(t, newEnvelope, unchanged)
}

func TestTeamProjectObjectCipherRejectsReorderingTruncationAndTampering(t *testing.T) {
	codec, _, _ := teamObjectCipherFixture(t, 'A', true)
	ctx := context.Background()
	body := append(bytes.Repeat([]byte{'x'}, TeamProjectBlobChunkBytes), bytes.Repeat([]byte{'y'}, TeamProjectBlobChunkBytes)...)
	identity := teamObjectCipherIdentity(body)
	envelope, err := codec.CreateEnvelope(ctx, identity)
	require.NoError(t, err)
	first, err := codec.EncodeChunk(ctx, identity, envelope, 0, body[:TeamProjectBlobChunkBytes])
	require.NoError(t, err)
	second, err := codec.EncodeChunk(ctx, identity, envelope, 1, body[TeamProjectBlobChunkBytes:])
	require.NoError(t, err)
	_, err = codec.DecodeChunk(ctx, identity, envelope, 1, first)
	require.ErrorContains(t, err, "authentication_failed")
	tampered := append([]byte(nil), first...)
	tampered[len(tampered)-1] ^= 1
	_, err = codec.DecodeChunk(ctx, identity, envelope, 0, tampered)
	require.ErrorContains(t, err, "authentication_failed")
	_, err = codec.DecodeChunk(ctx, identity, envelope, 0, first[:len(first)-1])
	require.ErrorContains(t, err, "chunk_invalid")
	m := TeamProjectBlobManifest{Schema: "team-project-object/v1", Identity: identity, PlainSHA256: TeamBytesDigest(body), Bytes: int64(len(body)), Chunks: []TeamProjectBlobChunkManifest{{Index: 0, PlainBytes: TeamProjectBlobChunkBytes, StoredBytes: int64(len(first)), StoredSHA256: TeamBytesDigest(first)}, {Index: 1, PlainBytes: TeamProjectBlobChunkBytes, StoredBytes: int64(len(second)), StoredSHA256: TeamBytesDigest(second)}}}
	raw, err := common.Marshal(m)
	require.NoError(t, err)
	sealedManifest, err := codec.SealManifest(ctx, identity, envelope, raw)
	require.NoError(t, err)
	sealedManifest[0] ^= 1
	_, err = codec.OpenManifest(ctx, identity, envelope, sealedManifest)
	require.ErrorContains(t, err, "manifest_authentication_failed")
	m.Chunks = m.Chunks[:1]
	raw, err = common.Marshal(m)
	require.NoError(t, err)
	_, err = codec.SealManifest(ctx, identity, envelope, raw)
	require.ErrorContains(t, err, "manifest_incomplete")
}

func TestTeamProjectObjectKeyringMissingChangedIdentityAndMalformedConfig(t *testing.T) {
	t.Setenv("TEAM_PROJECT_OBJECT_KEYRING_FILE", "")
	_, err := LoadTeamProjectObjectKeyringCodec()
	require.ErrorContains(t, err, "unconfigured")
	_, err = LoadTeamProjectObjectKeyringCodecFile("relative.json")
	require.ErrorContains(t, err, "keyring_unavailable")
	_, configPath, _ := teamObjectCipherFixture(t, 'A', true)
	raw, err := os.ReadFile(configPath)
	require.NoError(t, err)
	var cfg teamObjectKeyringConfig
	require.NoError(t, common.Unmarshal(raw, &cfg))
	require.NoError(t, os.WriteFile(cfg.Keys[cfg.Active], bytes.Repeat([]byte{'C'}, 32), 0600))
	_, err = LoadTeamProjectObjectKeyringCodecFile(configPath)
	require.ErrorContains(t, err, "key_identity_invalid")
	require.NotContains(t, err.Error(), configPath)
	require.NoError(t, os.WriteFile(configPath, []byte(`{"schema":"team.project.object.keyring.v1","schema":"other"}`), 0600))
	_, err = LoadTeamProjectObjectKeyringCodecFile(configPath)
	require.ErrorContains(t, err, "keyring_invalid")
	// These otherwise valid configurations would load if a last-key-wins
	// parser silently accepted duplicate control fields.
	require.NoError(t, os.WriteFile(cfg.Keys[cfg.Active], bytes.Repeat([]byte{'A'}, 32), 0600))
	keyPath, err := common.Marshal(cfg.Keys[cfg.Active])
	require.NoError(t, err)
	for name, duplicate := range map[string][]byte{
		"active_key_id": bytes.Replace(raw, []byte(`"active_key_id":`), []byte(`"active_key_id":"`+cfg.Active+`","active_key_id":`), 1),
		"key_id":        bytes.Replace(raw, []byte(`"keys":{`), []byte(`"keys":{"`+cfg.Active+`":`+string(keyPath)+`,`), 1),
	} {
		t.Run(name, func(t *testing.T) {
			require.NotEqual(t, raw, duplicate)
			require.NoError(t, os.WriteFile(configPath, duplicate, 0600))
			_, err := LoadTeamProjectObjectKeyringCodecFile(configPath)
			require.ErrorContains(t, err, "keyring_invalid")
		})
	}
}

type teamObjectFragmentReader struct {
	data []byte
	step int
}

func (r *teamObjectFragmentReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, io.EOF
	}
	n := len(p)
	if n > r.step {
		n = r.step
	}
	if n > len(r.data) {
		n = len(r.data)
	}
	copy(p, r.data[:n])
	r.data = r.data[n:]
	return n, nil
}

type teamObjectErrorReader struct{}

func (teamObjectErrorReader) Read([]byte) (int, error) {
	return 0, errors.New("synthetic upstream read error")
}

func TestTeamProjectObjectProtectionSpansChunksEscapesAndShortCredentials(t *testing.T) {
	for _, body := range []string{`{"password":"x"}`, `{"pa\u0073sword":"x"}`, `{"result":{"api_key":"s"}}`, `{"stdout":"{\"api_key\":\"x\"}"}`, `{"password"` + strings.Repeat(" ", 20000) + `:"x"}`, `{"note":"Bearer a"}`, `{"note":"unterminated`} {
		for _, step := range []int{1, 7, 4096} {
			protected, err := TeamProjectObjectRequiresProtection(context.Background(), &teamObjectFragmentReader{data: []byte(body), step: step})
			require.NoError(t, err)
			require.True(t, protected)
		}
	}
	protected, err := TeamProjectObjectRequiresProtection(context.Background(), strings.NewReader(`{"token_usage":{"input_tokens":12,"output_tokens":4},"result":"verified"}`))
	require.NoError(t, err)
	require.False(t, protected)
	_, err = TeamProjectObjectRequiresProtection(context.Background(), teamObjectErrorReader{})
	require.ErrorContains(t, err, "source_read_failed")
}

func TestTeamProjectProtectedProjectionAndExecutionUseEncryptedObjectSink(t *testing.T) {
	s, p := executionEvidenceFixture(t)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamProjectBlobObject{}, &model.TeamProjectBlobChunk{}, &model.TeamProjectGitInventory{}, &model.TeamProjectGitInventoryPage{}, &model.TeamProjectGitTreeSpool{}))
	codec, _, _ := teamObjectCipherFixture(t, 'A', true)
	store, err := NewTeamProjectBlobStore(s.DB, TeamProjectBlobConfig{Root: filepath.Join(t.TempDir(), "objects"), MaxObjectBytes: 16 << 20, ProjectQuotaBytes: 32 << 20, TotalQuotaBytes: 64 << 20, ReserveBytes: 1 << 20}, codec)
	require.NoError(t, err)
	payload := []byte(`{"ResultDigest":"` + strings.Repeat("b", 64) + `","SourceWatermark":{"Digest":"` + strings.Repeat("c", 64) + `"},"password":"synthetic-only","data_version":"project-` + strings.Repeat("d", 64) + `"}`)
	source := TeamProjectBlobSource{OwnerKey: p.OwnerKey, ProjectID: p.ID, BindingID: "binding-a", BindingRevision: 1, Kind: "project_progress_snapshot", ID: "snapshot-a", Version: TeamBytesDigest(payload), Bytes: int64(len(payload))}
	receipt, index, err := SealTeamProjectProtectedProjection(context.Background(), store, source, payload, "archive-snapshot-a")
	require.NoError(t, err)
	require.Equal(t, "sealed", receipt.State)
	require.NotContains(t, string(index), "ResultDigest")
	require.NotContains(t, string(index), strings.Repeat("b", 64))
	require.NotContains(t, string(index), TeamBytesDigest(payload))
	require.NotContains(t, string(index), "synthetic-only")
	require.Contains(t, string(index), receipt.ObjectRef)
	stream, err := store.OpenStream(context.Background(), p.OwnerKey, p.ID, receipt.ObjectRef, 0, -1)
	require.NoError(t, err)
	restored, err := io.ReadAll(stream)
	require.NoError(t, err)
	require.NoError(t, stream.Close())
	require.Equal(t, payload, restored)
	_, err = TeamProjectProtectedArchiveProjection(p.ID, "project-"+strings.Repeat("a", 64), receipt.ObjectRef)
	require.Error(t, err)
	original := `{"password":"synthetic-owned-original"}`
	digest, err := TeamJSONDigest([]byte(original))
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Updates(map[string]any{"result_json": original, "result_digest": digest}).Error)
	collected, err := CollectTeamProjectExecutionEvidence(context.Background(), s.DB, p)
	require.NoError(t, err)
	require.Len(t, collected.Descriptors, 1)
	descriptor := collected.Descriptors[0]
	require.True(t, descriptor.ProtectionRequired)
	_, err = ReadTeamProjectExecutionEvidence(context.Background(), s.DB, p, descriptor)
	require.Error(t, err)
	executionSource := source
	executionSource.Kind = "execution_original"
	executionSource.ID = descriptor.EvidenceID
	executionSource.Version = descriptor.SourceVersion
	executionSource.Bytes = descriptor.Bytes
	stored, err := SealTeamProjectProtectedExecutionEvidence(context.Background(), s.DB, p, descriptor, store, executionSource)
	require.NoError(t, err)
	require.Equal(t, "encrypted-chunks-v1", stored.Encoding)
	stream, err = store.OpenStream(context.Background(), p.OwnerKey, p.ID, stored.ObjectRef, 0, -1)
	require.NoError(t, err)
	restored, err = io.ReadAll(stream)
	require.NoError(t, err)
	require.NoError(t, stream.Close())
	require.Equal(t, original, string(restored))
	noKey, err := NewTeamProjectBlobStore(s.DB, TeamProjectBlobConfig{Root: filepath.Join(t.TempDir(), "no-key"), MaxObjectBytes: 16 << 20, ProjectQuotaBytes: 32 << 20, TotalQuotaBytes: 64 << 20, ReserveBytes: 1 << 20}, nil)
	require.NoError(t, err)
	_, _, err = SealTeamProjectProtectedProjection(context.Background(), noKey, source, payload, "archive-without-key")
	require.ErrorContains(t, err, "keyring_unconfigured")
}
