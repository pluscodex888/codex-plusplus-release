package auth

import (
	"strings"
	"time"
)

const MetadataDisposablePoolExpiresAt = "disposable_pool_expires_at"

// DisposablePoolExpired reports whether a time-limited credential has reached
// its hard routing deadline. Ordinary credentials do not carry this metadata
// and are therefore unaffected.
func DisposablePoolExpired(auth *Auth, now time.Time) bool {
	if auth == nil || len(auth.Metadata) == 0 {
		return false
	}
	raw, ok := auth.Metadata[MetadataDisposablePoolExpiresAt]
	if !ok {
		return false
	}
	value, ok := raw.(string)
	if !ok || strings.TrimSpace(value) == "" {
		return false
	}
	expiresAt, err := time.Parse(time.RFC3339, strings.TrimSpace(value))
	if err != nil {
		// Invalid expiry metadata is fail-closed for disposable credentials.
		return true
	}
	return !now.Before(expiresAt)
}
