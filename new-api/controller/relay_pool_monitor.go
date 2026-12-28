package controller

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func relayPoolAutoDisableReason(group string, health relayPoolHealth) string {
	if group == "default" {
		return ""
	}
	if health.Total == 0 {
		return "empty_pool"
	}
	// A versioned, per-card window prevents old upstreams or idle cards from
	// being mistaken for six failed attempts on every card.
	if health.RequestWindowSeconds == 600 && health.Total > 0 &&
		health.ZeroSuccessCardsLastTenMinutes == health.Total {
		return "all_cards_failed_10m"
	}
	return ""
}

func checkRelayPools(ctx context.Context) {
	catalog, err := model.GetEnabledModelPoolCatalog()
	if err != nil {
		common.SysError(fmt.Sprintf("relay pool catalog failed: %v", err))
		return
	}
	for _, pool := range relayPoolsForCatalog(catalog) {
		if pool.Group == "default" || model.IsVirtualRelayPool(pool.Group) || model.RelayPoolDisabledReason(pool.Group) != "" {
			continue
		}
		health, configured, err := fetchRelayPoolHealth(ctx, pool.Group)
		// A failed inventory request is never an empty inventory.
		if err != nil || !configured || health.UpdatedAt.IsZero() || time.Since(health.UpdatedAt) > 90*time.Second {
			continue
		}
		reason := relayPoolAutoDisableReason(pool.Group, health)
		if reason == "" {
			continue
		}
		if err := model.UpdateOptionsBulk(map[string]string{model.RelayPoolAutoDisabledPrefix + pool.Group: reason}); err != nil {
			common.SysError(fmt.Sprintf("relay pool stop persistence failed group=%s: %v", pool.Group, err))
			continue
		}
		common.SysLog(fmt.Sprintf("relay pool automatically disabled group=%s reason=%s", pool.Group, reason))
	}
}

// RunRelayPoolHealthMonitor checks without requiring anyone to open the UI.
func RunRelayPoolHealthMonitor(ctx context.Context) {
	// Independent five-minute aggregation; page requests cannot start it.
	go model.RunModelStatusAggregation(ctx)
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		checkRelayPools(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// UpdateRelayPoolMetadata is an administrator-only editor for name,
// description and state. Explicitly enabling a pool clears its safety stop.
func UpdateRelayPoolMetadata(c *gin.Context) {
	group := c.Param("group")
	catalog, catalogErr := model.GetEnabledModelPoolCatalog()
	if catalogErr != nil {
		writeRelayPoolError(c, catalogErr)
		return
	}
	supported := slices.ContainsFunc(relayPoolsForCatalog(catalog), func(pool relayPoolDefinition) bool { return pool.Group == group })
	if !supported {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "unsupported relay pool"})
		return
	}
	var entry model.RelayPoolMetadataEntry
	if err := c.ShouldBindJSON(&entry); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid pool metadata"})
		return
	}
	metadata := model.RelayPoolMetadata()
	metadata[group] = entry
	raw, err := common.Marshal(metadata)
	if err != nil {
		writeRelayPoolError(c, err)
		return
	}
	values := map[string]string{"RelayPoolMetadata": string(raw)}
	if entry.Enabled != nil && *entry.Enabled {
		values[model.RelayPoolAutoDisabledPrefix+group] = ""
	}
	if err := model.UpdateOptionsBulk(values); err != nil {
		writeRelayPoolError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": entry})
}
