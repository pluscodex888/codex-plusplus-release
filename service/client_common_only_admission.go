package service

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/gin-gonic/gin"
)

const clientCommonOnlyAdmissionKey = "client_common_only_authenticated_admission"

type clientCommonOnlyAdmission struct {
	ownerID                    int
	model, sessionID, inputSHA string
	requestScope               *gin.Context
	verify                     func(*gin.Context, *relaycommon.RelayInfo) error
}

// BindClientCommonOnlyAdmission is installed only after authenticated client
// history admission (AEAD or explicit first plaintext). It permits this /compact parent to acquire an
// ordinary model owner; it does not grant dispatch, pricing or model access.
// The reader callback rechecks its current immutable source and authorization
// after controller expansion. No request header or body can construct this type.
func BindClientCommonOnlyAdmission(c *gin.Context, ownerID int, sessionID, modelName, inputSHA string, verify func(*gin.Context, *relaycommon.RelayInfo) error) {
	if c == nil {
		return
	}
	c.Set(clientCommonOnlyAdmissionKey, clientCommonOnlyAdmission{ownerID: ownerID, sessionID: sessionID, model: modelName, inputSHA: inputSHA, requestScope: c, verify: verify})
}

func ClearClientCommonOnlyAdmission(c *gin.Context) {
	if c != nil {
		delete(c.Keys, clientCommonOnlyAdmissionKey)
	}
}

func clientCommonOnlyPoolAdmission(c *gin.Context, info *relaycommon.RelayInfo) bool {
	if c == nil || c.Request == nil || info == nil {
		return false
	}
	value, exists := c.Get(clientCommonOnlyAdmissionKey)
	intent, ok := value.(clientCommonOnlyAdmission)
	// The controller legitimately replaces *http.Request with WithContext.
	// Gin request scope remains stable, while Copy creates a distinct child.
	if !exists || !ok || intent.verify == nil || intent.requestScope != c || intent.ownerID <= 0 || intent.sessionID == "" || len(intent.inputSHA) != 64 ||
		info.UserId != intent.ownerID || common.GetContextKeyInt(c, constant.ContextKeyUserId) != intent.ownerID ||
		info.OriginModelName != intent.model || intent.model == "" ||
		c.Request.Method != http.MethodPost || c.Request.URL.Path != "/v1/responses/compact" || info.RequestURLPath != "/v1/responses/compact" ||
		info.RelayMode != relayconstant.RelayModeResponsesCompact || c.GetBool("context_compaction_private_round") || c.GetBool("context_compaction_native_round") {
		return false
	}
	return intent.verify(c, info) == nil
}
