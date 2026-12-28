package api

import (
	"crypto/subtle"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
)

type answerPoolHealthResponse struct {
	Total                          int        `json:"total"`
	Available                      int        `json:"available"`
	Cooling                        int        `json:"cooling"`
	QuotaExceeded                  int        `json:"quota_exceeded"`
	Disabled                       int        `json:"disabled"`
	FailedRequests                 int64      `json:"failed_requests"`
	SuccessesLastMinute            int64      `json:"successes_last_minute"`
	FailuresLastMinute             int64      `json:"failures_last_minute"`
	SuccessRateLastMinute          float64    `json:"success_rate_last_minute"`
	SuccessesLastTenMinutes        int64      `json:"successes_last_ten_minutes"`
	FailuresLastTenMinutes         int64      `json:"failures_last_ten_minutes"`
	ZeroSuccessCardsLastTenMinutes int        `json:"zero_success_cards_last_ten_minutes"`
	RequestWindowSeconds           int        `json:"request_window_seconds"`
	NextRecoverAt                  *time.Time `json:"next_recover_at,omitempty"`
	UpdatedAt                      time.Time  `json:"updated_at"`
}

func (s *Server) answerPoolHealth(c *gin.Context) {
	if !answerInternalAuthorized(c) {
		return
	}

	response := answerPoolHealthResponse{UpdatedAt: time.Now().UTC(), RequestWindowSeconds: 600}
	if s == nil || s.authManager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "credential pool unavailable"})
		return
	}

	requestedGroup := strings.TrimSpace(c.Query("credential_group"))
	if requestedGroup != "" {
		requestedGroup = strings.ToLower(requestedGroup)
	}
	now := time.Now()
	for _, entry := range s.authManager.List() {
		if entry == nil || !answerPoolCredentialProvider(entry.Provider) {
			continue
		}
		if requestedGroup != "" && auth.CredentialGroupForAuth(entry) != requestedGroup {
			continue
		}
		successesLastMinute, failuresLastMinute := entry.RecentRequestsLastMinute(now)
		successesLastTenMinutes, failuresLastTenMinutes := entry.RecentRequestsLastTenMinutes(now)
		response.SuccessesLastMinute += successesLastMinute
		response.FailuresLastMinute += failuresLastMinute
		response.SuccessesLastTenMinutes += successesLastTenMinutes
		response.FailuresLastTenMinutes += failuresLastTenMinutes
		if successesLastTenMinutes == 0 && failuresLastTenMinutes > 5 {
			response.ZeroSuccessCardsLastTenMinutes++
		}
		response.Total++
		response.FailedRequests += entry.Failed
		if entry.Disabled || entry.Status == auth.StatusDisabled {
			response.Disabled++
			continue
		}

		recoverAt := entry.NextRetryAfter
		if entry.Quota.NextRecoverAt.After(recoverAt) {
			recoverAt = entry.Quota.NextRecoverAt
		}
		if entry.Quota.Exceeded {
			response.QuotaExceeded++
		}
		if entry.Unavailable && recoverAt.After(now) {
			response.Cooling++
			if response.NextRecoverAt == nil || recoverAt.Before(*response.NextRecoverAt) {
				next := recoverAt.UTC()
				response.NextRecoverAt = &next
			}
			continue
		}
		response.Available++
	}
	lastMinuteTotal := response.SuccessesLastMinute + response.FailuresLastMinute
	if lastMinuteTotal > 0 {
		response.SuccessRateLastMinute = float64(response.SuccessesLastMinute) / float64(lastMinuteTotal)
	} else if response.Available > 0 {
		// An enabled pool with no traffic has no observed failures. Report it
		// as healthy for the short-window signal instead of showing a misleading
		// zero-percent success rate.
		response.SuccessRateLastMinute = 1
	}

	c.JSON(http.StatusOK, response)
}

func answerPoolCredentialProvider(provider string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "codex", "xai", "gemini", "gemini-cli", "antigravity", "vertex":
		return true
	default:
		return false
	}
}

func answerInternalAuthorized(c *gin.Context) bool {
	secret := strings.TrimSpace(os.Getenv("ANSWER_POOL_HEALTH_SECRET"))
	if secret == "" || subtle.ConstantTimeCompare([]byte(secret), []byte(strings.TrimSpace(c.GetHeader("X-Answer-Pool-Secret")))) != 1 {
		c.AbortWithStatus(http.StatusUnauthorized)
		return false
	}
	return true
}
