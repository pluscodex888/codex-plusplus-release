package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/QuantumNous/new-api/pkg/serverweb"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const ContextCompactionRequestKey = "context_compaction_request"
const contextSummaryOuterUserDispatchKey = "context_summary_outer_user_dispatch_started"
const contextCompactionPrivateRound = "context_compaction_private_round"
const contextCompactionNativeRound = "context_compaction_native_round"
const contextCompactionOriginalPrefix = "context_compaction_original_prefix"

// The provider's output limit includes reasoning as well as visible text.
// Reserve 12K tokens of headroom beside the 4K visible-summary target, within
// the existing private-summary transport's 16K upper bound.
const contextCompactionOutputTokens = uint(16384)
const contextCompactionVisibleLimitInstruction = "Keep the final visible summary within 4096 tokens. Prefer a shorter factual handoff over restating the history."

// Summary requests prohibit tools and collect all output privately. This
// capability is deliberately not on webRoundWriter: other private web rounds
// may have already executed tools and cannot safely restart their attempts.
type compactionRoundWriter struct{ *webRoundWriter }

func (w *compactionRoundWriter) UncommittedModelRound() bool { return true }

const contextCompactionInstructions = service.ContextSummaryEnglishHandoffInstructions + " " + contextCompactionVisibleLimitInstruction

// Keep small completed tool results as deterministic anchors beside the model
// generated handoff. Providers differ in how faithfully they summarize JSON
// tool output; the anchor prevents a valid historical result from being lost
// merely because a model paraphrased or omitted it. Large results remain in
// the normal bounded summarization path so a single log cannot defeat the
// checkpoint size budget.
const (
	contextCompactionExactToolAnchorBytes  = 12 << 10
	contextCompactionExactToolAnchorsBytes = 32 << 10
)

// PrepareContextCompaction runs before risk inspection and quota estimation.
// Expansion is account-bound and applies even when switching back to GPT or
// using passthrough. Ordinary provider-owned GPT compaction remains untouched.
func PrepareContextCompaction(c *gin.Context, format types.RelayFormat, request dto.Request) (dto.Request, error) {
	if c != nil {
		delete(c.Keys, service.PoolClientNativeCompactRequestKey)
	}
	if format != types.RelayFormatOpenAIResponses && format != types.RelayFormatOpenAIResponsesCompaction {
		return request, nil
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return request, err
	}
	raw, err := storage.Bytes()
	if err != nil {
		return request, err
	}
	captureContextCompactionPrefix(c, raw)
	expanded, changed, err := expandContextCompaction(c, common.GetContextKeyInt(c, constant.ContextKeyUserId), raw)
	if err != nil {
		return request, err
	}
	var body map[string]any
	if err = common.DecodeJsonStrict(expanded, &body); err != nil {
		return request, err
	}
	name, _ := body["model"].(string)
	name, err = selectedContextCompactionModel(c, name)
	if err != nil {
		return request, err
	}
	outputBudget := contextCompactionOutputTokens
	selectedSummaryV2 := hasContextSummaryV2Selection(c) && !(gptNativePrimaryEnabled() && gptNativeModel(name))
	clientWriter := clientHistoryState(c) != nil && clientHistoryExplicitRequest(request)
	if clientWriter {
		c.Set(ContextCompactionRequestKey, true)
		bindClientNonNativeCompactionAdmission(c, request, name)
		if gptNativePrimaryEnabled() && gptNativeModel(name) {
			c.Set(service.PoolClientNativeCompactRequestKey, true)
		}
	}
	if !clientWriter && (contextcompact.SupportsModel(name) || selectedSummaryV2) {
		trigger, err := contextCompactionTrigger(body["input"])
		if err != nil {
			return request, err
		}
		if trigger || format == types.RelayFormatOpenAIResponsesCompaction {
			c.Set(ContextCompactionRequestKey, true)
			input, _ := body["input"].([]any)
			if trigger && len(input) > 0 {
				input = input[:len(input)-1]
			}
			instructions, _ := common.Marshal(body["instructions"])
			if !selectedSummaryV2 && !hasNativeCompactionHistory(input) {
				plan, planErr := contextcompact.BuildPlanWithBudget(input, (64<<10)-len(instructions)-4096, 8)
				if planErr == nil {
					outputBudget = uint(len(plan.SummaryBatches)) * contextCompactionOutputTokens
				}
				var failure *contextcompact.Error
				if errors.As(planErr, &failure) && failure.Code == "context_compaction_no_reduction" {
					outputBudget = 0
				}
			}
			// Reserve the actual summary output budget; caller limits concern the
			// task, not this separate internal summarization generation.
			if r, ok := request.(*dto.OpenAIResponsesRequest); ok {
				r.MaxOutputTokens = common.GetPointer(outputBudget)
			}
			if r, ok := request.(*dto.OpenAIResponsesCompactionRequest); ok {
				r.SummaryOutputBudget = common.GetPointer(outputBudget)
			}
		}
	}
	if !changed {
		return request, nil
	}
	nextStorage, err := common.CreateBodyStorage(expanded)
	if err != nil {
		return request, err
	}
	// Unmarshal before committing the canonical request replacement.
	switch r := request.(type) {
	case *dto.OpenAIResponsesRequest:
		// RawMessage.UnmarshalJSON can reuse a slice's capacity. A shallow
		// struct copy would overwrite the caller's retained history in place.
		clone := &dto.OpenAIResponsesRequest{}
		if err = common.Unmarshal(expanded, clone); err == nil {
			if c.GetBool(ContextCompactionRequestKey) {
				clone.MaxOutputTokens = common.GetPointer(outputBudget)
			}
			request = clone
		}
	case *dto.OpenAIResponsesCompactionRequest:
		clone := &dto.OpenAIResponsesCompactionRequest{SummaryOutputBudget: r.SummaryOutputBudget}
		if err = common.Unmarshal(expanded, clone); err == nil {
			request = clone
		}
	}
	if err != nil {
		_ = nextStorage.Close()
		return request, err
	}
	c.Set(common.KeyBodyStorage, nextStorage)
	c.Request.Body = io.NopCloser(nextStorage)
	c.Request.ContentLength = nextStorage.Size()
	_ = storage.Close()
	return request, nil
}

func expandContextCompaction(c *gin.Context, userID int, raw []byte, channelSelected ...bool) ([]byte, bool, error) {
	if expanded, changed, handled, err := expandClientHistory(c, userID, raw); handled {
		return expanded, changed, err
	}
	body, parsedChanged, err := decodeContextCompactionEnvelope(c, raw)
	if err != nil {
		return nil, false, err
	}
	list, ok := body["input"].([]any)
	if !ok {
		return raw, false, nil
	}
	captureContextSummaryWireInput(c, list, raw)
	name, _ := body["model"].(string)
	name, err = selectedContextCompactionModel(c, name)
	if err != nil {
		return nil, false, err
	}
	if !contextcompact.SupportsModel(name) && c.GetString("context_compaction_origin_model") != "" {
		name = c.GetString("context_compaction_origin_model")
	}
	selected := len(channelSelected) > 0 && channelSelected[0]
	owned := false
	for _, value := range list {
		item, _ := value.(map[string]any)
		owned = owned || contextcompact.IsOwned(item)
	}
	if !owned && !contextcompact.SupportsModel(name) {
		return raw, false, nil
	}
	items := make([]any, 0, len(list))
	// An individually bounded compressed checkpoint can still amplify a list
	// containing many valid tokens. Reserve the complete accumulated input
	// before each append; foreign-only native history keeps its old policy.
	var expansionBudget contextcompact.ExpansionBudget
	reserveExpansion := func(covered int, replacement []contextcompact.Object) error {
		if !owned {
			return nil
		}
		if err := expansionBudget.ReplaceTail(covered, replacement); err != nil {
			return fmt.Errorf("context_compaction_history_unavailable: expanded history exceeds its size limit; preserve the original history: %w", err)
		}
		return nil
	}
	changed, expandedOwned, discardedHistory := parsedChanged, false, false
	expansionOriginal := raw
	expansionFormat := "exact_request"
	if parsedChanged {
		// The decoder already archived its exact-byte removal. Positions below
		// now refer to this sanitized intermediate view, not the original list.
		expansionOriginal, _ = common.Marshal(body)
		expansionFormat = "rendered_request"
	}
	var losses []contextHistoryLoss
	var key []byte
	var keyErr error
	if owned {
		key, keyErr = model.GetOrCreateContextCompactionKey(c.Request.Context())
	}
	for i, value := range list {
		item, ok := value.(map[string]any)
		if !ok {
			logContextCompactionSkip(c, name, i, "", "context_compaction_nonobject_skipped", value)
			losses = append(losses, contextHistoryLoss{i, "context_compaction_nonobject_skipped"})
			changed = true
			continue
		}
		if contextcompact.IsOwned(item) {
			var restored []contextcompact.Object
			covered := 0
			appliedCoverage := 0
			err := keyErr
			if err == nil {
				preceding := make([]contextcompact.Object, 0, i)
				for _, earlier := range list[:i] {
					object, _ := earlier.(map[string]any)
					preceding = append(preceding, object)
				}
				var binding *contextcompact.SummaryBinding
				restored, _, covered, binding, err = (contextcompact.Codec{Key: key}).ExpandItemWithSummary(item, userID, preceding)
				content, _ := item["encrypted_content"].(string)
				if err == nil && strings.HasPrefix(content, "aiot-compact-v4:") {
					err = validateNativeCarrierScope(c, binding)
					// The outer envelope does not make its native contents
					// portable. Apply the destination check to restored items too.
					if err == nil && selected && contextcompact.SupportsModel(name) && !nativeGrokCompactionRoute(c, name) {
						err = errors.New("native checkpoint carrier requires its compatible provider or authenticated readable restoration")
					}
				}
				// Expansion of an earlier checkpoint can change the working list.
				// Remove only the exact original suffix authenticated by this one.
				if err == nil && covered > 0 && covered <= len(items) {
					current, _ := common.Marshal(items[len(items)-covered:])
					original, _ := common.Marshal(preceding[len(preceding)-covered:])
					if bytes.Equal(current, original) {
						appliedCoverage = covered
					}
				}
			}
			changed = true
			if err != nil {
				if canceled := c.Request.Context().Err(); canceled != nil {
					return raw, false, canceled
				}
				reason := "context_compaction_key_unavailable"
				var failure *contextcompact.Error
				if errors.As(err, &failure) {
					reason = failure.Code
				}
				logContextCompactionSkip(c, name, i, "", reason, value)
				losses = append(losses, contextHistoryLoss{i, reason})
				// Historical decryption/source failures do not authorize reading
				// another owner, but also cannot stop the current caller's task.
				// Omit only this unusable item from this destination's copy.
				discardedHistory = true
				continue
			}
			if err = reserveExpansion(appliedCoverage, restored); err != nil {
				logContextCompactionSkip(c, name, i, "", "context_compaction_expansion_discarded", value)
				losses = append(losses, contextHistoryLoss{i, "context_compaction_expansion_discarded"})
				discardedHistory = true
				continue
			}
			items = items[:len(items)-appliedCoverage]
			for _, restoredItem := range restored {
				items = append(items, restoredItem)
			}
			expandedOwned = true
			continue
		}
		if item["type"] == "compaction_trigger" && contextcompact.SupportsModel(name) && i != len(list)-1 {
			logContextCompactionSkip(c, name, i, "", "context_compaction_stale_trigger_skipped", value)
			losses = append(losses, contextHistoryLoss{i, "context_compaction_stale_trigger_skipped"})
			changed = true
			continue
		}
		if item["type"] == "compaction" && contextcompact.SupportsModel(name) {
			// Before channel selection the request is still canonical. Defer
			// provider ownership validation until the authenticated destination is
			// known and its common-summary projection has had a chance to replace
			// foreign opaque state. Never claim that we decrypted provider state.
			if !nativeGrokCompactionRoute(c, name) {
				if !selected {
					logContextCompactionSkip(c, name, i, "", "context_compaction_foreign_context_deferred", value)
					if err := reserveExpansion(0, []contextcompact.Object{item}); err != nil {
						return raw, false, err
					}
					items = append(items, item)
					continue
				}
				logContextCompactionSkip(c, name, i, "", "context_compaction_foreign_context_lost", value)
				losses = append(losses, contextHistoryLoss{i, "context_compaction_foreign_context_lost"})
				changed, discardedHistory = true, true
				continue
			}
		}
		if err := reserveExpansion(0, []contextcompact.Object{item}); err != nil {
			return raw, false, err
		}
		items = append(items, item)
	}
	if !changed {
		return raw, false, nil
	}
	// An opaque checkpoint already contains its complete replacement history.
	// Mixing it with an upstream continuation ID could duplicate older turns.
	if expandedOwned || discardedHistory {
		for _, field := range []string{"previous_response_id", "conversation"} {
			if value := body[field]; value != nil && value != "" {
				logContextCompactionSkip(c, name, -1, field, "context_compaction_inline_history_preferred", value)
				delete(body, field)
			}
		}
	}
	body["input"] = items
	encoded, err := common.Marshal(body)
	if err == nil {
		recordContextHistoryLoss(c, userID, name, "context_compaction_expand", expansionFormat, expansionOriginal, encoded, losses)
	}
	if err == nil && expandedOwned && !discardedHistory {
		rememberContinuationFitOwnedExpansion(c, userID, raw, encoded, parsedChanged)
	}
	return encoded, true, err
}

// Codex v2 can reinsert original user/developer messages before the returned
// checkpoint. Record their exact original JSON identities before expansion, so
// a later request can remove only an authenticated duplicate prefix. Never
// infer equality from similar text, and never include items after a checkpoint
// in an expansion's deletion candidates.
func captureContextCompactionPrefix(c *gin.Context, raw []byte) {
	if _, exists := c.Get(contextCompactionOriginalPrefix); exists {
		return
	}
	items := gjson.GetBytes(raw, "input").Array()
	if len(items) == 0 || items[len(items)-1].Get("type").String() != "compaction_trigger" {
		return
	}
	var input []json.RawMessage
	_ = common.Unmarshal([]byte(gjson.GetBytes(raw, "input").Raw), &input)
	prefix := make([]contextcompact.Object, 0)
	// The v2 collector replays the stable leading developer instruction and
	// user turns. Later host/developer instructions are regenerated around the
	// checkpoint, so including them would make an otherwise valid replay proof
	// fail when the client omits or refreshes those dynamic instructions.
	developerCaptured := false
	for _, itemRaw := range input {
		var item contextcompact.Object
		if common.DecodeJsonStrict(itemRaw, &item) != nil {
			continue
		}
		role, _ := item["role"].(string)
		kind, _ := item["type"].(string)
		if (role == "user" || (role == "developer" && !developerCaptured)) && (kind == "" || kind == "message") {
			prefix = append(prefix, item)
			if role == "developer" {
				developerCaptured = true
			}
		}
	}
	c.Set(contextCompactionOriginalPrefix, prefix)
}

func selectedContextCompactionModel(c *gin.Context, name string) (string, error) {
	mapped, err := contextcompact.ResolveModel(name, common.GetContextKeyString(c, constant.ContextKeyChannelModelMapping))
	if err != nil {
		return "", err
	}
	if contextcompact.SupportsModel(mapped) {
		return mapped, nil
	}
	return name, nil
}

// Decode controls strictly, but retain each historical JSON object until it can
// be checked independently. A duplicate key inside one old item is skippable;
// duplicate model/auth/tool controls must never acquire a second interpretation.
func decodeContextCompactionEnvelope(c *gin.Context, raw []byte) (map[string]any, bool, error) {
	if !gjson.ValidBytes(raw) || !gjson.ParseBytes(raw).IsObject() {
		return nil, false, errors.New("Responses request must be a JSON object")
	}
	controls, err := sjson.SetRawBytes(raw, "input", []byte("[]"))
	if err != nil {
		return nil, false, err
	}
	var body map[string]any
	if err = common.DecodeJsonStrict(controls, &body); err != nil {
		return nil, false, err
	}
	name, _ := body["model"].(string)
	name, err = selectedContextCompactionModel(c, name)
	if err != nil {
		return nil, false, err
	}
	input := gjson.GetBytes(raw, "input")
	if !input.IsArray() {
		err = common.DecodeJsonStrict(raw, &body)
		return body, false, err
	}
	var original []json.RawMessage
	if err = common.Unmarshal([]byte(input.Raw), &original); err != nil {
		return nil, false, err
	}
	eligible := contextcompact.SupportsModel(name) || contextcompact.SupportsModel(c.GetString("context_compaction_origin_model"))
	if !eligible {
		for _, itemRaw := range original {
			var item contextcompact.Object
			if common.DecodeJsonStrict(itemRaw, &item) == nil && contextcompact.IsOwned(item) {
				eligible = true
				break
			}
		}
	}
	if !eligible {
		err = common.DecodeJsonStrict(raw, &body)
		return body, false, err
	}
	items := make([]any, 0, len(original))
	changed := false
	var losses []contextHistoryLoss
	for index, itemRaw := range original {
		var item map[string]any
		reason := ""
		if common.GetJsonType(itemRaw) != "object" {
			reason = "context_compaction_nonobject_skipped"
		} else if err = common.DecodeJsonStrict(itemRaw, &item); err != nil {
			reason = "history_item_duplicate_keys"
		}
		if reason != "" {
			logContextCompactionSkip(c, name, index, "", reason, itemRaw)
			losses = append(losses, contextHistoryLoss{index, reason})
			changed = true
			continue
		}
		items = append(items, item)
	}
	body["input"] = items
	if changed {
		if projected, marshalErr := common.Marshal(body); marshalErr == nil {
			recordContextHistoryLoss(c, common.GetContextKeyInt(c, constant.ContextKeyUserId), name, "context_compaction_decode", "exact_request", raw, projected, losses)
		}
	}
	return body, changed, nil
}

func logContextCompactionSkip(c *gin.Context, modelName string, index int, field, reason string, value any) {
	raw, _ := common.Marshal(value)
	diagnostic := historyDiagnosticForLog(common.NewHistoryDiagnostic(raw, "compaction_history"))
	record := map[string]any{"event": "conversation_history_item_skipped", "request_id": c.GetString(common.RequestIdKey), "model": modelName,
		"input_index": index, "field": field, "reason": reason, "body": diagnostic}
	if item, ok := value.(map[string]any); ok {
		record["item_type"] = item["type"]
		record["item_id"] = item["id"]
	}
	if encoded, err := common.Marshal(record); err == nil {
		logger.LogWarn(c, string(encoded))
	}
}

func nativeGrokCompactionRoute(c *gin.Context, name string) bool {
	if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(name)), "grok-") {
		return false
	}
	kind := common.GetContextKeyInt(c, constant.ContextKeyChannelType)
	if kind == constant.ChannelTypeXai {
		return true
	}
	endpoint, err := url.Parse(common.GetContextKeyString(c, constant.ContextKeyChannelBaseUrl))
	return kind == constant.ChannelTypeOpenAI && err == nil && strings.EqualFold(endpoint.Hostname(), "api.x.ai")
}

func hasNativeCompactionHistory(input any) bool {
	items, _ := input.([]any)
	for _, value := range items {
		item, _ := value.(map[string]any)
		if item["type"] == "compaction" && !contextcompact.IsOwned(item) {
			return true
		}
	}
	return false
}

// Native opaque Grok state cannot enter the portable text summarizer. Translate
// only the trigger protocol, keeping that state with the selected native owner.
func nativeGrokCompaction(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) *types.NewAPIError {
	return nativeCompactionUsing(c, info, request, contextCompactionDependencies{round: ResponsesHelper,
		settle: func(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage) {
			if info.ServerWebUsageCollector != nil {
				info.ServerWebUsageCollector(usage)
			} else {
				service.PostTextConsumeQuota(c, info, usage, nil)
			}
		}})
}

func nativeCompactionUsing(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, deps contextCompactionDependencies) *types.NewAPIError {
	roundInfo := *info
	roundInfo.SmartSchedulingSessionID = ""
	result, failure := runNativeCompactionRoundUsing(c, &roundInfo, request, deps)
	if result.Usage != nil {
		defer deps.settle(c, info, result.Usage)
	}
	if failure != nil {
		c.Header("X-AiOpenTool-Compaction-Recovery", "preserve-history")
		return failure
	}
	fail := func(err error, code string) *types.NewAPIError {
		c.Header("X-AiOpenTool-Compaction-Recovery", "preserve-history")
		return types.NewErrorWithStatusCode(err, types.ErrorCode(code), http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	response, usage := result.Response, result.Usage
	output := response["output"].([]any)
	response["usage"] = map[string]any{"input_tokens": usage.PromptTokens, "output_tokens": usage.CompletionTokens, "total_tokens": usage.TotalTokens,
		"input_tokens_details": map[string]any{"cached_tokens": usage.PromptTokensDetails.CachedTokens}, "output_tokens_details": map[string]any{"reasoning_tokens": usage.CompletionTokenDetails.ReasoningTokens}}
	if info.RelayMode == relayconstant.RelayModeResponsesCompact {
		c.JSON(http.StatusOK, response)
		return nil
	}
	// The v2 client consumes one checkpoint, not the native whole output.
	// We cannot inspect opaque state to prove external assistant/tool/media
	// items are sealed inside it. Even repeated original user/developer items
	// may be filtered or text-trimmed by the client's retained-prefix policy.
	// Keep legacy passthrough intact, but never claim a lossy v2 commit.
	if len(output) != 1 {
		return fail(errors.New("native compaction has external history items that v2 cannot preserve; original history retained"), "context_compaction_incomplete")
	}
	response["object"], response["status"], response["model"] = "response", "completed", info.OriginModelName
	if !info.IsStream {
		c.JSON(http.StatusOK, response)
		return nil
	}
	c.Header("Content-Type", "text/event-stream; charset=utf-8")
	c.Header("Cache-Control", "no-cache")
	events := make([]map[string]any, 0, len(output)+1)
	for index, item := range output {
		events = append(events, map[string]any{"type": "response.output_item.done", "output_index": index, "item": item})
	}
	events = append(events, map[string]any{"type": "response.completed", "response": response})
	for index, event := range events {
		event["sequence_number"] = index
		encoded, err := common.Marshal(event)
		if err != nil {
			return fail(err, "context_compaction_invalid")
		}
		if _, err = fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", event["type"], encoded); err != nil {
			return fail(err, "context_compaction_interrupted")
		}
		c.Writer.Flush()
	}
	return nil
}

func contextCompactionTrigger(value any) (bool, error) {
	items, _ := value.([]any)
	found := false
	for index, value := range items {
		item, _ := value.(map[string]any)
		if item["type"] != "compaction_trigger" {
			continue
		}
		if found || index != len(items)-1 {
			return false, errors.New("context_compaction_invalid: one compaction_trigger must be the final input item")
		}
		found = true
	}
	return found, nil
}

type contextCompactionDependencies struct {
	round  func(*gin.Context, *relaycommon.RelayInfo) *types.NewAPIError
	key    func(context.Context) ([]byte, error)
	settle func(*gin.Context, *relaycommon.RelayInfo, *dto.Usage)
}

func responsesWithContextCompaction(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) *types.NewAPIError {
	return responsesWithContextCompactionUsing(c, info, request, contextCompactionDependencies{
		round: ResponsesHelper, key: model.GetOrCreateContextCompactionKey,
		settle: func(c *gin.Context, i *relaycommon.RelayInfo, u *dto.Usage) {
			if i.ServerWebUsageCollector != nil {
				i.ServerWebUsageCollector(u)
				return
			}
			service.PostTextConsumeQuota(c, i, u, nil)
		},
	})
}

func responsesWithContextCompactionUsing(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, deps contextCompactionDependencies) *types.NewAPIError {
	var key []byte
	var keyErr error
	var keyAttempted bool
	var usage *dto.Usage
	loadKey := func() ([]byte, error) {
		if !keyAttempted {
			keyAttempted = true
			if deps.key == nil {
				keyErr = errors.New("context_compaction_key_unavailable")
			} else {
				key, keyErr = deps.key(c.Request.Context())
			}
		}
		return key, keyErr
	}
	fail := func(err error, code string, status int) *types.NewAPIError {
		if info.UserId > 0 && code != "context_compaction_unsupported" && !errors.Is(err, context.Canceled) &&
			c.Request.Context().Err() == nil && !c.Writer.Written() {
			if trimKey, keyFailure := loadKey(); keyFailure == nil {
				if fallback := publishTrimmedContext(c, info, request, trimKey, usage, code, err); fallback == nil || c.Writer.Written() || c.Request.Context().Err() != nil {
					return fallback
				}
			}
		}
		c.Header("X-AiOpenTool-Compaction-Recovery", "preserve-history")
		return types.NewErrorWithStatusCode(err, types.ErrorCode(code), status, types.ErrOptionWithSkipRetry())
	}
	if info.UserId <= 0 {
		return fail(errors.New("authenticated checkpoint owner is required"), "context_compaction_invalid", http.StatusUnauthorized)
	}
	if service.TeamModelRelayFromContext(c.Request.Context()) != nil {
		return fail(errors.New("team-managed relay must supply its own bounded context"), "context_compaction_unsupported", http.StatusBadRequest)
	}
	delete(c.Keys, contextSummaryFailureUsageKey)
	summaryDeps := deps
	summaryDeps.key = func(context.Context) ([]byte, error) { return loadKey() }
	if handled, summaryErr := tryResponsesWithContextSummaryV2Using(c, info, request, summaryDeps); handled {
		if summaryErr == nil {
			return nil
		}
		if actual, exists := c.Get(contextSummaryFailureUsageKey); exists {
			usage, _ = actual.(*dto.Usage)
		}
		var localPlanFailure contextSummaryLocalPlanFailure
		if usage == nil && errors.As(summaryErr, &localPlanFailure) && info.Billing != nil {
			// A successful local checkpoint bypasses the controller's error
			// refund. Release only this proven unissued reservation; dispatched
			// or unknown invocations keep their existing reconciliation state.
			info.Billing.Refund(c)
		}
		// Preserve the durable invocation's failed/unknown state. The local
		// fallback consumes only this request's inline input; it does not retry
		// the summary, restore conflicting stored history or settle its usage.
		return fail(summaryErr, string(summaryErr.GetErrorCode()), summaryErr.StatusCode)
	}
	// Tenant-scoped canonical receipt recovery has already run in the caller.
	// Any remaining provider-owned reference cannot be fetched by this private
	// summary generation. Keep supplied inline history and audit the lost link.
	copyRequest := *request
	request = &copyRequest
	var referenceLosses []contextHistoryLoss
	var referenceOriginal []byte
	if request.PreviousResponseID != "" || len(request.Conversation) > 0 && string(request.Conversation) != "null" {
		referenceOriginal, _ = common.Marshal(request)
	}
	if request.PreviousResponseID != "" {
		logContextCompactionSkip(c, info.OriginModelName, -1, "previous_response_id", "context_compaction_unresolved_continuation_skipped", request.PreviousResponseID)
		request.PreviousResponseID = ""
		referenceLosses = append(referenceLosses, contextHistoryLoss{-1, "previous_response_id_unresolved"})
	}
	if len(request.Conversation) > 0 && string(request.Conversation) != "null" {
		logContextCompactionSkip(c, info.OriginModelName, -1, "conversation", "context_compaction_unresolved_continuation_skipped", request.Conversation)
		request.Conversation = nil
		referenceLosses = append(referenceLosses, contextHistoryLoss{-1, "conversation_unresolved"})
	}
	if len(referenceLosses) > 0 {
		projected, _ := common.Marshal(request)
		recordContextHistoryLoss(c, info.UserId, info.OriginModelName, "context_compaction_references", "rendered_request", referenceOriginal, projected, referenceLosses)
	}
	var items []any
	if err := common.DecodeJsonStrict(request.Input, &items); err != nil {
		return fail(err, "context_compaction_invalid", http.StatusBadRequest)
	}
	if len(items) > 0 {
		last, _ := items[len(items)-1].(map[string]any)
		if last["type"] == "compaction_trigger" {
			items = items[:len(items)-1]
		}
	}
	// Include active instructions and JSON/prompt overhead in the bounded wire
	// budget. An oversized protected instruction remains in caller history.
	batchBudget := (64 << 10) - len(request.Instructions) - 4096
	if batchBudget < 4096 {
		return fail(errors.New("protected instructions leave no safe summary budget"), "context_compaction_no_reduction", http.StatusBadRequest)
	}
	plan, err := contextcompact.BuildPlanWithBudget(items, batchBudget, 8)
	for _, skipped := range plan.Skipped {
		logContextCompactionSkip(c, info.OriginModelName, skipped.Index, skipped.Field, skipped.Reason, skipped.Value)
	}
	if err != nil {
		code := "context_compaction_invalid"
		var failure *contextcompact.Error
		if errors.As(err, &failure) {
			code = failure.Code
		}
		return fail(err, code, http.StatusBadRequest)
	}
	key, err = loadKey()
	if err != nil {
		return fail(err, "context_compaction_key_unavailable", http.StatusInternalServerError)
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 180*time.Second)
	defer cancel()
	defer func() {
		if usage != nil {
			deps.settle(c, info, usage)
		}
	}()
	summaries := make([]string, 0, len(plan.SummaryBatches))
	for _, batch := range plan.SummaryBatches {
		transcript, err := common.Marshal(map[string]any{"active_instructions": request.Instructions, "history": batch})
		if err != nil {
			return fail(err, "context_compaction_invalid", http.StatusBadRequest)
		}
		// Encode history as data: active tools and old encrypted/provider-only items
		// never become executable declarations in the private summary generation.
		payload := map[string]any{
			"model": request.Model, "stream": true, "store": false,
			"max_output_tokens": contextCompactionOutputTokens,
			"instructions":      contextCompactionInstructions,
			"input":             []map[string]any{{"role": "user", "content": string(transcript)}},
		}
		if request.Reasoning != nil {
			payload["reasoning"] = request.Reasoning
		}
		data, err := common.Marshal(payload)
		if err != nil {
			return fail(err, "context_compaction_invalid", http.StatusBadRequest)
		}
		var summaryRequest dto.OpenAIResponsesRequest
		if err = common.Unmarshal(data, &summaryRequest); err != nil {
			return fail(err, "context_compaction_invalid", http.StatusBadRequest)
		}
		storage, err := common.CreateBodyStorage(data)
		if err != nil {
			return fail(err, "context_compaction_invalid", http.StatusInternalServerError)
		}
		defer storage.Close()
		child := c.Copy()
		clearPrivateHistoryContext(child)
		delete(child.Keys, contextSummaryOrdinaryChannelKey)
		child.Request = c.Request.Clone(ctx)
		child.Request.URL.Path = "/v1/responses"
		child.Request.Body = io.NopCloser(bytes.NewReader(data))
		child.Request.ContentLength = int64(len(data))
		child.Set(common.KeyBodyStorage, storage)
		child.Set(contextCompactionPrivateRound, true)
		child.Set(ContextCompactionRequestKey, false)
		// Channel overrides belong to the task generation. They must not restore
		// tools, task input or continuation state inside the summary-only request.
		common.SetContextKey(child, constant.ContextKeyChannelParamOverride, map[string]interface{}{})
		writer := &compactionRoundWriter{webRoundWriter: &webRoundWriter{ResponseWriter: c.Writer, header: make(http.Header)}}
		child.Writer = writer
		next := *info
		next.Request = &summaryRequest
		next.RelayMode = relayconstant.RelayModeResponses
		next.RelayFormat = types.RelayFormatOpenAIResponses
		next.RequestURLPath = "/v1/responses"
		next.IsStream = true
		next.GLMGatewayPrivateRound = true
		next.DisablePing = true
		next.GLMToolCodec = nil
		next.SmartSchedulingSessionID = ""
		next.SmartSchedulingActive = false
		var roundUsage *dto.Usage
		next.ServerWebUsageCollector = func(u *dto.Usage) {
			if u != nil {
				copy := *u
				roundUsage = &copy
			}
		}
		if estimate, e := service.EstimateRequestToken(child, summaryRequest.GetTokenCountMeta(), &next); e == nil && estimate > 0 {
			next.SetEstimatePromptTokens(estimate)
		}
		upstreamErr := deps.round(child, &next)
		// Each round's collector is a snapshot; add it once, then settle all actual
		// rounds once on the outer billing lease, including a failed last round.
		addContextCompactionUsage(&usage, roundUsage)
		if upstreamErr != nil {
			return fail(upstreamErr, "context_compaction_upstream_failed", upstreamErr.StatusCode)
		}
		if ctx.Err() != nil {
			return fail(ctx.Err(), "context_compaction_interrupted", http.StatusGatewayTimeout)
		}
		if writer.err != nil {
			return fail(writer.err, "context_compaction_incomplete", http.StatusBadGateway)
		}
		if writer.Status() != http.StatusOK {
			return fail(fmt.Errorf("summary upstream HTTP %d", writer.Status()), "context_compaction_upstream_failed", http.StatusBadGateway)
		}
		result, err := serverWebRoundResponse(writer.body.Bytes())
		if err != nil {
			return fail(err, "context_compaction_incomplete", http.StatusBadGateway)
		}
		summary, err := completedCompactionText(result)
		if err != nil {
			return fail(err, "context_compaction_incomplete", http.StatusBadGateway)
		}
		summary = appendExactToolResultAnchors(summary, batch)
		if roundUsage == nil {
			return fail(errors.New("completed summary has no usage receipt"), "context_compaction_usage_missing", http.StatusBadGateway)
		}
		summaries = append(summaries, summary)
	}
	history, err := contextcompact.FinishSummaries(plan, summaries)
	if err != nil {
		return fail(err, "context_compaction_no_reduction", http.StatusBadGateway)
	}
	var prefix []contextcompact.Object
	if info.RelayMode != relayconstant.RelayModeResponsesCompact {
		if original, exists := c.Get(contextCompactionOriginalPrefix); exists {
			prefix, _ = original.([]contextcompact.Object)
		}
	}
	item, err := (contextcompact.Codec{Key: key}).SealWithPrefix(info.UserId, history, prefix)
	if err != nil {
		return fail(err, "context_compaction_invalid", http.StatusInternalServerError)
	}
	if ctx.Err() != nil {
		return fail(ctx.Err(), "context_compaction_interrupted", http.StatusGatewayTimeout)
	}
	if usage == nil {
		return fail(errors.New("completed summary has no usage receipt"), "context_compaction_usage_missing", http.StatusBadGateway)
	}
	inputDetails := map[string]any{"cached_tokens": usage.PromptTokensDetails.CachedTokens}
	usageJSON := map[string]any{"input_tokens": usage.PromptTokens, "output_tokens": usage.CompletionTokens, "total_tokens": usage.TotalTokens,
		"input_tokens_details": inputDetails, "output_tokens_details": map[string]any{"reasoning_tokens": usage.CompletionTokenDetails.ReasoningTokens}}
	id := "resp_aiotcompact_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	output := []contextcompact.Object{item}
	if info.RelayMode == relayconstant.RelayModeResponsesCompact {
		c.JSON(http.StatusOK, map[string]any{"id": id, "object": "response.compaction", "created_at": time.Now().Unix(), "output": output, "usage": usageJSON})
		return nil
	}
	response := map[string]any{"id": id, "object": "response", "created_at": time.Now().Unix(), "status": "completed", "model": info.OriginModelName, "output": output, "usage": usageJSON, "error": nil}
	if !info.IsStream {
		c.JSON(http.StatusOK, response)
		return nil
	}
	// Emit only after validation and sealing. No private model deltas or error
	// frames can make the client commit a half-summary.
	c.Header("Content-Type", "text/event-stream; charset=utf-8")
	c.Header("Cache-Control", "no-cache")
	for index, event := range []map[string]any{
		{"type": "response.output_item.done", "output_index": 0, "item": item},
		{"type": "response.completed", "response": response},
	} {
		event["sequence_number"] = index
		encoded, e := common.Marshal(event)
		if e != nil {
			return fail(e, "context_compaction_invalid", http.StatusInternalServerError)
		}
		if _, e = fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", event["type"], encoded); e != nil {
			return fail(e, "context_compaction_interrupted", http.StatusBadGateway)
		}
		c.Writer.Flush()
	}
	return nil
}

func addContextCompactionUsage(total **dto.Usage, next *dto.Usage) {
	if next == nil {
		return
	}
	if *total == nil {
		copy := *next
		if next.InputTokensDetails != nil {
			details := *next.InputTokensDetails
			copy.InputTokensDetails = &details
		}
		if next.EstimatedCachedTokens != nil {
			copy.EstimatedCachedTokens = common.GetPointer(*next.EstimatedCachedTokens)
		}
		*total = &copy
		return
	}
	t := *total
	for _, field := range []struct {
		target *int
		value  int
	}{
		{&t.PromptTokens, next.PromptTokens}, {&t.CompletionTokens, next.CompletionTokens}, {&t.TotalTokens, next.TotalTokens},
		{&t.PromptCacheHitTokens, next.PromptCacheHitTokens}, {&t.InputTokens, next.InputTokens}, {&t.OutputTokens, next.OutputTokens},
		{&t.PromptTokensDetails.CachedTokens, next.PromptTokensDetails.CachedTokens}, {&t.PromptTokensDetails.CachedCreationTokens, next.PromptTokensDetails.CachedCreationTokens},
		{&t.PromptTokensDetails.TextTokens, next.PromptTokensDetails.TextTokens}, {&t.PromptTokensDetails.AudioTokens, next.PromptTokensDetails.AudioTokens}, {&t.PromptTokensDetails.ImageTokens, next.PromptTokensDetails.ImageTokens},
		{&t.CompletionTokenDetails.TextTokens, next.CompletionTokenDetails.TextTokens}, {&t.CompletionTokenDetails.AudioTokens, next.CompletionTokenDetails.AudioTokens}, {&t.CompletionTokenDetails.ImageTokens, next.CompletionTokenDetails.ImageTokens}, {&t.CompletionTokenDetails.ReasoningTokens, next.CompletionTokenDetails.ReasoningTokens},
		{&t.ClaudeCacheCreation5mTokens, next.ClaudeCacheCreation5mTokens}, {&t.ClaudeCacheCreation1hTokens, next.ClaudeCacheCreation1hTokens},
	} {
		*field.target = common.QuotaFromFloat(float64(*field.target) + float64(field.value))
	}
	t.CacheTokensUnknown = t.CacheTokensUnknown || next.CacheTokensUnknown
	t.TokensEstimated = t.TokensEstimated || next.TokensEstimated
	if next.InputTokensDetails != nil {
		if t.InputTokensDetails == nil {
			t.InputTokensDetails = &dto.InputTokenDetails{}
		}
		for _, field := range []struct {
			target *int
			value  int
		}{
			{&t.InputTokensDetails.CachedTokens, next.InputTokensDetails.CachedTokens},
			{&t.InputTokensDetails.CachedCreationTokens, next.InputTokensDetails.CachedCreationTokens},
			{&t.InputTokensDetails.TextTokens, next.InputTokensDetails.TextTokens},
			{&t.InputTokensDetails.AudioTokens, next.InputTokensDetails.AudioTokens},
			{&t.InputTokensDetails.ImageTokens, next.InputTokensDetails.ImageTokens},
		} {
			*field.target = common.QuotaFromFloat(float64(*field.target) + float64(field.value))
		}
	}
	if next.EstimatedCachedTokens != nil {
		if t.EstimatedCachedTokens == nil {
			t.EstimatedCachedTokens = common.GetPointer(0)
		}
		*t.EstimatedCachedTokens = common.QuotaFromFloat(float64(*t.EstimatedCachedTokens) + float64(*next.EstimatedCachedTokens))
	}
	// OpenRouter's existing settlement reads a numeric reported cost. Preserve
	// that optional measured basis across batches rather than charging batch 1.
	if cost, ok := next.Cost.(float64); ok {
		previous, _ := t.Cost.(float64)
		t.Cost = previous + cost
	}
}

func completedCompactionText(response serverweb.Object) (string, error) {
	if response["status"] != "completed" || response["error"] != nil || response["incomplete_details"] != nil {
		return "", errors.New("summary response did not complete")
	}
	output, _ := response["output"].([]any)
	var text strings.Builder
	for _, value := range output {
		item, _ := value.(map[string]any)
		if item["type"] == "reasoning" {
			continue
		}
		if item["type"] != "message" || item["role"] != "assistant" {
			return "", errors.New("summary contains a non-message output")
		}
		if status, ok := item["status"].(string); ok && status != "completed" {
			return "", errors.New("summary message did not complete")
		}
		parts, _ := item["content"].([]any)
		for _, value := range parts {
			part, _ := value.(map[string]any)
			if part["type"] != "output_text" {
				return "", errors.New("summary contains a refusal or non-text output")
			}
			partText, _ := part["text"].(string)
			text.WriteString(partText)
		}
	}
	if strings.TrimSpace(text.String()) == "" {
		return "", errors.New("summary is empty")
	}
	return text.String(), nil
}

func appendExactToolResultAnchors(summary string, batch []contextcompact.Object) string {
	anchors := make([]map[string]any, 0)
	bytesUsed := 0
	for _, item := range batch {
		kind, _ := item["type"].(string)
		switch kind {
		case "function_call_output", "custom_tool_call_output", "local_shell_call_output", "mcp_tool_call_output":
		default:
			continue
		}
		callID, _ := item["call_id"].(string)
		if callID == "" {
			continue
		}
		// Plain prose and large logs are intentionally left to the model
		// summary. Anchors are for structured results whose fields must remain
		// machine-readable across model families.
		output := item["output"]
		if text, ok := output.(string); ok {
			trimmed := strings.TrimSpace(text)
			if !strings.HasPrefix(trimmed, "{") || !json.Valid([]byte(trimmed)) {
				continue
			}
		} else if _, ok := output.(map[string]any); !ok {
			if _, ok = output.([]any); !ok {
				continue
			}
		}
		anchor := map[string]any{"call_id": callID, "output": item["output"]}
		raw, err := common.Marshal(anchor)
		if err != nil || len(raw) > contextCompactionExactToolAnchorBytes || bytesUsed+len(raw) > contextCompactionExactToolAnchorsBytes {
			continue
		}
		anchors = append(anchors, anchor)
		bytesUsed += len(raw)
	}
	if len(anchors) == 0 {
		return strings.TrimSpace(summary)
	}
	raw, err := common.Marshal(anchors)
	if err != nil {
		return strings.TrimSpace(summary)
	}
	return strings.TrimSpace(summary) + "\n\n[Exact historical tool results; preserve values verbatim]\n" + string(raw)
}

func validateCompactionSummaryOutbound(raw []byte) error {
	var body map[string]any
	if err := common.DecodeJsonStrict(raw, &body); err != nil {
		return err
	}
	for _, key := range []string{"tools", "additional_tools", "tool_choice", "parallel_tool_calls", "previous_response_id", "conversation", "context_management", "functionDeclarations", "function_declarations", "googleSearch", "google_search", "codeExecution", "code_execution", "toolConfig", "tool_config"} {
		if value, exists := body[key]; exists && value != nil {
			// Function-only codecs may explicitly encode an empty catalog or a
			// disabled tool choice. These do not grant an executable capability.
			if key == "tools" || key == "additional_tools" {
				if list, ok := value.([]any); ok && len(list) == 0 {
					continue
				}
			}
			if key == "parallel_tool_calls" && value == false {
				continue
			}
			if key == "tool_choice" && value == "none" {
				continue
			}
			return fmt.Errorf("summary-only request unexpectedly contains %s", key)
		}
	}
	if store, _ := body["store"].(bool); store {
		return errors.New("summary-only request must not create provider continuation state")
	}
	return nil
}
