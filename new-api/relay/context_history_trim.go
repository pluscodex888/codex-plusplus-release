package relay

import (
	"encoding/json"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/QuantumNous/new-api/pkg/errorregression"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// A local trimmed checkpoint is consumed by the existing owned-history reader.
// It is not an upstream summary or an official-provider encrypted checkpoint.
func publishTrimmedContext(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, key []byte, usage *dto.Usage, failureCode string, cause error) *types.NewAPIError {
	var input []contextcompact.Object
	if err := common.DecodeJsonStrict(request.Input, &input); err != nil {
		return types.NewError(err, types.ErrorCode("context_trim_input_invalid"), types.ErrOptionWithSkipRetry())
	}
	// Target 64 KiB for optional history. Indispensable current instructions,
	// screenshots and complete tool dependencies remain exact within the existing
	// checkpoint carrier limit even when they alone exceed this reduction target.
	// The next physical destination still owns its full request token check.
	trimmed, err := contextcompact.TrimHistoryForContinuation(input, 64<<10)
	if err != nil {
		return types.NewError(err, types.ErrorCode("context_trim_current_input_too_large"), types.ErrOptionWithSkipRetry())
	}
	var prefix []contextcompact.Object
	if info.RelayMode != relayconstant.RelayModeResponsesCompact {
		value, _ := c.Get(contextCompactionOriginalPrefix)
		prefix, _ = value.([]contextcompact.Object)
	}
	item, err := (contextcompact.Codec{Key: key}).SealWithPrefix(info.UserId, trimmed, prefix)
	if err != nil {
		return types.NewError(err, types.ErrorCode("context_trim_checkpoint_unavailable"), types.ErrOptionWithSkipRetry())
	}
	wire, err := common.Marshal([]contextcompact.Object{item})
	if err == nil && len(wire) > clientHistoryInputMaxBytes {
		// Use the already deployed bounded gzip reader when base64 overhead
		// alone makes the exact current tool/instruction view unreturnable.
		// This changes representation, not history or execution receipts.
		item, err = (contextcompact.Codec{Key: key}).SealWithSummaryCompressed(info.UserId, trimmed, prefix, nil)
		if err == nil {
			wire, err = common.Marshal([]contextcompact.Object{item})
		}
	}
	if err != nil || len(wire) > clientHistoryInputMaxBytes {
		return types.NewError(errClientHistoryPacketCapacity, types.ErrorCode("context_trim_checkpoint_unavailable"), types.ErrOptionWithSkipRetry())
	}
	// Audit is best effort and never an admission gate for the continuation.
	// These bodies go only to the existing private archive, not ordinary logs.
	original, _ := common.Marshal(request)
	derived := *request
	derived.Input, _ = common.Marshal(trimmed)
	derived.PreviousResponseID, derived.Conversation = "", nil
	projected, _ := common.Marshal(&derived)
	fragment, _ := common.Marshal(map[string]any{"failure_code": failureCode, "failure": cause.Error(), "usage": usage,
		"summary_job":               c.Writer.Header().Get("X-AiOpenTool-Summary-Job"),
		"summary_state_before_trim": c.Writer.Header().Get("X-AiOpenTool-Summary-State")})
	_, archiveErr := errorregression.RecordDegradation(c.Request.Context(), failureCode, original, projected, errorregression.DegradationMetadata{
		RequestID: c.GetString(common.RequestIdKey), Model: info.OriginModelName,
		Stage: "context_summary_trim", Reason: "summary_failed_local_trim", EvidenceFormat: "rendered_request",
		Fragments: []json.RawMessage{fragment},
	})
	if archiveErr != nil {
		logContextCompactionSkip(c, info.OriginModelName, -1, "", "context_trim_archive_unavailable", nil)
	}
	if err := c.Request.Context().Err(); err != nil {
		return types.NewError(err, types.ErrorCode("context_compaction_interrupted"), types.ErrOptionWithSkipRetry())
	}
	c.Header("X-AiOpenTool-Compaction-Failure", failureCode)
	c.Header("X-AiOpenTool-Summary-State", "trimmed")
	c.Header("X-AiOpenTool-Compaction-Recovery", "trimmed-history")
	return publishContextSummaryV2(c, info, item, usage)
}
