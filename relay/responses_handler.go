package relay

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"

	"github.com/QuantumNous/new-api/common"
	appconstant "github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/QuantumNous/new-api/pkg/errorregression"
	"github.com/QuantumNous/new-api/pkg/glmbridge"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
	"github.com/QuantumNous/new-api/pkg/serverweb"
	"github.com/QuantumNous/new-api/relay/channel"
	"github.com/QuantumNous/new-api/relay/channel/xai"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func projectCodexCompactionInput(request *dto.OpenAIResponsesRequest) error {
	if request == nil || len(bytes.TrimSpace(request.Input)) == 0 {
		return nil
	}
	var input []contextcompact.Object
	if err := common.DecodeJsonStrict(request.Input, &input); err != nil {
		return fmt.Errorf("decode compaction input for Codex media projection: %w", err)
	}
	projected, err := contextcompact.ProjectCompactionInput(input)
	if err != nil {
		return fmt.Errorf("project compaction media for Codex: %w", err)
	}
	request.Input, err = common.Marshal(projected)
	if err != nil {
		return fmt.Errorf("encode projected Codex compaction input: %w", err)
	}
	return nil
}

// Missing local history is recoverable from the authenticated current input.
// Trim before returning the projection error so a stale/unavailable source
// cannot interrupt the user's turn or authorize a provider replay.
// A stored-format error is recoverable only after source authentication and
// digest validation; generic invalid input, foreign state and CAS stay errors.
func tryHistoryProjectionTrim(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, failure error) (bool, *types.NewAPIError) {
	recoverable := errors.Is(failure, responsescompat.ErrHistoryUnavailable) || errors.Is(failure, service.ErrContextSummaryStoredSourceFormat)
	if !recoverable || c == nil || c.Request == nil || c.Writer.Written() || c.Request.Context().Err() != nil || info == nil || request == nil || info.UserId <= 0 {
		return false, nil
	}
	key, err := model.GetOrCreateContextCompactionKey(c.Request.Context())
	if err != nil {
		return false, nil
	}
	// This outer request has not reached provider dispatch. A successful local
	// checkpoint bypasses the controller's failure-only refund; release only
	// that unissued reservation, never a prior attempt or a summary child.
	if info.Billing != nil && !c.GetBool(contextSummaryOuterUserDispatchKey) &&
		!c.GetBool(contextCompactionPrivateRound) && !c.GetBool(contextCompactionNativeRound) {
		info.Billing.Refund(c)
	}
	return true, publishTrimmedContext(c, info, request, key, nil, "context_compaction_history_unavailable", failure)
}

func ResponsesHelper(c *gin.Context, info *relaycommon.RelayInfo) (newAPIError *types.NewAPIError) {
	enterSummaryResponses(c)
	defer func() {
		if newAPIError != nil {
			AbortClientInlineResponse(c, info)
		}
		newAPIError = contextSummaryHistoryFailure(newAPIError)
		if newAPIError != nil && newAPIError.GetErrorCode() == types.ErrorCode("context_compaction_history_unavailable") {
			// Older clients interpret this header as permission to create a
			// desktop fallback checkpoint. Missing source cannot authorize that.
			c.Writer.Header().Del("X-AiOpenTool-Compaction-Recovery")
		}
	}()
	info.InitChannelMeta(c)
	info.ClientHistoryResponse = nil // Every attempt/child owns its publication.
	if !c.GetBool(contextCompactionPrivateRound) && !c.GetBool(contextCompactionNativeRound) {
		delete(c.Keys, "context_claude_native_compaction")
		service.ClearClientHistoryNativeCredentials(c)
		service.ClearClientHistoryPoolNative(c)
	}
	defer channel.WithServerAssistantRawHistoryRecovery(c, func(raw []byte) ([]byte, error) {
		// A native compact round is already bound to the provider that owns its
		// opaque checkpoint.  The raw assistant mirror must preserve those bytes
		// instead of invoking canonical cross-channel recovery on them.
		if c.GetBool(contextCompactionNativeRound) {
			return raw, nil
		}
		recovered, err := restoreCanonicalServerAssistantHistory(c, info, raw)
		if err != nil {
			return nil, err
		}
		request := &dto.OpenAIResponsesRequest{Model: gjson.GetBytes(recovered, "model").String()}
		if shouldDegradeUnboundGPTCheckpoint(c, info, request, recovered) {
			return degradeOpaqueCheckpointHistory(c, info, raw, recovered, nil, nil, "gpt_native_checkpoint_binding_unavailable_at_egress")
		}
		return recovered, nil
	})()
	planner := service.TeamPlannerRelayFromContext(c.Request.Context())
	teamRelay := service.TeamModelRelayFromContext(c.Request.Context())
	role := service.TeamRoleRelayFromContext(c.Request.Context())
	if planner != nil && info.ApiType != appconstant.APITypeOpenAI && info.ApiType != appconstant.APITypeZhipuV4 {
		return types.NewError(fmt.Errorf("planner requires an OpenAI Responses or Zhipu V4 channel"), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	if role != nil && info.ApiType != appconstant.APITypeOpenAI && info.ApiType != appconstant.APITypeZhipuV4 && info.ApiType != appconstant.APITypeXai {
		return types.NewError(fmt.Errorf("team role requires an observable Responses channel"), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	compactionModel, mappingErr := selectedContextCompactionModel(c, info.OriginModelName)
	if mappingErr != nil {
		return types.NewError(mappingErr, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}
	if info.RelayMode == relayconstant.RelayModeResponsesCompact && clientHistoryState(c) == nil && !contextcompact.SupportsModel(compactionModel) && !hasContextSummaryV2Selection(c) {
		switch info.ApiType {
		case appconstant.APITypeOpenAI, appconstant.APITypeCodex:
		default:
			return types.NewErrorWithStatusCode(
				fmt.Errorf("unsupported endpoint %q for api type %d", "/v1/responses/compact", info.ApiType),
				types.ErrorCodeInvalidRequest,
				http.StatusBadRequest,
				types.ErrOptionWithSkipRetry(),
			)
		}
	}

	var responsesReq *dto.OpenAIResponsesRequest
	switch req := info.Request.(type) {
	case *dto.OpenAIResponsesRequest:
		responsesReq = req
	case *dto.OpenAIResponsesCompactionRequest:
		responsesReq = &dto.OpenAIResponsesRequest{
			Model:              req.Model,
			Input:              req.Input,
			Instructions:       req.Instructions,
			PreviousResponseID: req.PreviousResponseID,
		}
	default:
		return types.NewErrorWithStatusCode(
			fmt.Errorf("invalid request type, expected dto.OpenAIResponsesRequest or dto.OpenAIResponsesCompactionRequest, got %T", info.Request),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}

	request, err := common.DeepCopy(responsesReq)
	if err != nil {
		return types.NewError(fmt.Errorf("failed to copy request to GeneralOpenAIRequest: %w", err), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	captureContextSummaryContinuationFit(c, info, request)
	summarySelectionInput := append([]byte(nil), request.Input...)
	// API-key relay clients use their local browser companion. Keep original
	// history intact, but never advertise the official-login CUA as executable.
	if len(request.Tools) > 0 {
		wrapper := append([]byte(`{"tools":`), request.Tools...)
		wrapper = append(wrapper, '}')
		var projected struct {
			Tools json.RawMessage `json:"tools"`
		}
		if err := common.Unmarshal(projectBrowserForInfo(wrapper, info), &projected); err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		request.Tools = projected.Tools
	}

	var ordinarySummaryModel string
	var summaryChannelErr error
	if !gptNativePrimaryEnabled() {
		ordinarySummaryModel, summaryChannelErr = contextSummaryOrdinaryChannelModel(c, info)
	}
	if summaryChannelErr != nil {
		return types.NewError(summaryChannelErr, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	err = helper.ModelMappedHelper(c, info, request)
	if err != nil {
		return types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}
	if ordinarySummaryModel != "" {
		info.OriginModelName = ordinarySummaryModel
	}
	if handled, failure := tryResponsesWithClientHistory(c, info, request); handled {
		return failure
	}
	// The direct Codex compaction endpoint does not accept input_video on the
	// official wire. Client-history native writes already project their frozen
	// material in context_client_native_writer.go; this standalone path has no
	// writer, so project only the outbound clone after history handling has
	// declined it. The canonical request and tool receipts remain untouched.
	if info.RelayMode == relayconstant.RelayModeResponsesCompact {
		if err := projectCodexCompactionInput(request); err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCode("context_compaction_invalid"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
	}
	// Missing optional native history must not buy a compression child before
	// this ordinary request or buffer its output. The independent client compact
	// request owns that work and returns its packet; final credential selection
	// below still chooses a compatible native cache or the readable common view.
	installClientInlineResponse(c, info, request)
	installClientRebindResponse(c, info, request)
	// ChannelMeta is lazy: it exists only after InitChannelMeta above. Bind
	// the summary runtime after model mapping so it sees this attempt's
	// selected channel and actual upstream model, including on retries.
	BindContextSummaryDurableRuntime(c, info)
	bindContextSummaryContinuationFitRoute(c, info)
	// Normalize the cloned Responses history before native provider adaptors
	// turn it into Chat/Gemini messages. The canonical client body stays intact.
	requestJSON, marshalRequestErr := common.Marshal(request)
	if marshalRequestErr != nil {
		return types.NewError(marshalRequestErr, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	captureContextCompactionPrefix(c, requestJSON)
	c.Set("context_compaction_origin_model", info.OriginModelName)
	// The first controller pass runs before a destination channel exists. Once
	// this attempt is mapped, project authenticated foreign opaque history to
	// the common summary before compaction validation; otherwise GLM/Gemini/Grok
	// would reject the checkpoint before recoverConversationHistory can replace
	// it. Same-channel native state remains untouched by the projection.
	errorregression.Snapshot(c.Request.Context(), "context_summary_projection_input", requestJSON)
	// The native compaction child is already bound to the selected provider;
	// projecting its opaque checkpoint through the common history reader would
	// reject a valid native request before the provider-owned compact round.
	nativeCompactRound := c.GetBool(contextCompactionNativeRound)
	projectedHistory := requestJSON
	var projectionErr error
	if !nativeCompactRound {
		projectedHistory, projectionErr = projectCompletedConversationHistory(c, info, requestJSON)
	}
	if projectionErr != nil {
		if recovered, trimErr := tryHistoryProjectionTrim(c, info, request, projectionErr); recovered {
			return trimErr
		}
		return types.NewErrorWithStatusCode(projectionErr, types.ErrorCode("context_compaction_invalid"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if !bytes.Equal(projectedHistory, requestJSON) {
		errorregression.Snapshot(c.Request.Context(), "context_summary_projection_output", projectedHistory)
		requestJSON = projectedHistory
		// Unmarshalling into the old DTO keeps fields intentionally removed by
		// projection (for example previous_response_id/conversation).
		request = &dto.OpenAIResponsesRequest{}
		if err = common.Unmarshal(projectedHistory, request); err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
	}
	degradeClientCheckpoint := shouldDegradeClientCheckpointAtEgress(info, request, requestJSON)
	degradeUnboundGPTCheckpoint := shouldDegradeUnboundGPTCheckpoint(c, info, request, requestJSON)
	if degradeClientCheckpoint || degradeUnboundGPTCheckpoint {
		reason := "checkpoint_source_unavailable_at_egress"
		degrade := degradeClientCheckpointHistory
		if degradeUnboundGPTCheckpoint {
			reason = "gpt_native_checkpoint_binding_unavailable_at_egress"
			degrade = degradeOpaqueCheckpointHistory
		}
		degraded, degradationErr := degrade(c, info, requestJSON, requestJSON, nil, nil, reason)
		if degradationErr != nil {
			return types.NewError(degradationErr, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		}
		requestJSON = degraded
		request = &dto.OpenAIResponsesRequest{}
		if err = common.Unmarshal(requestJSON, request); err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
	}
	nativeProofStart := requestJSON
	expanded, expandedChanged := requestJSON, false
	var expandErr error
	if !c.GetBool(contextCompactionNativeRound) {
		expanded, expandedChanged, expandErr = expandDestinationContextCompaction(c, info, requestJSON)
	}
	if expandErr != nil {
		return types.NewErrorWithStatusCode(expandErr, types.ErrorCode("context_compaction_invalid"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if expandedChanged {
		requestJSON = expanded
		if err = common.Unmarshal(expanded, request); err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
	}
	// A GPT target remains on the provider/client lane when native routing is
	// actually confirmed. An incomplete metadata mirror must not suppress the
	// ordinary readable-summary path; it only weakens optional validation.
	if !gptNativePrimaryRoute(info, request) && !gptNativePrimaryIntent(info, request) && (contextcompact.SupportsModel(info.OriginModelName) || contextcompact.SupportsModel(request.Model) || hasContextSummaryV2Selection(c)) && !c.GetBool(contextCompactionPrivateRound) && !c.GetBool(contextCompactionNativeRound) {
		var input any
		if err = common.DecodeJsonStrict(request.Input, &input); err != nil {
			return types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		}
		trigger, triggerErr := contextCompactionTrigger(input)
		if triggerErr != nil {
			return types.NewError(triggerErr, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		}
		if info.RelayMode == relayconstant.RelayModeResponsesCompact || trigger {
			// Compact canonical history before target-specific wire projection.
			// The planner preserves metadata and unfinished tools; projecting here
			// would irreversibly lose them when switching models after compact.
			// A native Grok compaction owns its opaque checkpoint at the xAI
			// boundary.  The generic server-web/history recovery cannot prove a
			// portable replacement for that state and would reject the request
			// before the selected native owner receives it.  Keep this path
			// byte-preserving; foreign Grok requests still use the common recovery
			// path below.
			restored := requestJSON
			var restoreErr error
			if !(nativeGrokCompactionRoute(c, compactionModel) && hasNativeCompactionHistory(input)) {
				restored, restoreErr = restoreServerWebHistoryWithRecovery(c, info, requestJSON, func(body []byte) ([]byte, error) { return body, nil })
			}
			if restoreErr != nil {
				return types.NewError(restoreErr, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
			}
			request = &dto.OpenAIResponsesRequest{}
			if err = common.Unmarshal(restored, request); err != nil {
				return types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
			}
			if !hasContextSummaryV2Selection(c) && nativeGrokCompactionRoute(c, compactionModel) && hasNativeCompactionHistory(input) {
				attemptSummaryDispatch(c)
				return nativeGrokCompaction(c, info, request)
			}
			defer bindProjectedSummarySelection(c, info.UserId, summarySelectionInput, request.Input)()
			attemptSummaryDispatch(c)
			return responsesWithContextCompaction(c, info, request)
		}
	}
	// Any later channel retry that re-enters this request must not treat its
	// outer user reservation as untouched. Set before ordinary routing can
	// dispatch; compaction returns above before this conservative marker.
	c.Set(contextSummaryOuterUserDispatchKey, true)
	// Recover before any channel or tool codec inspects historical items.
	recoveredHistory, historyErr := restoreServerWebHistory(c, info, requestJSON)
	if historyErr != nil {
		return types.NewError(historyErr, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	if !bytes.Equal(recoveredHistory, requestJSON) {
		requestJSON = recoveredHistory
		request = &dto.OpenAIResponsesRequest{}
		if err = common.Unmarshal(requestJSON, request); err != nil {
			return types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		}
	}
	stripped, stripErr := stripInternalResponsesItems(c, info, requestJSON)
	if stripErr != nil {
		return types.NewError(stripErr, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	if !bytes.Equal(stripped, requestJSON) {
		requestJSON = stripped
		if err = common.Unmarshal(requestJSON, request); err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
	}
	if !model_setting.GetGlobalSettings().PassThroughRequestEnabled && !info.ChannelSetting.PassThroughBodyEnabled {
		normalized, normalizeErr := normalizeResponsesToolIDs(c, info, requestJSON)
		if normalizeErr != nil {
			return types.NewError(normalizeErr, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		if !bytes.Equal(normalized, requestJSON) {
			requestJSON = normalized
			if err = common.Unmarshal(normalized, request); err != nil {
				return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
			}
		}
	}
	if info.ServerWebUsageCollector == nil && info.RelayMode != relayconstant.RelayModeResponsesCompact && serverWebFamily(request.Model) != "" {
		raw, marshalErr := common.Marshal(request)
		if marshalErr != nil {
			return types.NewError(marshalErr, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		var webRequest serverweb.Object
		if decodeErr := common.Unmarshal(raw, &webRequest); decodeErr != nil {
			return types.NewError(decodeErr, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		if needsServerWebForChannel(webRequest, info.ApiType, service.ClaudeProviderTypeForRelay(info, request.Model)) {
			attemptSummaryDispatch(c)
			return responsesWithServerWeb(c, info, webRequest)
		}
	}

	// Gateway web receipts must reach both ordinary model switches and compact.
	// Restoring recorded bytes never executes search or replays a client tool.
	// A native compaction child is already the selected provider-owned compact
	// request; generic receipt/history recovery cannot replace its opaque
	// checkpoint with a portable view before the native endpoint sees it.
	restored := requestJSON
	var restoreErr error
	if !nativeCompactRound {
		restored, restoreErr = restoreServerWebHistory(c, info, requestJSON)
	}
	if restoreErr != nil {
		return types.NewError(restoreErr, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	passThrough := nativeCompactRound || (!c.GetBool(contextCompactionPrivateRound) && (model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled))
	// Compare canonical history before GPT wire projections change readable
	// reasoning or unwrap a verified local exec frame. Neither transformation
	// is a caller edit or permission to reuse a different authored command.
	deferHistoryWireProjection := !passThrough && responsescompat.HasProjectablePlaintextReasoningForGPT(restored, responseTargetModels(info, restored)...)
	if !passThrough && !deferHistoryWireProjection {
		execProjection, execProjectionErr := responsescompat.ProjectExecHistoryForGPT(restored, responseTargetModels(info, restored)...)
		if execProjectionErr != nil {
			return types.NewError(execProjectionErr, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		deferHistoryWireProjection = !bytes.Equal(execProjection, restored)
	}
	if !deferHistoryWireProjection {
		restored, restoreErr = stripCodexResponsesMetadata(c, info, restored)
		if restoreErr != nil {
			return types.NewError(restoreErr, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
	}
	if !bytes.Equal(restored, requestJSON) {
		var restoredRequest dto.OpenAIResponsesRequest
		if err = common.Unmarshal(restored, &restoredRequest); err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		request = &restoredRequest
		requestJSON = restored
	}
	if !passThrough {
		// Recover provider-specific Responses history while it is still in the
		// canonical representation. Native adaptors turn `input` into
		// Chat/Gemini messages below; doing this afterward loses the item
		// identity and lets opaque reasoning/compaction state reach a provider
		// that cannot read it.
		if deferHistoryWireProjection {
			recoveredHistory, historyErr = projectCompletedConversationHistoryWithPlaintextEligibility(c, info, requestJSON, true)
			if historyErr == nil {
				recoveredHistory, historyErr = stripCodexResponsesMetadata(c, info, recoveredHistory)
			}
			if historyErr == nil {
				recoveredHistory, historyErr = recoverProviderConversationHistory(c, info, recoveredHistory)
			}
		} else {
			recoveredHistory, historyErr = recoverConversationHistory(c, info, requestJSON)
		}
		if historyErr != nil {
			return types.NewError(historyErr, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		if !bytes.Equal(recoveredHistory, requestJSON) {
			var recoveredRequest dto.OpenAIResponsesRequest
			if err = common.Unmarshal(recoveredHistory, &recoveredRequest); err != nil {
				return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
			}
			request = &recoveredRequest
			requestJSON = recoveredHistory
		}
	}

	advanceNativeReadableProof(c, nativeProofStart, requestJSON)
	adaptor := requestAdaptor(c, info)
	if adaptor == nil {
		return types.NewError(fmt.Errorf("invalid api type: %d", info.ApiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	// A native adaptor can install a request-specific client-tool codec during
	// conversion. Reset before that boundary, never erase it before DoResponse.
	info.GLMToolCodec = nil
	adaptor.Init(info)
	var requestBody io.Reader
	if passThrough {
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
		}
		raw, readErr := storage.Bytes()
		if readErr != nil {
			return types.NewError(readErr, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
		}
		projectionInput := raw
		if !nativeCompactRound {
			errorregression.Snapshot(c.Request.Context(), "context_summary_projection_input", projectionInput)
			var projectionErr error
			raw, projectionErr = projectCompletedConversationHistory(c, info, projectionInput)
			if projectionErr != nil {
				return types.NewErrorWithStatusCode(projectionErr, types.ErrorCode("context_compaction_invalid"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			if !bytes.Equal(raw, projectionInput) {
				errorregression.Snapshot(c.Request.Context(), "context_summary_projection_output", raw)
			}
			if shouldDegradeUnboundGPTCheckpoint(c, info, request, raw) {
				raw, err = degradeOpaqueCheckpointHistory(c, info, projectionInput, raw, nil, nil, "gpt_native_checkpoint_binding_unavailable_at_egress")
				if err != nil {
					return types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
				}
			}
			raw, _, err = expandDestinationContextCompaction(c, info, raw)
			if err != nil {
				return types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
			}
			raw, err = restoreServerWebHistory(c, info, raw)
			if err != nil {
				return types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
			}
			raw, historyErr = recoverConversationHistory(c, info, raw)
			if historyErr != nil {
				return types.NewError(historyErr, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
			}
		}
		nativePassthroughStart := raw
		normalized, normalizeErr := normalizeResponsesToolIDs(c, info, raw)
		if normalizeErr != nil {
			return types.NewError(normalizeErr, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		normalized, stripErr = stripInternalResponsesItems(c, info, normalized)
		if stripErr != nil {
			return types.NewError(stripErr, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		normalized, stripErr = stripCodexResponsesMetadata(c, info, normalized)
		if stripErr != nil {
			return types.NewError(stripErr, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		if info.ApiType == appconstant.APITypeCodex {
			normalized, stripErr = responsescompat.FilterOfficialGPTOutbound(normalized, responseTargetModels(info, normalized)...)
			if stripErr != nil {
				return types.NewError(stripErr, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
			}
		}
		normalized = projectBrowserForInfo(normalized, info)
		advanceNativeReadableProof(c, nativePassthroughStart, normalized)
		normalized = channel.ProjectWaitRequest(c, info, normalized)
		logConversionTrace(c, "responses.request.passthrough", info, "client_to_provider", 0, raw, normalized, nil)
		requestBody = bytes.NewReader(normalized)
		info.UpstreamRequestBodySize = int64(len(normalized))
	} else {
		// Preserve canonical source/history and project only the cloned tools
		// before native adaptors flatten namespace declarations.
		waitView := channel.ProjectWaitRequest(c, info, requestJSON)
		if !bytes.Equal(waitView, requestJSON) {
			var projected struct {
				Tools json.RawMessage `json:"tools"`
			}
			if err = common.Unmarshal(waitView, &projected); err != nil {
				return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
			}
			request.Tools = projected.Tools
		}
		convertedRequest, err := adaptor.ConvertOpenAIResponsesRequest(c, info, *request)
		if err != nil {
			logConversionTrace(c, "responses.request.convert", info, "canonical_to_provider", 0, requestJSON, nil, err)
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		relaycommon.AppendRequestConversionFromRequest(info, convertedRequest)
		jsonData, err := common.Marshal(convertedRequest)
		if err != nil {
			logConversionTrace(c, "responses.request.convert", info, "canonical_to_provider", 0, requestJSON, nil, err)
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		channel.BindWaitRequestConversion(c, info, convertedRequest, jsonData)
		logConversionTrace(c, "responses.request.convert", info, "canonical_to_provider", 0, requestJSON, jsonData, nil)
		if strings.HasPrefix(strings.ToLower(request.Model), "glm-") {
			storage, readErr := common.GetBodyStorage(c)
			if readErr != nil {
				return types.NewError(readErr, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
			}
			original, readErr := storage.Bytes()
			if readErr != nil {
				return types.NewError(readErr, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
			}
			jsonData, err = mergeGLMResponsesExtensions(original, jsonData)
			if err != nil {
				logConversionTrace(c, "responses.request.provider_extensions", info, "canonical_to_provider", 0, jsonData, nil, err)
				return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
			}
			logConversionTrace(c, "responses.request.provider_extensions", info, "canonical_to_provider", 0, nil, jsonData, nil)
		}

		// remove disabled fields for OpenAI Responses API
		jsonData, err = relaycommon.RemoveDisabledFields(jsonData, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled)
		if err != nil {
			logConversionTrace(c, "responses.request.remove_disabled_fields", info, "canonical_to_provider", 0, jsonData, nil, err)
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}

		// apply param override
		if len(info.ParamOverride) > 0 {
			jsonData, err = relaycommon.ApplyParamOverrideWithRelayInfo(jsonData, info)
			if err != nil {
				logConversionTrace(c, "responses.request.param_override", info, "canonical_to_provider", 0, jsonData, nil, err)
				return newAPIErrorFromParamOverride(err)
			}
		}
		// Repair legacy item IDs and paired call IDs after channel overrides.
		// Tool arguments/results stay intact; every repair is auditable.
		nativeFinalStart := jsonData
		jsonData, err = normalizeResponsesToolIDs(c, info, jsonData)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		jsonData, err = stripCodexResponsesMetadata(c, info, jsonData)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		if info.ApiType == appconstant.APITypeCodex {
			jsonData, err = responsescompat.FilterOfficialGPTOutbound(jsonData, responseTargetModels(info, jsonData)...)
			if err != nil {
				return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
			}
		}
		jsonData = projectBrowserForInfo(jsonData, info)
		advanceNativeReadableProof(c, nativeFinalStart, jsonData)
		logConversionTrace(c, "responses.request.outbound", info, "canonical_to_provider", 0, requestJSON, jsonData, nil)

		body, size, closer, err := relaycommon.NewOutboundJSONBody(jsonData)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		defer closer.Close()
		jsonData = nil
		info.UpstreamRequestBodySize = size
		requestBody = body
	}

	deferNativeCPA := deferNativeHistoryToCPA(c, info, requestJSON)
	if !deferNativeCPA && strings.HasPrefix(strings.ToLower(request.Model), "grok-") && (info.ApiType == appconstant.APITypeOpenAI || info.ApiType == appconstant.APITypeXai) {
		body, readErr := io.ReadAll(requestBody)
		if readErr != nil {
			return types.NewError(readErr, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
		}
		nativeWebStart := body
		body, readErr = xai.NormalizeResponsesWebSearchJSON(body)
		if readErr != nil {
			return types.NewError(readErr, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		advanceNativeReadableProof(c, nativeWebStart, body)
		requestBody = bytes.NewReader(body)
		info.UpstreamRequestBodySize = int64(len(body))
	}
	var httpResp *http.Response
	// Adapt client-owned tools before a function-only upstream receives them.
	// Grok/Gemini/DeepSeek/Claude over an OpenAI-compatible relay use the same lossless envelope,
	// but never the GLM execution/control-character compatibility policy.
	modelFamily := strings.ToLower(request.Model)
	functionOnlyRelay := (strings.HasPrefix(modelFamily, "grok-") || strings.HasPrefix(modelFamily, "gemini-") || strings.HasPrefix(modelFamily, "deepseek-") || strings.HasPrefix(modelFamily, "claude-")) &&
		(info.ApiType == appconstant.APITypeOpenAI || info.ApiType == appconstant.APITypeXai)
	if clientHistoryClaudeRoute(info, request) && clientHistoryState(c) != nil && !c.GetBool(contextCompactionPrivateRound) {
		body, readErr := io.ReadAll(requestBody)
		if readErr != nil {
			return types.NewError(readErr, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
		}
		requestBody = bytes.NewReader(selectClientClaudeHistory(c, info, request, body))
	}
	if !deferNativeCPA && !thirdPartyGLMChannel(c, info) && (strings.HasPrefix(modelFamily, "glm-") || functionOnlyRelay) {
		body, readErr := io.ReadAll(requestBody)
		if readErr != nil {
			return types.NewError(readErr, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
		}
		makeCodec := glmbridge.NewCodec
		if functionOnlyRelay {
			makeCodec = glmbridge.NewFunctionToolCodec
		}
		codec, wire, codecErr := makeCodec(body)
		if codecErr != nil {
			return types.NewErrorWithStatusCode(codecErr, types.ErrorCodeConvertRequestFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		advanceNativeReadableProof(c, body, wire)
		info.GLMToolCodec = codec
		info.UpstreamRequestBodySize = int64(len(wire))
		requestBody = bytes.NewReader(wire)
	}
	if teamRelay != nil {
		body, readErr := io.ReadAll(io.LimitReader(requestBody, dto.TeamContextByteBudget+1))
		if readErr != nil || len(body) > dto.TeamContextByteBudget {
			return types.NewError(fmt.Errorf("planner wire request exceeds its byte budget"), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		}
		if err := teamRelay.ValidateOutbound(body); err != nil {
			return service.TeamModelRelayError(err, types.ErrorCodeInvalidRequest)
		}
		if info.ApiType != appconstant.APITypeZhipuV4 {
			if err := teamRelay.BeginWireSend(c.Request.Context(), "responses", body); err != nil {
				return service.TeamModelRelayError(err, types.ErrorCodeInvalidRequest)
			}
		}
		requestBody = bytes.NewReader(body)
	}
	if c.GetBool(contextCompactionPrivateRound) {
		body, readErr := io.ReadAll(requestBody)
		if readErr != nil {
			return types.NewError(readErr, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
		}
		if err = validateCompactionSummaryOutbound(body); err != nil {
			return types.NewError(err, types.ErrorCode("context_compaction_invalid"), types.ErrOptionWithSkipRetry())
		}
		requestBody = bytes.NewReader(body)
	}
	attemptSummaryDispatch(c)
	installClientNativeSelection(c, info, request)
	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		if teamRelay != nil {
			return service.TeamModelRelayError(err, types.ErrorCodeDoRequestFailed)
		}
		return types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}

	statusCodeMappingStr := c.GetString("status_code_mapping")

	if resp != nil {
		httpResp = resp.(*http.Response)
		if planner != nil {
			body, readErr := io.ReadAll(io.LimitReader(httpResp.Body, dto.TeamContextByteBudget+1))
			_ = httpResp.Body.Close()
			if readErr != nil || len(body) > dto.TeamContextByteBudget {
				return types.NewError(fmt.Errorf("planner upstream response is incomplete or too large"), types.ErrorCodeReadResponseBodyFailed, types.ErrOptionWithSkipRetry())
			}
			httpResp.Body = io.NopCloser(bytes.NewReader(body))
			if httpResp.StatusCode == http.StatusOK {
				if usage := planner.ObserveProviderFailure(body, c.GetBool("glm_responses_chat_fallback")); usage != nil {
					// Complete provider failure is not transport uncertainty. Settle
					// only its actual usage through the existing price/BillingSession
					// path; the private observer separately verifies settlement. Do
					// not feed partial output into the success codec or history.
					service.PostTextConsumeQuota(c, info, usage, nil)
					service.IOCopyBytesGracefully(c, httpResp, body)
					return nil
				}
				var terminalErr error
				if c.GetBool("glm_responses_chat_fallback") {
					terminalErr = planner.ObserveChatResponse(body)
				} else {
					terminalErr = planner.ObserveProviderResponse(body)
				}
				if terminalErr != nil {
					return types.NewError(terminalErr, types.ErrorCodeBadResponseBody, types.ErrOptionWithSkipRetry())
				}
			}
		}

		if httpResp.StatusCode != http.StatusOK {
			if info.GLMToolCodec != nil {
				return forwardGLMHTTPError(c, httpResp)
			}
			newAPIError = service.RelayErrorHandler(c.Request.Context(), httpResp, false)
			// reset status code 重置状态码
			service.ResetStatusCode(newAPIError, statusCodeMappingStr)
			return newAPIError
		}
	}

	usage, newAPIError := adaptor.DoResponse(c, httpResp, info)
	if info.ServerWebUsageCollector != nil {
		if measured, ok := usage.(*dto.Usage); ok && measured != nil {
			info.ServerWebUsageCollector(measured)
		}
		return newAPIError
	}
	if newAPIError != nil {
		// reset status code 重置状态码
		service.ResetStatusCode(newAPIError, statusCodeMappingStr)
		return newAPIError
	}

	usageDto := usage.(*dto.Usage)
	// A managed compact response already has the authenticated stage's frozen
	// actual-model price. Repricing here can disagree with its signed receipt.
	if info.RelayMode == relayconstant.RelayModeResponsesCompact && !service.IsPoolStageRelay(info) {
		originModelName := info.OriginModelName
		originPriceData := info.PriceData

		_, err := helper.ModelPriceHelper(c, info, info.GetEstimatePromptTokens(), &types.TokenCountMeta{})
		if err != nil {
			info.OriginModelName = originModelName
			info.PriceData = originPriceData
			return types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithSkipRetry())
		}
		service.PostTextConsumeQuota(c, info, usageDto, nil)

		info.OriginModelName = originModelName
		info.PriceData = originPriceData
		return nil
	}

	finishInlineSettlement := observeClientInlineSettlement(c, info)
	defer finishInlineSettlement()
	if strings.HasPrefix(info.OriginModelName, "gpt-4o-audio") {
		service.PostAudioConsumeQuota(c, info, usageDto, "")
	} else {
		service.PostTextConsumeQuota(c, info, usageDto, nil)
	}
	return nil
}

// Client-owned checkpoints may be projected for a confirmed non-GPT target.
// GPT/native requests keep them unless the provider binding is absent.
func shouldDegradeClientCheckpointAtEgress(info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, body []byte) bool {
	return hasClientOwnedCompaction(body) && !gptNativePrimaryRoute(info, request) && !gptNativePrimaryIntent(info, request)
}

// Routing hints do not authenticate an opaque checkpoint. Keep native history
// only when its exact source can be verified within this caller's admission;
// an unavailable optional source instead uses the existing no-replay trim.
func shouldDegradeUnboundGPTCheckpoint(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, body []byte) bool {
	if hasGatewayOwnedCompaction(body) || !hasOpaqueNativeCheckpoint(body) || (!gptNativePrimaryRoute(info, request) && !gptNativePrimaryIntent(info, request)) || c == nil || c.Request == nil {
		return false
	}
	if info == nil || info.UserId <= 0 {
		return true
	}
	// These are routing continuity keys, not permission to read another
	// account's archive. Archive recovery retains its independent scope checks.
	if contextSummarySessionID(c) != "" {
		return false
	}
	return strings.TrimSpace(gjson.GetBytes(body, "prompt_cache_key").String()) == ""
}

// Preserve provider extensions unknown to the shared DTO so native GLM can
// validate them, and a Chat fallback cannot silently drop semantic controls.
// Known fields remain owned by the adaptor; channel restrictions/overrides run
// after this merge, so this never restores a field deliberately disabled there.
func mergeGLMResponsesExtensions(original, converted []byte) ([]byte, error) {
	var source, target map[string]json.RawMessage
	if err := common.ValidateJSONNoDuplicateObjectKeys(original); err != nil {
		return nil, err
	}
	if err := common.Unmarshal(original, &source); err != nil {
		return nil, err
	}
	if err := common.Unmarshal(converted, &target); err != nil {
		return nil, err
	}
	if source == nil || target == nil {
		return nil, fmt.Errorf("Responses body must be an object")
	}
	known := map[string]bool{}
	typ := reflect.TypeOf(dto.OpenAIResponsesRequest{})
	for index := 0; index < typ.NumField(); index++ {
		name := strings.Split(typ.Field(index).Tag.Get("json"), ",")[0]
		if name != "" && name != "-" {
			known[name] = true
		}
	}
	for key, value := range source {
		if !known[key] {
			if _, exists := target[key]; !exists {
				target[key] = value
			}
		}
	}
	return common.Marshal(target)
}
