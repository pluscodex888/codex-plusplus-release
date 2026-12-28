package relay

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/cachex"
	"github.com/QuantumNous/new-api/pkg/requesttrace"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
	"github.com/QuantumNous/new-api/pkg/serverweb"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/samber/hot"
)

func serverWebFamily(model string) string {
	model = strings.ToLower(model)
	if strings.HasPrefix(model, "grok-") {
		return "grok"
	}
	if strings.HasPrefix(model, "glm-") {
		return "glm"
	}
	if strings.HasPrefix(model, "deepseek") {
		return "deepseek"
	}
	if strings.HasPrefix(model, "gemini-") {
		return "gemini"
	}
	if strings.HasPrefix(model, "claude-") {
		return "claude"
	}
	return ""
}

var webReceiptOnce sync.Once
var webReceipts *cachex.HybridCache[string]

func serverWebReceipts() *cachex.HybridCache[string] {
	webReceiptOnce.Do(func() {
		webReceipts = cachex.NewHybridCache(cachex.HybridCacheConfig[string]{Namespace: cachex.Namespace("server_web_receipt:v1"), Redis: common.RDB, RedisCodec: cachex.StringCodec{}, RedisEnabled: func() bool { return common.RedisEnabled && common.RDB != nil }, Memory: func() *hot.HotCache[string, string] { return hot.NewHotCache[string, string](hot.LRU, 1024).Build() }})
	})
	return webReceipts
}

// Private response collector: no headers, internal function calls or partial
// errors can escape to the caller before the public Responses envelope exists.
type webRoundWriter struct {
	gin.ResponseWriter
	header   http.Header
	body     bytes.Buffer
	status   int
	err      error
	activity func() error
}

func (w *webRoundWriter) Header() http.Header { return w.header }
func (w *webRoundWriter) WriteHeader(n int)   { w.status = n }
func (w *webRoundWriter) WriteHeaderNow() {
	if w.status == 0 {
		w.status = 200
	}
}
func (w *webRoundWriter) Write(b []byte) (int, error) {
	w.WriteHeaderNow()
	if w.body.Len()+len(b) > 8*1024*1024 {
		w.err = fmt.Errorf("server web upstream response exceeds 8 MiB")
		return 0, w.err
	}
	if len(b) > 0 && w.activity != nil {
		if err := w.activity(); err != nil {
			w.err = err
			return 0, err
		}
	}
	return w.body.Write(b)
}
func (w *webRoundWriter) WriteString(s string) (int, error) { return w.Write([]byte(s)) }
func (w *webRoundWriter) Size() int                         { return w.body.Len() }
func (w *webRoundWriter) Status() int {
	if w.status == 0 {
		return 200
	}
	return w.status
}
func (w *webRoundWriter) Written() bool { return w.status != 0 }
func (w *webRoundWriter) Flush()        { w.WriteHeaderNow() }

type serverWebDependencies struct {
	round     func(*gin.Context, *relaycommon.RelayInfo) *types.NewAPIError
	execute   func(context.Context, serverweb.Query) ([]serverweb.Page, error)
	settle    func(*gin.Context, *relaycommon.RelayInfo, *dto.Usage)
	roundIdle time.Duration
}

func responsesWithServerWeb(c *gin.Context, info *relaycommon.RelayInfo, request serverweb.Object) *types.NewAPIError {
	return responsesWithServerWebUsing(c, info, request, serverWebDependencies{round: ResponsesHelper, execute: serverweb.Execute, settle: func(c *gin.Context, i *relaycommon.RelayInfo, u *dto.Usage) {
		service.PostTextConsumeQuota(c, i, u, nil)
	}})
}
func responsesWithServerWebUsing(c *gin.Context, info *relaycommon.RelayInfo, request serverweb.Object, deps serverWebDependencies) *types.NewAPIError {
	// Function-only web rounds consume a private upstream stream. A healthy long generation
	// must not expire because the previous nonstream round hid its progress.
	family := serverWebFamily(fmt.Sprint(request["model"]))
	streamRounds := family == "glm" || family == "claude"
	ctx := c.Request.Context()
	cancel := func() {}
	if !streamRounds {
		ctx, cancel = context.WithTimeoutCause(ctx, 180*time.Second, requesttrace.ServerWebDeadline)
	}
	defer cancel()
	trace := requesttrace.Get(ctx)
	trace.Event("server_web_start", map[string]any{"budget_ms": 180000, "upstream_stream": streamRounds, "idle_budget": streamRounds})
	defer func() { trace.Event("server_web_end", map[string]any{"reason": requesttrace.Reason(ctx, ctx.Err())}) }()
	originalStorage, e := common.GetBodyStorage(c)
	if e != nil {
		return types.NewError(e, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
	}
	raw, e := originalStorage.Bytes()
	if e != nil {
		return types.NewError(e, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
	}
	var original serverweb.Object
	if e = common.Unmarshal(raw, &original); e != nil {
		return types.NewError(e, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}
	// Preserve extension fields as well as the canonical request. The ordinary
	// provider pipeline still validates them; search cannot erase constraints.
	for k, v := range original {
		if _, ok := request[k]; !ok {
			request[k] = v
		}
	}
	scope := serverWebScope(c, original, info)
	queryCacheEnabled := serverWebThreadID(c, original) != ""
	cache := serverWebReceipts()
	usageMap := serverweb.Object{}
	usageCount := 0
	poolRounds := service.IsPoolStageRelay(info)
	poolRoundIndex := 0
	// Ordinary billing aggregates the reservation once; pool billing settles
	// each signed round below, using that round's actual-model price.
	defer func() {
		if usageCount > 0 && !poolRounds {
			data, err := common.Marshal(usageMap)
			if err != nil {
				return
			}
			var usage dto.Usage
			if common.Unmarshal(data, &usage) == nil {
				deps.settle(c, info, &usage)
			}
		}
	}()
	stream, _ := request["stream"].(bool)
	sequence := 0
	responseID := ""
	var upstreamErr *types.NewAPIError
	cachedExecute := serverweb.WithQueryCache(deps.execute,
		func(key string) ([]serverweb.Page, bool, error) {
			if !queryCacheEnabled {
				return nil, false, nil
			}
			data, found, err := cache.Get(scope + ":" + key)
			if err != nil || !found {
				return nil, found, err
			}
			var pages []serverweb.Page
			err = common.Unmarshal([]byte(data), &pages)
			return pages, true, err
		},
		func(key string, pages []serverweb.Page) error {
			if !queryCacheEnabled {
				return nil
			}
			data, err := common.Marshal(pages)
			if err != nil {
				return err
			}
			return cache.SetWithTTL(scope+":"+key, string(data), 24*time.Hour)
		},
		func(err error) { logger.LogError(c, "server web query cache write failed: "+err.Error()) })
	host := serverweb.Host{Execute: cachedExecute,
		HistoryDrop: func(drop serverweb.HistoryDrop) {
			logConversationHistoryDrop(c, info, drop.Index, drop.Type, drop.ID, drop.Reason, responsescompat.HistoryDrop{Body: drop.Body})
		},
		Load: func(id string) ([]serverweb.Object, error) {
			data, ok, err := getServerWebReceipt(scope + ":" + id)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, fmt.Errorf("%w: %s", serverweb.ErrHistoryNotFound, id)
			}
			var receipt []serverweb.Object
			err = common.Unmarshal([]byte(data), &receipt)
			return receipt, err
		},
		Save: func(id string, receipt []serverweb.Object) error {
			data, err := common.Marshal(receipt)
			if err != nil {
				return err
			}
			return saveServerWebReceipt(scope+":"+id, string(data))
		},
	}
	host.Round = func(roundCtx context.Context, body serverweb.Object) (serverweb.Object, error) {
		idle := deps.roundIdle
		if idle <= 0 {
			idle = 180 * time.Second
		}
		activity := func() error { return nil }
		if streamRounds {
			var stop context.CancelFunc
			var progress func()
			roundCtx, progress, stop = serverWebIdleContext(roundCtx, idle)
			defer stop()
			// The host owns this transport override. Keep Run's canonical request
			// and its tool/history state independent of streaming implementation.
			cloned := make(serverweb.Object, len(body))
			for key, value := range body {
				cloned[key] = value
			}
			body = cloned
			body["stream"] = true
			lastNotice := time.Time{}
			activity = func() error {
				progress()
				if !stream || time.Since(lastNotice) < time.Second {
					return nil
				}
				lastNotice = time.Now()
				// Native clients can ignore comments for their SSE idle deadline.
				// Run emits a sequenced status event, without private model/tool data.
				return serverweb.ReportProgress(roundCtx)
			}
		}
		data, err := common.Marshal(body)
		if err != nil {
			return nil, err
		}
		var req dto.OpenAIResponsesRequest
		if err = common.Unmarshal(data, &req); err != nil {
			return nil, err
		}
		storage, err := common.CreateBodyStorage(data)
		if err != nil {
			return nil, err
		}
		defer storage.Close()
		child := c.Copy()
		// These private rounds derive from the already recovered client view.
		// Their internal search calls must not reuse the parent's input admission.
		clearPrivateHistoryContext(child)
		child.Request = c.Request.Clone(roundCtx)
		child.Request.Body = io.NopCloser(bytes.NewReader(data))
		child.Request.ContentLength = int64(len(data))
		child.Set(common.KeyBodyStorage, storage)
		writer := &webRoundWriter{ResponseWriter: c.Writer, header: make(http.Header), activity: activity}
		child.Writer = writer
		next := *info
		next.Request = &req
		next.IsStream = streamRounds
		next.GLMGatewayPrivateRound = streamRounds
		next.DisablePing = true
		next.GLMToolCodec = nil
		next.SmartSchedulingSessionID = ""
		if estimate, estimateErr := service.EstimateRequestToken(child, req.GetTokenCountMeta(), &next); estimateErr == nil && estimate > 0 {
			next.SetEstimatePromptTokens(estimate)
		}
		if err := service.BeginPoolServerWebRound(info, &next, poolRoundIndex); err != nil {
			upstreamErr = types.NewErrorWithStatusCode(err, types.ErrorCode("pool_server_web_round_rejected"), http.StatusBadGateway, types.ErrOptionWithSkipRetry())
			return nil, upstreamErr
		}
		poolRoundIndex++
		if poolRounds {
			common.SetContextKey(child, common.RequestIdKey, next.RequestId)
			trace.Event("server_web_pool_round", map[string]any{"root_request_id": info.RequestId, "round_request_id": next.RequestId, "round_index": poolRoundIndex - 1})
		}
		var roundUsage *dto.Usage
		next.ServerWebUsageCollector = func(usage *dto.Usage) {
			if usage != nil {
				copyUsage := *usage
				roundUsage = &copyUsage
			}
			encoded, err := common.Marshal(usage)
			if err != nil {
				return
			}
			var value serverweb.Object
			if common.Unmarshal(encoded, &value) == nil {
				serverweb.MergeUsage(usageMap, value)
				usageCount++
			}
		}
		upstreamErr = deps.round(child, &next)
		if poolRounds {
			// Each signed transaction has its own frozen actual-model price and
			// receipt. Aggregating all generations into round zero is incorrect.
			if roundUsage != nil {
				deps.settle(child, &next, roundUsage)
			}
			if upstreamErr == nil {
				if err := service.CompletePoolStageRelay(&next); err != nil {
					upstreamErr = types.NewErrorWithStatusCode(err, types.ErrorCode("pool_server_web_settlement_pending"), http.StatusBadGateway, types.ErrOptionWithSkipRetry())
				}
			}
		}
		if cause := context.Cause(roundCtx); cause == serverWebIdleDeadline {
			upstreamErr = types.NewErrorWithStatusCode(cause, types.ErrorCode("server_web_upstream_idle_timeout"), http.StatusGatewayTimeout, types.ErrOptionWithSkipRetry())
		}
		if upstreamErr != nil {
			return nil, upstreamErr
		}
		if writer.err != nil {
			return nil, writer.err
		}
		if writer.Status() != 200 {
			return nil, fmt.Errorf("server web upstream HTTP %d", writer.Status())
		}
		if streamRounds {
			return serverWebRoundResponse(writer.body.Bytes())
		}
		var result serverweb.Object
		if err = common.Unmarshal(writer.body.Bytes(), &result); err != nil {
			return nil, fmt.Errorf("invalid upstream Responses body: %w", err)
		}
		return result, nil
	}
	if stream {
		host.Emit = func(event serverweb.Object) error {
			sequence, _ = event["sequence_number"].(int)
			if r, ok := event["response"].(map[string]any); ok {
				if id, ok := r["id"].(string); ok {
					responseID = id
				}
			}
			data, err := common.Marshal(event)
			if err != nil {
				return err
			}
			c.Header("Content-Type", "text/event-stream; charset=utf-8")
			c.Header("Cache-Control", "no-cache")
			_, err = fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", event["type"], data)
			c.Writer.Flush()
			return err
		}
	}
	result, err := serverweb.Run(ctx, request, host)
	if err != nil {
		failure := types.NewErrorWithStatusCode(err, types.ErrorCode("server_web_search_failed"), http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		if upstreamErr != nil {
			failure = upstreamErr
			types.ErrOptionWithSkipRetry()(failure)
		}
		c.Header("X-Should-Retry", "false")
		if stream && c.Writer.Written() {
			detail := failure.ToOpenAIError()
			event := serverweb.Object{"type": "response.failed", "sequence_number": sequence + 1, "response": serverweb.Object{"id": responseID, "object": "response", "status": "failed", "error": detail, "output": []any{}}}
			data, _ := common.Marshal(event)
			fmt.Fprintf(c.Writer, "event: response.failed\ndata: %s\n\n", data)
			c.Writer.Flush()
			c.Set("glm_upstream_response_forwarded", true)
		}
		return failure
	}
	if (info.SmartSchedulingActive || info.ContextSummaryResponseObserver != nil) && (info.SmartSchedulingSessionID != "" || info.ContextSummaryResponseObserver != nil) {
		data, marshalErr := common.Marshal(result)
		if marshalErr == nil {
			if recordErr := service.ObserveCompletedRelayResponse(info, data, true); recordErr != nil {
				logger.LogError(c, "failed to record server web session: "+recordErr.Error())
			}
		}
	}
	if !stream {
		c.JSON(http.StatusOK, result)
	}
	return nil
}

func needsServerWebForChannel(request serverweb.Object, apiType int, providerTypes ...string) bool {
	family := serverWebFamily(fmt.Sprint(request["model"]))
	if family == "claude" {
		providerType := "unknown"
		if len(providerTypes) > 0 {
			providerType = providerTypes[0]
		}
		if providerType == "official" {
			return false
		}
		return (providerType == "kiro" || apiType != constant.APITypeAnthropic) && serverweb.Needs(request)
	}
	if family == "grok" {
		return serverweb.Needs(request)
	}
	if family == "gemini" && apiType != constant.APITypeGemini && apiType != constant.APITypeVertexAi {
		// A GPT-compatible CPA endpoint cannot consume generateContent googleSearch.
		// Run search here and send ordinary functions through that endpoint.
		return serverweb.Needs(request)
	}
	return family != "" && serverweb.NeedsLocal(request, family)
}
