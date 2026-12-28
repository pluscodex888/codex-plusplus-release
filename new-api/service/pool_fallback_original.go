package service

import (
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// CapturePoolFallbackOriginalRequest preserves the authenticated ordinary
// request identity before a legacy GPT route is replaced with a managed model.
// raw is read by the server from its body storage, never from a client digest.
// Capturing a digest neither admits a request nor reserves quota.
func CapturePoolFallbackOriginalRequest(c *gin.Context, raw []byte) {
	if c.GetString(poolOriginalDigestKey) == "" {
		c.Set(poolOriginalDigestKey, model.PoolStageDigest(raw))
	}
}
