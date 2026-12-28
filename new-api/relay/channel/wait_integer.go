package channel

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/pkg/levelwire"
	"github.com/QuantumNous/new-api/pkg/requesttrace"
	"github.com/QuantumNous/new-api/pkg/waitcompat"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/constant"
	"github.com/gin-gonic/gin"
)

func waitRequestEligible(c *gin.Context, info *relaycommon.RelayInfo) bool {
	return c != nil && c.Request != nil && c.Request.URL != nil && info != nil &&
		waitcompat.Matches(c.Request.Context(), info.UserId) && c.Request.Method == http.MethodPost &&
		c.Request.URL.Path == "/v1/responses" && info.RelayMode == constant.RelayModeResponses &&
		!c.GetBool("context_compaction_private_round") && !c.GetBool("context_compaction_native_round")
}

// ProjectWaitRequest owns only the ordinary canonical Responses delivery view,
// before any adaptor flattens tool declarations. It never modifies BodyStorage.
// CPA receives no normal-view opt-in; the assistant raw view has a separate
// signed-path scope below and is independently derived by that handoff owner.
func ProjectWaitRequest(c *gin.Context, info *relaycommon.RelayInfo, original []byte) []byte {
	if !waitRequestEligible(c, info) {
		return original
	}
	projected := waitcompat.ProjectWaitRequest(original)
	plan, strict := waitcompat.CaptureRequestPlan(c.Request.Context(), info.UserId, original)
	c.Set(waitFinalPlanKey, &waitFinalPlan{info: info, plan: plan, reason: strict.Reason, format: waitcompat.WireResponses})
	before, after := sha256.Sum256(original), sha256.Sum256(projected.Body)
	requesttrace.Get(c.Request.Context()).Event("wait_integer_request_projection", map[string]any{
		"owner": "newapi_normal", "direction": "request", "schema_accepted": projected.Accepted,
		"reason": projected.Reason, "changed": projected.Changed,
		"source_sha256": hex.EncodeToString(before[:]), "projected_sha256": hex.EncodeToString(after[:]),
		"declarations": projected.Declarations, "fields": projected.Fields,
	})
	return projected.Body
}

func applyWaitRequestTransport(c *gin.Context, info *relaycommon.RelayInfo, req *http.Request) error {
	waitcompat.Clear(req.Header)
	if !waitRequestEligible(c, info) || req.URL == nil || !isInternalCLIProxyTarget(req.URL.String()) ||
		!isServerAssistantRawEnvelopeRequest(req) {
		return nil
	}
	if req.Method != http.MethodPost || (req.URL.Path != "/v1/server-assistant/responses" && req.URL.Path != "/v1/server-assistant/chat/completions") {
		return errors.New("wait_integer_raw_target_invalid")
	}
	if req.Header.Get("X-Answer-Level-Method") != req.Method || req.Header.Get("X-Answer-Level-Path") != req.URL.EscapedPath() {
		return errors.New("wait_integer_request_identity_target_invalid")
	}
	key, err := levelwire.LoadKey()
	if err != nil {
		return err
	}
	return waitcompat.Sign(req.Header, key, info.UserId, time.Now())
}
