package model

import (
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

// VirtualRelayPoolGroup is the billing/display owner for enabled channel
// models that have no ability row in any configured pool. It is deliberately
// outside the user group namespace so it cannot grant API-key permissions.
const VirtualRelayPoolGroup = constant.VirtualRelayPoolGroup

const VirtualRelayPoolName = "AI Channel Pool"

func IsVirtualRelayPool(group string) bool {
	return strings.TrimSpace(group) == VirtualRelayPoolGroup
}

// RelayPoolRatioForModel returns the effective billing multiplier for a
// pool/model pair. GPT models served by the virtual channel pool use the
// configured default-group multiplier; other virtual-pool models retain the
// virtual pool's neutral multiplier.
func RelayPoolRatioForModel(group, modelName string) float64 {
	if IsVirtualRelayPool(group) && ratio_setting.IsGPTModel(modelName) {
		return ratio_setting.GetGroupRatio("default")
	}
	return ratio_setting.GetGroupRatio(group)
}

// BillingGroupsForModel is the single projection used when materializing
// channel abilities. Provider-only models cannot inherit legacy pool groups.
func (channel *Channel) BillingGroupsForModel(modelName string, fallback []string) []string {
	settings := channel.GetOtherSettings()
	modelName = strings.TrimSpace(modelName)
	// Billing follows the same one-hop channel mapping as the actual request.
	// A configured alias may be absent from the upstream model list.
	var mapping map[string]string
	if common.UnmarshalJsonStr(channel.GetModelMapping(), &mapping) == nil {
		if target := strings.TrimSpace(mapping[modelName]); target != "" {
			if len(settings.UpstreamModelBillingPools[target]) > 0 || settings.UpstreamModelBillingSources[target] == "ai_provider" {
				modelName = target
			}
		}
	}
	if settings.UpstreamModelBillingSources[modelName] == "ai_provider" {
		return []string{VirtualRelayPoolGroup}
	}
	if groups := settings.UpstreamModelBillingPools[modelName]; len(groups) > 0 {
		return groups
	}
	return fallback
}

// Each pool/model has its own option so simultaneous edits cannot replace
// another model's policy. Missing options preserve existing availability.
func RelayPoolModelOptionKey(group, modelName string) string {
	return fmt.Sprintf("RelayPoolModelDisabled:%x", sha256.Sum256([]byte(group+"\x00"+modelName)))
}

func RelayPoolModelDisabled(group, modelName string) bool {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return common.OptionMap[RelayPoolModelOptionKey(group, modelName)] == "true" ||
		common.OptionMap[RelayPoolModelOptionKey(group, ratio_setting.FormatMatchingModelName(modelName))] == "true"
}

func FilterRelayPoolModels(group string, models []string) []string {
	visible := make([]string, 0, len(models))
	for _, name := range models {
		if RelayPoolModelBelongsToDisplayPool(group, name) && !RelayPoolModelDisabled(group, name) {
			visible = append(visible, name)
		}
	}
	return visible
}

// RelayPoolModelBelongsToDisplayPool is kept as a compatibility seam for old
// callers. Card-pool membership is no longer a model-family or API-key filter:
// every enabled model is returned, and the per-pool enabled flag is exposed as
// metadata. The global model directory and request routing never call this as
// an authorization check.
func RelayPoolModelBelongsToDisplayPool(group, modelName string) bool {
	return strings.TrimSpace(modelName) != ""
}

type RelayPoolMetadataEntry struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Enabled     *bool  `json:"enabled,omitempty"`
}

func RelayPoolMetadata() map[string]RelayPoolMetadataEntry {
	common.OptionMapRWMutex.RLock()
	raw := common.OptionMap["RelayPoolMetadata"]
	common.OptionMapRWMutex.RUnlock()
	result := make(map[string]RelayPoolMetadataEntry)
	if strings.TrimSpace(raw) != "" {
		_ = common.UnmarshalJsonStr(raw, &result)
	}
	if result == nil {
		result = make(map[string]RelayPoolMetadataEntry)
	}
	return result
}

const RelayPoolAutoDisabledPrefix = "RelayPoolAutoDisabled:"

// RelayPoolDisabledReason is shared by selection, status and request routing.
// Automatic stops never apply to the default fallback pool.
func RelayPoolDisabledReason(group string) string {
	if entry := RelayPoolMetadata()[group]; entry.Enabled != nil && !*entry.Enabled {
		return "admin_disabled"
	}
	if group == "default" || group == "" {
		return ""
	}
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return common.OptionMap[RelayPoolAutoDisabledPrefix+group]
}
