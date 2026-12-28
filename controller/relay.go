package controller

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/samber/lo"

	"github.com/QuantumNous/new-api/pkg/errorregression"
)

func relayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	switch info.RelayMode {
	case relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits:
		err = relay.ImageHelper(c, info)
	case relayconstant.RelayModeAudioSpeech:
		fallthrough
	case relayconstant.RelayModeAudioTranslation:
		fallthrough
	case relayconstant.RelayModeAudioTranscription:
		err = relay.AudioHelper(c, info)
	case relayconstant.RelayModeRerank:
		err = relay.RerankHelper(c, info)
	case relayconstant.RelayModeEmbeddings:
		err = relay.EmbeddingHelper(c, info)
	case relayconstant.RelayModeResponses, relayconstant.RelayModeResponsesCompact:
		err = relay.ResponsesHelper(c, info)
	default:
		err = relay.TextHelper(c, info)
	}
	return err
}

func geminiRelayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	if strings.Contains(c.Request.URL.Path, "embed") {
		err = relay.GeminiEmbeddingHandler(c, info)
	} else {
		err = relay.GeminiHelper(c, info)
	}
	return err
}

func Relay(c *gin.Context, relayFormat types.RelayFormat) {
	planner := service.TeamModelRelayFromContext(c.Request.Context())
	assistantRelay := service.TeamAssistantRelayProofAllowsOfficial(c.Request.Context(), "glm-5.3-flash")

	requestId := c.GetString(common.RequestIdKey)
	//group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	//originalModel := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)

	var (
		newAPIError             *types.NewAPIError
		ws                      *websocket.Conn
		smartTransaction        *smartStreamTransaction
		contextSummaryFinalized bool
	)
	defer func() {
		if !contextSummaryFinalized {
			if err := relay.FinalizeContextSummaryAdmission(c, false); err != nil {
				logger.LogWarn(c, "context summary admission discarded: "+err.Error())
			}
		}
	}()
	// Native Codex compaction is a blocking client transaction. Keep a durable
	// session fence until the relay has produced its final response so a second
	// request cannot race the same history while the first compaction is open.
	defer relay.ReleaseNativeCompactionLock(c)

	if relayFormat == types.RelayFormatOpenAIRealtime {
		var err error
		ws, err = upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			helper.WssError(c, ws, types.NewError(err, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry()).ToOpenAIError())
			return
		}
		defer ws.Close()
	}

	defer func() {
		if newAPIError != nil {
			errorregression.FailureError(c.Request.Context(), "relay", newAPIError.StatusCode, string(newAPIError.GetErrorCode()), newAPIError)
			if smartTransaction != nil {
				newAPIError.SetMessage(common.MessageWithRequestId(newAPIError.Error(), requestId))
				smartTransaction.fail(newAPIError)
				return
			}
			if assistantRelay || types.IsSkipRetryError(newAPIError) || types.IsNonRetryablePolicyCode(fmt.Sprint(newAPIError.ToOpenAIError().Code)) {
				c.Header("X-Should-Retry", "false")
			}
			logger.LogError(c, fmt.Sprintf("relay error: %s", common.LocalLogPreview(newAPIError.Error())))
			if c.GetBool("glm_upstream_response_forwarded") {
				// The GLM bridge already emitted the original failure/terminal SSE.
				// Keep the internal error for refund/accounting, without appending JSON.
				return
			}
			newAPIError.SetMessage(common.MessageWithRequestId(newAPIError.Error(), requestId))
			switch relayFormat {
			case types.RelayFormatOpenAIRealtime:
				helper.WssError(c, ws, newAPIError.ToOpenAIError())
			case types.RelayFormatClaude:
				c.JSON(newAPIError.StatusCode, gin.H{
					"type":  "error",
					"error": newAPIError.ToClaudeError(),
				})
			default:
				c.JSON(newAPIError.StatusCode, gin.H{
					"error": newAPIError.ToOpenAIError(),
				})
			}
		}
	}()

	request, err := helper.GetAndValidateRequest(c, relayFormat)
	if err != nil {
		// Map "request body too large" to 413 so clients can handle it correctly
		if common.IsRequestBodyTooLargeError(err) || errors.Is(err, common.ErrRequestBodyTooLarge) {
			newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
		} else {
			newAPIError = types.NewError(err, types.ErrorCodeInvalidRequest)
		}
		return
	}

	if err = rejectClientNativeHistoryProof(c); err != nil {
		newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		return
	}
	if newAPIError = admitUserSessionCreation(c, relayFormat); newAPIError != nil {
		return
	}
	if err = service.CapturePoolOriginalRequest(c, request); err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
		return
	}
	// Count accepted business requests once, before provider retries/fallback.
	// This observation must never stop normal model work or alter its body.
	if activityErr := service.CaptureTeamBusinessActivity(c.Request.Context(), model.DB, c.GetInt("id"), requestId,
		relayFormat == types.RelayFormatOpenAIResponsesCompaction); activityErr != nil {
		logger.LogWarn(c, "team_patrol_activity_capture_unavailable")
	}
	// This runs before compaction preparation so a verified source selection can
	// choose the same v2 path for GPT and non-GPT models. The header only opts
	// into negotiation; ownership and source verification happen server-side.
	_ = relay.PrepareContextSummaryAdmission(c, request, common.GetContextKeyInt(c, constant.ContextKeyUserId), requestId)
	request, err = relay.PrepareContextCompaction(c, relayFormat, request)
	if err != nil {
		newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCode("context_compaction_invalid"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		return
	}
	if err = consumeSmartStreamCapability(c, request); err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		return
	}
	relayInfo, err := relaycommon.GenRelayInfo(c, relayFormat, request, ws)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeGenRelayInfoFailed)
		return
	}
	relaycommon.SetReasoningEffortFromRequest(relayInfo, request)
	if planner != nil {
		if err = planner.Validate(relayInfo); err != nil {
			newAPIError = service.TeamModelRelayError(err, types.ErrorCodeInvalidRequest)
			return
		}
		relayInfo.ForcePreConsume = true
		relayInfo.SynchronousTokenBilling = true
		relayInfo.UserSetting.AcceptUnsetRatioModel = false
	}
	if assistantRelay {
		relayInfo.ForcePreConsume = true
		relayInfo.UserSetting.AcceptUnsetRatioModel = false
	}
	poolCandidate := service.IsPoolStageCandidateForRequest(c, relayInfo)
	if poolCandidate {
		initializePoolSessionIdentity(c, relayInfo)
	}
	if planner == nil && !assistantRelay && !poolCandidate && c.GetBool(relay.ContextCompactionRequestKey) {
		initializeCompactionSchedulingPermission(c, relayInfo)
	}
	if planner == nil && !assistantRelay && !poolCandidate && !c.GetBool(relay.ContextCompactionRequestKey) {
		initializeSmartSchedulingSession(c, relayInfo)
		defer service.FinishSmartSessionRequest(relayInfo.SmartSchedulingSessionID, relayInfo.RequestId)
		request, sessionBodyChanged, sessionErr := prepareSmartSchedulingSessionRequest(c, relayFormat, relayInfo, request)
		if sessionErr != nil {
			newAPIError = types.NewErrorWithStatusCode(sessionErr, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			return
		}
		if sessionBodyChanged {
			// Rebuild relay metadata from the canonical body so adaptors, token
			// counting and tool capability checks all consume the same history.
			relayInfo, err = relaycommon.GenRelayInfo(c, relayFormat, request, ws)
			if err != nil {
				newAPIError = types.NewError(err, types.ErrorCodeGenRelayInfoFailed)
				return
			}
			relaycommon.SetReasoningEffortFromRequest(relayInfo, request)
			initializeSmartSchedulingSession(c, relayInfo)
		}
	}
	_ = relay.PrepareContextSummaryAdmission(c, request, relayInfo.UserId, requestId)
	if lockErr := relay.AcquireNativeCompactionLock(c, relayInfo, request); lockErr != nil {
		newAPIError = lockErr
		return
	}
	attachCyberRiskContext(c, relayInfo)
	captureRequestContextAudit(c, relayInfo, relayFormat)
	if relayInfo.RelayMode == relayconstant.RelayModeImagesGenerations {
		if !imageGenerationServiceOnline(common.GetContextKeyString(c, constant.ContextKeyUsingGroup)) {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": gin.H{"code": "image_service_unavailable", "message": "image generation service is unavailable"}})
			return
		}
		imageCount := 1
		if imageRequest, ok := request.(*dto.ImageRequest); ok && imageRequest.N != nil {
			imageCount = int(*imageRequest.N)
		}
		queueID, state, err := defaultImageQueue.acquire(c.GetHeader("X-Image-Queue-ID"), relayInfo.UserId, imageCount)
		c.Header("X-Image-Queue-ID", queueID)
		if err != nil {
			newAPIError = types.NewErrorWithStatusCode(
				err,
				types.ErrorCodeAccessDenied,
				http.StatusTooManyRequests,
				types.ErrOptionWithSkipRetry(),
			)
			return
		}
		if state == "queued" {
			status, _ := defaultImageQueue.status(relayInfo.UserId, queueID, true)
			c.JSON(http.StatusAccepted, status)
			return
		}
	}
	needSensitiveCheck := setting.ShouldCheckPromptSensitive()
	needCountToken := constant.CountToken
	// The risk filter needs the normalized request text even when ordinary token
	// counting is disabled. Keep the existing lightweight pricing metadata path.
	var meta *types.TokenCountMeta
	var riskMeta *types.TokenCountMeta
	if needSensitiveCheck || needCountToken {
		meta = request.GetTokenCountMeta()
		riskMeta = meta
	} else {
		riskMeta = request.GetTokenCountMeta()
		meta = fastTokenCountMetaForPricing(request)
	}

	if riskMeta != nil {
		var riskBody []byte
		if storage, storageErr := common.GetBodyStorage(c); storageErr == nil {
			riskBody, _ = storage.Bytes()
		}
		matchedKeywords, matchEvidence := service.InspectCyberRiskRequest(riskBody, riskMeta.CombineText)
		if len(matchedKeywords) > 0 {
			input := service.CyberRiskEventInputFromContext(c.Request.Context(), model.CyberRiskEventKeyword, string(types.ErrorCodeRiskKeywordBlocked), service.RiskKeywordClientMessage(matchedKeywords), matchedKeywords)
			evidenceJSON, _ := common.Marshal(matchEvidence)
			input.MatchEvidence = string(evidenceJSON)
			if _, recordErr := model.RecordCyberRiskEvent(input); recordErr != nil {
				common.SysLog("failed to record keyword risk event: " + recordErr.Error())
			}
			newAPIError = types.NewErrorWithStatusCode(errors.New(service.RiskKeywordClientMessage(matchedKeywords)), types.ErrorCodeRiskKeywordBlocked, http.StatusForbidden, types.ErrOptionWithSkipRetry())
			c.Header("X-Should-Retry", "false")
			return
		}
	}

	if needSensitiveCheck && meta != nil {
		contains, words := service.CheckSensitiveText(meta.CombineText)
		if contains {
			logger.LogWarn(c, fmt.Sprintf("user sensitive words detected: %s", strings.Join(words, ", ")))
			newAPIError = types.NewError(err, types.ErrorCodeSensitiveWordsDetected)
			return
		}
	}

	// Once a GPT card has been rate-limited, keep subsequent requests on the
	// configured replacement route for the bounded cooldown window. This avoids
	// immediately sending the next turn into the same known 429 while retaining
	// the normal GPT path after expiry.
	directTransparentFallback := false
	if planner == nil && !assistantRelay && !poolCandidate && service.SmartSchedulingCooldownActiveForSession(relayInfo.UserId, relayInfo.AnswerUserID, relayInfo.SmartSchedulingSessionID, relayInfo.OriginModelName, time.Now()) {
		if cooldownFallback := prepareTransparentSmartFallback(c, relayInfo); cooldownFallback != nil && activateTransparentSmartFallbackRequest(c, relayInfo, cooldownFallback) {
			request = relayInfo.Request
			directTransparentFallback = true
			if needSensitiveCheck || needCountToken {
				meta = request.GetTokenCountMeta()
			} else {
				meta = fastTokenCountMetaForPricing(request)
			}
		}
	}

	tokens, err := service.EstimateRequestToken(c, meta, relayInfo)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeCountTokenFailed)
		return
	}

	relayInfo.SetEstimatePromptTokens(tokens)

	poolManaged := false
	if planner == nil && service.IsPoolStageCandidateForRequest(c, relayInfo) {
		poolManaged, err = service.BeginPoolStageRelay(c, relayInfo, tokens, meta, helper.HandleGroupRatio(c, relayInfo))
		if err != nil {
			newAPIError = poolStageAdmissionError(err)
			return
		}
	}
	// Pool-stage relay owns its own admission/settlement boundary. It may
	// forward a downstream Responses stream, but it must not pass the desktop's
	// smart-stream negotiation through to that inner hop: doing so can combine
	// transactional v2 chunks with a downstream terminal response.failed and
	// leave the outer client with an invalid mixed stream. The outer client can
	// still consume the ordinary Responses SSE and retain its own task state.
	if poolManaged {
		disableSmartStreamForPool(c)
	}
	// Keep a non-pool GPT attempt private until its terminal outcome is known.
	// The server-assistant bridge can return a structured upstream 429 before
	// any model output is committed; that attempt may then be replaced once by
	// the configured GLM route. Pool requests have their own signed stage
	// protocol and must not enter this legacy transaction.
	var transparentFallback *transparentSmartFallback
	if planner == nil && !assistantRelay && !poolManaged && !directTransparentFallback {
		transparentFallback = prepareTransparentSmartFallback(c, relayInfo)
	}
	var priceData types.PriceData
	if !poolManaged {
		priceData, err = helper.ModelPriceHelper(c, relayInfo, tokens, meta)
	}
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithSkipRetry())
		return
	}

	// common.SetContextKey(c, constant.ContextKeyTokenCountMeta, meta)

	relayInfo.SynchronousTokenBilling = poolManaged || planner != nil || assistantRelay || directTransparentFallback || transparentFallback != nil
	if planner != nil {
		quota, reserveErr := planner.Reserve(c.Request.Context(), relayInfo)
		if reserveErr != nil {
			newAPIError = service.TeamModelRelayError(reserveErr, types.ErrorCodeModelPriceError)
			return
		}
		priceData.QuotaToPreConsume = quota
		relayInfo.PriceData.QuotaToPreConsume = quota
		if role := service.TeamRoleRelayFromContext(c.Request.Context()); role != nil {
			role.SetStepHeader(c)
		}
	}
	if poolManaged {
		// The authenticated per-stage grant performs the first durable reserve.
		// No legacy reserve may exist before that grant.
	} else if priceData.FreeModel {
		logger.LogInfo(c, fmt.Sprintf("模型 %s 免费，跳过预扣费", relayInfo.OriginModelName))
	} else {
		if planner != nil {
			planner.BillingStarted()
		}
		errorregression.Stage(c.Request.Context(), "billing", map[string]any{"model": relayInfo.OriginModelName})
		newAPIError = service.PreConsumeBilling(c, priceData.QuotaToPreConsume, relayInfo)
		if newAPIError != nil {
			errorregression.FailureError(c.Request.Context(), "billing", newAPIError.StatusCode, string(newAPIError.GetErrorCode()), newAPIError)
			return
		}
	}
	if planner != nil {
		planner.ObserveBilling(relayInfo)
	}

	defer func() {
		// Only return quota if downstream failed and quota was actually pre-consumed
		if newAPIError != nil {
			newAPIError = service.NormalizeViolationFeeError(newAPIError)
			if relayInfo.Billing != nil {
				relayInfo.Billing.Refund(c)
			}
			service.ChargeViolationFeeIfNeeded(c, relayInfo, newAPIError)
			service.ChargeCyberRiskFine(c, relayInfo, newAPIError)
		}
	}()

	retryParam := &service.RetryParam{
		Ctx:         c,
		TokenGroup:  relayInfo.TokenGroup,
		ModelName:   relayInfo.OriginModelName,
		RequestPath: c.Request.URL.Path,
		Retry:       common.GetPointer(0),
	}
	relayInfo.RetryIndex = 0
	relayInfo.LastError = nil
	relayInfo.SmartSchedulingProbe = transparentFallback != nil
	if transparentFallback != nil {
		relayInfo.DisablePing = true
	}
	var smartPrimaryWriter *smartResponseBuffer
	var smartOriginalWriter gin.ResponseWriter
	// A negotiated ordinary request remains active while CPA advances its chain.
	if relayInfo.IsStream && c.GetBool(smartStreamMetadataKey) && relayInfo.SmartSchedulingActive && operation_setting.GetSmartSchedulingSetting().Enabled &&
		planner == nil && !assistantRelay && !poolManaged && relayInfo.TimedPoolGrant == "" {
		relayInfo.DisablePing = true
		smartTransaction = newSmartStreamTransactionProtocol(c.Writer, requestId, c.GetString("smart_stream_protocol"))
		c.Writer = smartTransaction
	} else if transparentFallback != nil && relayInfo.IsStream {
		smartOriginalWriter = c.Writer
		smartPrimaryWriter = newSmartResponseBuffer(c.Writer)
		c.Writer = smartPrimaryWriter
		defer func() {
			if smartOriginalWriter != nil && c.Writer == smartPrimaryWriter {
				c.Writer = smartOriginalWriter
			}
		}()
	}

	retryLimit := common.RetryTimes
	if model.IsGLMChannelFailoverModel(relayInfo.OriginModelName) {
		retryLimit = max(retryLimit, c.GetInt("glm_channel_attempt_limit")-1)
	}
	if planner != nil || assistantRelay || poolManaged || directTransparentFallback {
		retryLimit = 0
	}
	for ; retryParam.GetRetry() <= retryLimit; retryParam.IncreaseRetry() {
		relayInfo.RetryIndex = retryParam.GetRetry()
		if smartPrimaryWriter != nil && !smartPrimaryWriter.Overflowed() {
			smartPrimaryWriter.Discard()
		}
		relay.BindContextSummaryResponseObserver(c, relayInfo, fmt.Sprintf("%s:%d", requestId, relayInfo.RetryIndex))
		channel, channelErr := getChannel(c, relayInfo, retryParam)
		if channelErr != nil {
			logger.LogError(c, channelErr.Error())
			if newAPIError == nil {
				newAPIError = channelErr
			}
			break
		}
		attachCyberRiskContext(c, relayInfo)

		addUsedChannel(c, channel.Id)
		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			// Ensure consistent 413 for oversized bodies even when error occurs later (e.g., retry path)
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
			} else {
				newAPIError = types.NewErrorWithStatusCode(bodyErr, types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)

		switch relayFormat {
		case types.RelayFormatOpenAIRealtime:
			newAPIError = relay.WssHelper(c, relayInfo)
		case types.RelayFormatClaude:
			newAPIError = relay.ClaudeHelper(c, relayInfo)
		case types.RelayFormatGemini:
			newAPIError = geminiRelayHandler(c, relayInfo)
		default:
			newAPIError = relayHandler(c, relayInfo)
		}
		newAPIError = service.NormalizeCyberPolicyAPIError(c.Request.Context(), newAPIError)
		if newAPIError == nil && poolManaged {
			if err := service.CompletePoolStageRelay(relayInfo); err != nil {
				newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
			}
		}

		if newAPIError == nil {
			relay.FinalizeClientInlineResponse(c, relayInfo)
			if err := relay.FinalizeContextSummaryAdmission(c, true); err != nil {
				// The model response is already committed to the caller. A source
				// revision race only prevents the optional server-side summary
				// receipt from being published; client-owned history remains the
				// authority. Record it as deferred sidecar work instead of emitting
				// context_summary_conflict, which was incorrectly counted as a
				// business failure in production. Other persistence failures remain
				// warnings for operational follow-up.
				if errors.Is(err, model.ErrContextSummaryConflict) {
					if raw, marshalErr := common.Marshal(map[string]any{
						"event":      "context_summary_completion_deferred",
						"request_id": requestId,
						"reason":     "source_revision_advanced_after_response",
						"accepted":   true,
					}); marshalErr == nil {
						logger.LogInfo(c, string(raw))
					}
				} else {
					logger.LogWarn(c, "context summary completion was not persisted: "+err.Error())
				}
			}
			contextSummaryFinalized = true
			relayInfo.LastError = nil
			service.RecordChannelSuccess(channel.Id)
			if smartTransaction != nil {
				smartTransaction.commit()
			}
			if smartPrimaryWriter != nil {
				smartPrimaryWriter.Commit()
				c.Writer = smartOriginalWriter
			}
			return
		}

		relay.AbortClientInlineResponse(c, relayInfo)
		newAPIError = service.NormalizeViolationFeeError(newAPIError)
		relayInfo.LastError = newAPIError

		processChannelError(c, *types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()), newAPIError)
		fallbackEligible := shouldAttemptTransparentFallback(c, newAPIError, smartTransaction != nil)
		// Native compaction cannot be replaced in-place: its signed checkpoint
		// must remain on the provider protocol.  It can still arm the same
		// conversation-level five-minute fence, so the next ordinary turn does
		// not start again at the failed GPT layer.
		if fallbackEligible && relayInfo.SmartSchedulingSessionID != "" && c.GetBool("smart_scheduling_allowed") {
			service.MarkSmartSchedulingCooldownForSession(relayInfo.UserId, relayInfo.AnswerUserID, relayInfo.SmartSchedulingSessionID, relayInfo.OriginModelName, time.Now())
		}
		if transparentFallback != nil && c.GetBool("server_assistant_selected") {
			transparentFallback = prepareTransparentSmartFallback(c, relayInfo)
		}
		if transparentFallback != nil && fallbackEligible {
			if smartPrimaryWriter != nil {
				if !smartPrimaryWriter.Overflowed() {
					smartPrimaryWriter.Discard()
				}
				c.Writer = smartOriginalWriter
			}
			nextInfo, fallbackErr, attempted := runTransparentSmartFallback(c, relayInfo, transparentFallback)
			transparentFallback = nil
			if attempted {
				relayInfo, newAPIError = nextInfo, fallbackErr
				logger.LogInfo(c, fmt.Sprintf("smart scheduling fallback result model=%s api_error=%t client_response_started=%t", relayInfo.OriginModelName, newAPIError != nil, c.Writer.Written()))
				if newAPIError == nil {
					relay.FinalizeClientInlineResponse(c, relayInfo)
					if smartTransaction != nil {
						smartTransaction.commit()
					}
					return
				}
				break
			}
		}
		if !shouldRetry(c, newAPIError, retryLimit-retryParam.GetRetry()) {
			break
		}
	}
	if smartPrimaryWriter != nil && c.Writer == smartPrimaryWriter {
		c.Writer = smartOriginalWriter
	}
	if err := relay.FinalizeContextSummaryAdmission(c, false); err != nil {
		logger.LogWarn(c, "context summary failed attempt discarded: "+err.Error())
	}
	contextSummaryFinalized = true

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := fmt.Sprintf("重试：%s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}
	if newAPIError != nil {
		gopool.Go(func() {
			perfmetrics.RecordRelaySample(relayInfo, false, 0)
		})
	}
}

// attachCyberRiskContext binds the authenticated user and selected channel to
// the request context consumed by the upstream cyber_policy error handler. It
// intentionally stores no token/key material. A channel is not a card: the
// internal CLI response supplies the selected credential's opaque identity.
func attachCyberRiskContext(c *gin.Context, relayInfo *relaycommon.RelayInfo) {
	if c == nil || c.Request == nil || relayInfo == nil {
		return
	}
	riskContext, _ := service.RiskRequestContextFrom(c.Request.Context())
	riskContext.UserId = relayInfo.UserId
	riskContext.UserEmail = relayInfo.UserEmail
	if riskContext.UserEmail == "" {
		riskContext.UserEmail = common.GetContextKeyString(c, constant.ContextKeyUserEmail)
	}
	riskContext.RequestId = relayInfo.RequestId
	if riskContext.RequestId == "" {
		riskContext.RequestId = c.GetString(common.RequestIdKey)
	}
	riskContext.ModelName = relayInfo.OriginModelName
	if riskContext.RequestBody == "" {
		if storage, err := common.GetBodyStorage(c); err == nil {
			if body, readErr := storage.Bytes(); readErr == nil {
				riskContext.RequestBody = service.SanitizeCyberRiskBody(body, 256*1024)
			}
		}
	}
	// Selected channels are stored in the shared context-key namespace by
	// SetupContextForSelectedChannel. The plain Gin keys are only populated for
	// a few legacy paths, so prefer the authoritative context values and fall
	// back to them for compatibility.
	riskContext.ChannelId = common.GetContextKeyInt(c, constant.ContextKeyChannelId)
	if riskContext.ChannelId == 0 {
		riskContext.ChannelId = c.GetInt("channel_id")
	}
	riskContext.ChannelName = common.GetContextKeyString(c, constant.ContextKeyChannelName)
	if riskContext.ChannelName == "" {
		riskContext.ChannelName = c.GetString("channel_name")
	}
	riskContext.CardKeyIndex = common.GetContextKeyInt(c, constant.ContextKeyChannelMultiKeyIndex)
	riskContext.CardIdentity = ""
	c.Request = c.Request.WithContext(service.WithRiskRequestContext(c.Request.Context(), riskContext))
}

func captureRequestContextAudit(c *gin.Context, relayInfo *relaycommon.RelayInfo, relayFormat types.RelayFormat) {
	if common.GetContextKeyString(c, constant.ContextKeyUserName) != "aigirl" || c.Request == nil {
		return
	}
	if !strings.HasPrefix(strings.ToLower(c.GetHeader("Content-Type")), "application/json") {
		return
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		logger.LogError(c, "failed to load request context audit body: "+err.Error())
		return
	}
	body, err := storage.Bytes()
	if err != nil {
		logger.LogError(c, "failed to read request context audit body: "+err.Error())
		return
	}
	requestPath := ""
	if c.Request.URL != nil {
		requestPath = c.Request.URL.Path
	}
	saved, err := model.SaveRequestContextAudit(model.RequestContextAuditInput{RequestId: c.GetString(common.RequestIdKey), UserId: relayInfo.UserId, Username: "aigirl", ModelName: relayInfo.OriginModelName, RequestPath: requestPath, RelayFormat: string(relayFormat), Body: body})
	if err != nil {
		logger.LogError(c, "failed to save request context audit: "+err.Error())
		return
	}
	if saved {
		c.Set("request_context_available", true)
	}
}

var upgrader = websocket.Upgrader{
	Subprotocols: []string{"realtime"}, // WS 握手支持的协议，如果有使用 Sec-WebSocket-Protocol，则必须在此声明对应的 Protocol TODO add other protocol
	CheckOrigin: func(r *http.Request) bool {
		return true // 允许跨域
	},
}

func addUsedChannel(c *gin.Context, channelId int) {
	useChannel := c.GetStringSlice("use_channel")
	useChannel = append(useChannel, fmt.Sprintf("%d", channelId))
	c.Set("use_channel", useChannel)
}

func fastTokenCountMetaForPricing(request dto.Request) *types.TokenCountMeta {
	if request == nil {
		return &types.TokenCountMeta{}
	}
	meta := &types.TokenCountMeta{
		TokenType: types.TokenTypeTokenizer,
	}
	switch r := request.(type) {
	case *dto.GeneralOpenAIRequest:
		maxCompletionTokens := lo.FromPtrOr(r.MaxCompletionTokens, uint(0))
		maxTokens := lo.FromPtrOr(r.MaxTokens, uint(0))
		if maxCompletionTokens > maxTokens {
			meta.MaxTokens = int(maxCompletionTokens)
		} else {
			meta.MaxTokens = int(maxTokens)
		}
	case *dto.OpenAIResponsesRequest:
		meta.MaxTokens = int(lo.FromPtrOr(r.MaxOutputTokens, uint(0)))
	case *dto.ClaudeRequest:
		meta.MaxTokens = int(lo.FromPtr(r.MaxTokens))
	case *dto.ImageRequest:
		// Pricing for image requests depends on ImagePriceRatio; safe to compute even when CountToken is disabled.
		return r.GetTokenCountMeta()
	default:
		// Best-effort: leave CombineText empty to avoid large allocations.
	}
	return meta
}

func getChannel(c *gin.Context, info *relaycommon.RelayInfo, retryParam *service.RetryParam) (*model.Channel, *types.NewAPIError) {
	if info.ChannelMeta == nil || service.IsPoolStageRelay(info) {
		if info.SmartSchedulingFrom != "" && !smartFallbackChannelAllowed(c.GetInt("channel_type")) {
			return nil, types.NewError(fmt.Errorf("smart scheduling requires an OpenAI or Zhipu channel"), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
		}
		autoBan := c.GetBool("auto_ban")
		autoBanInt := 1
		if !autoBan {
			autoBanInt = 0
		}
		return &model.Channel{
			Id:      c.GetInt("channel_id"),
			Type:    c.GetInt("channel_type"),
			Name:    c.GetString("channel_name"),
			AutoBan: &autoBanInt,
		}, nil
	}
	channel, selectGroup, err := service.CacheGetRandomSatisfiedChannel(retryParam)

	info.PriceData.GroupRatioInfo = helper.HandleGroupRatio(c, info)

	if err != nil {
		return nil, types.NewError(fmt.Errorf("获取分组 %s 下模型 %s 的可用渠道失败（retry）: %s", selectGroup, info.OriginModelName, err.Error()), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	if channel == nil {
		return nil, types.NewError(fmt.Errorf("分组 %s 下模型 %s 的可用渠道不存在（retry）", selectGroup, info.OriginModelName), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	if info.SmartSchedulingFrom != "" && !smartFallbackChannelAllowed(channel.Type) {
		return nil, types.NewError(fmt.Errorf("smart scheduling requires an OpenAI or Zhipu channel"), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}

	newAPIError := middleware.SetupContextForSelectedChannel(c, channel, info.OriginModelName)
	if newAPIError != nil {
		return nil, newAPIError
	}
	return channel, nil
}

func shouldAttemptTransparentFallback(c *gin.Context, apiErr *types.NewAPIError, transactional bool) bool {
	if relay.IsClientCheckpointImportFailure(apiErr) {
		return false
	}
	if service.IsAuthenticatedNativeHistoryRejection(apiErr) {
		return false
	}
	return service.IsSmartSchedulingRateLimit(apiErr) || c.GetBool("server_assistant_selected") && service.IsServerAssistantTechnicalFailure(apiErr) && !service.IsServerAssistantHistoryConflict(apiErr) || transactional && smartStreamCanFallback(apiErr)
}

func shouldRetry(c *gin.Context, openaiErr *types.NewAPIError, retryTimes int) bool {
	if service.IsAuthenticatedNativeHistoryRejection(openaiErr) {
		return false
	}
	if c != nil {
		if allowed, exists := c.Get("smart_scheduling_allowed"); exists && allowed != true {
			return false // A user opt-out also forbids outer channel failover.
		}
	}
	if c != nil && c.GetBool("server_assistant_selected") {
		return false
	}
	if openaiErr == nil {
		return false
	}
	if types.IsNonRetryablePolicyCode(fmt.Sprint(openaiErr.ToOpenAIError().Code)) {
		return false
	}
	// Never create another generation after output was committed or the caller
	// canceled. This guard precedes channel-error and retry-policy overrides.
	if c != nil && (c.GetBool("glm_upstream_response_forwarded") || c.Writer != nil && c.Writer.Written() || c.Request != nil && c.Request.Context().Err() != nil) {
		return false
	}
	if service.ShouldSkipRetryAfterChannelAffinityFailure(c) {
		return false
	}
	if c.GetBool("glm_gateway_requested") || c.GetBool("glm_thirdparty_adaptor") {
		// The third-party adapter must not switch to an official channel.
		// The fixed CLI route already owns its one same-model fallback. Never
		// replay the whole gateway chain via the outer channel retry loop.
		return false
	}
	if c.GetInt("glm_channel_attempt_limit") > 0 {
		return retryTimes > 0 && service.CanFailoverGLMChannel(c, openaiErr)
	}
	if types.IsChannelError(openaiErr) {
		return true
	}
	if types.IsSkipRetryError(openaiErr) {
		return false
	}
	if retryTimes <= 0 {
		return false
	}
	if _, ok := c.Get("specific_channel_id"); ok {
		return false
	}
	code := openaiErr.StatusCode
	if code >= 200 && code < 300 {
		return false
	}
	if code < 100 || code > 599 {
		return true
	}
	if operation_setting.IsAlwaysSkipRetryCode(openaiErr.GetErrorCode()) {
		return false
	}
	return operation_setting.ShouldRetryByStatusCode(code)
}

func processChannelError(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError) {
	logger.LogError(c, fmt.Sprintf("channel error (channel #%d, status code: %d): %s", channelError.ChannelId, err.StatusCode, common.LocalLogPreview(err.Error())))
	// 不要使用context获取渠道信息，异步处理时可能会出现渠道信息不一致的情况
	// do not use context to get channel info, there may be inconsistent channel info when processing asynchronously
	if service.ShouldDisableChannelForError(channelError, err) && channelError.AutoBan {
		gopool.Go(func() {
			service.DisableChannel(channelError, err.ErrorWithStatusCode())
		})
	}

	if constant.ErrorLogEnabled && types.IsRecordErrorLog(err) {
		// 保存错误日志到mysql中
		userId := c.GetInt("id")
		tokenName := c.GetString("token_name")
		modelName := c.GetString("original_model")
		tokenId := c.GetInt("token_id")
		userGroup := c.GetString("group")
		channelId := c.GetInt("channel_id")
		other := make(map[string]interface{})
		if c.Request != nil && c.Request.URL != nil {
			other["request_path"] = c.Request.URL.Path
		}
		other["error_type"] = err.GetErrorType()
		other["error_code"] = err.GetErrorCode()
		other["status_code"] = err.StatusCode
		other["channel_id"] = channelId
		other["channel_name"] = c.GetString("channel_name")
		other["channel_type"] = c.GetInt("channel_type")
		adminInfo := make(map[string]interface{})
		adminInfo["use_channel"] = c.GetStringSlice("use_channel")
		isMultiKey := common.GetContextKeyBool(c, constant.ContextKeyChannelIsMultiKey)
		if isMultiKey {
			adminInfo["is_multi_key"] = true
			adminInfo["multi_key_index"] = common.GetContextKeyInt(c, constant.ContextKeyChannelMultiKeyIndex)
		}
		service.AppendChannelAffinityAdminInfo(c, adminInfo)
		other["admin_info"] = adminInfo
		startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
		if startTime.IsZero() {
			startTime = time.Now()
		}
		useTimeSeconds := int(time.Since(startTime).Seconds())
		model.RecordErrorLog(c, userId, channelId, modelName, tokenName, err.MaskSensitiveErrorWithStatusCode(), tokenId, useTimeSeconds, common.GetContextKeyBool(c, constant.ContextKeyIsStream), userGroup, other)
	}

}

func RelayMidjourney(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatMjProxy, nil, nil)

	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"description": fmt.Sprintf("failed to generate relay info: %s", err.Error()),
			"type":        "upstream_error",
			"code":        4,
		})
		return
	}

	var mjErr *dto.MidjourneyResponse
	switch relayInfo.RelayMode {
	case relayconstant.RelayModeMidjourneyNotify:
		mjErr = relay.RelayMidjourneyNotify(c)
	case relayconstant.RelayModeMidjourneyTaskFetch, relayconstant.RelayModeMidjourneyTaskFetchByCondition:
		mjErr = relay.RelayMidjourneyTask(c, relayInfo.RelayMode)
	case relayconstant.RelayModeMidjourneyTaskImageSeed:
		mjErr = relay.RelayMidjourneyTaskImageSeed(c)
	case relayconstant.RelayModeSwapFace:
		mjErr = relay.RelaySwapFace(c, relayInfo)
	default:
		mjErr = relay.RelayMidjourneySubmit(c, relayInfo)
	}
	//err = relayMidjourneySubmit(c, relayMode)
	log.Println(mjErr)
	if mjErr != nil {
		statusCode := http.StatusBadRequest
		if mjErr.Code == 30 {
			mjErr.Result = "当前分组负载已饱和，请稍后再试，或升级账户以提升服务质量。"
			statusCode = http.StatusTooManyRequests
		}
		c.JSON(statusCode, gin.H{
			"description": fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result),
			"type":        "upstream_error",
			"code":        mjErr.Code,
		})
		channelId := c.GetInt("channel_id")
		logger.LogError(c, fmt.Sprintf("relay error (channel #%d, status code %d): %s", channelId, statusCode, fmt.Sprintf("%s %s", mjErr.Description, mjErr.Result)))
	}
}

func RelayNotImplemented(c *gin.Context) {
	err := types.OpenAIError{
		Message: "API not implemented",
		Type:    "new_api_error",
		Param:   "",
		Code:    "api_not_implemented",
	}
	c.JSON(http.StatusNotImplemented, gin.H{
		"error": err,
	})
}

func RelayNotFound(c *gin.Context) {
	err := types.OpenAIError{
		Message: fmt.Sprintf("Invalid URL (%s %s)", c.Request.Method, c.Request.URL.Path),
		Type:    "invalid_request_error",
		Param:   "",
		Code:    "",
	}
	c.JSON(http.StatusNotFound, gin.H{
		"error": err,
	})
}

func RelayTaskFetch(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, &dto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}
	if taskErr := relay.RelayTaskFetch(c, relayInfo.RelayMode); taskErr != nil {
		respondTaskError(c, taskErr)
	}
}

func RelayTask(c *gin.Context) {
	relayInfo, err := relaycommon.GenRelayInfo(c, types.RelayFormatTask, nil, nil)
	if err != nil {
		c.JSON(http.StatusInternalServerError, &dto.TaskError{
			Code:       "gen_relay_info_failed",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		})
		return
	}

	attachCyberRiskContext(c, relayInfo)
	if riskContext, ok := service.RiskRequestContextFrom(c.Request.Context()); ok {
		if matchedKeywords := model.MatchCyberRiskKeywords(riskContext.RequestBody); len(matchedKeywords) > 0 {
			input := service.CyberRiskEventInputFromContext(c.Request.Context(), model.CyberRiskEventKeyword, string(types.ErrorCodeRiskKeywordBlocked), service.RiskKeywordClientMessage(matchedKeywords), matchedKeywords)
			if _, recordErr := model.RecordCyberRiskEvent(input); recordErr != nil {
				common.SysLog("failed to record task keyword risk event: " + recordErr.Error())
			}
			taskErr := &dto.TaskError{Code: string(types.ErrorCodeRiskKeywordBlocked), Message: service.RiskKeywordClientMessage(matchedKeywords), StatusCode: http.StatusForbidden, LocalError: true, Error: errors.New(service.RiskKeywordClientMessage(matchedKeywords))}
			respondTaskError(c, taskErr)
			return
		}
	}
	if taskErr := relay.ResolveOriginTask(c, relayInfo); taskErr != nil {
		respondTaskError(c, taskErr)
		return
	}

	var result *relay.TaskSubmitResult
	var taskErr *dto.TaskError
	defer func() {
		if taskErr != nil && relayInfo.Billing != nil {
			relayInfo.Billing.Refund(c)
		}
		if taskErr != nil && taskErr.Code == string(types.ErrorCodeCyberPolicy) {
			service.ChargeCyberRiskFine(c, relayInfo, types.NewErrorWithStatusCode(taskErr.Error, types.ErrorCodeCyberPolicy, taskErr.StatusCode, types.ErrOptionWithSkipRetry()))
		}
	}()

	retryParam := &service.RetryParam{
		Ctx:         c,
		TokenGroup:  relayInfo.TokenGroup,
		ModelName:   relayInfo.OriginModelName,
		RequestPath: c.Request.URL.Path,
		Retry:       common.GetPointer(0),
	}

	for ; retryParam.GetRetry() <= common.RetryTimes; retryParam.IncreaseRetry() {
		var channel *model.Channel

		if lockedCh, ok := relayInfo.LockedChannel.(*model.Channel); ok && lockedCh != nil {
			channel = lockedCh
			if retryParam.GetRetry() > 0 {
				if setupErr := middleware.SetupContextForSelectedChannel(c, channel, relayInfo.OriginModelName); setupErr != nil {
					taskErr = service.TaskErrorWrapperLocal(setupErr.Err, "setup_locked_channel_failed", http.StatusInternalServerError)
					break
				}
			}
		} else {
			var channelErr *types.NewAPIError
			channel, channelErr = getChannel(c, relayInfo, retryParam)
			if channelErr != nil {
				logger.LogError(c, channelErr.Error())
				taskErr = service.TaskErrorWrapperLocal(channelErr.Err, "get_channel_failed", http.StatusInternalServerError)
				break
			}
		}

		attachCyberRiskContext(c, relayInfo)
		addUsedChannel(c, channel.Id)
		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusRequestEntityTooLarge)
			} else {
				taskErr = service.TaskErrorWrapperLocal(bodyErr, "read_request_body_failed", http.StatusBadRequest)
			}
			break
		}
		c.Request.Body = io.NopCloser(bodyStorage)

		result, taskErr = relay.RelayTaskSubmit(c, relayInfo)
		if taskErr != nil && taskErr.Code == string(types.ErrorCodeCyberPolicy) && !taskErr.LocalError {
			// Some task adaptors surface the provider error from DoResponse
			// instead of returning the raw HTTP body. Normalize that path too;
			// LocalError means RelayTaskSubmit already recorded and replaced it.
			apiErr := types.NewErrorWithStatusCode(taskErr.Error, types.ErrorCodeCyberPolicy, taskErr.StatusCode, types.ErrOptionWithSkipRetry())
			taskErr = service.TaskErrorFromAPIError(service.NormalizeCyberPolicyAPIError(c.Request.Context(), apiErr))
			taskErr.LocalError = true
		}
		if taskErr == nil {
			service.RecordChannelSuccess(channel.Id)
			break
		}

		if !taskErr.LocalError {
			processChannelError(c,
				*types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey,
					common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()),
				types.NewOpenAIError(taskErr.Error, types.ErrorCodeBadResponseStatusCode, taskErr.StatusCode))
		}

		if !shouldRetryTaskRelay(c, channel.Id, taskErr, common.RetryTimes-retryParam.GetRetry()) {
			break
		}
	}

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := fmt.Sprintf("重试：%s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}

	// ── 成功：结算 + 日志 + 插入任务 ──
	if taskErr == nil {
		if settleErr := service.SettleBilling(c, relayInfo, result.Quota); settleErr != nil {
			common.SysError("settle task billing error: " + settleErr.Error())
		}
		service.LogTaskConsumption(c, relayInfo)

		task := model.InitTask(result.Platform, relayInfo)
		task.PrivateData.UpstreamTaskID = result.UpstreamTaskID
		task.PrivateData.BillingReference = relayInfo.RequestId
		task.PrivateData.BillingSource = relayInfo.BillingSource
		task.PrivateData.SubscriptionId = relayInfo.SubscriptionId
		task.PrivateData.TokenId = relayInfo.TokenId
		task.PrivateData.NodeName = common.NodeName
		task.PrivateData.BillingContext = &model.TaskBillingContext{
			ModelPrice:      relayInfo.PriceData.ModelPrice,
			GroupRatio:      relayInfo.PriceData.GroupRatioInfo.GroupRatio,
			ModelRatio:      relayInfo.PriceData.ModelRatio,
			OtherRatios:     relayInfo.PriceData.OtherRatios,
			OriginModelName: relayInfo.OriginModelName,
			PerCallBilling:  common.StringsContains(constant.TaskPricePatches, relayInfo.OriginModelName) || relayInfo.PriceData.UsePrice,
		}
		task.Quota = result.Quota
		task.Data = result.TaskData
		task.Action = relayInfo.Action
		if insertErr := task.Insert(); insertErr != nil {
			common.SysError("insert task error: " + insertErr.Error())
		}
	}

	if taskErr != nil {
		respondTaskError(c, taskErr)
	}
}

// respondTaskError 统一输出 Task 错误响应（含 429 限流提示改写）
func respondTaskError(c *gin.Context, taskErr *dto.TaskError) {
	if taskErr.StatusCode == http.StatusTooManyRequests {
		taskErr.Message = "当前分组上游负载已饱和，请稍后再试"
	}
	c.JSON(taskErr.StatusCode, taskErr)
}

func shouldRetryTaskRelay(c *gin.Context, channelId int, taskErr *dto.TaskError, retryTimes int) bool {
	if taskErr == nil {
		return false
	}
	if service.ShouldSkipRetryAfterChannelAffinityFailure(c) {
		return false
	}
	if retryTimes <= 0 {
		return false
	}
	if _, ok := c.Get("specific_channel_id"); ok {
		return false
	}
	if taskErr.StatusCode == http.StatusTooManyRequests {
		return true
	}
	if taskErr.StatusCode == 307 {
		return true
	}
	if taskErr.StatusCode/100 == 5 {
		// 超时不重试
		if operation_setting.IsAlwaysSkipRetryStatusCode(taskErr.StatusCode) {
			return false
		}
		return true
	}
	if taskErr.StatusCode == http.StatusBadRequest {
		return false
	}
	if taskErr.StatusCode == 408 {
		// azure处理超时不重试
		return false
	}
	if taskErr.LocalError {
		return false
	}
	if taskErr.StatusCode/100 == 2 {
		return false
	}
	return true
}
