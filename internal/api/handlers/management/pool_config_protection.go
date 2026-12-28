package management

import (
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"gopkg.in/yaml.v3"
)

// protectPoolConfigurationLocked protects identities during legacy provider
// edits. It runs only on management writes, never on request selection paths.
// Existing installations without pool-routing retain their original behavior.
func (h *Handler) protectPoolConfigurationLocked(c *gin.Context) bool {
	if h.cfg == nil || h.cfg.PoolRouting == nil {
		return true
	}
	raw, err := os.ReadFile(h.configFilePath)
	var previous config.Config
	if err == nil {
		err = yaml.Unmarshal(raw, &previous)
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "pool_config_read_failed"})
		return false
	}
	candidate := h.cfg.CloneForRuntime()
	if err = preserveLegacyPoolConfiguration(&previous, candidate); err != nil {
		// Legacy handlers mutate h.cfg before calling persist. Restore the last
		// persisted state rather than leaving a rejected route active in memory.
		h.cfg.OpenAICompatibility = previous.OpenAICompatibility
		h.cfg.GeminiKey = previous.GeminiKey
		h.cfg.CodexKey = previous.CodexKey
		h.cfg.ClaudeKey = previous.ClaudeKey
		h.cfg.VertexCompatAPIKey = previous.VertexCompatAPIKey
		h.cfg.PoolRouting = previous.PoolRouting
		c.JSON(http.StatusConflict, gin.H{"error": "pool_configuration_conflict", "message": err.Error()})
		return false
	}
	*h.cfg = *candidate
	return true
}

func preserveLegacyPoolConfiguration(previous, next *config.Config) error {
	if previous == nil || next == nil {
		return fmt.Errorf("pool configuration unavailable")
	}
	if previous.PoolRouting != nil {
		if next.PoolRouting == nil {
			next.PoolRouting = previous.CloneForRuntime().PoolRouting
		} else if !poolRoutingEqual(next.PoolRouting, previous.PoolRouting) {
			return fmt.Errorf("edit pool-routing through its revision-checked endpoint")
		}
	} else if next.PoolRouting != nil {
		return fmt.Errorf("initialize pool-routing through its revision-checked endpoint")
	}
	if next.PoolRouting == nil {
		return nil
	}
	if err := config.PreservePoolProviderIDs(previous, next); err != nil {
		return err
	}
	// Legacy provider forms may omit this independent association. Restore it
	// using the retained channel ID, not a possibly reordered array position.
	for _, old := range previous.OpenAICompatibility {
		if old.GatewayFallbackProvider == "" {
			continue
		}
		if err := preservePoolFallbackTarget(previous, next, old.GatewayFallbackProvider); err != nil {
			return err
		}
		for i := range next.OpenAICompatibility {
			p := &next.OpenAICompatibility[i]
			if p.ProviderID == "" || p.ProviderID != old.ProviderID {
				continue
			}
			if p.GatewayFallbackProvider != "" && p.GatewayFallbackProvider != old.GatewayFallbackProvider {
				return fmt.Errorf("protected gateway fallback association cannot be changed by pool configuration")
			}
			p.GatewayFallbackProvider = old.GatewayFallbackProvider
		}
	}
	return config.EnsurePoolProviderIDs(next)
}

// The legacy executor resolves a fallback by name. Preserve both that name and
// its persistent identity so a rename, deletion or same-name replacement cannot
// turn an unchanged association string into a different or missing destination.
func preservePoolFallbackTarget(previous, next *config.Config, targetName string) error {
	targetName = strings.TrimSpace(targetName)
	var oldTarget *config.OpenAICompatibility
	for i := range previous.OpenAICompatibility {
		p := &previous.OpenAICompatibility[i]
		if p.Name != targetName {
			continue
		}
		if oldTarget != nil || p.ProviderID == "" {
			return fmt.Errorf("protected gateway fallback target identity is unavailable")
		}
		oldTarget = p
	}
	if oldTarget == nil {
		return fmt.Errorf("protected gateway fallback target identity is unavailable")
	}
	var matched bool
	for _, p := range next.OpenAICompatibility {
		if p.ProviderID == oldTarget.ProviderID {
			if p.Name != targetName {
				return fmt.Errorf("protected gateway fallback target cannot be renamed")
			}
			matched = true
		}
		if p.Name == targetName && p.ProviderID != oldTarget.ProviderID {
			return fmt.Errorf("protected gateway fallback target identity cannot be replaced")
		}
	}
	if !matched {
		return fmt.Errorf("protected gateway fallback target cannot be removed")
	}
	return nil
}
