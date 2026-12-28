package service

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const teamObjectCipherSchema = "team.project.object.cipher.v1"
const teamObjectKeyringSchema = "team.project.object.keyring.v1"
const teamObjectManifestLimit = 4 << 20

// Keys are private and never part of a DTO, Stringer, error, or Git manifest.
// Historical keys can open objects; only active is used to create envelopes.
type TeamProjectObjectKeyringCodec struct {
	active string
	keys   map[string][]byte
}

type teamObjectKeyringConfig struct {
	Schema string            `json:"schema"`
	Active string            `json:"active_key_id"`
	Keys   map[string]string `json:"keys"`
}

type teamObjectCipherEnvelope struct {
	Schema         string `json:"schema"`
	ObjectID       string `json:"object_id"`
	KeyID          string `json:"key_id"`
	KeyFingerprint string `json:"key_fingerprint"`
	WrapNonce      string `json:"wrap_nonce"`
	WrappedPayload string `json:"wrapped_payload"`
}

type teamObjectWrappedPayload struct {
	DEK      []byte                  `json:"dek"`
	Identity TeamProjectBlobIdentity `json:"identity"`
}

func LoadTeamProjectObjectKeyringCodec() (*TeamProjectObjectKeyringCodec, error) {
	filename := strings.TrimSpace(os.Getenv("TEAM_PROJECT_OBJECT_KEYRING_FILE"))
	if filename == "" {
		return nil, errors.New("team_object_keyring_unconfigured")
	}
	return LoadTeamProjectObjectKeyringCodecFile(filename)
}

func LoadTeamProjectObjectKeyringCodecFile(filename string) (*TeamProjectObjectKeyringCodec, error) {
	raw, err := teamObjectReadSecretFile(filename, 64<<10)
	if err != nil {
		return nil, errors.New("team_object_keyring_unavailable")
	}
	var config teamObjectKeyringConfig
	if common.DecodeJsonStrict(raw, &config) != nil || config.Schema != teamObjectKeyringSchema || len(config.Keys) == 0 || len(config.Keys) > 32 || !teamObjectSHA(config.Active) {
		return nil, errors.New("team_object_keyring_invalid")
	}
	codec := &TeamProjectObjectKeyringCodec{active: config.Active, keys: make(map[string][]byte, len(config.Keys))}
	for id, keyFile := range config.Keys {
		if !teamObjectSHA(id) {
			return nil, errors.New("team_object_key_id_invalid")
		}
		keyRaw, readErr := teamObjectReadSecretFile(keyFile, 1024)
		if readErr != nil {
			return nil, errors.New("team_object_key_unavailable")
		}
		key := keyRaw
		if len(key) != 32 {
			trimmed := strings.TrimSpace(string(keyRaw))
			switch len(trimmed) {
			case 64:
				key, err = hex.DecodeString(trimmed)
			case 44:
				key, err = base64.StdEncoding.Strict().DecodeString(trimmed)
			default:
				err = errors.New("invalid")
			}
		}
		if err != nil || len(key) != 32 || TeamBytesDigest(key) != id {
			return nil, errors.New("team_object_key_identity_invalid")
		}
		codec.keys[id] = append([]byte(nil), key...)
	}
	if codec.keys[codec.active] == nil {
		return nil, errors.New("team_object_active_key_unavailable")
	}
	return codec, nil
}

func teamObjectReadSecretFile(filename string, limit int64) ([]byte, error) {
	if !filepath.IsAbs(filename) || filepath.Clean(filename) != filename {
		return nil, errors.New("invalid")
	}
	info, err := os.Lstat(filename)
	if err != nil || !info.Mode().IsRegular() || teamGitReparse(info) || info.Size() <= 0 || info.Size() > limit {
		return nil, errors.New("invalid")
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("invalid")
	}
	f, err := os.Open(filename)
	if err != nil {
		return nil, errors.New("unavailable")
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !os.SameFile(info, actual) {
		return nil, errors.New("changed")
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(raw) == 0 || int64(len(raw)) > limit {
		return nil, errors.New("invalid")
	}
	return raw, nil
}

func teamObjectSHA(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, c := range value {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func teamObjectIdentityBytes(identity TeamProjectBlobIdentity) ([]byte, error) {
	s := identity.Source
	if !validTeamIdentifier(identity.ObjectID) || !validTeamIdentifier(s.OwnerKey) || !validTeamIdentifier(s.ProjectID) || s.Kind == "" || s.ID == "" || s.Version == "" || s.Bytes < 0 || !s.Protected {
		return nil, errors.New("team_object_cipher_binding_invalid")
	}
	if s.ExpectedSHA256 != "" && !teamObjectSHA(s.ExpectedSHA256) {
		return nil, errors.New("team_object_cipher_binding_invalid")
	}
	raw, err := common.Marshal(identity)
	if err != nil || len(raw) > 16<<10 {
		return nil, errors.New("team_object_cipher_binding_invalid")
	}
	return raw, nil
}

func (c *TeamProjectObjectKeyringCodec) wrappingAEAD(keyID string) (cipher.AEAD, error) {
	if c == nil || len(c.keys[keyID]) != 32 {
		return nil, errors.New("team_object_key_unavailable")
	}
	h := hmac.New(sha256.New, c.keys[keyID])
	_, _ = h.Write([]byte("team.project.object.wrap.v1"))
	block, err := aes.NewCipher(h.Sum(nil))
	if err != nil {
		return nil, errors.New("team_object_cipher_unavailable")
	}
	return cipher.NewGCM(block)
}

func teamObjectWrapAAD(e teamObjectCipherEnvelope) []byte {
	raw, _ := common.Marshal([]any{e.Schema, e.ObjectID, e.KeyID, e.KeyFingerprint})
	return raw
}

func (c *TeamProjectObjectKeyringCodec) wrap(ctx context.Context, identity TeamProjectBlobIdentity, dek []byte) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if _, err := teamObjectIdentityBytes(identity); err != nil {
		return "", err
	}
	aead, err := c.wrappingAEAD(c.active)
	if err != nil {
		return "", err
	}
	e := teamObjectCipherEnvelope{Schema: teamObjectCipherSchema, ObjectID: identity.ObjectID, KeyID: c.active, KeyFingerprint: c.active}
	nonce := make([]byte, aead.NonceSize())
	if _, err = io.ReadFull(rand.Reader, nonce); err != nil {
		return "", errors.New("team_object_cipher_random_unavailable")
	}
	plain, err := common.Marshal(teamObjectWrappedPayload{DEK: dek, Identity: identity})
	if err != nil {
		return "", err
	}
	e.WrapNonce = base64.RawStdEncoding.EncodeToString(nonce)
	e.WrappedPayload = base64.RawStdEncoding.EncodeToString(aead.Seal(nil, nonce, plain, teamObjectWrapAAD(e)))
	raw, err := common.Marshal(e)
	return string(raw), err
}

func (c *TeamProjectObjectKeyringCodec) CreateEnvelope(ctx context.Context, identity TeamProjectBlobIdentity) (string, error) {
	if c == nil {
		return "", errors.New("team_object_key_unavailable")
	}
	if _, err := teamObjectIdentityBytes(identity); err != nil {
		return "", err
	}
	dek := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, dek); err != nil {
		return "", errors.New("team_object_cipher_random_unavailable")
	}
	return c.wrap(ctx, identity, dek)
}

func (c *TeamProjectObjectKeyringCodec) unwrap(ctx context.Context, envelope string) (teamObjectWrappedPayload, error) {
	var p teamObjectWrappedPayload
	if err := ctx.Err(); err != nil {
		return p, err
	}
	var e teamObjectCipherEnvelope
	if len(envelope) > 48<<10 || common.DecodeJsonStrict([]byte(envelope), &e) != nil || e.Schema != teamObjectCipherSchema || !validTeamIdentifier(e.ObjectID) || !teamObjectSHA(e.KeyID) || e.KeyFingerprint != e.KeyID {
		return p, errors.New("team_object_envelope_invalid")
	}
	aead, err := c.wrappingAEAD(e.KeyID)
	if err != nil {
		return p, err
	}
	nonce, err := base64.RawStdEncoding.Strict().DecodeString(e.WrapNonce)
	if err != nil || len(nonce) != aead.NonceSize() {
		return p, errors.New("team_object_envelope_invalid")
	}
	sealed, err := base64.RawStdEncoding.Strict().DecodeString(e.WrappedPayload)
	if err != nil || len(sealed) < aead.Overhead() {
		return p, errors.New("team_object_envelope_invalid")
	}
	plain, err := aead.Open(nil, nonce, sealed, teamObjectWrapAAD(e))
	if err != nil {
		return p, errors.New("team_object_envelope_authentication_failed")
	}
	if common.DecodeJsonStrict(plain, &p) != nil || len(p.DEK) != 32 || p.Identity.ObjectID != e.ObjectID {
		return teamObjectWrappedPayload{}, errors.New("team_object_envelope_invalid")
	}
	if _, err = teamObjectIdentityBytes(p.Identity); err != nil {
		return teamObjectWrappedPayload{}, err
	}
	return p, nil
}

func (c *TeamProjectObjectKeyringCodec) bound(ctx context.Context, identity TeamProjectBlobIdentity, envelope string) (teamObjectWrappedPayload, error) {
	p, err := c.unwrap(ctx, envelope)
	if err != nil {
		return p, err
	}
	if p.Identity != identity {
		return teamObjectWrappedPayload{}, errors.New("team_object_cipher_scope_mismatch")
	}
	return p, nil
}

func teamObjectDataAEAD(p teamObjectWrappedPayload) (cipher.AEAD, error) {
	block, err := aes.NewCipher(p.DEK)
	if err != nil {
		return nil, errors.New("team_object_cipher_unavailable")
	}
	return cipher.NewGCM(block)
}

func teamObjectDataBinding(identity TeamProjectBlobIdentity, purpose string, index, length int64) ([]byte, []byte, error) {
	if index < 0 || length < 0 {
		return nil, nil, errors.New("team_object_cipher_chunk_invalid")
	}
	binding, err := teamObjectIdentityBytes(identity)
	if err != nil {
		return nil, nil, err
	}
	nonce := make([]byte, 12)
	if purpose == "chunk" {
		copy(nonce, []byte{'T', 'O', 'C', 1})
	} else {
		copy(nonce, []byte{'T', 'O', 'M', 1})
	}
	binary.BigEndian.PutUint64(nonce[4:], uint64(index))
	aad, err := common.Marshal([]any{teamObjectCipherSchema, purpose, TeamBytesDigest(binding), index, length})
	return nonce, aad, err
}

func teamObjectExpectedChunk(identity TeamProjectBlobIdentity, index int64) (int64, error) {
	if index < 0 || identity.Source.Bytes <= 0 || index > (identity.Source.Bytes-1)/TeamProjectBlobChunkBytes {
		return 0, errors.New("team_object_cipher_chunk_invalid")
	}
	left := identity.Source.Bytes - index*TeamProjectBlobChunkBytes
	if left > TeamProjectBlobChunkBytes {
		left = TeamProjectBlobChunkBytes
	}
	return left, nil
}

// The storage caller MUST persist the per-index plaintext SHA/length BEFORE
// Seal. A retry may only use the same bytes. This is also required after a
// restart; the stateless codec cannot replace the storage nonce-use journal.
func (c *TeamProjectObjectKeyringCodec) EncodeChunk(ctx context.Context, identity TeamProjectBlobIdentity, envelope string, index int64, plain []byte) ([]byte, error) {
	length, err := teamObjectExpectedChunk(identity, index)
	if err != nil || int64(len(plain)) != length {
		return nil, errors.New("team_object_cipher_chunk_invalid")
	}
	p, err := c.bound(ctx, identity, envelope)
	if err != nil {
		return nil, err
	}
	aead, err := teamObjectDataAEAD(p)
	if err != nil {
		return nil, err
	}
	nonce, aad, err := teamObjectDataBinding(identity, "chunk", index, length)
	if err != nil {
		return nil, err
	}
	return aead.Seal(nil, nonce, plain, aad), nil
}

func (c *TeamProjectObjectKeyringCodec) DecodeChunk(ctx context.Context, identity TeamProjectBlobIdentity, envelope string, index int64, sealed []byte) ([]byte, error) {
	length, err := teamObjectExpectedChunk(identity, index)
	if err != nil || int64(len(sealed)) != length+16 {
		return nil, errors.New("team_object_cipher_chunk_invalid")
	}
	p, err := c.bound(ctx, identity, envelope)
	if err != nil {
		return nil, err
	}
	aead, err := teamObjectDataAEAD(p)
	if err != nil {
		return nil, err
	}
	nonce, aad, err := teamObjectDataBinding(identity, "chunk", index, length)
	if err != nil {
		return nil, err
	}
	plain, err := aead.Open(nil, nonce, sealed, aad)
	if err != nil {
		return nil, errors.New("team_object_chunk_authentication_failed")
	}
	return plain, nil
}

func teamObjectValidateManifest(identity TeamProjectBlobIdentity, plain []byte) error {
	if len(plain) == 0 || len(plain) > teamObjectManifestLimit {
		return errors.New("team_object_manifest_invalid")
	}
	var m TeamProjectBlobManifest
	if common.DecodeJsonStrict(plain, &m) != nil || m.Schema != "team-project-object/v1" || m.Identity != identity || m.Bytes != identity.Source.Bytes || !teamObjectSHA(m.PlainSHA256) {
		return errors.New("team_object_manifest_invalid")
	}
	if identity.Source.ExpectedSHA256 != "" && identity.Source.ExpectedSHA256 != m.PlainSHA256 {
		return errors.New("team_object_manifest_source_mismatch")
	}
	expected := int64(0)
	if m.Bytes > 0 {
		expected = (m.Bytes-1)/TeamProjectBlobChunkBytes + 1
	}
	if int64(len(m.Chunks)) != expected {
		return errors.New("team_object_manifest_incomplete")
	}
	for i, chunk := range m.Chunks {
		length, err := teamObjectExpectedChunk(identity, int64(i))
		if err != nil || chunk.Index != int64(i) || chunk.PlainBytes != length || chunk.StoredBytes != length+16 || !teamObjectSHA(chunk.StoredSHA256) {
			return errors.New("team_object_manifest_chunk_invalid")
		}
	}
	return nil
}

func (c *TeamProjectObjectKeyringCodec) SealManifest(ctx context.Context, identity TeamProjectBlobIdentity, envelope string, plain []byte) ([]byte, error) {
	if err := teamObjectValidateManifest(identity, plain); err != nil {
		return nil, err
	}
	p, err := c.bound(ctx, identity, envelope)
	if err != nil {
		return nil, err
	}
	aead, err := teamObjectDataAEAD(p)
	if err != nil {
		return nil, err
	}
	nonce, aad, err := teamObjectDataBinding(identity, "manifest", 0, int64(len(plain)))
	if err != nil {
		return nil, err
	}
	return aead.Seal(nil, nonce, plain, aad), nil
}

func (c *TeamProjectObjectKeyringCodec) OpenManifest(ctx context.Context, identity TeamProjectBlobIdentity, envelope string, sealed []byte) ([]byte, error) {
	if len(sealed) < 16 || len(sealed) > teamObjectManifestLimit+16 {
		return nil, errors.New("team_object_manifest_invalid")
	}
	p, err := c.bound(ctx, identity, envelope)
	if err != nil {
		return nil, err
	}
	aead, err := teamObjectDataAEAD(p)
	if err != nil {
		return nil, err
	}
	nonce, aad, err := teamObjectDataBinding(identity, "manifest", 0, int64(len(sealed)-16))
	if err != nil {
		return nil, err
	}
	plain, err := aead.Open(nil, nonce, sealed, aad)
	if err != nil {
		return nil, errors.New("team_object_manifest_authentication_failed")
	}
	if err = teamObjectValidateManifest(identity, plain); err != nil {
		return nil, err
	}
	return plain, nil
}

// Recovery is a separate authenticated operator/service path. It needs the
// authorized project scope and opaque object ID, not hidden source SHA values.
func (c *TeamProjectObjectKeyringCodec) RecoverManifest(ctx context.Context, ownerKey, projectID, objectID, envelope string, sealed []byte) (TeamProjectBlobIdentity, []byte, error) {
	p, err := c.unwrap(ctx, envelope)
	if err != nil {
		return TeamProjectBlobIdentity{}, nil, err
	}
	if p.Identity.ObjectID != objectID || p.Identity.Source.OwnerKey != ownerKey || p.Identity.Source.ProjectID != projectID {
		return TeamProjectBlobIdentity{}, nil, errors.New("team_object_cipher_scope_mismatch")
	}
	plain, err := c.OpenManifest(ctx, p.Identity, envelope, sealed)
	return p.Identity, plain, err
}

func (c *TeamProjectObjectKeyringCodec) RewrapEnvelope(ctx context.Context, identity TeamProjectBlobIdentity, envelope string) (string, error) {
	p, err := c.bound(ctx, identity, envelope)
	if err != nil {
		return "", err
	}
	var e teamObjectCipherEnvelope
	if common.DecodeJsonStrict([]byte(envelope), &e) != nil {
		return "", errors.New("team_object_envelope_invalid")
	}
	if e.KeyID == c.active {
		return envelope, nil
	}
	return c.wrap(ctx, p.Identity, p.DEK)
}
