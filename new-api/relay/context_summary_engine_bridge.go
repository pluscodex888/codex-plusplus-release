package relay

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// ContextSummaryGenerator connects the durable service to the single-send
// provider transport. No public body field can create this generator or claim
// platform funding. The engine requires its own current authorization callback.
func ContextSummaryGenerator(parent *gin.Context) service.ContextSummaryGenerator {
	return contextSummaryGeneratorUsing(parent, RunContextSummaryModel)
}

func contextSummaryGeneratorUsing(parent *gin.Context, run func(*gin.Context, ContextSummaryModelRequest) (ContextSummaryModelResult, error)) service.ContextSummaryGenerator {
	return func(ctx context.Context, request service.ContextSummaryGeneration) (service.ContextSummaryGenerationResult, error) {
		var result service.ContextSummaryGenerationResult
		// This transport is platform-funded only. Ordinary compression must
		// remain on the normal metered relay, even for the same model/channel.
		if parent == nil || parent.Request == nil {
			return result, model.ErrContextSummaryInvalid
		}
		modelRequest, err := contextSummaryModelRequestFromGeneration(request)
		if err != nil {
			return result, err
		}
		child := parent.Copy()
		child.Request = parent.Request.Clone(ctx)
		response, err := run(child, modelRequest)
		result.Text, result.ActualModel = response.Text, response.ActualModel
		result.Producer = response.Producer
		result.VerifiedZeroDispatch = response.VerifiedZeroDispatch
		result.Sent = err == nil
		var transportErr *ContextSummaryModelError
		if errors.As(err, &transportErr) {
			result.Sent, result.OutcomeUnknown = transportErr.Sent, transportErr.OutcomeUnknown
		}
		if usage := response.Usage; usage != nil {
			result.Usage = model.ContextSummaryUsage{InputTokens: int64(usage.PromptTokens), OutputTokens: int64(usage.CompletionTokens), CacheReadTokens: int64(usage.PromptTokensDetails.CachedTokens), CacheWriteTokens: int64(usage.PromptTokensDetails.CachedCreationTokens), ReasoningTokens: int64(usage.CompletionTokenDetails.ReasoningTokens)}
		}
		return result, err
	}
}
