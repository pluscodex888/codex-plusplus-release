package relay

import (
	"context"
	"errors"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// This is the complete Responses envelope built by the summary relay. A route
// tokenizer must count this envelope, including instructions and framing, not
// only the service engine's source JSON. Provider adaptors may still transform
// it; a policy for such a route must account for that final transformation too.
// Neither the envelope nor its plaintext belongs in a budget diagnostic log.
type contextSummaryPayload struct {
	request dto.OpenAIResponsesRequest
	wire    []byte
}

// The route owns tokenization and any provider-specific conversion overhead.
// A byte count or a model-name guess is not a tokenizer implementation.
type contextSummaryPayloadCounter func(context.Context, service.ContextSummaryTarget, []byte) (int64, error)

// The resolver must bind the public request model to input.Target through the
// current channel mapping. It must not infer the tokenizer from a public alias.
// These measurement helpers are opt-in; they do not install a production
// capacity resolver or change the engine's unconfigured legacy budget.
func measureOrdinaryContextSummaryPayload(ctx context.Context, c *gin.Context, request *dto.OpenAIResponsesRequest, input service.ContextSummaryModelBudgetInput, counter contextSummaryPayloadCounter) (int64, error) {
	if input.Purpose != model.ContextSummaryOrdinary || counter == nil {
		return 0, model.ErrContextSummaryInvalid
	}
	var incremental struct {
		Sources []contextsummary.PromptSource `json:"sources"`
	}
	if common.DecodeJsonStrict([]byte(input.Input), &incremental) != nil || len(incremental.Sources) == 0 {
		return 0, model.ErrContextSummaryInvalid
	}
	payload, err := ordinaryContextSummaryPayload(c, request, incremental.Sources)
	if err != nil {
		return 0, err
	}
	return countContextSummaryPayload(ctx, input.Target, payload, counter)
}

func measureAdvancedContextSummaryPayload(ctx context.Context, input service.ContextSummaryModelBudgetInput, format contextSummaryPayloadInput, counter contextSummaryPayloadCounter) (int64, error) {
	if counter == nil {
		return 0, model.ErrContextSummaryInvalid
	}
	request, err := contextSummaryModelRequestFromGeneration(service.ContextSummaryGeneration{
		Target: input.Target, Purpose: input.Purpose, Instructions: input.Instructions, Input: input.Input,
	})
	if err != nil {
		return 0, err
	}
	payload, err := privateContextSummaryPayload(request, format)
	if err != nil {
		return 0, err
	}
	return countContextSummaryPayload(ctx, input.Target, payload, counter)
}

func countContextSummaryPayload(ctx context.Context, target service.ContextSummaryTarget, payload contextSummaryPayload, counter contextSummaryPayloadCounter) (int64, error) {
	if ctx == nil {
		return 0, model.ErrContextSummaryInvalid
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	count, err := counter(ctx, target, payload.wire)
	if canceled := ctx.Err(); canceled != nil {
		return 0, canceled
	}
	return count, err
}

func ordinaryContextSummaryPayload(c *gin.Context, request *dto.OpenAIResponsesRequest, sources []contextsummary.PromptSource, planInstructions ...string) (contextSummaryPayload, error) {
	if c == nil || request == nil {
		return contextSummaryPayload{}, model.ErrContextSummaryInvalid
	}
	material, err := common.Marshal(sources)
	if err != nil {
		return contextSummaryPayload{}, errors.New("context_summary_v2_material_invalid")
	}
	instructions, err := contextSummaryV2BudgetInstructions(c)
	if err != nil {
		return contextSummaryPayload{}, err
	}
	for _, extra := range planInstructions {
		instructions += " " + extra
	}
	return encodeContextSummaryPayload(request.Model, instructions,
		[]map[string]any{{"role": "user", "content": string(material)}},
		contextCompactionOutputTokens, true, request.Reasoning, request.ServiceTier)
}

// The CPA private summary contract accepts a string input. The direct provider
// adaptor path uses a user message. Keep those wire contracts distinct while
// sharing the exact builder with preflight measurement.
type contextSummaryPayloadInput uint8

const (
	contextSummaryMessageInput contextSummaryPayloadInput = iota
	contextSummaryTextInput
)

func privateContextSummaryPayload(request ContextSummaryModelRequest, format contextSummaryPayloadInput) (contextSummaryPayload, error) {
	var input any
	switch format {
	case contextSummaryMessageInput:
		input = []map[string]any{{"role": "user", "content": request.Input}}
	case contextSummaryTextInput:
		input = request.Input
	default:
		return contextSummaryPayload{}, model.ErrContextSummaryInvalid
	}
	var reasoning *dto.Reasoning
	if request.ReasoningEffort != "" {
		reasoning = &dto.Reasoning{Effort: request.ReasoningEffort}
	}
	return encodeContextSummaryPayload(request.Model, request.Instructions, input,
		request.MaxOutputTokens, false, reasoning, "")
}

func encodeContextSummaryPayload(modelName, instructions string, input any, outputTokens uint, stream bool, reasoning *dto.Reasoning, serviceTier string) (contextSummaryPayload, error) {
	payload := map[string]any{"model": modelName, "stream": stream, "store": false,
		"max_output_tokens": outputTokens, "instructions": instructions, "input": input}
	if reasoning != nil {
		payload["reasoning"] = reasoning
	}
	if serviceTier != "" {
		payload["service_tier"] = serviceTier
	}
	wire, err := common.Marshal(payload)
	if err != nil {
		return contextSummaryPayload{}, err
	}
	var request dto.OpenAIResponsesRequest
	if err := common.Unmarshal(wire, &request); err != nil {
		return contextSummaryPayload{}, err
	}
	return contextSummaryPayload{request: request, wire: wire}, nil
}

// Used before counting as well as dispatch: the visible-output instruction is
// part of the prompt. It is not proof of an upstream hard output-token limit.
func contextSummaryModelRequestFromGeneration(request service.ContextSummaryGeneration) (ContextSummaryModelRequest, error) {
	if request.Purpose != model.ContextSummaryAdvanced {
		return ContextSummaryModelRequest{}, model.ErrContextSummaryInvalid
	}
	id, err := strconv.Atoi(request.Target.Provider)
	if err != nil || id <= 0 {
		return ContextSummaryModelRequest{}, model.ErrContextSummaryInvalid
	}
	return ContextSummaryModelRequest{ChannelID: id, Model: request.Target.Model,
		ReasoningEffort: request.Target.Effort,
		Instructions:    request.Instructions + " " + contextCompactionVisibleLimitInstruction,
		Input:           request.Input, MaxOutputTokens: contextCompactionOutputTokens,
		Deadline: request.Deadline, BeforeSend: request.BeforeSend,
		InternalCapability: &ContextSummaryCapability{JobID: request.JobID, InvocationID: request.InvocationID,
			Scope: request.Scope, SourceDigest: request.SourceDigest, Purpose: request.Purpose,
			IsFallback: request.IsFallback, OriginalModel: request.Original.Model}}, nil
}
