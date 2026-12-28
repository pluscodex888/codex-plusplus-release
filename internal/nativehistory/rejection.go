package nativehistory

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

const RejectionHeader = "X-Aiot-Native-History-Rejection"
const rejectionDomain = "aiopentool/native-checkpoint/rejection/v1\x00"

// This receipt proves a local, pre-provider rejection of this exact verified
// request. Provider status, text, or headers alone cannot create the receipt.
type rejectionClaims struct {
	Version            int    `json:"version"`
	KeyID              string `json:"key_id"`
	RequestTokenDigest string `json:"request_token_digest"`
	Code               string `json:"code"`
	Status             int    `json:"status"`
	IssuedAt           int64  `json:"issued_at"`
	ExpiresAt          int64  `json:"expires_at"`
}

type localRejection struct {
	cause error
	token string
}

func (e *localRejection) Error() string { return e.cause.Error() }
func (e *localRejection) Unwrap() error { return e.cause }
func (*localRejection) StatusCode() int { return http.StatusBadRequest }
func (*localRejection) NoReplay() bool  { return true }
func (e *localRejection) Headers() http.Header {
	return http.Header{RejectionHeader: []string{e.token}}
}

// RejectionReceipt accepts only the private local wrapper, never a provider's
// header or same-text error. HTTP writers use this independently of passthrough.
func RejectionReceipt(err error) string {
	var local *localRejection
	if errors.As(err, &local) && local != nil {
		return local.token
	}
	return ""
}

// LocalRejection is called only at the physical pre-send projection boundary.
// The signer belongs to this verified request. Rotation or a transient key-file
// failure after admission must not replace its key or revive cross-hop replay.
func (v *Verified) LocalRejection(err error) error {
	if v == nil {
		return err
	}
	return v.localRejection(err, v.claims.KeyID, v.rejectionKey, time.Now())
}

func (v *Verified) localRejection(err error, keyID string, key []byte, now time.Time) error {
	if v == nil || keyID != v.claims.KeyID {
		return err
	}
	return signLocalHistoryRejection(err, keyID, key, v.tokenDigest, v.claims.IssuedAt, v.claims.ExpiresAt, now)
}

func signLocalHistoryRejection(err error, keyID string, key []byte, tokenDigest string, issuedAt, requestExpiresAt int64, now time.Time) error {
	if tokenDigest == "" || len(key) < 32 || len(key) > 4096 || now.Unix() >= requestExpiresAt || now.Unix() < issuedAt-5 {
		return err
	}
	code := ""
	switch {
	case errors.Is(err, ErrContractMismatch):
		code = "native_history_contract_mismatch"
	case errors.Is(err, ErrUnavailable):
		code = "context_compaction_history_unavailable"
	default:
		return err
	}
	expiresAt := min(now.Unix()+60, requestExpiresAt)
	claims := rejectionClaims{1, keyID, tokenDigest, code, http.StatusBadRequest, now.Unix(), expiresAt}
	raw, marshalErr := json.Marshal(claims)
	if marshalErr != nil {
		return err
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(rejectionDomain + encoded))
	return &localRejection{cause: err, token: encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))}
}
