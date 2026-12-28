package operation_setting

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

const GPTNativeDualOptionKey = "context_summary.gpt_native_dual_enabled"

func init() {
	config.GlobalConfig.Register("context_summary", &struct {
		GPTNativeDualEnabled bool `json:"gpt_native_dual_enabled"`
	}{GPTNativeDualEnabled: true})
}

// IsGPTNativeDualEnabled controls only the optional GPT native companion.
// Universal summaries remain enabled independently, and disabling the companion
// does not delete retained checkpoints. Read the live option under the same lock
// used by option updates instead of racing on the reflection-backed config.
func IsGPTNativeDualEnabled() bool {
	common.OptionMapRWMutex.RLock()
	value, exists := common.OptionMap[GPTNativeDualOptionKey]
	common.OptionMapRWMutex.RUnlock()
	return !exists || value != "false"
}
