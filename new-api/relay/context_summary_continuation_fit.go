package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const continuationFitMetadataKey = "aiopentool_continuation_fit"
const continuationFitContextKey = "context_summary_continuation_fit_candidate"
const continuationFitMaxBytes = 4 << 20 // Optional measurement memory bound, not a token limit.

type continuationFitOptIn struct {
	Version          int                        `json:"version"`
	Nonce            string                     `json:"nonce"`
	InputDigest      string                     `json:"input_digest"`
	ControlsDigest   string                     `json:"controls_digest"`
	EnvelopeDigest   string                     `json:"envelope_digest"`
	EnvelopeNonInput map[string]json.RawMessage `json:"envelope_noninput"`
}

type continuationFitCandidate struct {
	OptIn           continuationFitOptIn
	Input           []byte
	Wire            []byte
	Model           string
	Route           *service.PoolPlanModelCapacityKey
	RequestID       string
	UserID          int
	TokenID         int
	ObservationOnly bool
	Restoration     *continuationFitRestoration
}

type continuationFitResult struct {
	Version             int    `json:"version"`
	Nonce               string `json:"nonce"`
	InputDigest         string `json:"input_digest"`
	ControlsDigest      string `json:"controls_digest"`
	EnvelopeDigest      string `json:"envelope_digest"`
	Model               string `json:"model"`
	RuntimeRevision     string `json:"runtime_revision"`
	CapacityRevision    string `json:"capacity_revision"`
	IssuedAt            int64  `json:"issued_at"`
	ExpiresAt           int64  `json:"expires_at"`
	MeasuredInputTokens int64  `json:"measured_input_tokens"`
	ContextWindowTokens int64  `json:"context_window_tokens"`
	MaxInputTokens      int64  `json:"max_input_tokens"`
	OutputReserveTokens int64  `json:"output_reserve_tokens"`
	SafetyTokens        int64  `json:"safety_tokens"`
	// Already included in MeasuredInputTokens; clients must not add it twice.
	WrapperReserveTokens   int64  `json:"wrapper_reserve_tokens"`
	MeasurementMethod      string `json:"measurement_method"`
	MeasuredEnvelopeDigest string `json:"measured_envelope_digest"`
	DigestAlgorithm        string `json:"digest_algorithm"`
	OriginEnvelopeDigest   string `json:"origin_envelope_digest,omitempty"`
	SourceInputDigest      string `json:"source_input_digest,omitempty"`
	CheckpointCount        int    `json:"checkpoint_count,omitempty"`
	RestorationMethod      string `json:"restoration_method,omitempty"`
}

// The DTO for /responses/compact deliberately has no metadata/tools fields.
// Read the opt-in from the immutable original body, never infer missing final
// business controls from the smaller compact DTO. Nothing here dispatches.
func captureContextSummaryContinuationFit(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) {
	delete(c.Keys, continuationFitContextKey)
	if len(request.Metadata) > 0 {
		request.Metadata = stripContinuationFitMetadataObject(request.Metadata)
	}
	if info.RelayMode != relayconstant.RelayModeResponsesCompact || info.UserId <= 0 || c.GetBool(contextCompactionPrivateRound) || c.GetBool(contextCompactionNativeRound) {
		return
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil || storage.Size() > continuationFitMaxBytes {
		return
	}
	raw, err := storage.Bytes()
	if err != nil {
		return
	}
	candidate := parseContinuationFitCandidate(raw)
	if value, exists := c.Get(continuationFitExpansionKey); exists {
		// The controller has already replaced BodyStorage with the authenticated
		// expansion. Only its private mapping can recover the original binding.
		if expanded, ok := value.(*continuationFitCandidate); ok && expanded != nil &&
			expanded.Restoration != nil && continuationFitSameInput(expanded.Input, request.Input) &&
			continuationFitRestorationCurrent(c, info, expanded) {
			candidate = expanded
		}
	}
	if candidate != nil && candidate.OptIn.Version == 2 && candidate.Restoration == nil {
		return
	}
	if candidate != nil && continuationFitSameInput(candidate.Input, request.Input) {
		c.Set(continuationFitContextKey, candidate)
	}
}

func bindContextSummaryContinuationFitRoute(c *gin.Context, info *relaycommon.RelayInfo) {
	value, exists := c.Get(continuationFitContextKey)
	candidate, ok := value.(*continuationFitCandidate)
	if !exists || !ok || candidate == nil || info.ChannelMeta == nil || info.ChannelType != constant.ChannelTypeOpenAI || info.RequestId == "" || info.UserId <= 0 || info.TokenId <= 0 || len(info.ParamOverride) != 0 {
		return
	}
	mapped, err := contextcompact.ResolveModel(candidate.Model, common.GetContextKeyString(c, constant.ContextKeyChannelModelMapping))
	if err != nil || mapped != info.UpstreamModelName {
		return
	}
	key, ok := service.PoolRequestModelCapacityKey(info)
	if !ok {
		// A broken existing billing owner must not be silently rebound. The
		// observation-only path is for negotiated native compact, which the
		// controller deliberately excludes from outer pool settlement.
		if _, owns := info.Billing.(*service.PoolStageBillingSettler); owns || info.RelayMode != relayconstant.RelayModeResponsesCompact || !hasContextSummaryV2Selection(c) || !c.GetBool(ContextCompactionRequestKey) {
			return
		}
		key, ok = service.ObservePoolPlanModelCapacityKey(info.ChannelId, mapped, time.Now())
		candidate.ObservationOnly = true
	}
	if !ok || key.ChannelID != info.ChannelId || key.Model != mapped {
		return
	}
	candidate.Route = &key
	candidate.RequestID, candidate.UserID, candidate.TokenID = info.RequestId, info.UserId, info.TokenId
}

func parseContinuationFitCandidate(raw []byte) *continuationFitCandidate {
	if len(raw) > continuationFitMaxBytes || !continuationFitValidUnicode(raw) {
		return nil
	}
	var body map[string]json.RawMessage
	if common.DecodeJsonStrict(raw, &body) != nil {
		return nil
	}
	var metadata map[string]json.RawMessage
	if common.Unmarshal(body["metadata"], &metadata) != nil {
		return nil
	}
	var opt continuationFitOptIn
	if common.DecodeJsonStrict(metadata[continuationFitMetadataKey], &opt) != nil || (opt.Version != 1 && opt.Version != 2) || len(opt.Nonce) < 16 || len(opt.Nonce) > 128 || strings.TrimSpace(opt.Nonce) != opt.Nonce {
		return nil
	}
	for _, digest := range []string{opt.InputDigest, opt.ControlsDigest, opt.EnvelopeDigest} {
		if len(digest) != 64 || strings.Trim(digest, "0123456789abcdef") != "" {
			return nil
		}
	}
	var publicModel, finalModel string
	if common.Unmarshal(body["model"], &publicModel) != nil || publicModel == "" ||
		common.Unmarshal(opt.EnvelopeNonInput["model"], &finalModel) != nil || finalModel != publicModel {
		return nil
	}
	// Native may carry instructions entirely in input and advertise no tools.
	// Missing fields remain absent; never fill controls from older history.
	if value, exists := opt.EnvelopeNonInput["instructions"]; exists && common.GetJsonType(value) != "string" {
		return nil
	}
	if value, exists := opt.EnvelopeNonInput["tools"]; exists && common.GetJsonType(value) != "array" {
		return nil
	}
	if _, exists := opt.EnvelopeNonInput["input"]; exists {
		return nil
	}
	// References and server-owned slices are not complete business input.
	for _, key := range []string{"previous_response_id", "conversation"} {
		for _, value := range []json.RawMessage{body[key], opt.EnvelopeNonInput[key]} {
			if len(value) > 0 && string(value) != "null" && string(value) != `""` {
				return nil
			}
		}
	}
	var input []map[string]json.RawMessage
	if common.Unmarshal(body["input"], &input) != nil || len(input) < 2 {
		return nil
	}
	last := input[len(input)-1]
	if len(last) != 1 || string(last["type"]) != `"compaction_trigger"` {
		return nil
	}
	checkpoints := 0
	for _, item := range input[:len(input)-1] {
		if len(item) == 0 {
			return nil
		}
		var kind string
		_ = common.Unmarshal(item["type"], &kind)
		if kind == "" {
			var role string
			if common.Unmarshal(item["role"], &role) != nil || (role != "user" && role != "developer" && role != "system" && role != "assistant") ||
				(common.GetJsonType(item["content"]) != "string" && common.GetJsonType(item["content"]) != "array") {
				return nil
			}
		}
		switch kind {
		case "", "message", "function_call", "function_call_output", "custom_tool_call", "custom_tool_call_output", "reasoning":
			var value any
			raw, err := common.Marshal(item)
			if err != nil || common.DecodeJsonStrict(raw, &value) != nil || !continuationFitTextOnly(value) {
				return nil
			}
		case "compaction":
			if opt.Version != 2 || !continuationFitOwnedCheckpoint(item) {
				return nil
			}
			checkpoints++
		default:
			return nil
		}
	}
	if opt.Version == 2 && checkpoints == 0 {
		return nil
	}
	// Reject non-text/opaque content recursively. Its token cost cannot be
	// established by the text tokenizer; this only disables optional recovery.
	var value any
	if common.DecodeJsonStrict(body["input"], &value) != nil || (opt.Version == 1 && !continuationFitTextOnly(value)) {
		return nil
	}
	measurementInput, err := common.Marshal(input[:len(input)-1])
	if err != nil {
		return nil
	}
	opt.EnvelopeNonInput["metadata"] = stripContinuationFitMetadataObject(opt.EnvelopeNonInput["metadata"])
	if len(opt.EnvelopeNonInput["metadata"]) == 0 {
		delete(opt.EnvelopeNonInput, "metadata")
	}
	opt.EnvelopeNonInput["input"] = measurementInput
	wire, err := common.Marshal(opt.EnvelopeNonInput)
	delete(opt.EnvelopeNonInput, "input")
	if err != nil || len(wire) > continuationFitMaxBytes {
		return nil
	}
	return &continuationFitCandidate{OptIn: opt, Input: append([]byte(nil), body["input"]...), Wire: wire, Model: publicModel}
}

func continuationFitTextOnly(value any) bool {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			if !continuationFitTextOnly(item) {
				return false
			}
		}
	case map[string]any:
		for key, item := range v {
			switch key {
			case "encrypted_content", "encrypted_reasoning", "image_url", "file_id", "file_data", "audio", "video":
				return false
			}
			if key == "type" {
				if kind, ok := item.(string); ok {
					switch kind {
					case "message", "function_call", "function_call_output", "custom_tool_call", "custom_tool_call_output", "reasoning", "compaction_trigger", "input_text", "output_text", "text", "summary_text":
					default:
						return false
					}
				}
			}
			if !continuationFitTextOnly(item) {
				return false
			}
		}
	}
	return true
}

func continuationFitSameInput(a, b []byte) bool {
	var left, right any
	if common.DecodeJsonStrict(a, &left) != nil || common.DecodeJsonStrict(b, &right) != nil {
		return false
	}
	x, err := common.Marshal(left)
	if err != nil {
		return false
	}
	y, err := common.Marshal(right)
	return err == nil && bytes.Equal(x, y)
}

func stripContinuationFitMetadataObject(raw []byte) []byte {
	var metadata map[string]json.RawMessage
	if common.Unmarshal(raw, &metadata) != nil {
		return raw
	}
	if _, exists := metadata[continuationFitMetadataKey]; !exists {
		return raw
	}
	delete(metadata, continuationFitMetadataKey)
	if len(metadata) == 0 {
		return nil
	}
	encoded, err := common.Marshal(metadata)
	if err != nil {
		return raw
	}
	return encoded
}

// Also applies to raw passthrough and CPA-owned history: the negotiation is
// never a provider parameter, even when the optional fit is unavailable.
func stripContinuationFitMetadata(body []byte) ([]byte, error) {
	if !bytes.Contains(body, []byte(continuationFitMetadataKey)) {
		return body, nil
	}
	var envelope map[string]json.RawMessage
	if err := common.Unmarshal(body, &envelope); err != nil {
		return nil, err
	}
	before := envelope["metadata"]
	after := stripContinuationFitMetadataObject(before)
	if bytes.Equal(before, after) {
		return body, nil
	}
	if len(after) == 0 {
		delete(envelope, "metadata")
	} else {
		envelope["metadata"] = after
	}
	return common.Marshal(envelope)
}

func withContextSummaryContinuationFit(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, failure *types.NewAPIError) *types.NewAPIError {
	if failure == nil || failure.StatusCode != http.StatusBadRequest || failure.GetErrorCode() != "context_summary_v2_no_reduction" ||
		(!errors.Is(failure, errContextSummaryNoReduction) && !errors.Is(failure, errContextSummaryNoTextBudget) && !errors.Is(failure, contextsummary.ErrExactSummarySource)) || c == nil || c.Request.Context().Err() != nil ||
		info == nil || info.UserId <= 0 || info.ChannelMeta == nil || info.ChannelType != constant.ChannelTypeOpenAI || len(info.ParamOverride) != 0 {
		return failure
	}
	value, exists := c.Get(continuationFitContextKey)
	candidate, ok := value.(*continuationFitCandidate)
	if !exists || !ok || candidate == nil || request == nil || !continuationFitSameInput(candidate.Input, request.Input) {
		return failure
	}
	if candidate.OptIn.Version == 2 && !continuationFitRestorationCurrent(c, info, candidate) {
		return failure
	}
	mapped, err := contextcompact.ResolveModel(candidate.Model, common.GetContextKeyString(c, constant.ContextKeyChannelModelMapping))
	if err != nil || mapped != info.UpstreamModelName {
		return failure
	}
	if candidate.Route == nil || candidate.RequestID != info.RequestId || candidate.UserID != info.UserId || candidate.TokenID != info.TokenId || candidate.Route.ChannelID != info.ChannelId || candidate.Route.Model != mapped || !continuationFitRouteCurrent(candidate, info) {
		return failure
	}
	key := *candidate.Route
	now := time.Now()
	observations, ok := service.LookupPoolPlanModelCapacities(key, now)
	if !ok {
		return failure
	}
	target := service.ContextSummaryTarget{Model: mapped, Provider: strconv.Itoa(info.ChannelId)}
	result := measureContextSummaryContinuationFit(c.Request.Context(), candidate, target, observations, now, contextSummaryRouteCounter(observations))
	if result == nil {
		return failure
	}
	// Capacity is a current response snapshot. Directory changes during the
	// calculation invalidate it; this is not a promise about future routing.
	current, currentOK := service.LookupPoolPlanModelCapacities(key, time.Now())
	if !currentOK || len(current) == 0 || current[0].CapacityRevision != result.CapacityRevision || !continuationFitRouteCurrent(candidate, info) ||
		(candidate.OptIn.Version == 2 && !continuationFitRestorationCurrent(c, info, candidate)) {
		return failure
	}
	metadata, err := common.Marshal(map[string]any{"continuation_fit": result})
	if err != nil {
		return failure
	}
	public := failure.ToOpenAIError()
	// WithOpenAIError normally appends metadata to the error message. Attach it
	// afterward so neither request controls nor proof JSON pollutes that text.
	wrapped := types.WithOpenAIError(public, failure.StatusCode, types.ErrOptionWithSkipRetry())
	public.Metadata = metadata
	wrapped.RelayError, wrapped.Err = public, failure.Err
	return wrapped
}

func continuationFitRouteCurrent(candidate *continuationFitCandidate, info *relaycommon.RelayInfo) bool {
	key, ok := service.PoolRequestModelCapacityKey(info)
	if candidate.ObservationOnly {
		key, ok = service.ObservePoolPlanModelCapacityKey(info.ChannelId, candidate.Route.Model, time.Now())
	}
	return ok && key == *candidate.Route
}

func measureContextSummaryContinuationFit(ctx context.Context, candidate *continuationFitCandidate, target service.ContextSummaryTarget, observations []service.PoolModelCapacityObservation, now time.Time, count contextSummaryPayloadCounter) *continuationFitResult {
	if ctx == nil || ctx.Err() != nil || candidate == nil || count == nil ||
		(candidate.OptIn.Version == 2 && candidate.Restoration == nil) {
		return nil
	}
	policy := contextSummaryCapacityBudgetPolicy(target, model.ContextSummaryOrdinary, observations, now)
	if policy == nil {
		return nil
	}
	digest, digestErr := continuationFitEnvelopeDigest(candidate.Wire)
	if digestErr != nil {
		return nil
	}
	counted, err := count(ctx, target, candidate.Wire)
	available := min(policy.MaxInputTokens, policy.ContextWindowTokens-policy.OutputReserveTokens-policy.SafetyTokens)
	if err != nil || ctx.Err() != nil || counted <= 0 || counted > available-policy.WrapperReserveTokens {
		return nil
	}
	expires := now.Add(30 * time.Second)
	for _, observation := range observations {
		if observation.ExpiresAt.Before(expires) {
			expires = observation.ExpiresAt
		}
	}
	if !expires.After(time.Now()) {
		return nil
	}
	result := &continuationFitResult{Version: candidate.OptIn.Version, Nonce: candidate.OptIn.Nonce, InputDigest: candidate.OptIn.InputDigest, ControlsDigest: candidate.OptIn.ControlsDigest,
		EnvelopeDigest: candidate.OptIn.EnvelopeDigest, Model: candidate.Model, RuntimeRevision: observations[0].RuntimeRevision, CapacityRevision: observations[0].CapacityRevision,
		IssuedAt: now.UnixMilli(), ExpiresAt: expires.UnixMilli(), MeasuredInputTokens: counted + policy.WrapperReserveTokens,
		ContextWindowTokens: policy.ContextWindowTokens, MaxInputTokens: policy.MaxInputTokens, OutputReserveTokens: policy.OutputReserveTokens,
		SafetyTokens: policy.SafetyTokens, WrapperReserveTokens: policy.WrapperReserveTokens, MeasurementMethod: "route_model_estimate_full_business_envelope_v1",
		MeasuredEnvelopeDigest: digest, DigestAlgorithm: "typed-json-sha256-v1"}
	if restored := candidate.Restoration; restored != nil {
		result.OriginEnvelopeDigest, result.SourceInputDigest = restored.originEnvelopeDigest, restored.sourceInputDigest
		result.CheckpointCount, result.RestorationMethod = restored.checkpointCount, "owned_checkpoint_scoped_expansion_v1"
		result.MeasurementMethod = "route_model_estimate_restored_business_envelope_v2"
	}
	return result
}
