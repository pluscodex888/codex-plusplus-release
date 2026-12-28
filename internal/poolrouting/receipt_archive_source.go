package poolrouting

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/errorregression"
)

var errReceiptArchiveSource = errors.New("pool routing: original receipt archive binding unavailable")

// ArchivedReceiptSource contains only data read from the configured encrypted
// outbox and the claimed, closed regression archive. Its fields cannot be set by
// external callers. Loading it neither signs a correction nor changes money.
// The correction producer must separately classify all captured output before
// accepting it; provenance alone is not evidence of uncommitted output.
type ArchivedReceiptSource struct {
	receipt                          Claims
	receiptDigest, assertionDigest   string
	archiveDigest                    string
	upstreamChunks, downstreamChunks [][]byte
	caseID, claimOwner               string
	caseRevision                     int64
}

// ReceiptArchiveInspection exposes identities and digests, never assertions,
// nonces, prompts, response content, or tool arguments.
type ReceiptArchiveInspection struct {
	CaseID, RequestID, RequestDigest, ReceiptDigest, AssertionDigest, ArchiveDigest string
	StageIndex, UpstreamChunks, DownstreamChunks                                    int
}

func (s *ArchivedReceiptSource) Inspection() ReceiptArchiveInspection {
	if s == nil {
		return ReceiptArchiveInspection{}
	}
	return ReceiptArchiveInspection{s.caseID, s.receipt.RequestID, s.receipt.RequestDigest,
		s.receiptDigest, s.assertionDigest, s.archiveDigest, s.receipt.StageIndex,
		len(s.upstreamChunks), len(s.downstreamChunks)}
}

// LoadClaimedReceiptArchive binds the original HMAC-authenticated receipt to an
// exact trusted capture through request ID, raw ingress digest, stage, provider,
// and model. The nonce remains in the original authenticated receipt. Callers
// supply identifiers only, never a path, receipt, digest, or SSE body to trust.
func (b *BillingClient) LoadClaimedReceiptArchive(ctx context.Context, store *errorregression.Store, caseID, owner, outboxID string) (*ArchivedReceiptSource, error) {
	if b == nil || b.outbox == nil || store == nil || owner == "" || len(owner) > 128 || len(outboxID) != 64 {
		return nil, errReceiptArchiveSource
	}
	if _, err := hex.DecodeString(outboxID); err != nil || ctx.Err() != nil {
		return nil, errReceiptArchiveSource
	}
	now := time.Now()
	entry, err := store.Get(caseID)
	if err != nil || entry.Status != "running" || entry.ClaimOwner != owner || entry.ClaimUntil <= now.Unix() ||
		entry.CaptureError != "" || entry.Code != "finalization_failed" || entry.Stage != "billing" || entry.HTTPStatus != 422 {
		return nil, errReceiptArchiveSource
	}
	var ciphertext []byte
	var issuedAt int64
	var stageKey, state string
	err = b.outbox.db.QueryRowContext(ctx, "SELECT ciphertext,issued_at,stage_key,state FROM receipt_outbox_v1 WHERE scope=? AND id=?", b.outbox.scope, outboxID).
		Scan(&ciphertext, &issuedAt, &stageKey, &state)
	if err != nil || (state != "pending" && state != "blocked") || issuedAt > now.Unix()+5 || now.Unix()-issuedAt >= int64(receiptRecoveryAge/time.Second) ||
		len(ciphertext) <= b.outbox.aead.NonceSize() || len(ciphertext) > 17<<10 {
		return nil, errReceiptArchiveSource
	}
	n := b.outbox.aead.NonceSize()
	assertion, err := b.outbox.aead.Open(nil, ciphertext[:n], ciphertext[n:], []byte(b.outbox.scope+"\x00"+outboxID))
	assertionHash := sha256.Sum256(assertion)
	if err != nil || hex.EncodeToString(assertionHash[:]) != outboxID {
		return nil, errReceiptArchiveSource
	}
	// Verify the original authority at its immutable issuance time, with an
	// independent current 72-hour recovery bound. Do not reissue old authority.
	receipt, err := VerifyClaims(string(assertion), map[string][]byte{b.keyID: b.key}, time.Unix(issuedAt, 0))
	expectedStage := sha256.Sum256([]byte(receipt.BillingReference + "\x00" + receipt.Nonce))
	if err != nil || receipt.Kind != "receipt" || receipt.IssuedAt != issuedAt || receipt.RequestID != entry.RequestID ||
		receipt.Outcome != "late_failure" || !receipt.OutputCommitted || receipt.Usage != nil || receipt.UsageDigest != "" ||
		hex.EncodeToString(expectedStage[:]) != stageKey || issuedAt < entry.Created-5 || issuedAt >= entry.Expires {
		return nil, errReceiptArchiveSource
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.SplitN(string(assertion), ".", 2)[0])
	if err != nil {
		return nil, errReceiptArchiveSource
	}
	receiptHash := sha256.Sum256(payload)
	reader, err := store.Read(caseID)
	if err != nil {
		return nil, errReceiptArchiveSource
	}
	packed, readErr := io.ReadAll(io.LimitReader(reader, (8<<20)+1))
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil || len(packed) > 8<<20 || ctx.Err() != nil {
		return nil, errReceiptArchiveSource
	}
	compressed := bytes.NewReader(packed)
	zip, err := gzip.NewReader(compressed)
	if err != nil {
		return nil, errReceiptArchiveSource
	}
	zip.Multistream(false)
	plain, readErr := io.ReadAll(io.LimitReader(zip, (16<<20)+1))
	closeErr = zip.Close()
	if readErr != nil || closeErr != nil || len(plain) > 16<<20 || compressed.Len() != 0 {
		return nil, errReceiptArchiveSource
	}
	archiveHash := sha256.Sum256(packed)
	source := &ArchivedReceiptSource{receipt: receipt, receiptDigest: hex.EncodeToString(receiptHash[:]),
		assertionDigest: outboxID, archiveDigest: hex.EncodeToString(archiveHash[:]),
		caseID: caseID, claimOwner: owner, caseRevision: entry.Revision}
	ingress := sha256.New()
	ingressBytes, stageCount, attempts, sends, finalizations, sequence := 0, 0, 0, 0, 0, 0
	for _, line := range bytes.Split(plain, []byte{'\n'}) {
		if len(line) == 0 {
			continue
		}
		if ctx.Err() != nil {
			return nil, errReceiptArchiveSource
		}
		var event struct {
			Sequence int             `json:"sequence"`
			Stage    string          `json:"stage"`
			Data     json.RawMessage `json:"data"`
		}
		sequence++
		if json.Unmarshal(line, &event) != nil || event.Sequence != sequence {
			return nil, errReceiptArchiveSource
		}
		switch event.Stage {
		case "billing":
			var data struct {
				StageIndex *int   `json:"stage_index"`
				Provider   string `json:"provider"`
				Model      string `json:"model"`
				ErrorCode  string `json:"error_code"`
				HTTPStatus int    `json:"http_status"`
			}
			if json.Unmarshal(event.Data, &data) != nil {
				return nil, errReceiptArchiveSource
			}
			if data.StageIndex != nil {
				stageCount++
				if stageCount != 1 || *data.StageIndex != receipt.StageIndex || data.Provider != receipt.ProviderID || data.Model != receipt.UpstreamModel {
					return nil, errReceiptArchiveSource
				}
			} else if data.ErrorCode == "finalization_failed" && data.HTTPStatus == 422 {
				finalizations++
			} else {
				return nil, errReceiptArchiveSource
			}
		case "upstream_attempt":
			attempts++
		case "upstream_send":
			sends++
		case "ingress", "upstream_response", "downstream_response":
			var chunk struct {
				Raw    bool   `json:"raw"`
				Body   []byte `json:"raw_body_base64"`
				Length int    `json:"source_bytes"`
			}
			if json.Unmarshal(event.Data, &chunk) != nil || !chunk.Raw || len(chunk.Body) == 0 || chunk.Length != len(chunk.Body) {
				return nil, errReceiptArchiveSource
			}
			if event.Stage == "ingress" {
				if stageCount != 0 || attempts != 0 || sends != 0 {
					return nil, errReceiptArchiveSource
				}
				ingressBytes += len(chunk.Body)
				_, _ = ingress.Write(chunk.Body)
			} else {
				if stageCount != 1 || attempts != 1 || sends != 1 {
					return nil, errReceiptArchiveSource
				}
				if event.Stage == "upstream_response" {
					source.upstreamChunks = append(source.upstreamChunks, chunk.Body)
				} else {
					source.downstreamChunks = append(source.downstreamChunks, chunk.Body)
				}
			}
		}
	}
	if ingressBytes == 0 || hex.EncodeToString(ingress.Sum(nil)) != receipt.RequestDigest || stageCount != 1 || attempts != 1 || sends != 1 || finalizations != 1 ||
		len(source.upstreamChunks) == 0 || len(source.downstreamChunks) == 0 {
		return nil, errReceiptArchiveSource
	}
	current, err := store.Get(caseID)
	if err != nil || current.Revision != entry.Revision || current.Path != entry.Path || current.CaptureError != "" || current.ClaimOwner != owner || current.ClaimUntil <= time.Now().Unix() {
		return nil, errReceiptArchiveSource
	}
	return source, nil
}
