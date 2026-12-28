package management

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/auth/codex"
	coreauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
)

const (
	codexRTPoolMaxBodyBytes = 1024 * 1024
	codexRTPoolMaxAccounts  = 100
	codexRTPoolTTL          = 24 * time.Hour
)

var codexRTPoolNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,47}$`)

type codexRTPoolImportRequest struct {
	PoolName string                     `json:"pool_name"`
	Accounts []codexRTPoolImportAccount `json:"accounts"`
}

type codexRTPoolImportAccount struct {
	RefreshToken string `json:"refresh_token"`
	RT           string `json:"rt"`
}

type codexRTPoolImportFailure struct {
	Index int    `json:"index"`
	Code  string `json:"code"`
}

type codexRTPoolImportResponse struct {
	Status    string                     `json:"status"`
	PoolName  string                     `json:"pool_name"`
	TTLHours  int                        `json:"ttl_hours"`
	Requested int                        `json:"requested"`
	Imported  int                        `json:"imported"`
	Files     []string                   `json:"files"`
	Failed    []codexRTPoolImportFailure `json:"failed"`
}

// ImportCodexRTPool exchanges refresh tokens server-side, validates that each
// account is ChatGPT Plus, and persists every successful account as an
// independent, 24-hour credential. Tokens are never returned to the browser.
func (h *Handler) ImportCodexRTPool(c *gin.Context) {
	c.Header("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
	if h == nil || h.cfg == nil || strings.TrimSpace(h.cfg.AuthDir) == "" {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "auth storage unavailable"})
		return
	}
	if h.codexTokenRefresher == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "codex token refresh unavailable"})
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, codexRTPoolMaxBodyBytes)
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	var req codexRTPoolImportRequest
	if err := decoder.Decode(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
		return
	}

	poolName := strings.TrimSpace(strings.TrimSuffix(req.PoolName, filepath.Ext(req.PoolName)))
	if poolName == "" {
		poolName = "day-plus"
	}
	if !codexRTPoolNamePattern.MatchString(poolName) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid pool_name"})
		return
	}
	if len(req.Accounts) == 0 || len(req.Accounts) > codexRTPoolMaxAccounts {
		c.JSON(http.StatusBadRequest, gin.H{"error": "accounts must contain between 1 and 100 entries"})
		return
	}

	result := codexRTPoolImportResponse{
		Status:    "ok",
		PoolName:  poolName,
		TTLHours:  int(codexRTPoolTTL / time.Hour),
		Requested: len(req.Accounts),
		Files:     make([]string, 0, len(req.Accounts)),
		Failed:    make([]codexRTPoolImportFailure, 0),
	}
	seen := make(map[[32]byte]struct{}, len(req.Accounts))
	seenAccountIDs := make(map[string]struct{}, len(req.Accounts))

	for index, account := range req.Accounts {
		refreshToken := strings.TrimSpace(account.RefreshToken)
		if refreshToken == "" {
			refreshToken = strings.TrimSpace(account.RT)
		}
		if refreshToken == "" {
			result.Failed = append(result.Failed, codexRTPoolImportFailure{Index: index, Code: "missing_refresh_token"})
			continue
		}
		fingerprint := sha256.Sum256([]byte(refreshToken))
		if _, duplicate := seen[fingerprint]; duplicate {
			result.Failed = append(result.Failed, codexRTPoolImportFailure{Index: index, Code: "duplicate_refresh_token"})
			continue
		}
		seen[fingerprint] = struct{}{}

		tokenData, err := h.codexTokenRefresher(c.Request.Context(), refreshToken, 3)
		if err != nil || tokenData == nil || strings.TrimSpace(tokenData.AccessToken) == "" || strings.TrimSpace(tokenData.IDToken) == "" {
			result.Failed = append(result.Failed, codexRTPoolImportFailure{Index: index, Code: "refresh_failed"})
			continue
		}
		claims, err := codex.ParseJWTToken(tokenData.IDToken)
		if err != nil || claims == nil {
			result.Failed = append(result.Failed, codexRTPoolImportFailure{Index: index, Code: "invalid_id_token"})
			continue
		}
		planType := strings.ToLower(strings.TrimSpace(claims.CodexAuthInfo.ChatgptPlanType))
		if planType != "plus" {
			result.Failed = append(result.Failed, codexRTPoolImportFailure{Index: index, Code: "not_plus"})
			continue
		}
		accountID := strings.TrimSpace(tokenData.AccountID)
		if accountID == "" {
			accountID = strings.TrimSpace(claims.CodexAuthInfo.ChatgptAccountID)
		}
		if accountID == "" {
			result.Failed = append(result.Failed, codexRTPoolImportFailure{Index: index, Code: "missing_account_id"})
			continue
		}
		accountKey := strings.ToLower(accountID)
		if _, duplicate := seenAccountIDs[accountKey]; duplicate {
			result.Failed = append(result.Failed, codexRTPoolImportFailure{Index: index, Code: "duplicate_account"})
			continue
		}
		seenAccountIDs[accountKey] = struct{}{}

		now := time.Now().UTC()
		rotatedRefreshToken := strings.TrimSpace(tokenData.RefreshToken)
		if rotatedRefreshToken == "" {
			rotatedRefreshToken = refreshToken
		}
		email := strings.TrimSpace(tokenData.Email)
		if email == "" {
			email = strings.TrimSpace(claims.Email)
		}
		metadata := map[string]any{
			"type":                                   "codex",
			"id_token":                               tokenData.IDToken,
			"access_token":                           tokenData.AccessToken,
			"refresh_token":                          rotatedRefreshToken,
			"account_id":                             accountID,
			"chatgpt_account_id":                     accountID,
			"chatgpt_user_id":                        strings.TrimSpace(claims.CodexAuthInfo.ChatgptUserID),
			"email":                                  email,
			"plan_type":                              planType,
			"chatgpt_plan_type":                      planType,
			"expired":                                strings.TrimSpace(tokenData.Expire),
			"last_refresh":                           now.Format(time.RFC3339),
			"disposable_pool":                        true,
			"disposable_pool_name":                   poolName,
			coreauth.MetadataDisposablePoolExpiresAt: now.Add(codexRTPoolTTL).Format(time.RFC3339),
		}
		data, err := json.MarshalIndent(metadata, "", "  ")
		if err != nil {
			result.Failed = append(result.Failed, codexRTPoolImportFailure{Index: index, Code: "persist_failed"})
			continue
		}
		accountFingerprint := sha256.Sum256([]byte(accountID))
		fileName := "codex-" + poolName + "-" + hex.EncodeToString(accountFingerprint[:6]) + ".json"
		if err := h.writeAuthFile(c.Request.Context(), fileName, data); err != nil {
			result.Failed = append(result.Failed, codexRTPoolImportFailure{Index: index, Code: "persist_failed"})
			continue
		}
		result.Imported++
		result.Files = append(result.Files, fileName)
	}

	statusCode := http.StatusOK
	if len(result.Failed) > 0 {
		result.Status = "partial"
		statusCode = http.StatusMultiStatus
	}
	if result.Imported == 0 {
		result.Status = "error"
		statusCode = http.StatusBadRequest
	}
	c.JSON(statusCode, result)
}
