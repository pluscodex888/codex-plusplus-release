package openai

import (
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

func logOpenAIConversionTrace(c *gin.Context, stage string, info *relaycommon.RelayInfo, direction string, sequence int, event string, before, after []byte, conversionErr error) {
	if event != "" {
		stage += "." + event
	}
	// Keep the helper's existing metadata path and model selection, while
	// including the exact SSE sequence in every stream record.
	relaycommon.LogConversionTrace(c, stage, info, direction, sequence, before, after, conversionErr)
}
