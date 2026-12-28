package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type relayPoolDefinition struct {
	Group string
	Name  string
}

var userRelayPools = []relayPoolDefinition{
	{Group: "default", Name: "Pro20 Pool"},
	{Group: "welfare", Name: "Grok Pool"},
	{Group: "gemini-3.1", Name: "Gemini 3.1 Pool"},
	{Group: model.VirtualRelayPoolGroup, Name: model.VirtualRelayPoolName},
}

func relayPoolsForCatalog(catalog []model.ModelPoolCatalogEntry) []relayPoolDefinition {
	result := append([]relayPoolDefinition(nil), userRelayPools...)
	seen := make(map[string]struct{}, len(result))
	for _, pool := range result {
		seen[pool.Group] = struct{}{}
	}
	groups := make(map[string]struct{})
	for _, entry := range catalog {
		for _, group := range entry.Pools {
			groups[group] = struct{}{}
		}
	}
	additional := make([]string, 0, len(groups))
	for group := range groups {
		if _, exists := seen[group]; !exists {
			additional = append(additional, group)
		}
	}
	sort.Strings(additional)
	for _, group := range additional {
		result = append(result, relayPoolDefinition{Group: group, Name: group})
	}
	return result
}

func relayPoolSignal(available, total int) int {
	if total <= 0 || available <= 0 {
		return 0
	}
	level := int((float64(available)/float64(total))*6 + 0.5)
	if level < 1 {
		level = 1
	}
	if level > 6 {
		level = 6
	}
	return level
}

func relayPoolHasCapacity(channelCount int64, health relayPoolHealth, healthConfigured bool) bool {
	if healthConfigured {
		return health.Available > 0
	}
	return channelCount > 0
}

func relayPoolQuality(health relayPoolHealth, available bool) float64 {
	if !available {
		return 0
	}
	successes, failures := health.SuccessesLastMinute, health.FailuresLastMinute
	if health.RequestWindowSeconds == 600 {
		successes, failures = health.SuccessesLastTenMinutes, health.FailuresLastTenMinutes
	}
	if successes+failures == 0 {
		return 1
	}
	return float64(successes) / float64(successes+failures)
}

func relayPoolCapacity(ctx context.Context, group string, channelCount int64) (bool, relayPoolHealth, bool) {
	health, configured, err := fetchRelayPoolHealth(ctx, group)
	if err != nil {
		// The database-backed channel count remains a valid fallback when the
		// optional CLI card health endpoint is temporarily unavailable.
		return channelCount > 0, health, configured
	}
	return relayPoolHasCapacity(channelCount, health, configured), health, configured
}

func GetUserRelayPoolOptions(c *gin.Context) {
	if c.Query("view") == "model-status" {
		GetModelStatus(c)
		return
	}
	user := &model.User{}
	if err := model.DB.First(user, "id = ?", c.GetInt("id")).Error; err != nil {
		writeRelayPoolError(c, err)
		return
	}
	currentGroup := ""
	managedTokenReady := false
	if _, err := model.GetAnswerManagedToken(user.Id); err == nil {
		managedTokenReady = true
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		writeRelayPoolError(c, err)
		return
	}
	common.SysLog(fmt.Sprintf("relay pool options trace user_id=%d user_group=%q token_group=%q managed_token_ready=%t", user.Id, user.Group, currentGroup, managedTokenReady))
	metadata := model.RelayPoolMetadata()
	catalog, catalogErr := model.GetEnabledModelPoolCatalog()
	if catalogErr != nil {
		writeRelayPoolError(c, catalogErr)
		return
	}
	poolDefinitions := relayPoolsForCatalog(catalog)
	pools := make([]gin.H, 0, len(poolDefinitions))
	for _, pool := range poolDefinitions {
		channelCount, countErr := model.CountEnabledChannelsForGroup(pool.Group)
		if countErr != nil {
			writeRelayPoolError(c, countErr)
			return
		}
		available, health, healthConfigured := relayPoolCapacity(c.Request.Context(), pool.Group, channelCount)
		var availableChannels any = channelCount
		if healthConfigured {
			// CLI health is the authoritative card count when configured. The
			// New API channel is only a routing entry and must not be counted as
			// an additional card in the pool switch UI.
			availableChannels = int64(health.Available)
			if health.UpdatedAt.IsZero() {
				availableChannels = nil
			}
		}
		poolMeta := metadata[pool.Group]
		poolName := pool.Name
		if strings.TrimSpace(poolMeta.Name) != "" {
			poolName = strings.TrimSpace(poolMeta.Name)
		}
		poolModels := make([]gin.H, 0)
		for _, entry := range catalog {
			if !slices.Contains(entry.Pools, pool.Group) {
				continue
			}
			if !model.RelayPoolModelBelongsToDisplayPool(pool.Group, entry.Model) {
				continue
			}
			poolModels = append(poolModels, gin.H{
				"model":   entry.Model,
				"ratio":   entry.PoolRatios[pool.Group],
				"enabled": entry.PoolEnabled[pool.Group],
			})
		}
		disabledReason := model.RelayPoolDisabledReason(pool.Group)
		enabled := disabledReason == ""
		if !enabled {
			available = false
		}
		var qualityRate any
		signal := 0
		if !healthConfigured || !health.UpdatedAt.IsZero() || !enabled {
			rate := relayPoolQuality(health, available)
			qualityRate = rate
			signal = relayPoolSignal(int(rate*10000), 10000)
		}
		var successRate *float64
		if enabled && healthConfigured && !health.UpdatedAt.IsZero() {
			rate := health.SuccessRateLastMinute
			if health.SuccessesLastMinute+health.FailuresLastMinute == 0 && available {
				rate = 1
			}
			successRate = &rate
		}
		poolRatio := ratio_setting.GetGroupRatio(pool.Group)
		if model.IsVirtualRelayPool(pool.Group) {
			poolRatio = 1
		}
		pools = append(pools, gin.H{
			"group": pool.Group, "name": poolName, "description": poolMeta.Description,
			"ratio":                    poolRatio,
			"models":                   poolModels,
			"available":                available,
			"enabled":                  enabled,
			"disabled_reason":          disabledReason,
			"quality":                  signal,
			"quality_success_rate":     qualityRate,
			"quality_window_seconds":   health.RequestWindowSeconds,
			"signal":                   signal,
			"successes_last_minute":    health.SuccessesLastMinute,
			"failures_last_minute":     health.FailuresLastMinute,
			"success_rate_last_minute": successRate,
			"enabled_channels":         channelCount,
			"available_channels":       availableChannels,
			"cli_available_cards":      health.Available,
			"cli_health_configured":    healthConfigured,
		})
	}
	common.SysLog(fmt.Sprintf("relay pool options response user_id=%d current_group=%q pools=%q", user.Id, currentGroup, relayPoolGroupNames(pools)))
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": gin.H{
		"current_group": currentGroup, "managed_token_ready": managedTokenReady, "pools": pools,
		"switchable": false,
	}})
}

func SwitchUserRelayPool(c *gin.Context) {
	// Pool selection is no longer a user/API-key operation. Keep this route for
	// old clients so they receive an explicit migration response instead of
	// silently mutating token routing state.
	c.Header("Allow", "GET")
	c.JSON(http.StatusGone, gin.H{
		"success": false,
		"code":    "relay_pool_switch_removed",
		"message": "relay pools are display and billing metadata; channel selection is automatic",
	})
}

func relayPoolGroupNames(pools []gin.H) []string {
	groups := make([]string, 0, len(pools))
	for _, pool := range pools {
		if group, ok := pool["group"].(string); ok {
			groups = append(groups, group)
		}
	}
	return groups
}

func writeRelayPoolError(c *gin.Context, err error) {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "managed relay token not found"})
		return
	}
	if err != nil && strings.Contains(err.Error(), "only Answer") {
		c.JSON(http.StatusForbidden, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "relay pool service is temporarily unavailable"})
}
