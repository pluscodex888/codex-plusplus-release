package auth

import (
	"net/http"
	"strings"
	"time"

	"github.com/tidwall/gjson"
)

// Only an explicit provider rejection can override a future local expiry.
// A generic 401, invalid grant, or message mentioning expiry is insufficient.
func providerRejectedExpiredAccess(result Result) bool {
	if result.Success || result.Error == nil || result.Error.HTTPStatus != http.StatusUnauthorized {
		return false
	}
	if result.Error.Code == "token_expired" {
		return true
	}
	if len(result.Error.Message) > 64*1024 || !gjson.Valid(result.Error.Message) {
		return false
	}
	code := gjson.Get(result.Error.Message, "error.code").String()
	return code == "token_expired" || code == "auth_unavailable" &&
		gjson.Get(result.Error.Message, "error.upstream_code").String() == "token_expired"
}

func canRefreshRejectedAccess(auth *Auth, now time.Time) bool {
	if auth == nil || auth.Disabled || auth.Status == StatusDisabled ||
		!strings.EqualFold(auth.Provider, "codex") || auth.AuthKind() == AuthKindAPIKey ||
		DisposablePoolExpired(auth, now) || hasUnauthorizedAuthFailure(auth) {
		return false
	}
	refreshToken, _ := auth.Metadata["refresh_token"].(string)
	return strings.TrimSpace(refreshToken) != ""
}

func rejectedAccessNeedsRefresh(auth *Auth, now time.Time) bool {
	return canRefreshRejectedAccess(auth, now) && auth.expiredAccessCredentialSHA256 != "" &&
		auth.expiredAccessCredentialSHA256 == authRefreshCredentialDigest(auth)
}
