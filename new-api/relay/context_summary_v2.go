package relay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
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
	"github.com/google/uuid"
)

const contextSummaryV2SelectionKey = "context_summary_v2_verified_selection"
const contextSummaryV2ModelObserverKey = "context_summary_v2_model_observer"
const contextSummaryCheckpointBindingKey = "context_summary_checkpoint_binding"
const contextSummaryFailureUsageKey = "context_summary_failure_measured_usage"

// Only the local plan builder can issue this proof: no summary generator or
// provider invocation has run. A matching error code or absent usage after a
// send is insufficient to release a reservation.
type contextSummaryLocalPlanFailure struct{ cause error }

func (e contextSummaryLocalPlanFailure) Error() string { return e.cause.Error() }
func (e contextSummaryLocalPlanFailure) Unwrap() error { return e.cause }

var (
	errContextSummaryNoReduction     = errors.New("context_summary_v2_no_reduction")
	errContextSummaryHistoryBudget   = errors.New("context_summary_v2_history_budget_exceeded")
	errContextSummarySourceSnapshot  = errors.New("context_summary_v2_source_snapshot_invalid")
	errContextSummaryInput           = errors.New("context_summary_v2_input_invalid")
	errContextSummaryLineage         = errors.New("context_summary_v2_lineage_invalid")
	errContextSummarySourceSelection = errors.New("context_summary_v2_source_selection_invalid")
	errContextSummaryProtectedSource = errors.New("context_summary_v2_protected_source")
)

func isContextSummaryV2LocalInputError(err error) bool {
	return errors.Is(err, errContextSummaryHistoryBudget) ||
		errors.Is(err, errContextSummarySourceSnapshot) ||
		errors.Is(err, errContextSummaryInput) ||
		errors.Is(err, errContextSummaryLineage) ||
		errors.Is(err, errContextSummarySourceSelection) ||
		errors.Is(err, errContextSummaryProtectedSource)
}

// This carrier preserves source metadata, not background text. Repeating a
// paragraph here can exceed the short messages being summarized and make a
// valid compact result fail the real byte-reduction check.
const contextSummaryV2EnvelopeNotice = "[Summarized]"

// Model identity separates the dispatched channel mapping from a response
// field that an adaptor may have rewritten to the client-facing alias.
type ContextSummaryV2ModelIdentity struct {
	RoutedModel         string
	ReportedModel       string
	ClientModelRestored bool
	Producer            service.ContextSummaryProducerIdentity
}

func SetContextSummaryV2ModelObserver(c *gin.Context, observer func(ContextSummaryV2ModelIdentity)) {
	c.Set(contextSummaryV2ModelObserverKey, observer)
}

// ContextSummaryV2Selection is populated only by the authenticated source
// classifier/store. No HTTP field or model output can opt into this contract.
// InputSHA256 covers the exact request.Input bytes, including a trailing trigger.
type ContextSummaryV2Selection struct {
	UserID                      int
	InputSHA256                 string
	Sources                     []ContextSummaryV2Source
	Inherited                   []contextSummaryV2Inherited
	AcknowledgedSummaryRevision int64
}

type contextSummaryV2Inherited struct {
	InputIndex int
	ItemSHA256 string
	Sources    []contextsummary.PromptSource
	// CoveredRefs records sources already represented by another inherited
	// summary. They are intentionally not added to the next model prompt, but
	// the outer history projection still needs their ownership to decide which
	// exact item may be replaced after a partial durable run.
	CoveredRefs []string
}

type ContextSummaryV2Source struct {
	InputIndex int
	SourceRef  string
	// ItemSHA256 covers the exact JSON element bytes in request.Input.
	ItemSHA256 string
}

// SetContextSummaryV2Selection does not classify arbitrary user text. Its caller
// must verify source ownership, current source revision, background eligibility,
// credential exclusion and task status before constructing the selection.
func SetContextSummaryV2Selection(c *gin.Context, selection ContextSummaryV2Selection) {
	selection.Sources = append([]ContextSummaryV2Source(nil), selection.Sources...)
	selection.Inherited = append([]contextSummaryV2Inherited(nil), selection.Inherited...)
	for i := range selection.Inherited {
		selection.Inherited[i].Sources = append([]contextsummary.PromptSource(nil), selection.Inherited[i].Sources...)
		selection.Inherited[i].CoveredRefs = append([]string(nil), selection.Inherited[i].CoveredRefs...)
	}
	c.Set(contextSummaryV2SelectionKey, selection)
}

// Presence is a server-side routing intent, not proof that the snapshot is
// valid. Invalid intent must reach the fail-closed validator, never legacy
// compression. Private/native summary rounds cannot recursively opt in.
func hasContextSummaryV2Selection(c *gin.Context) bool {
	_, exists := c.Get(contextSummaryV2SelectionKey)
	return exists && !c.GetBool(contextCompactionPrivateRound) && !c.GetBool(contextCompactionNativeRound)
}

type contextSummaryV2Plan struct {
	original      []contextcompact.Object
	selected      map[int]bool
	selectedRefs  map[int][]string
	sources       []contextsummary.PromptSource
	allowed       []string
	originalBytes int
}

// planContextSummaryV2 protects all user/system/developer messages, all tools,
// attachments and unclassified content even if a mistaken source selection
// tries to include them. Only complete plain assistant background is eligible.
func planContextSummaryV2(input json.RawMessage, userID int, selection ContextSummaryV2Selection) (contextSummaryV2Plan, error) {
	return planContextSummaryV2WithSourceBudget(input, userID, selection, 48<<10)
}

func planContextSummaryV2WithSourceBudget(input json.RawMessage, userID int, selection ContextSummaryV2Selection, maxSourceBytes int) (contextSummaryV2Plan, error) {
	return planContextSummaryV2WithNativeCarrier(input, userID, selection, maxSourceBytes, false)
}

func planContextSummaryV2WithNativeCarrier(input json.RawMessage, userID int, selection ContextSummaryV2Selection, maxSourceBytes int, preserveNative bool) (contextSummaryV2Plan, error) {
	fail := contextSummaryV2Plan{}
	if len(input) > 16<<20 || maxSourceBytes <= 0 || maxSourceBytes > service.ContextSummaryGenerationMaxBytes {
		return fail, errContextSummaryHistoryBudget
	}
	digest := sha256.Sum256(input)
	if userID <= 0 || selection.UserID != userID || selection.InputSHA256 != hex.EncodeToString(digest[:]) || len(selection.Sources)+len(selection.Inherited) == 0 {
		return fail, errContextSummarySourceSnapshot
	}
	var rawItems []json.RawMessage
	if err := common.DecodeJsonStrict(input, &rawItems); err != nil || len(rawItems) == 0 {
		return fail, errContextSummaryInput
	}
	plan := contextSummaryV2Plan{selected: make(map[int]bool), selectedRefs: make(map[int][]string)}
	for _, raw := range rawItems {
		var item contextcompact.Object
		if err := common.DecodeJsonStrict(raw, &item); err != nil || item == nil {
			return fail, errContextSummaryInput
		}
		plan.original = append(plan.original, item)
	}
	if plan.original[len(plan.original)-1]["type"] == "compaction_trigger" {
		plan.original = plan.original[:len(plan.original)-1]
	}
	// Compare the same representation on both sides of finish. Desktop JSON
	// leaves HTML characters literal; Marshal escapes them in protected tool
	// output. Comparing that unchanged output against raw client bytes could
	// reject a genuinely smaller summary forever, including durable reuse.
	// The control trigger is not historical content or a compression saving.
	normalizedOriginal, err := common.Marshal(plan.original)
	if err != nil {
		return fail, errContextSummaryInput
	}
	plan.originalBytes = len(normalizedOriginal)
	// Find an unresolved tool interval. Nothing in its user round may be
	// summarized, including assistant explanations surrounding the pending call.
	lastUser, pendingFrom := 0, len(plan.original)
	pending := make(map[string]int)
	for index, item := range plan.original {
		if item["role"] == "user" {
			lastUser = index
		}
		kind, _ := item["type"].(string)
		callID, _ := item["call_id"].(string)
		// Hosted web search completes inside its own historical item; unlike
		// caller-executed functions it has no call_id/output pair to await.
		// Keep the complete item protected in finish, but do not freeze the
		// user round after an explicitly terminal, identified search. A failed
		// hosted search is a retained failure receipt, not a caller action.
		if kind == "web_search_call" && (item["status"] == "completed" || item["status"] == "failed") && callID == "" {
			if id, ok := item["id"].(string); ok && strings.TrimSpace(id) != "" {
				continue
			}
		}
		if strings.HasSuffix(kind, "_call_output") {
			if callID != "" {
				delete(pending, callID)
			}
		} else if strings.HasSuffix(kind, "_call") {
			if callID == "" {
				if lastUser < pendingFrom {
					pendingFrom = lastUser
				}
			} else if _, exists := pending[callID]; !exists {
				pending[callID] = lastUser
			}
		}
	}
	for _, start := range pending {
		if start < pendingFrom {
			pendingFrom = start
		}
	}
	refs := make(map[string]bool)
	for _, inherited := range selection.Inherited {
		if inherited.InputIndex < 0 || inherited.InputIndex >= len(plan.original) || inherited.InputIndex >= pendingFrom || plan.selected[inherited.InputIndex] {
			return fail, errContextSummaryLineage
		}
		hash := sha256.Sum256(rawItems[inherited.InputIndex])
		if inherited.ItemSHA256 != hex.EncodeToString(hash[:]) {
			return fail, errContextSummarySourceSnapshot
		}
		for _, source := range inherited.Sources {
			if source.Ref == "" || refs[source.Ref] {
				return fail, errContextSummaryLineage
			}
			refs[source.Ref] = true
			plan.allowed = append(plan.allowed, source.Ref)
			plan.sources = append(plan.sources, source)
		}
		for _, ref := range inherited.CoveredRefs {
			// A duplicate literal is safe only when the authenticated inherited
			// summary above already owns this source. It must not introduce a new
			// prompt source or silently broaden the allowlist.
			if ref == "" || !refs[ref] {
				return fail, errContextSummaryLineage
			}
		}
		plan.selected[inherited.InputIndex] = true
		plan.selectedRefs[inherited.InputIndex] = append(plan.selectedRefs[inherited.InputIndex], inherited.CoveredRefs...)
		for _, source := range inherited.Sources {
			plan.selectedRefs[inherited.InputIndex] = append(plan.selectedRefs[inherited.InputIndex], source.Ref)
		}
	}
	requestedSources := make(map[int]bool)
	retainedExactSource := false
	for _, source := range selection.Sources {
		if source.InputIndex < 0 || source.InputIndex >= len(plan.original) || source.InputIndex >= pendingFrom || plan.selected[source.InputIndex] || requestedSources[source.InputIndex] || strings.TrimSpace(source.SourceRef) == "" || refs[source.SourceRef] {
			return fail, errContextSummarySourceSelection
		}
		itemDigest := sha256.Sum256(rawItems[source.InputIndex])
		if source.ItemSHA256 != hex.EncodeToString(itemDigest[:]) {
			return fail, errContextSummarySourceSnapshot
		}
		item := plan.original[source.InputIndex]
		if item["role"] != "assistant" || (item["type"] != nil && item["type"] != "message") || (item["status"] != nil && item["status"] != "completed") {
			return fail, errContextSummaryProtectedSource
		}
		for field := range item {
			switch field {
			case "role", "type", "id", "status", "content":
			case "phase":
				if item[field] != nil {
					if _, ok := item[field].(string); !ok {
						return fail, errContextSummaryProtectedSource
					}
				}
			case "internal_chat_message_metadata_passthrough":
				if item[field] != nil {
					if _, ok := item[field].(map[string]any); !ok {
						return fail, errContextSummaryProtectedSource
					}
				}
			default:
				return fail, errContextSummaryProtectedSource
			}
		}
		var text strings.Builder
		switch content := item["content"].(type) {
		case string:
			text.WriteString(content)
		case []any:
			for _, value := range content {
				part, ok := value.(map[string]any)
				if !ok || (part["type"] != "output_text" && part["type"] != "text") {
					return fail, errContextSummaryProtectedSource
				}
				for field, value := range part {
					switch field {
					case "type", "text":
					case "annotations", "logprobs":
						// Responses serializers include empty metadata on plain
						// text. Nonempty citations/scores still require exact
						// preservation; never discard them during compression.
						if value != nil {
							items, array := value.([]any)
							if !array || len(items) != 0 {
								return fail, errContextSummaryProtectedSource
							}
						}
					default:
						return fail, errContextSummaryProtectedSource
					}
				}
				partText, ok := part["text"].(string)
				if !ok {
					return fail, errContextSummaryProtectedSource
				}
				text.WriteString(partText)
			}
		default:
			return fail, errContextSummaryProtectedSource
		}
		if strings.TrimSpace(text.String()) == "" {
			return fail, errors.New("context_summary_v2_source_empty")
		}
		// Keep exact-text items in the immutable delivery history without
		// blocking other independently authenticated background sources. Reserve
		// their input/ref identities before skipping so duplicates cannot gain
		// authority through a retained item. Exact text never enters the prompt.
		requestedSources[source.InputIndex], refs[source.SourceRef] = true, true
		if contextsummary.RequiresExactSummaryText(text.String()) {
			retainedExactSource = true
			continue
		}
		plan.selected[source.InputIndex] = true
		plan.selectedRefs[source.InputIndex] = append(plan.selectedRefs[source.InputIndex], source.SourceRef)
		plan.allowed = append(plan.allowed, source.SourceRef)
		plan.sources = append(plan.sources, contextsummary.PromptSource{Ref: source.SourceRef, Text: text.String()})
	}
	// The explicit carrier writer preserves one native item exactly. It never
	// grants that item text-source eligibility or sends it to the summarizer.
	carriers := 0
	for index, item := range plan.original {
		if item["type"] == "compaction" {
			carriers++
			if preserveNative && carriers == 1 && !plan.selected[index] && contextcompact.IsProtectedNativeCarrier(item) {
				continue
			}
		}
		if item["type"] == "compaction" || item["type"] == "compaction_trigger" {
			return fail, errors.New("context_summary_v2_history_unavailable")
		}
	}
	if preserveNative && carriers != 1 {
		return fail, errors.New("context_summary_v2_history_unavailable")
	}
	if len(plan.sources) == 0 && retainedExactSource {
		return fail, contextsummary.ErrExactSummarySource
	}
	if err := contextsummary.CheckEnglishSummarySources(plan.sources); err != nil {
		return fail, err
	}
	material, err := common.Marshal(plan.sources)
	if err != nil || len(material) > maxSourceBytes {
		return fail, errors.New("context_summary_v2_source_budget_exceeded")
	}
	return plan, nil
}

// finish validates before replacing selected background. Exact items preserve
// their original order and values. The resulting summary remains a historical
// assistant message, not a developer instruction or a new user command.
func (plan contextSummaryV2Plan) finish(raw []byte, covered map[string]string) ([]contextcompact.Object, error) {
	if err := contextsummary.CheckEnglishSummarySources(plan.sources); err != nil {
		return nil, err
	}
	if covered != nil && len(covered) == 0 {
		return nil, errors.New("context_summary_v2_no_covered_sources")
	}
	body, err := contextsummary.ParseV2(raw, plan.allowed, 32<<10)
	if err != nil {
		return nil, err
	}
	if len(body.BackgroundFacts)+len(body.Decisions)+len(body.Uncertainties) == 0 {
		return nil, errors.New("context_summary_v2_empty_summary")
	}
	replacement, err := contextsummary.HistoricalMessage(body)
	if err != nil {
		return nil, err
	}
	history := make([]contextcompact.Object, 0, len(plan.original))
	inserted := false
	for index, item := range plan.original {
		replace := plan.selected[index]
		if replace && covered != nil {
			replace = false
			for _, ref := range plan.selectedRefs[index] {
				if _, ok := covered[ref]; ok {
					replace = true
					break
				}
			}
		}
		if replace {
			if !inserted {
				history = append(history, replacement)
				inserted = true
			}
			_, hasPhase := item["phase"]
			_, hasMetadata := item["internal_chat_message_metadata_passthrough"]
			if hasPhase || hasMetadata {
				// Lineage requires the one bare canonical HistoricalMessage
				// above. Do not attach source metadata to it or duplicate the
				// summary text across the retained envelopes. Only covered
				// background text changes; every envelope field stays exact.
				retained := make(contextcompact.Object, len(item))
				for field, value := range item {
					retained[field] = value
				}
				retained["content"] = []any{map[string]any{"type": "output_text", "text": contextSummaryV2EnvelopeNotice}}
				history = append(history, retained)
			}
			continue
		}
		history = append(history, item)
	}
	updated, err := common.Marshal(history)
	if err != nil {
		return nil, err
	}
	if len(updated) >= plan.originalBytes {
		return nil, errContextSummaryNoReduction
	}
	return history, nil
}

// contextSummaryV2Generator is injectable so the durable job engine can own
// deduplication and dispatch. This ordinary-only integration never invokes
// Astra or marks a user-billed round as platform-funded.
type contextSummaryV2GenerationResult struct {
	Raw                       []byte
	Usage                     *dto.Usage
	CoveredSourceFingerprints map[string]string
	PendingSources            int
	PlatformFundingProof      *service.ContextSummaryPlatformFundingProof
}

type contextSummaryV2Generator func(*gin.Context, *relaycommon.RelayInfo, *dto.OpenAIResponsesRequest, []contextsummary.PromptSource) (contextSummaryV2GenerationResult, error)

func contextSummaryV2SelectionSourceBudget(c *gin.Context) int {
	legacy := 48 << 10
	if c == nil {
		return legacy
	}
	value, exists := c.Get(contextSummaryDurableKey)
	if !exists {
		return legacy
	}
	runtime, ok := value.(ContextSummaryDurableRuntime)
	if !ok || runtime.Engine == nil || (runtime.Request.Purpose != model.ContextSummaryOrdinary && runtime.Request.Purpose != model.ContextSummaryAdvanced) {
		return legacy
	}
	// Durable ordinary has independent <=48 KiB block packing and a source-set
	// ceiling of 2 MiB. Durable Advanced measures the full prompt before reserve.
	// This raises only source-selection capacity; each generation still uses its
	// own 48 KiB chunk/64 KiB legacy input or configured model-budget guard.
	return service.ContextSummaryGenerationMaxBytes
}

func tryResponsesWithContextSummaryV2Using(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, deps contextCompactionDependencies) (bool, *types.NewAPIError) {
	value, exists := c.Get(contextSummaryV2SelectionKey)
	if !exists {
		return false, nil
	}
	// This acknowledgement comes only from the server's typed admission. A
	// client Accept header alone cannot turn an ordinary failure into v2.
	c.Header("X-AiOpenTool-Context-Summary", contextsummary.SchemaVersion)
	c.Header("X-AiOpenTool-Summary-State", "preserve_history")
	selection, ok := value.(ContextSummaryV2Selection)
	if !ok {
		c.Header("X-AiOpenTool-Compaction-Recovery", "preserve-history")
		return true, types.NewErrorWithStatusCode(errors.New("context_summary_v2_selection_invalid"), types.ErrorCode("context_summary_v2_invalid"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	wireMode, wireErr := contextSummaryWireEncodingForRequest(c)
	if wireErr == nil && wireMode == "gzip-v3" {
		// A controlled direct entry may not have passed Prepare. Capture its
		// exact input now, never after native restoration changes its size.
		_, _, wireErr = requireContextSummaryWireInput(c, request.Input)
	}
	if wireErr != nil {
		c.Header("X-AiOpenTool-Compaction-Recovery", "preserve-history")
		return true, types.NewErrorWithStatusCode(wireErr, types.ErrorCode("context_summary_v2_invalid"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	request, selection, restore, prepareErr := prepareNativeCheckpointSummary(c, info, request, selection)
	if prepareErr != nil {
		c.Header("X-AiOpenTool-Compaction-Recovery", "preserve-history")
		return true, contextSummaryHistoryFailure(types.NewErrorWithStatusCode(prepareErr,
			types.ErrorCode("context_summary_v2_failed"), http.StatusBadGateway, types.ErrOptionWithSkipRetry()))
	}
	defer restore()
	generate, _, err := contextSummaryDurableGenerator(c, deps)
	if err != nil {
		c.Header("X-AiOpenTool-Compaction-Recovery", "preserve-history")
		return true, types.NewErrorWithStatusCode(errors.New("context_summary_v2_runtime_invalid"), types.ErrorCode("context_summary_v2_invalid"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	return true, responsesWithContextSummaryV2Using(c, info, request, selection, deps, generate)
}

func responsesWithContextSummaryV2Using(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, selection ContextSummaryV2Selection, deps contextCompactionDependencies, generate contextSummaryV2Generator) (failure *types.NewAPIError) {
	defer func() { failure = withContextSummaryContinuationFit(c, info, request, failure) }()
	fail := func(err error) *types.NewAPIError {
		c.Header("X-AiOpenTool-Compaction-Recovery", "preserve-history")
		if state := c.Writer.Header().Get("X-AiOpenTool-Summary-State"); state == "succeeded" || state == "reused" {
			// A completed durable model job is not publication success. Keep
			// its job/usage intact while rejected publication preserves history.
			c.Header("X-AiOpenTool-Summary-State", "preserve_history")
		}
		// A history admission conflict is a client/session state conflict, not
		// an upstream gateway failure. Preserve an already classified API error
		// and its status; otherwise the original 409 is followed by a misleading
		// 502 and clients retry the same stale history.
		if err == nil {
			return types.NewErrorWithStatusCode(errors.New("context_summary_v2_failed"), types.ErrorCode("context_summary_v2_failed"), http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
		var apiErr *types.NewAPIError
		if errors.As(err, &apiErr) && apiErr != nil && apiErr.StatusCode >= 400 && apiErr.StatusCode < 600 {
			return apiErr
		}
		// These failures are authenticated local-input/provenance checks. They
		// must not be reported as a 502 upstream failure or sent through a
		// provider fallback; the original history remains untouched.
		if isContextSummaryV2LocalInputError(err) {
			return types.NewErrorWithStatusCode(err, types.ErrorCode("context_summary_v2_invalid"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		if errors.Is(err, contextsummary.ErrExactSummarySource) {
			return types.NewErrorWithStatusCode(fmt.Errorf("%w: exact source retained without summary dispatch; original history is preserved", err),
				types.ErrorCode("context_summary_v2_no_reduction"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		if errors.Is(err, errContextSummaryNoTextBudget) {
			// The minimum valid summary cannot fit before any model dispatch.
			// Preserve the precise cause, but classify this like the measured
			// no-reduction result rather than an upstream gateway failure.
			return types.NewErrorWithStatusCode(fmt.Errorf("%w: eligible background cannot fit a shorter valid summary; original history is preserved", err),
				types.ErrorCode("context_summary_v2_no_reduction"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		if errors.Is(err, errContextSummaryNoReduction) {
			// No shorter eligible background was produced. This local capacity
			// result cannot be recovered by retrying another upstream provider.
			return types.NewErrorWithStatusCode(fmt.Errorf("%w: eligible background was not reduced; original history is preserved", err),
				types.ErrorCode("context_summary_v2_no_reduction"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		if errors.Is(err, model.ErrContextSummaryConflict) {
			return types.NewErrorWithStatusCode(err, types.ErrorCode("context_summary_conflict"), http.StatusConflict, types.ErrOptionWithSkipRetry())
		}
		if errors.Is(err, model.ErrContextSummaryQuota) {
			return types.NewErrorWithStatusCode(err, types.ErrorCode("context_summary_platform_quota_exhausted"), http.StatusTooManyRequests, types.ErrOptionWithSkipRetry())
		}
		if errors.Is(err, errContextSummaryPlatformRouteUnavailable) {
			return types.NewErrorWithStatusCode(err, types.ErrorCode("context_summary_platform_route_unavailable"), http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
		}
		return types.NewErrorWithStatusCode(err, types.ErrorCode("context_summary_v2_failed"), http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	if service.TeamModelRelayFromContext(c.Request.Context()) != nil {
		return fail(errors.New("context_summary_v2_team_scope_unsupported"))
	}
	// Validate deployment configuration before dispatching a billable call.
	if _, err := contextSummaryCheckpointWriteBinding(nil); err != nil {
		return fail(err)
	}
	wireMode, err := contextSummaryWireEncodingForRequest(c)
	if err != nil {
		return fail(err)
	}
	var wireBaseline contextSummaryWireInput
	var wirePrefix []contextcompact.Object
	carrier, err := nativeCarrierForInput(c, request.Input)
	if err != nil {
		return fail(err)
	}
	if wireMode == "gzip-v3" || carrier != nil {
		wireBaseline, wirePrefix, err = requireContextSummaryWireInput(c, request.Input)
		if err != nil {
			return fail(err)
		}
	}
	maxSourceBytes := contextSummaryV2SelectionSourceBudget(c)
	plan, err := planContextSummaryV2WithNativeCarrier(request.Input, info.UserId, selection, maxSourceBytes, carrier != nil)
	if err != nil {
		return fail(contextSummaryLocalPlanFailure{cause: err})
	}
	previousPlan, hadPlan := c.Get(contextSummaryV2TextPlanKey)
	c.Set(contextSummaryV2TextPlanKey, plan)
	defer func() {
		if hadPlan {
			c.Set(contextSummaryV2TextPlanKey, previousPlan)
		} else {
			delete(c.Keys, contextSummaryV2TextPlanKey)
		}
	}()
	key, err := deps.key(c.Request.Context())
	if err != nil {
		return fail(errors.New("context_summary_v2_key_unavailable"))
	}
	if generate == nil {
		generate = func(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, sources []contextsummary.PromptSource) (contextSummaryV2GenerationResult, error) {
			budget, err := plan.textBudget(nil, nil, sources)
			if err != nil {
				return contextSummaryV2GenerationResult{}, err
			}
			child := c.Copy()
			child.Request = c.Request.Clone(c.Request.Context())
			child.Set(contextSummaryV2TextBudgetKey, budget)
			raw, usage, err := ordinaryContextSummaryV2(child, info, request, sources, deps.round)
			if err == nil {
				refs := make([]string, 0, len(sources))
				for _, source := range sources {
					refs = append(refs, source.Ref)
				}
				raw = service.CompressEnglishSummaryJSON(child.Request.Context(), raw, refs)
			}
			return contextSummaryV2GenerationResult{Raw: raw, Usage: usage}, err
		}
	}
	generated, err := generate(c, info, request, plan.sources)
	raw, usage := generated.Raw, generated.Usage
	platformFunded := generated.PlatformFundingProof != nil
	if !platformFunded && usage != nil {
		// The public compaction owner may publish a local trimmed result after
		// this function fails. Preserve measured usage without settling twice.
		c.Set(contextSummaryFailureUsageKey, usage)
	}
	if platformFunded && usage != nil {
		return fail(errors.New("context_summary_v2_platform_result_has_user_usage"))
	}
	var reused bool
	if !platformFunded {
		// Ordinary usage remains on the original billing lease, including
		// rejected output. Reuse is distinct from a newly platform-funded call.
		var reuseErr error
		reused, reuseErr = settleContextSummaryReuse(c, info)
		if reuseErr != nil {
			return fail(errors.New("context_summary_v2_reuse_settlement_failed"))
		}
		if usage != nil && !reused {
			defer deps.settle(c, info, usage)
		}
	}
	if err != nil {
		return fail(err)
	}
	if usage == nil && !platformFunded {
		return fail(errors.New("context_summary_v2_usage_missing"))
	}
	if c.Request.Context().Err() != nil {
		return fail(errors.New("context_summary_v2_interrupted"))
	}
	covered := generated.CoveredSourceFingerprints
	if covered == nil {
		// The legacy/direct generator has no durable coverage ledger. Its
		// validated output is allowed to replace the selected source set.
		covered = nil
	}
	history, err := plan.finish(raw, covered)
	if err != nil {
		return fail(err)
	}
	var prefix []contextcompact.Object
	if info.RelayMode != relayconstant.RelayModeResponsesCompact {
		if original, exists := c.Get(contextCompactionOriginalPrefix); exists {
			prefix, _ = original.([]contextcompact.Object)
		}
	}
	if wireMode == "gzip-v3" || carrier != nil {
		prefix = wirePrefix
	}
	var binding *contextcompact.SummaryBinding
	if value, exists := c.Get(contextSummaryCheckpointBindingKey); exists {
		binding, _ = value.(*contextcompact.SummaryBinding)
	}
	if carrier == nil {
		binding, err = contextSummaryCheckpointWriteBinding(binding)
		if err != nil {
			return fail(err)
		}
	}
	codec := contextcompact.Codec{Key: key}
	var item contextcompact.Object
	if carrier != nil {
		item, err = sealProtectedNativeCarrier(codec, info.UserId, wireBaseline.Input, history, prefix, binding, carrier)
	} else {
		item, err = sealContextSummaryCheckpoint(wireMode, wireBaseline.Input, prefix,
			func() (contextcompact.Object, error) {
				return codec.SealWithSummaryCompressed(info.UserId, history, prefix, binding)
			},
			func() (contextcompact.Object, error) {
				return codec.SealWithSummary(info.UserId, history, prefix, binding)
			})
	}
	if err != nil {
		return fail(err)
	}
	if platformFunded {
		if !c.GetBool(ContextCompactionRequestKey) || c.GetBool(contextSummaryOuterUserDispatchKey) {
			return fail(errors.New("context_summary_platform_outer_user_dispatch_already_started"))
		}
		if err = service.SettlePlatformFundedSummary(c, info, generated.PlatformFundingProof); err != nil {
			return fail(errors.New("context_summary_v2_platform_settlement_failed"))
		}
		// This compact response reports no user-billable model usage. Actual
		// provider usage and cost stay attached to the signed platform invocation.
		usage = &dto.Usage{}
	}
	c.Header("X-AiOpenTool-Summary-State", "succeeded")
	return publishContextSummaryV2(c, info, item, usage)
}

const contextSummaryV2Instructions = contextsummary.EnglishBackgroundInstructions + " " + contextCompactionVisibleLimitInstruction

// Keep the public summary error unchanged while retaining the precise provider
// code for archive classification. Do not retain the upstream body or expose an
// upstream API error through Unwrap: that would change retry/HTTP semantics.
type contextSummaryUpstreamFailure struct {
	code              string
	admissionRejected bool
}

func (e contextSummaryUpstreamFailure) Error() string                  { return "context_summary_v2_upstream_failed" }
func (e contextSummaryUpstreamFailure) RegressionUpstreamCode() string { return e.code }
func (e contextSummaryUpstreamFailure) SummaryAdmissionRejected() bool { return e.admissionRejected }

func ordinaryContextSummaryV2(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, sources []contextsummary.PromptSource, round func(*gin.Context, *relaycommon.RelayInfo) *types.NewAPIError) ([]byte, *dto.Usage, error) {
	payload, err := ordinaryContextSummaryPayload(c, request, sources)
	if err != nil {
		return nil, nil, err
	}
	data, summaryRequest := payload.wire, payload.request
	storage, err := common.CreateBodyStorage(data)
	if err != nil {
		return nil, nil, err
	}
	defer storage.Close()
	ctx, cancel := context.WithTimeout(c.Request.Context(), 180*time.Second)
	defer cancel()
	child := c.Copy()
	// The verified background prompt is a new internal artifact, not a client
	// edit of the outer conversation. Keep the outer admission for its durable
	// authorization and publication, but never compare this private prompt with
	// that conversation or archive a false history mismatch before dispatch.
	delete(child.Keys, contextSummaryAdmissionKey)
	clearPrivateHistoryContext(child)
	// Copy keeps pointer values and callbacks capturing the parent context.
	// These proofs authorize that parent's exact input, not this newly built
	// summary prompt. Advancing a copied proof can also invalidate the parent.
	delete(child.Keys, nativeReadableProofKey)
	delete(child.Keys, nativePortableContextKey)
	delete(child.Keys, nativeGapContextKey)
	delete(child.Keys, nativeEnvelopeReadableKey)
	delete(child.Keys, nativeEnvelopeStreamKey)
	delete(child.Keys, service.NativeHistoryRejectionExpectationKey)
	delete(child.Keys, "codexpp_history_projection")
	// The outer compact channel-selection intent is not a capability for the
	// private Responses generation. Its source plan was validated above.
	delete(child.Keys, contextSummaryOrdinaryChannelKey)
	child.Request = c.Request.Clone(ctx)
	child.Request.URL.Path = "/v1/responses"
	child.Request.Body, child.Request.ContentLength = io.NopCloser(bytes.NewReader(data)), int64(len(data))
	child.Set(common.KeyBodyStorage, storage)
	child.Set(contextCompactionPrivateRound, true)
	dispatch := &contextSummaryDispatch{}
	child.Set(contextSummaryDispatchKey, dispatch)
	child.Set(ContextCompactionRequestKey, false)
	child.Set(contextSummaryV2SelectionKey, nil)
	common.SetContextKey(child, constant.ContextKeyChannelParamOverride, map[string]interface{}{})
	writer := &webRoundWriter{ResponseWriter: c.Writer, header: make(http.Header)}
	child.Writer = writer
	next := *info
	next.Request, next.RelayMode, next.RelayFormat = &summaryRequest, relayconstant.RelayModeResponses, types.RelayFormatOpenAIResponses
	next.RequestURLPath, next.IsStream, next.GLMGatewayPrivateRound, next.DisablePing = "/v1/responses", true, true, true
	next.GLMToolCodec, next.SmartSchedulingSessionID, next.SmartSchedulingActive = nil, "", false
	// The summary provider's own response is an internal compaction artifact,
	// never a user conversation source. Do not feed it back to the outer
	// completion collector.
	next.ContextSummaryResponseObserver = nil
	identity := ContextSummaryV2ModelIdentity{}
	defer func() {
		if next.ChannelMeta != nil {
			identity.RoutedModel = next.UpstreamModelName
			identity.ClientModelRestored = next.IsModelMapped
		}
		if value, exists := c.Get(contextSummaryV2ModelObserverKey); exists {
			if observer, ok := value.(func(ContextSummaryV2ModelIdentity)); ok && observer != nil {
				observer(identity)
			}
		}
	}()
	var usage *dto.Usage
	next.ServerWebUsageCollector = func(actual *dto.Usage) {
		if actual != nil {
			usage = nil
			addContextCompactionUsage(&usage, actual)
		}
	}
	if estimate, estimateErr := service.EstimateRequestToken(child, summaryRequest.GetTokenCountMeta(), &next); estimateErr == nil && estimate > 0 {
		next.SetEstimatePromptTokens(estimate)
	}
	if upstreamErr := round(child, &next); upstreamErr != nil {
		code := string(upstreamErr.GetErrorCode())
		// A real local validation failure before the adaptor/delegation boundary
		// proves non-generation, independent of the HTTP/error code. Do not infer
		// this from absent usage: attempted/partial/unknown callbacks remain
		// ambiguous unless the provider explicitly rejected authentication.
		localRejection := dispatch.entered && !dispatch.attempted
		authRejection := upstreamErr.StatusCode == http.StatusUnauthorized &&
			(code == "token_expired" || code == "auth_unavailable" || code == "invalid_api_key")
		rejected := writer.body.Len() == 0 && usage == nil && (localRejection || authRejection)
		return nil, usage, contextSummaryUpstreamFailure{code: code, admissionRejected: rejected}
	}
	if ctx.Err() != nil || writer.err != nil || writer.Status() != http.StatusOK {
		return nil, usage, errors.New("context_summary_v2_incomplete")
	}
	response, err := serverWebRoundResponse(writer.body.Bytes())
	if err != nil {
		return nil, usage, errors.New("context_summary_v2_incomplete")
	}
	identity.ReportedModel, _ = response["model"].(string)
	text, err := completedCompactionText(response)
	if err != nil {
		return nil, usage, errors.New("context_summary_v2_incomplete")
	}
	// Producer evidence is observational. A pending/mismatched callback must
	// not reject an otherwise complete summary or cause another model charge.
	// The returned pending identity retains the request/stage for reconciliation.
	identity.Producer, _ = service.ContextSummaryProducerIdentityForRelay(&next)
	return []byte(text), usage, nil
}

func publishContextSummaryV2(c *gin.Context, info *relaycommon.RelayInfo, item contextcompact.Object, usage *dto.Usage) *types.NewAPIError {
	id := "resp_aiotsummary_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	var usageJSON map[string]any
	if usage != nil {
		usageJSON = map[string]any{"input_tokens": usage.PromptTokens, "output_tokens": usage.CompletionTokens, "total_tokens": usage.TotalTokens, "input_tokens_details": map[string]any{"cached_tokens": usage.PromptTokensDetails.CachedTokens}, "output_tokens_details": map[string]any{"reasoning_tokens": usage.CompletionTokenDetails.ReasoningTokens}}
	}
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
	c.Header("Content-Type", "text/event-stream; charset=utf-8")
	c.Header("Cache-Control", "no-cache")
	for index, event := range []map[string]any{{"type": "response.output_item.done", "output_index": 0, "item": item}, {"type": "response.completed", "response": response}} {
		event["sequence_number"] = index
		encoded, err := common.Marshal(event)
		if err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCode("context_summary_v2_publish_failed"), http.StatusInternalServerError, types.ErrOptionWithSkipRetry())
		}
		if _, err = fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", event["type"], encoded); err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCode("context_summary_v2_publish_failed"), http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
		c.Writer.Flush()
	}
	return nil
}
