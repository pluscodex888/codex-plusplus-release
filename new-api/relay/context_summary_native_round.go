package relay

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// A native response is a complete canonical window, never just its opaque item.
// The pure round neither writes the caller response nor settles caller billing.
type nativeCompactionRoundResult struct {
	RawResponse, Input []byte
	Response           map[string]any
	Usage              *dto.Usage
	Info               *relaycommon.RelayInfo
}

func runNativeCompactionRoundUsing(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, deps contextCompactionDependencies) (result nativeCompactionRoundResult, failure *types.NewAPIError) {
	fail := func(err error, code string) *types.NewAPIError {
		return types.NewErrorWithStatusCode(err, types.ErrorCode(code), http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	var input []any
	if err := common.DecodeJsonStrict(request.Input, &input); err != nil {
		return result, fail(err, "context_compaction_invalid")
	}
	if len(input) == 0 {
		return result, fail(errors.New("native compaction history is empty"), "context_compaction_no_reduction")
	}
	last, _ := input[len(input)-1].(map[string]any)
	if last["type"] == "compaction_trigger" {
		input = input[:len(input)-1]
	}
	rawInput, err := common.Marshal(input)
	if err != nil {
		return result, fail(err, "context_compaction_invalid")
	}
	compactRequest := &dto.OpenAIResponsesCompactionRequest{Model: request.Model, Input: rawInput, Instructions: request.Instructions, PreviousResponseID: request.PreviousResponseID}
	raw, err := common.Marshal(compactRequest)
	if err != nil {
		return result, fail(err, "context_compaction_invalid")
	}
	storage, err := common.CreateBodyStorage(raw)
	if err != nil {
		return result, fail(err, "context_compaction_invalid")
	}
	defer storage.Close()
	ctx, cancel := context.WithTimeout(c.Request.Context(), 180*time.Second)
	defer cancel()
	child := c.Copy()
	clearPrivateHistoryContext(child)
	child.Request = c.Request.Clone(ctx)
	child.Request.URL.Path = "/v1/responses/compact"
	child.Request.Body = io.NopCloser(bytes.NewReader(raw))
	child.Request.ContentLength = int64(len(raw))
	child.Set(common.KeyBodyStorage, storage)
	child.Set(contextCompactionNativeRound, true)
	common.SetContextKey(child, constant.ContextKeyChannelParamOverride, map[string]interface{}{})
	writer := &webRoundWriter{ResponseWriter: c.Writer, header: make(http.Header)}
	child.Writer = writer
	next := *info
	if !c.GetBool(contextCompactionNativeRound) {
		// A dual round installs its own observer explicitly. A standalone
		// private round must not feed its output into the outer task collector.
		next.ContextSummaryResponseObserver = nil
	}
	next.Request = compactRequest
	next.RelayMode = relayconstant.RelayModeResponsesCompact
	next.RelayFormat = types.RelayFormatOpenAIResponsesCompaction
	next.RequestURLPath = "/v1/responses/compact"
	next.IsStream, next.DisablePing = false, true
	next.SmartSchedulingActive = false
	result.Info = &next
	next.ServerWebUsageCollector = func(u *dto.Usage) {
		if u != nil {
			copy := *u
			result.Usage = &copy
		}
	}
	if ctx.Err() != nil {
		return result, fail(ctx.Err(), "context_compaction_interrupted")
	}
	if upstreamErr := deps.round(child, &next); upstreamErr != nil {
		return result, types.NewErrorWithStatusCode(upstreamErr, upstreamErr.GetErrorCode(), upstreamErr.StatusCode, types.ErrOptionWithSkipRetry())
	}
	if ctx.Err() != nil {
		return result, fail(ctx.Err(), "context_compaction_interrupted")
	}
	if writer.err != nil {
		return result, fail(writer.err, "context_compaction_incomplete")
	}
	var response map[string]any
	if err = common.DecodeJsonStrict(writer.body.Bytes(), &response); err != nil {
		return result, fail(err, "context_compaction_incomplete")
	}
	if writer.Status() != http.StatusOK || response["object"] != "response.compaction" || response["error"] != nil || response["incomplete_details"] != nil {
		return result, fail(errors.New("native compaction did not complete"), "context_compaction_incomplete")
	}
	output, ok := response["output"].([]any)
	_, measuredUsage := response["usage"].(map[string]any)
	if !ok || !hasNativeCompactionHistory(output) || result.Usage == nil || !measuredUsage {
		return result, fail(errors.New("native compaction has no checkpoint or usage"), "context_compaction_incomplete")
	}
	for _, value := range output {
		item, ok := value.(map[string]any)
		if !ok {
			return result, fail(errors.New("native compaction output is invalid"), "context_compaction_incomplete")
		}
		if item["type"] == "compaction" {
			content, _ := item["encrypted_content"].(string)
			if content == "" {
				return result, fail(errors.New("native compaction checkpoint is empty"), "context_compaction_incomplete")
			}
		}
	}
	result.RawResponse = append([]byte(nil), writer.body.Bytes()...)
	result.Input = append([]byte(nil), rawInput...)
	result.Response = response
	return result, nil
}
