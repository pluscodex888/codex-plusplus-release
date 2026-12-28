package service

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

var ErrContextSummaryCipher = errors.New("context_summary_cipher_invalid")

// Bindings are obtained from authenticated ownership and the durable snapshot,
// never from a generated summary. Different payload kinds cannot be substituted.
type ContextSummaryBinding struct {
	Scope                  model.ContextSummaryScope
	Branch                 string
	LifecycleEpoch         int64
	Revision               int64
	Kind                   string
	BlockKey               string `json:",omitempty"`
	ProjectionKey          string `json:",omitempty"`
	NativeCheckpointSHA256 string `json:",omitempty"`
	SourceEventSHA256      string `json:",omitempty"`
}

type ContextSummaryCipher struct{ aead cipher.AEAD }

// Domain separation allows reuse of the installed compaction master secret
// without sharing an encryption key or ciphertext format with client checkpoints.
func NewContextSummaryCipher(master []byte) (*ContextSummaryCipher, error) {
	if len(master) != 32 {
		return nil, ErrContextSummaryCipher
	}
	h := hmac.New(sha256.New, master)
	_, _ = h.Write([]byte("aiot.context-summary.store.v2"))
	block, err := aes.NewCipher(h.Sum(nil))
	if err != nil {
		return nil, ErrContextSummaryCipher
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, ErrContextSummaryCipher
	}
	return &ContextSummaryCipher{aead: aead}, nil
}

func (b ContextSummaryBinding) aad() ([]byte, error) {
	if b.Scope.OwnerUserID <= 0 || b.Scope.SessionID == "" || len(b.Scope.SessionID) > 256 || len(b.Branch) > 256 || b.LifecycleEpoch < 1 || b.Revision < 1 || (b.Kind != "source" && b.Kind != "summary" && b.Kind != "summary_coverage" && b.Kind != "summary_block" && b.Kind != "projection" && b.Kind != "client_import" && b.Kind != "native_checkpoint" && b.Kind != "source_witness") {
		return nil, ErrContextSummaryCipher
	}
	if b.Kind == "source_witness" {
		if len(b.SourceEventSHA256) != 64 || b.BlockKey != "" || b.ProjectionKey != "" || b.NativeCheckpointSHA256 != "" {
			return nil, ErrContextSummaryCipher
		}
	} else if b.SourceEventSHA256 != "" {
		return nil, ErrContextSummaryCipher
	}
	if b.Kind == "native_checkpoint" {
		if len(b.NativeCheckpointSHA256) != 64 || b.BlockKey != "" || b.ProjectionKey != "" {
			return nil, ErrContextSummaryCipher
		}
	} else if b.NativeCheckpointSHA256 != "" {
		return nil, ErrContextSummaryCipher
	}
	if b.Kind == "summary_block" {
		if len(b.BlockKey) != 64 || b.ProjectionKey != "" {
			return nil, ErrContextSummaryCipher
		}
	} else if b.Kind == "projection" || b.Kind == "client_import" {
		if len(b.ProjectionKey) != 64 || b.BlockKey != "" {
			return nil, ErrContextSummaryCipher
		}
	} else if b.BlockKey != "" || b.ProjectionKey != "" {
		return nil, ErrContextSummaryCipher
	}
	return common.Marshal(b)
}

func (c *ContextSummaryCipher) Seal(binding ContextSummaryBinding, plaintext []byte) (string, error) {
	limit := 2 << 20
	if binding.Kind == "native_checkpoint" {
		limit = model.ContextSummaryNativeCheckpointMaxBytes
	}
	if c == nil || c.aead == nil || len(plaintext) == 0 || len(plaintext) > limit {
		return "", ErrContextSummaryCipher
	}
	aad, err := binding.aad()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err = io.ReadFull(rand.Reader, nonce); err != nil {
		return "", ErrContextSummaryCipher
	}
	sealed := c.aead.Seal(nonce, nonce, plaintext, aad)
	return "css2:" + base64.RawURLEncoding.EncodeToString(sealed), nil
}

func (c *ContextSummaryCipher) Open(binding ContextSummaryBinding, ciphertext string) ([]byte, error) {
	plainLimit, cipherLimit := 2<<20, 3<<20
	if binding.Kind == "native_checkpoint" {
		plainLimit, cipherLimit = model.ContextSummaryNativeCheckpointMaxBytes, model.ContextSummaryNativeCheckpointCipherMaxBytes
	}
	if c == nil || c.aead == nil || len(ciphertext) < 5 || len(ciphertext) > cipherLimit || ciphertext[:5] != "css2:" {
		return nil, ErrContextSummaryCipher
	}
	aad, err := binding.aad()
	if err != nil {
		return nil, err
	}
	sealed, err := base64.RawURLEncoding.DecodeString(ciphertext[5:])
	if err != nil || len(sealed) < c.aead.NonceSize()+c.aead.Overhead() {
		return nil, ErrContextSummaryCipher
	}
	plain, err := c.aead.Open(nil, sealed[:c.aead.NonceSize()], sealed[c.aead.NonceSize():], aad)
	if err != nil || len(plain) > plainLimit {
		return nil, ErrContextSummaryCipher
	}
	return plain, nil
}
