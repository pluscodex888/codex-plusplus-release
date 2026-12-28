package relay

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// A logical model is not the physical destination behind CPA. Only an upgraded,
// explicitly pinned Responses receiver may defer these history adaptations.
// It receives the original input and decides separately for each actual target.
func nativeHistoryGapCPARoute(c *gin.Context, info *relaycommon.RelayInfo) (internal, enabled bool) {
	if c == nil || info == nil || info.ChannelMeta == nil || info.ApiType != constant.APITypeOpenAI ||
		info.RelayMode != relayconstant.RelayModeResponses || thirdPartyGLMChannel(c, info) {
		return false, false
	}
	adaptor := requestAdaptor(c, info)
	if adaptor == nil {
		return false, false
	}
	adaptor.Init(info)
	target, err := adaptor.GetRequestURL(info)
	if err != nil {
		return false, false
	}
	return channel.NativeHistoryGapCPARoute(target, info)
}

func deferNativeHistoryToCPA(c *gin.Context, info *relaycommon.RelayInfo, body []byte) bool {
	if hasClientOwnedCompaction(body) {
		return false
	}
	input := gjson.GetBytes(body, "input")
	if !input.IsArray() {
		return false
	}
	recognized := false
	for _, item := range input.Array() {
		recognized = recognized || responsescompat.RecognizedNativeHistoryGapItem([]byte(item.Raw))
	}
	if !recognized || c == nil || c.Request == nil {
		return false
	}
	// A prior desktop-import/degradation pass cannot silently convert a mixed
	// ingress into authorization for this separate native-only contract.
	if storage, err := common.GetBodyStorage(c); err == nil {
		if ingress, err := storage.Bytes(); err != nil || hasClientOwnedCompaction(ingress) {
			return false
		}
	}
	value, exists := c.Get(nativeGapContextKey)
	callback, ok := value.(func([]byte, http.Header, string, string) ([]byte, error))
	if !exists || !ok || callback == nil {
		return false
	}
	value, _ = c.Get(contextSummaryAdmissionKey)
	admission, ok := value.(*contextSummaryAdmission)
	if !ok || admission == nil || admission.snapshot == nil || admission.store == nil || admission.cipher == nil ||
		info == nil || admission.scope.OwnerUserID != info.UserId || admission.scope.SessionID != contextSummarySessionID(c) ||
		admission.epoch != admission.snapshot.LifecycleEpoch || admission.branch != contextSummaryBranch {
		return false
	}
	_, enabled := nativeHistoryGapCPARoute(c, info)
	return enabled
}

func expandDestinationContextCompaction(c *gin.Context, info *relaycommon.RelayInfo, body []byte) ([]byte, bool, error) {
	if deferNativeHistoryToCPA(c, info, body) {
		return body, false, nil
	}
	return expandContextCompaction(c, info.UserId, body, true)
}
