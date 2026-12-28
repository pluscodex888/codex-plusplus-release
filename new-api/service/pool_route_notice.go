package service

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// Display metadata comes from the authenticated managed route, cross-checked
// against the billing grant. Model text, caller headers and provider model
// self-identification are never routing authority.
type poolRouteNotice struct {
	Version        int    `json:"version"`
	RequestID      string `json:"request_id"`
	RequestedModel string `json:"requested_model"`
	ActualModel    string `json:"actual_model"`
	StageIndex     int    `json:"stage_index"`
	Kind           string `json:"kind"`
	Reason         string `json:"reason"`
	RetryAt        int64  `json:"retry_at"`
}

func verifiedPoolRouteNotice(raw string, request model.PoolStageRequest, stage model.PoolBillingStage, now int64) (poolRouteNotice, bool) {
	var n poolRouteNotice
	if len(raw) > 8192 {
		return n, false
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || json.Unmarshal(data, &n) != nil || n.Version != 1 || n.RequestID != request.RequestID || n.RequestedModel != request.RequestedModel || n.ActualModel != stage.ActualModel || n.StageIndex != stage.StageIndex {
		return n, false
	}
	if n.Kind != "original" && n.Kind != "fallback" && n.Kind != "configured_prepend" && n.Kind != "configured_entry" {
		return n, false
	}
	switch n.Reason {
	case "", "rate_limit", "upstream_failure", "channel_unavailable", "configured_order":
	default:
		return n, false
	}
	if n.RetryAt < 0 || n.RetryAt > now+int64(PoolSessionFallbackDuration/time.Second) {
		return n, false
	}
	return n, true
}
func publishPoolRouteNotice(c *gin.Context, info *relaycommon.RelayInfo, response *http.Response, request model.PoolStageRequest, stage model.PoolBillingStage) {
	raw := response.Header.Get("X-Aiopentool-Route-Notice")
	response.Header.Del("X-Aiopentool-Route-Notice")
	n, ok := verifiedPoolRouteNotice(raw, request, stage, time.Now().Unix())
	if !ok {
		return
	} // older CPA stays compatible; never manufacture a fallback.
	c.Header("X-CodexPP-Requested-Model", n.RequestedModel)
	c.Header("X-CodexPP-Actual-Model", n.ActualModel)
	// Opt-in SSE survives the encrypted bridge which does not forward arbitrary
	// HTTP headers. It is status data, not assistant text or conversation history.
	if info.IsStream && c.GetBool("codexpp_smart_stream") {
		c.Header("Content-Type", "text/event-stream; charset=utf-8")
		data, _ := json.Marshal(struct {
			Type string `json:"type"`
			poolRouteNotice
		}{"codexpp.model_route.v1", n})
		_, _ = fmt.Fprintf(c.Writer, "event: codexpp.model_route.v1\ndata: %s\n\n", data)
		c.Writer.Flush()
	}
}
