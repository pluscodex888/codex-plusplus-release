package poolwire

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// VerifyRecoveryReceipt authenticates an ORIGINAL receipt for the dedicated
// recovery endpoint only. Ordinary proposal/grant/receipt expiry is unchanged.
// The caller must still check the stored request, stage nonce, frozen price,
// usage digest and idempotent terminal ledger before settling anything.
func VerifyRecoveryReceipt(token string, keys map[string][]byte, now time.Time) (Claims, error) {
	return verifyRecoveryKind(token, keys, now, "receipt")
}

func VerifyRecoveryCorrection(token string, keys map[string][]byte, now time.Time) (Claims, error) {
	return verifyRecoveryKind(token, keys, now, "receipt_correction")
}

func verifyRecoveryKind(token string, keys map[string][]byte, now time.Time, kind string) (Claims, error) {
	invalid := errors.New("pool routing: invalid recovery receipt")
	if len(token) == 0 || len(token) > 16<<10 {
		return Claims{}, invalid
	}
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return Claims{}, invalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Claims{}, invalid
	}
	var hint struct {
		IssuedAt int64 `json:"issued_at"`
	}
	if json.Unmarshal(raw, &hint) != nil || hint.IssuedAt <= 0 {
		return Claims{}, invalid
	}
	// This timestamp is not trusted until VerifyClaims validates both the
	// canonical object and its HMAC, including the original short TTL.
	claims, err := VerifyClaims(token, keys, time.Unix(hint.IssuedAt, 0))
	if err != nil || claims.Kind != kind {
		return Claims{}, invalid
	}
	age := now.Sub(time.Unix(claims.IssuedAt, 0))
	if age < -5*time.Second || age >= 72*time.Hour {
		return Claims{}, invalid
	}
	return claims, nil
}
