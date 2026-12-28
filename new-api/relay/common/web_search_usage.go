package common

import (
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/serverweb"
)

// RecordNativeWebSearch counts actual provider executions, never declarations.
// Local serverweb HTTP searches do not incur an upstream native-tool fee.
func RecordNativeWebSearch(info *RelayInfo, count int) {
	if info == nil || count <= 0 {
		return
	}
	if info.ResponsesUsageInfo == nil {
		info.ResponsesUsageInfo = &ResponsesUsageInfo{}
	}
	if info.ResponsesUsageInfo.BuiltInTools == nil {
		info.ResponsesUsageInfo.BuiltInTools = map[string]*BuildInToolInfo{}
	}
	tools := info.ResponsesUsageInfo.BuiltInTools
	key := "web_search"
	for _, alias := range []string{"web_search", "web_search_preview", "web_search_2025_08_26", "web_search_preview_2025_03_11"} {
		if tools[alias] != nil {
			key = alias
			break
		}
	}
	if tools[key] == nil {
		tools[key] = &BuildInToolInfo{ToolName: key}
	}
	if count > 2147483647-tools[key].CallCount {
		tools[key].CallCount = 2147483647
	} else {
		tools[key].CallCount += count
	}
}

// NativeWebSearchCounter deduplicates output_item.done and terminal snapshots.
type NativeWebSearchCounter map[string]bool

func (seen NativeWebSearchCounter) Observe(info *RelayInfo, item dto.ResponsesOutput, fallback string) {
	if item.Type != "web_search_call" || item.Status != "completed" {
		return
	}
	key := item.ID
	if key == "" {
		key = fallback
	}
	if key == "" {
		return
	}
	if seen[key] {
		return
	}
	seen[key] = true
	RecordNativeWebSearch(info, 1)
}

func WebSearchPriceKey(toolType string) string {
	if !serverweb.Native(toolType) {
		return ""
	}
	if toolType == "web_search_preview" || toolType == "web_search_preview_2025_03_11" {
		return "web_search_preview"
	}
	return "web_search"
}
