package management

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/util"
	coreauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	sdkconfig "github.com/router-for-me/CLIProxyAPI/v7/sdk/config"
	log "github.com/sirupsen/logrus"
	"gopkg.in/yaml.v3"
)

const (
	latestReleaseURL       = "https://api.github.com/repos/router-for-me/CLIProxyAPI/releases/latest"
	latestReleaseUserAgent = "CLIProxyAPI"
)

func (h *Handler) GetConfig(c *gin.Context) {
	if h == nil || h.cfg == nil {
		c.JSON(200, gin.H{})
		return
	}
	if isProxyDiscoveryRequest(c) {
		c.JSON(http.StatusOK, gin.H{
			"proxy-url":                           h.cfg.ProxyURL,
			"usage-statistics-enabled":            h.cfg.UsageStatisticsEnabled,
			"redis-usage-queue-retention-seconds": h.cfg.RedisUsageQueueRetentionSeconds,
		})
		return
	}
	c.JSON(200, new(*h.cfg))
}

type releaseInfo struct {
	TagName string `json:"tag_name"`
	Name    string `json:"name"`
}

// GetLatestVersion returns the latest release version from GitHub without downloading assets.
func (h *Handler) GetLatestVersion(c *gin.Context) {
	client := &http.Client{Timeout: 10 * time.Second}
	proxyURL := ""
	if h != nil && h.cfg != nil {
		proxyURL = strings.TrimSpace(h.cfg.ProxyURL)
	}
	if proxyURL != "" {
		sdkCfg := &sdkconfig.SDKConfig{ProxyURL: proxyURL}
		util.SetProxy(sdkCfg, client)
	}

	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodGet, latestReleaseURL, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "request_create_failed", "message": err.Error()})
		return
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", latestReleaseUserAgent)

	resp, err := client.Do(req)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "request_failed", "message": err.Error()})
		return
	}
	defer func() {
		if errClose := resp.Body.Close(); errClose != nil {
			log.WithError(errClose).Debug("failed to close latest version response body")
		}
	}()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		c.JSON(http.StatusBadGateway, gin.H{"error": "unexpected_status", "message": fmt.Sprintf("status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))})
		return
	}

	var info releaseInfo
	if errDecode := json.NewDecoder(resp.Body).Decode(&info); errDecode != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": "decode_failed", "message": errDecode.Error()})
		return
	}

	version := strings.TrimSpace(info.TagName)
	if version == "" {
		version = strings.TrimSpace(info.Name)
	}
	if version == "" {
		c.JSON(http.StatusBadGateway, gin.H{"error": "invalid_response", "message": "missing release version"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"latest-version": version})
}

func WriteConfig(path string, data []byte) error {
	return config.WriteConfigFile(path, config.NormalizeCommentIndentation(data))
}

func (h *Handler) PutConfigYAML(c *gin.Context) {
	body, err := io.ReadAll(c.Request.Body)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_yaml", "message": "cannot read request body"})
		return
	}
	var cfg config.Config
	if err = yaml.Unmarshal(body, &cfg); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_yaml", "message": err.Error()})
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	body, err = preservePoolConfigYAML(h.cfg, &cfg, body)
	if err != nil {
		c.JSON(http.StatusConflict, gin.H{"error": "pool_configuration_conflict", "message": err.Error()})
		return
	}
	// Validate config using LoadConfigOptional with optional=false to enforce parsing
	tmpDir := filepath.Dir(h.configFilePath)
	tmpFile, err := os.CreateTemp(tmpDir, "config-validate-*.yaml")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "write_failed", "message": err.Error()})
		return
	}
	tempFile := tmpFile.Name()
	if _, errWrite := tmpFile.Write(body); errWrite != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tempFile)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "write_failed", "message": errWrite.Error()})
		return
	}
	if errClose := tmpFile.Close(); errClose != nil {
		_ = os.Remove(tempFile)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "write_failed", "message": errClose.Error()})
		return
	}
	defer func() {
		_ = os.Remove(tempFile)
	}()
	newCfg, err := config.LoadConfigOptional(tempFile, false)
	if err != nil {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "invalid_config", "message": err.Error()})
		return
	}
	if h.cfg != nil && (h.cfg.PoolRouting != nil || newCfg.PoolRouting != nil) {
		if err = preserveLegacyPoolConfiguration(h.cfg, newCfg); err != nil {
			c.JSON(http.StatusConflict, gin.H{"error": "pool_configuration_conflict", "message": err.Error()})
			return
		}
	}
	previousBytes, err := os.ReadFile(h.configFilePath)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "read_failed"})
		return
	}
	if err = WriteConfig(h.configFilePath, body); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "write_failed"})
		return
	}
	v2, v1, c2, c1 := newCfg.Routing.UserLevelCapacity()
	policy := coreauth.AdmissionConfig{Vip2NewSessionsPerHour: v2, Vip1NewSessionsPerHour: v1, Vip2MaxConcurrent: c2, Vip1MaxConcurrent: c1}
	if h.authManager != nil {
		if err = h.authManager.SetAdmissionPolicy(policy, newCfg.Routing.UserLevelMatching); err != nil {
			if restoreErr := WriteConfig(h.configFilePath, previousBytes); restoreErr != nil {
				log.WithError(restoreErr).Error("routing_config_restore_failed")
			}
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "routing policy was not activated"})
			return
		}
	}
	log.WithFields(log.Fields{"event": "routing_capacity_changed", "operator": c.GetString("answer_user_id"), "policy_version": coreauth.AdmissionPolicyVersion(policy, newCfg.Routing.UserLevelMatching)}).Info("routing config updated")
	h.cfg = newCfg
	c.JSON(http.StatusOK, gin.H{"ok": true, "changed": []string{"config"}})
}

// GetConfigYAML returns the raw config.yaml file bytes without re-encoding.
// It preserves comments and original formatting/styles.
func (h *Handler) GetConfigYAML(c *gin.Context) {
	data, err := os.ReadFile(h.configFilePath)
	if err != nil {
		if os.IsNotExist(err) {
			c.JSON(http.StatusNotFound, gin.H{"error": "not_found", "message": "config file not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "read_failed", "message": err.Error()})
		return
	}
	c.Header("Content-Type", "application/yaml; charset=utf-8")
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	// Write raw bytes as-is
	_, _ = c.Writer.Write(data)
}

// Debug
func (h *Handler) GetDebug(c *gin.Context) { c.JSON(200, gin.H{"debug": h.cfg.Debug}) }
func (h *Handler) PutDebug(c *gin.Context) { h.updateBoolField(c, func(v bool) { h.cfg.Debug = v }) }

// UsageStatisticsEnabled
func (h *Handler) GetUsageStatisticsEnabled(c *gin.Context) {
	c.JSON(200, gin.H{"usage-statistics-enabled": h.cfg.UsageStatisticsEnabled})
}
func (h *Handler) PutUsageStatisticsEnabled(c *gin.Context) {
	h.updateBoolField(c, func(v bool) { h.cfg.UsageStatisticsEnabled = v })
}

func (h *Handler) GetSchedulerHealthControlEnabled(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"scheduler-health-control-enabled": h.cfg.SchedulerHealthControlEnabled})
}

func (h *Handler) PutSchedulerHealthControlEnabled(c *gin.Context) {
	h.updateBoolField(c, func(v bool) {
		h.cfg.SchedulerHealthControlEnabled = v
		coreauth.SetSchedulerHealthControlEnabled(v)
	})
}

// UsageStatisticsEnabled
func (h *Handler) GetLoggingToFile(c *gin.Context) {
	c.JSON(200, gin.H{"logging-to-file": h.cfg.LoggingToFile})
}
func (h *Handler) PutLoggingToFile(c *gin.Context) {
	h.updateBoolField(c, func(v bool) { h.cfg.LoggingToFile = v })
}

// LogsMaxTotalSizeMB
func (h *Handler) GetLogsMaxTotalSizeMB(c *gin.Context) {
	c.JSON(200, gin.H{"logs-max-total-size-mb": h.cfg.LogsMaxTotalSizeMB})
}
func (h *Handler) PutLogsMaxTotalSizeMB(c *gin.Context) {
	var body struct {
		Value *int `json:"value"`
	}
	if errBindJSON := c.ShouldBindJSON(&body); errBindJSON != nil || body.Value == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}
	value := *body.Value
	if value < 0 {
		value = 0
	}
	h.cfg.LogsMaxTotalSizeMB = value
	h.persist(c)
}

// ErrorLogsMaxFiles
func (h *Handler) GetErrorLogsMaxFiles(c *gin.Context) {
	c.JSON(200, gin.H{"error-logs-max-files": h.cfg.ErrorLogsMaxFiles})
}
func (h *Handler) PutErrorLogsMaxFiles(c *gin.Context) {
	var body struct {
		Value *int `json:"value"`
	}
	if errBindJSON := c.ShouldBindJSON(&body); errBindJSON != nil || body.Value == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}
	value := *body.Value
	if value < 0 {
		value = 10
	}
	h.cfg.ErrorLogsMaxFiles = value
	h.persist(c)
}

// Request log
func (h *Handler) GetRequestLog(c *gin.Context) { c.JSON(200, gin.H{"request-log": h.cfg.RequestLog}) }
func (h *Handler) PutRequestLog(c *gin.Context) {
	h.updateBoolField(c, func(v bool) { h.cfg.RequestLog = v })
}

// Websocket auth
func (h *Handler) GetWebsocketAuth(c *gin.Context) {
	c.JSON(200, gin.H{"ws-auth": h.cfg.WebsocketAuth})
}
func (h *Handler) PutWebsocketAuth(c *gin.Context) {
	h.updateBoolField(c, func(v bool) { h.cfg.WebsocketAuth = v })
}

// Request retry
func (h *Handler) GetRequestRetry(c *gin.Context) {
	c.JSON(200, gin.H{"request-retry": h.cfg.RequestRetry})
}
func (h *Handler) PutRequestRetry(c *gin.Context) {
	h.updateIntField(c, func(v int) { h.cfg.RequestRetry = v })
}

// Max retry interval
func (h *Handler) GetMaxRetryInterval(c *gin.Context) {
	c.JSON(200, gin.H{"max-retry-interval": h.cfg.MaxRetryInterval})
}
func (h *Handler) PutMaxRetryInterval(c *gin.Context) {
	h.updateIntField(c, func(v int) { h.cfg.MaxRetryInterval = v })
}

// ForceModelPrefix
func (h *Handler) GetForceModelPrefix(c *gin.Context) {
	c.JSON(200, gin.H{"force-model-prefix": h.cfg.ForceModelPrefix})
}
func (h *Handler) PutForceModelPrefix(c *gin.Context) {
	h.updateBoolField(c, func(v bool) { h.cfg.ForceModelPrefix = v })
}

func normalizeRoutingStrategy(strategy string) (string, bool) {
	normalized := strings.ToLower(strings.TrimSpace(strategy))
	switch normalized {
	case "", "round-robin", "roundrobin", "rr":
		return "round-robin", true
	case "fill-first", "fillfirst", "ff":
		return "fill-first", true
	case "session-id":
		return "session-id", true
	default:
		return "", false
	}
}

// RoutingStrategy
func (h *Handler) GetRoutingStrategy(c *gin.Context) {
	strategy, ok := normalizeRoutingStrategy(h.cfg.Routing.Strategy)
	if !ok {
		c.JSON(200, gin.H{"strategy": strings.TrimSpace(h.cfg.Routing.Strategy)})
		return
	}
	c.JSON(200, gin.H{"strategy": strategy})
}
func (h *Handler) PutRoutingStrategy(c *gin.Context) {
	var body struct {
		Value *string `json:"value"`
	}
	if errBindJSON := c.ShouldBindJSON(&body); errBindJSON != nil || body.Value == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid body"})
		return
	}
	normalized, ok := normalizeRoutingStrategy(*body.Value)
	if !ok {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid strategy"})
		return
	}
	h.cfg.Routing.Strategy = normalized
	h.persist(c)
}

// GetRoutingCapacity returns the effective user-level channel limits. Zero
// values in legacy config are materialized as documented defaults.
func (h *Handler) GetRoutingCapacity(c *gin.Context) {
	h.mu.Lock()
	defer h.mu.Unlock()
	// The legacy endpoint had no pool selector. Keep that call equivalent to
	// the default card pool, while allowing callers to inspect a pool override.
	credentialGroup := strings.ToLower(strings.TrimSpace(c.Query("credential_group")))
	if credentialGroup == "" {
		credentialGroup = "default"
	}
	routing := h.cfg.Routing.ForPool(credentialGroup)
	vip2Rate, vip1Rate, vip2Concurrent, vip1Concurrent := routing.UserLevelCapacity()
	policy := coreauth.AdmissionConfig{Vip2NewSessionsPerHour: vip2Rate, Vip1NewSessionsPerHour: vip1Rate, Vip2MaxConcurrent: vip2Concurrent, Vip1MaxConcurrent: vip1Concurrent}
	matching := routing.UserLevelMatching
	if h.authManager != nil {
		var err error
		policy, matching, err = h.authManager.AdmissionPolicyForPool(credentialGroup)
		if err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "ADMISSION_STORE_UNAVAILABLE"})
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{
		"credential_group":    credentialGroup,
		"user-level-matching": matching,
		"policy-version":      coreauth.AdmissionPolicyVersion(policy, matching),
		"vip2":                gin.H{"new-sessions-per-hour": policy.Vip2NewSessionsPerHour, "max-concurrent-sessions": policy.Vip2MaxConcurrent},
		"vip1":                gin.H{"new-sessions-per-hour": policy.Vip1NewSessionsPerHour, "max-concurrent-sessions": policy.Vip1MaxConcurrent},
	})
}

// PutRoutingCapacity atomically updates all four bounded channel settings.
// A partial update is deliberately rejected so the UI cannot show a mixture
// of old and new limits across replicas.
func (h *Handler) PutRoutingCapacity(c *gin.Context) {
	var body struct {
		UserLevelMatching *bool `json:"user-level-matching"`
		Vip2              struct {
			NewSessionsPerHour    *int `json:"new-sessions-per-hour"`
			MaxConcurrentSessions *int `json:"max-concurrent-sessions"`
		} `json:"vip2"`
		Vip1 struct {
			NewSessionsPerHour    *int `json:"new-sessions-per-hour"`
			MaxConcurrentSessions *int `json:"max-concurrent-sessions"`
		} `json:"vip1"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Vip2.NewSessionsPerHour == nil || body.Vip2.MaxConcurrentSessions == nil || body.Vip1.NewSessionsPerHour == nil || body.Vip1.MaxConcurrentSessions == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "all four capacity values are required"})
		return
	}
	values := []*int{body.Vip2.NewSessionsPerHour, body.Vip2.MaxConcurrentSessions, body.Vip1.NewSessionsPerHour, body.Vip1.MaxConcurrentSessions}
	for _, value := range values {
		if *value <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "capacity values must be positive"})
			return
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	candidate := *h.cfg
	before := h.cfg.Routing
	candidate.Routing.Vip2NewSessionsPerHour = *body.Vip2.NewSessionsPerHour
	candidate.Routing.Vip2MaxConcurrentSessions = *body.Vip2.MaxConcurrentSessions
	candidate.Routing.Vip1NewSessionsPerHour = *body.Vip1.NewSessionsPerHour
	candidate.Routing.Vip1MaxConcurrentSessions = *body.Vip1.MaxConcurrentSessions
	if body.UserLevelMatching != nil {
		candidate.Routing.UserLevelMatching = *body.UserLevelMatching
	}
	policy := coreauth.AdmissionConfig{Vip2NewSessionsPerHour: *body.Vip2.NewSessionsPerHour, Vip1NewSessionsPerHour: *body.Vip1.NewSessionsPerHour, Vip2MaxConcurrent: *body.Vip2.MaxConcurrentSessions, Vip1MaxConcurrent: *body.Vip1.MaxConcurrentSessions}
	if err := config.SaveConfigPreserveComments(h.configFilePath, &candidate); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to persist routing capacity"})
		return
	}
	if h.authManager != nil {
		if err := h.authManager.SetAdmissionPolicy(policy, candidate.Routing.UserLevelMatching); err != nil {
			if restoreErr := config.SaveConfigPreserveComments(h.configFilePath, h.cfg); restoreErr != nil {
				log.WithError(restoreErr).Error("routing_capacity_file_restore_failed")
			}
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "routing policy was not activated"})
			return
		}
	}
	h.cfg.Routing = candidate.Routing
	version := coreauth.AdmissionPolicyVersion(policy, candidate.Routing.UserLevelMatching)
	log.WithFields(log.Fields{"event": "routing_capacity_changed", "operator": c.GetString("answer_user_id"), "before": before, "after": candidate.Routing, "policy_version": version}).Info("routing capacity updated")
	c.JSON(http.StatusOK, gin.H{"status": "ok", "policy-version": version, "effective": true})
}

// GetRoutingPools returns the configured per-card-pool overrides. Pool names
// are normalized to lower case by the config loader; the global routing fields
// remain the fallback for pools that are not listed here.
func (h *Handler) GetRoutingPools(c *gin.Context) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.cfg == nil {
		c.JSON(http.StatusOK, gin.H{"pools": gin.H{}})
		return
	}
	pools := make(map[string]config.RoutingPoolConfig, len(h.cfg.Routing.Pools))
	for name, pool := range h.cfg.Routing.Pools {
		pools[strings.ToLower(strings.TrimSpace(name))] = pool
	}
	c.JSON(http.StatusOK, gin.H{"pools": pools, "pool-names": h.cfg.Routing.PoolNames()})
}

// PutRoutingPools replaces the complete set of per-card-pool overrides in one
// atomic update. A complete replacement avoids stale settings surviving after
// an operator removes a pool from the UI.
func (h *Handler) PutRoutingPools(c *gin.Context) {
	var body struct {
		Pools map[string]config.RoutingPoolConfig `json:"pools"`
	}
	if err := c.ShouldBindJSON(&body); err != nil || body.Pools == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "pools map is required"})
		return
	}
	normalized := make(map[string]config.RoutingPoolConfig, len(body.Pools))
	for name, pool := range body.Pools {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "pool names must not be empty"})
			return
		}
		if pool.Strategy != "" {
			strategy, ok := normalizeRoutingStrategy(pool.Strategy)
			if !ok {
				c.JSON(http.StatusBadRequest, gin.H{"error": "invalid pool strategy"})
				return
			}
			pool.Strategy = strategy
		}
		for field, value := range map[string]int{
			"vip2-new-sessions-per-hour":   pool.Vip2NewSessionsPerHour,
			"vip1-new-sessions-per-hour":   pool.Vip1NewSessionsPerHour,
			"vip2-max-concurrent-sessions": pool.Vip2MaxConcurrentSessions,
			"vip1-max-concurrent-sessions": pool.Vip1MaxConcurrentSessions,
		} {
			if value < 0 {
				c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("pool %s %s must not be negative", name, field)})
				return
			}
		}
		if _, exists := normalized[name]; exists {
			c.JSON(http.StatusBadRequest, gin.H{"error": "duplicate pool names after normalization"})
			return
		}
		normalized[name] = pool
	}

	h.mu.Lock()
	defer h.mu.Unlock()
	candidate := *h.cfg
	candidate.Routing.Pools = normalized
	if err := candidate.Routing.ValidateUserLevelCapacity(); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := config.SaveConfigPreserveComments(h.configFilePath, &candidate); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to persist routing pools"})
		return
	}
	h.cfg.Routing = candidate.Routing
	snapshot := h.reloadSnapshotConfigLocked()
	c.JSON(http.StatusOK, gin.H{"status": "ok", "pool-names": candidate.Routing.PoolNames()})
	var reqCtx context.Context
	if c != nil && c.Request != nil {
		reqCtx = c.Request.Context()
	}
	h.reloadConfigAfterManagementSaveAsync(reqCtx, snapshot)
}

// Proxy URL
func (h *Handler) GetProxyURL(c *gin.Context) { c.JSON(200, gin.H{"proxy-url": h.cfg.ProxyURL}) }
func (h *Handler) PutProxyURL(c *gin.Context) {
	h.updateStringField(c, func(v string) { h.cfg.ProxyURL = v })
}
func (h *Handler) DeleteProxyURL(c *gin.Context) {
	h.cfg.ProxyURL = ""
	h.persist(c)
}
