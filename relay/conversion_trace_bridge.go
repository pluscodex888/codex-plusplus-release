package relay

import (
	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/gin-gonic/gin"
)

// logConversionTrace keeps the shared handlers concise while attaching only
// routing metadata. The trace helper owns payload credential filtering.
func logConversionTrace(c *gin.Context, stage string, info *relaycommon.RelayInfo, direction string, sequence int, before, after []byte, conversionErr error) {
	relaycommon.LogConversionTrace(c, stage, info, direction, sequence, before, after, conversionErr)
}
