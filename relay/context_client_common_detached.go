package relay

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/gin-gonic/gin"
)

const clientCommonAcceptHeader = "X-AiOpenTool-Client-Common-Accept"

// Negotiates the packet receipt/common-only recovery transport. Compaction
// still waits for both lane outcomes; this header no longer defers common work.
// It never changes authorization scope or makes common success mandatory.
func clientHistoryDetachedCommon(c *gin.Context) bool {
	if c == nil || c.Request == nil {
		return false
	}
	values := c.Request.Header.Values(clientCommonAcceptHeader)
	return len(values) == 1 && values[0] == "v1"
}

// This receipt belongs to a generated, authenticated packet. Inline responses
// carry it in the successful terminal because SSE headers may already be sent.
// It neither asserts client persistence nor permits replay of a paid call.
func clientHistoryDeliveryReceipt(cycle contextcompact.ClientCycle, packet contextcompact.Object) json.RawMessage {
	sealed, ok := packet["encrypted_content"].(string)
	if !ok || !contextcompact.IsClientCycle(packet) || cycle.Validate() != nil {
		return nil
	}
	raw, err := common.Marshal(map[string]any{
		"version": 1, "cycle": cycle.ID, "commonStatus": cycle.Common.Status,
		"nativeStatus": cycle.Native.Status, "commit": "uncommitted",
		"baseSha256": "", "packetSha256": model.PoolStageDigest([]byte(sealed)), "operation": 0,
	})
	if err != nil {
		return nil
	}
	return raw
}
