package relay

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// Non-native full-history compaction needs an ordinary signed parent for both
// first plaintext and authenticated carried history with a current suffix.
// Reuse the request-local proof only after history admission; neither an archive
// header nor a packet alone grants access. Common-only and native paths retain
// their separate contracts.
func bindClientNonNativeCompactionAdmission(c *gin.Context, request dto.Request, selectedModel string) {
	state := clientHistoryState(c)
	compact, ok := request.(*dto.OpenAIResponsesCompactionRequest)
	if c == nil || c.Request == nil || !ok || compact == nil || compact.PreviousResponseID != "" || !contextcompact.SupportsModel(selectedModel) ||
		c.Request.Method != http.MethodPost || c.Request.URL.Path != "/v1/responses/compact" ||
		c.GetBool(contextCompactionPrivateRound) || c.GetBool(contextCompactionNativeRound) ||
		len(c.Request.Header.Values(clientCommonOnlyHeader)) != 0 || state == nil || state.optional || state.err != nil ||
		state.ownerID <= 0 || state.sessionID == "" || state.epoch <= 0 || len(state.original) != 64 {
		return
	}
	owner, session, epoch, digest := state.ownerID, state.sessionID, state.epoch, state.original
	bootstrap := state.bootstrap
	requestModel := compact.Model
	publicModel := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
	if publicModel == "" {
		publicModel = compact.Model
	}
	service.BindClientCommonOnlyAdmission(c, owner, session, publicModel, digest, func(current *gin.Context, info *relaycommon.RelayInfo) error {
		admitted := clientHistoryState(current)
		currentRequest, validRequest := info.Request.(*dto.OpenAIResponsesCompactionRequest)
		if admitted == nil || admitted != state || admitted.bootstrap != bootstrap || admitted.optional || admitted.err != nil ||
			admitted.ownerID != owner || admitted.sessionID != session || admitted.epoch != epoch || admitted.original != digest ||
			contextSummarySessionID(current) != session || len(current.Request.Header.Values(clientCommonOnlyHeader)) != 0 ||
			!validRequest || currentRequest == nil || currentRequest.Model != requestModel || currentRequest.PreviousResponseID != "" {
			return contextcompact.ErrClientCycleConflict
		}
		// Reuse the same request-bound source and current metadata validation as
		// normal client-history admission, including revoke/epoch/cancellation.
		handled, err := admitClientHistoryInput(current, owner, clientHistoryInput(info.Request))
		if err != nil {
			return err
		}
		if !handled || clientHistoryState(current) != state || state.err != nil {
			return contextcompact.ErrClientCycleConflict
		}
		return nil
	})
}
