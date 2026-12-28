package controller

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

type relayPoolHealth struct {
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

func fetchRelayPoolHealth(ctx context.Context, group string) (relayPoolHealth, bool, error) {
	var health relayPoolHealth
	secret := strings.TrimSpace(os.Getenv("ANSWER_POOL_HEALTH_SECRET"))
	if secret == "" {
		return health, false, nil
	}

	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("CLI_PROXY_API_INTERNAL_URL")), "/")
	if baseURL == "" {
		baseURL = "http://cli-proxy-api:8317"
	}
	requestCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	endpoint := baseURL + "/v0/internal/answer/pool-health"
	if group = strings.TrimSpace(group); group != "" {
		endpoint += "?credential_group=" + url.QueryEscape(strings.ToLower(group))
	}
	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return health, true, fmt.Errorf("create relay pool health request: %w", err)
	}
	req.Header.Set("X-Answer-Pool-Secret", secret)

	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		return health, true, fmt.Errorf("read relay pool health: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return health, true, fmt.Errorf("relay pool health returned HTTP %d", resp.StatusCode)
	}

	if err = common.DecodeJson(resp.Body, &health); err != nil {
		return health, true, fmt.Errorf("decode relay pool health: %w", err)
	}
	return health, true, nil
}

func GetRelayPoolHealth(c *gin.Context) {
	health, configured, err := fetchRelayPoolHealth(c.Request.Context(), c.Query("credential_group"))
	if !configured {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "relay pool health is not configured"})
		return
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": health})
}
