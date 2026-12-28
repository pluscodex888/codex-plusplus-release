package serverassistant

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/nativehistory"
)

// The authenticated journal read survives proxies that discard HTTP trailers.
// It only observes an admitted turn; it must never submit generation again.
type replyBody struct {
	io.ReadCloser
	client                          *http.Client
	statusURL, token, turnID, runID string
	deliveryID                      string
	digest                          hash.Hash
	bytes                           int64
	eof                             bool
	nativeAttempt                   *nativehistory.AssistantNativeAttempt
	resume                          *acceptedJournalResume
}

func (b *replyBody) Read(p []byte) (int, error) {
	var n int
	var err error
	if b.resume != nil {
		n, err = b.resume.read(b, p)
	} else {
		n, err = b.ReadCloser.Read(p)
	}
	if b.digest == nil {
		b.digest = sha256.New()
	}
	_, _ = b.digest.Write(p[:n])
	b.bytes += int64(n)
	if err == io.EOF {
		b.eof = true
	}
	return n, err
}

func VerifyReplyCommit(ctx context.Context, response *http.Response) (result error) {
	state := response.Trailer.Get("X-Codexpp-Raw-State")
	b, ok := response.Body.(*replyBody)
	if state == "completed" && (!ok || b.deliveryID == "" && b.nativeAttempt == nil) {
		return nil
	}
	if state == "completed" && ok && b.deliveryID == "" {
		// The original successful trailer remains sufficient for business
		// delivery. An optional native status proof cannot reverse that success.
		defer func() { result = nil }()
	}
	failure := &ReplyError{Code: "server_assistant_reply_not_committed", Stage: "history_commit", Outcome: "accepted", UpstreamBody: []byte(response.Trailer.Get("X-Codexpp-Raw-Error")), UpstreamHeaders: response.Trailer.Clone()}
	// A negative terminal trailer is authoritative. Never override it with a query.
	if state != "" && state != "completed" {
		return failure
	}
	if !ok || !b.eof || b.runID == "" {
		return failure
	}
	statusCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(statusCtx, http.MethodGet, b.statusURL, nil)
	if err != nil {
		failure.Cause = err
		return failure
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	r, err := b.client.Do(req)
	if err != nil {
		failure.Cause = err
		return failure
	}
	defer r.Body.Close()
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	failure.UpstreamStatus, failure.UpstreamBody, failure.UpstreamHeaders = r.StatusCode, body, r.Header.Clone()
	if err != nil {
		failure.Cause = err
		return failure
	}
	var snapshot struct {
		RunID       string `json:"runId"`
		TurnID      string `json:"turnId"`
		State       string `json:"state"`
		Bytes       *int64 `json:"bytes"`
		NativeProof string `json:"nativeProof"`
		Deliveries  map[string]struct {
			RawBytes *int64 `json:"rawBytes"`
			Bytes    *int64 `json:"bytes"`
			SHA256   string `json:"sha256"`
		} `json:"deliveries"`
	}
	if r.StatusCode != http.StatusOK || json.Unmarshal(body, &snapshot) != nil {
		return failure
	}
	if snapshot.RunID != b.runID || snapshot.TurnID != b.turnID || snapshot.Bytes == nil {
		failure.Cause = errors.New("journal identity or committed byte count missing or invalid")
		return failure
	}
	if b.deliveryID != "" {
		receipt, found := snapshot.Deliveries[b.deliveryID]
		if !found || receipt.RawBytes == nil || receipt.Bytes == nil || b.digest == nil ||
			*receipt.RawBytes != *snapshot.Bytes || *receipt.Bytes != b.bytes ||
			receipt.SHA256 != hex.EncodeToString(b.digest.Sum(nil)) {
			failure.Cause = fmt.Errorf("projected delivery proof mismatch: receipt_found=%t received_bytes=%d journal_bytes=%d", found, b.bytes, *snapshot.Bytes)
			return failure
		}
	} else if *snapshot.Bytes != b.bytes {
		failure.Cause = fmt.Errorf("journal byte count differs from received stream: received_bytes=%d journal_bytes=%d", b.bytes, *snapshot.Bytes)
		return failure
	}
	if snapshot.State != "completed" {
		return failure
	}
	if b.nativeAttempt != nil && b.digest != nil {
		// Only the existing committed delivery permits importing an optional
		// remote final identity. Old assistants have no proof and stay common.
		b.nativeAttempt.AcceptCompleted(snapshot.NativeProof, hex.EncodeToString(b.digest.Sum(nil)), b.runID, b.turnID)
	}
	return nil
}
