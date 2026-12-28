package relay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
	"github.com/QuantumNous/new-api/pkg/errorregression"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const (
	contextSummaryAdmissionKey = "context_summary_admission"
	contextSummaryBranch       = "main"
	contextSummaryAcceptHeader = "X-AiOpenTool-Context-Summary-Accept"
)

type contextSummaryAdmission struct {
	store                 *model.ContextSummaryStore
	cipher                *service.ContextSummaryCipher
	scope                 model.ContextSummaryScope
	branch                string
	epoch                 int64
	input                 []byte
	responseAttemptID     string
	completionInput       []byte
	completionAttemptID   string
	snapshot              *model.ContextSummarySnapshot
	snapshotReadError     error
	collector             *service.ContextSummaryCompletionCollector
	observer              func([]byte, bool)
	lineage               *contextcompact.SummaryBinding
	sourceIdentities      []model.ContextSummarySourceIdentity
	sourceError           error
	nativeCheckpointMode  string
	completionWitnessOnly bool
}

// PrepareContextSummaryAdmission is called after authentication and before
// compaction routing. Completed-history observation belongs to every authenticated
// stable session, including ordinary requests before the first compression.
// The accept header negotiates summary generation only; it cannot grant access
// to a source. Ownership, expiry and verified events remain required.
func PrepareContextSummaryAdmission(c *gin.Context, request dto.Request, ownerID int, requestID string) (resultErr error) {
	if c == nil {
		return nil
	}
	if c.Request != nil {
		errorregression.Stage(c.Request.Context(), "context_conversion", map[string]any{"request_id": requestID})
		defer func() {
			if resultErr != nil {
				errorregression.FailureError(c.Request.Context(), "context_conversion", 0, "context_admission_failed", resultErr)
			}
		}()
	}
	// Both controller preparations run synchronously before any dispatch or
	// copied context is handed to a worker. Rebuild derived authority even when
	// the new input fails admission; no earlier selection/runtime may survive.
	ResetContextSummaryAdmission(c)
	for _, key := range []string{contextSummaryAdmissionKey, contextSummaryV2SelectionKey, contextSummaryDurableKey, contextSummaryCheckpointBindingKey, contextSummaryReuseKey, nativePortableContextKey} {
		delete(c.Keys, key)
	}
	// Client v5 retains its authenticated request-local view across both passes.
	// It must never fall through to the legacy server history/session lifecycle.
	if handled, err := prepareClientHistoryAdmission(c, request, ownerID); handled {
		return err
	}
	// The authenticated request-lineage proof is retained for the controller's
	// second preparation after checkpoint expansion. Its scope is revalidated.
	if request == nil || ownerID <= 0 {
		return nil
	}
	summaryNegotiated := c.GetHeader(contextSummaryAcceptHeader) == contextsummary.SchemaVersion
	// The native compact endpoint has a separate DTO, but must use the same
	// authenticated source admission before choosing provider-owned compaction.
	var input json.RawMessage
	nativeCheckpointMode := ""
	switch responses := request.(type) {
	case *dto.OpenAIResponsesRequest:
		if responses != nil {
			input = responses.Input
		}
	case *dto.OpenAIResponsesCompactionRequest:
		if responses != nil {
			input = responses.Input
			nativeCheckpointMode = service.NativeCheckpointCompact
		}
	}
	if nativeCheckpointMode == "" {
		var items []struct {
			Type string `json:"type"`
		}
		if common.Unmarshal(input, &items) == nil {
			for _, item := range items {
				if item.Type == "compaction_trigger" {
					nativeCheckpointMode = service.NativeCheckpointTrigger
				}
			}
		}
	}
	if len(input) == 0 {
		return nil
	}
	sessionID := contextSummarySessionID(c)
	if sessionID == "" {
		return nil
	}
	scope := model.ContextSummaryScope{OwnerUserID: ownerID, SessionID: sessionID}
	// Keep an explicit failed/unresolved admission for a stable authenticated
	// session. A storage failure is not proof that no historical source exists.
	admission := &contextSummaryAdmission{scope: scope, branch: contextSummaryBranch, nativeCheckpointMode: nativeCheckpointMode, snapshotReadError: model.ErrContextSummaryInvalid}
	c.Set(contextSummaryAdmissionKey, admission)
	if len(input) > service.ContextSummaryCompletionMaxBytes {
		// Large input must not disable observation of a small accepted output.
		// Retain no extra input copy and grant no snapshot/recovery authority.
		admission.completionWitnessOnly = true
	} else {
		admission.input = append([]byte(nil), input...)
	}
	key, err := model.GetOrCreateContextCompactionKey(c.Request.Context())
	if err != nil {
		admission.snapshotReadError = err
		return recordUnavailableContextSummaryAdmission(c, request, admission, requestID, "key_read", err)
	} // unavailable persistence never grants recovery or summary authority
	cipher, err := service.NewContextSummaryCipher(key)
	if err != nil {
		admission.snapshotReadError = err
		return nil
	}
	admission.cipher = cipher
	store := model.NewContextSummaryStore(model.DB, nil)
	if store == nil || model.DB == nil {
		return nil
	}
	admission.store = store
	// This is an authenticated user request, the only event allowed to renew
	// the 72-hour session. Reads, retries and background jobs never call this.
	if err = store.TouchSession(c.Request.Context(), scope, time.Now()); err != nil {
		admission.snapshotReadError = err
		return recordUnavailableContextSummaryAdmission(c, request, admission, requestID, "session_touch", err)
	}
	session, err := store.Session(c.Request.Context(), scope)
	if err != nil {
		admission.snapshotReadError = err
		return recordUnavailableContextSummaryAdmission(c, request, admission, requestID, "session_read", err)
	}
	admission.epoch = session.LifecycleEpoch
	if admission.completionWitnessOnly {
		collector, collectErr := service.NewContextSummaryCompletionCollector(requestID)
		if collectErr == nil {
			admission.collector = collector
		}
		return nil
	}
	snapshot, readErr := store.Current(c.Request.Context(), scope, contextSummaryBranch)
	admission.snapshotReadError = readErr
	if readErr != nil && !errors.Is(readErr, model.ErrContextSummaryNotFound) {
		return recordUnavailableContextSummaryAdmission(c, request, admission, requestID, "snapshot_read", readErr)
	}
	if readErr == nil {
		if snapshot.LifecycleEpoch != admission.epoch {
			admission.snapshotReadError = model.ErrContextSummaryConflict
			return nil
		}
		// Re-evaluate only a stored v1 word-boundary false positive that this
		// request actually carries. Provenance and CAS live in the service; a
		// failed attempt leaves the original protected source and ordinary
		// request behavior unchanged. Keep the flag across the second prepare.
		if !c.GetBool("context_summary_classification_attempted") {
			var attempted bool
			snapshot, attempted = service.TryReclassifyContextSummaryBackground(c.Request.Context(), store, cipher, scope, contextSummaryBranch, snapshot, admission.input)
			if attempted {
				c.Set("context_summary_classification_attempted", true)
			}
		}
		admission.snapshot = snapshot
		admission.input, admission.lineage = prepareContextSummaryLineage(c, cipher, key, scope, admission.branch, snapshot, admission.input)
		if bundle, loadErr := service.LoadContextSummarySource(cipher, scope, contextSummaryBranch, snapshot); loadErr == nil {
			if summaryNegotiated {
				admission.sourceIdentities, admission.sourceError = resolveContextSummaryAdmissionSources(c.Request.Context(), admission, bundle.Sources)
				admitVerifiedSources(c, admission.input, bundle.Sources, store, scope, contextSummaryBranch, snapshot.LifecycleEpoch, bundle.Exact)
				admitContextSummaryLineage(c, admission)
			}
		}
	}
	collector, collectErr := service.NewContextSummaryCompletionCollector(requestID)
	if collectErr != nil {
		return nil
	}
	admission.collector = collector
	c.Set(contextSummaryAdmissionKey, admission)
	return nil
}

// This only decides whether unavailable supplemental storage can be ignored.
// It grants neither a summary source nor recovery/dispatch/tool authority.
// The unresolved admission is retained, and no request bytes are changed.
func recordUnavailableContextSummaryAdmission(c *gin.Context, request dto.Request, admission *contextSummaryAdmission, requestID, stage string, cause error) error {
	if admission != nil && admission.completionWitnessOnly {
		// This path has no recovery/snapshot authority to fall back from.
		// Record the lost optional capture without rendering another copy of
		// the large input or turning capture storage into a dispatch gate.
		if c != nil && c.Request != nil {
			errorregression.FailureError(c.Request.Context(), "context_completion", 0, "context_completion_witness_unavailable", errors.New("bounded completion capture storage unavailable"))
		}
		return nil
	}
	responses, ok := request.(*dto.OpenAIResponsesRequest)
	if !ok || responses == nil || admission == nil || admission.nativeCheckpointMode != "" ||
		c == nil || c.Request == nil || c.Request.URL == nil || c.Request.Method != "POST" ||
		c.Request.URL.Path != "/v1/responses" || c.Request.Context().Err() != nil ||
		!contextSummaryAuxiliaryStorageFailure(stage, cause) || !contextSummarySelfContainedInput(responses) {
		return nil
	}
	// Capture the entire effective request, including instructions and tools.
	// BodyStorage is exact ingress evidence only when it describes this DTO.
	body, err := common.Marshal(responses)
	if err != nil {
		return fmt.Errorf("auxiliary_summary_evidence_unavailable: render_request: %w", err)
	}
	format := "rendered_request"
	if storage, storageErr := common.GetBodyStorage(c); storageErr == nil {
		if raw, rawErr := storage.Bytes(); rawErr == nil {
			var ingress dto.OpenAIResponsesRequest
			if common.ValidateJSONNoDuplicateObjectKeys(raw) == nil && common.Unmarshal(raw, &ingress) == nil {
				rendered, renderErr := common.Marshal(&ingress)
				if renderErr == nil && bytes.Equal(rendered, body) {
					body, format = raw, "exact_request"
				}
			}
		}
	}
	scopeBytes, _ := common.Marshal([]any{admission.scope.OwnerUserID, admission.scope.SessionID, admission.branch})
	scopeSHA := sha256.Sum256(scopeBytes)
	// The failure description belongs in the private archive, never the public
	// anomaly log. No source bytes were read at these failure boundaries.
	fragment, err := common.Marshal(map[string]any{
		"schema": "aiot.auxiliary-summary-decision.v1", "decision": errorregression.AuxiliarySourceIgnored,
		"read_stage": stage, "cause_type": "auxiliary_storage_unavailable", "cause": cause.Error(),
		"source_material_available": false, "current_input_unchanged": true,
		"source_epoch": admission.epoch, "source_revision": int64(0),
	})
	if err != nil {
		return fmt.Errorf("auxiliary_summary_evidence_unavailable: decision: %w", err)
	}
	receipt, err := errorregression.RecordDegradation(c.Request.Context(), "auxiliary_summary_unavailable", body, body,
		errorregression.DegradationMetadata{
			RequestID: requestID, Model: responses.Model, Stage: "context_summary_admission",
			Reason: stage + "_unavailable_input_unchanged", Scope: hex.EncodeToString(scopeSHA[:]),
			SourceEpoch: admission.epoch, Disposition: errorregression.AuxiliarySourceIgnored, EvidenceFormat: format,
			Fragments: []json.RawMessage{fragment},
		})
	if err != nil {
		return recordContextSummaryDiagnosticFailure(c, requestID, "context_summary_admission", err)
	}
	errorregression.Stage(c.Request.Context(), "context_summary_auxiliary_ignored", map[string]any{
		"evidence_id": receipt.ID, "indexed": receipt.Indexed, "read_stage": stage,
		"disposition": errorregression.AuxiliarySourceIgnored, "input_unchanged": true,
	})
	return nil
}

func contextSummaryAuxiliaryStorageFailure(stage string, cause error) bool {
	if cause == nil {
		return false
	}
	// These are authority/integrity/lifecycle decisions, not storage outages.
	for _, strict := range []error{model.ErrContextSummaryInvalid, model.ErrContextSummaryConflict,
		model.ErrContextSummaryExpired, model.ErrContextSummaryNotFound, model.ErrContextSummaryQuota,
		service.ErrContextSummaryCipher, context.Canceled, context.DeadlineExceeded} {
		if errors.Is(cause, strict) {
			return false
		}
	}
	switch stage {
	case "key_read":
		// The key loader intentionally exposes only stable messages. A corrupt
		// stored key or failed entropy source must not be recast as a DB outage.
		switch cause.Error() {
		case "context compaction key database is unavailable", "failed to load context compaction key", "failed to persist context compaction key":
			return true
		}
	case "session_touch", "session_read", "snapshot_read":
		return true // only errors returned at these auxiliary store boundaries
	}
	return false
}

// Conservative, non-mutating eligibility check. Unknown/opaque formats retain
// their existing recovery path. Complete tool pairs are preserved as history;
// this check never executes a tool or invents a missing receipt.
func contextSummarySelfContainedInput(request *dto.OpenAIResponsesRequest) bool {
	if request.PreviousResponseID != "" || len(bytes.TrimSpace(request.Conversation)) != 0 {
		return false
	}
	var input any
	if common.DecodeJsonStrict(request.Input, &input) != nil || contextSummaryOpaqueInput(input) {
		return false
	}
	if text, ok := input.(string); ok {
		return strings.TrimSpace(text) != ""
	}
	items, ok := input.([]any)
	if !ok || len(items) == 0 {
		return false
	}
	calls, outputs := map[string]string{}, map[string]bool{}
	hasUser := false
	for _, value := range items {
		item, ok := value.(map[string]any)
		if !ok {
			return false
		}
		kind, isString := item["type"].(string)
		if _, exists := item["type"]; exists && !isString {
			return false
		}
		if status, exists := item["status"]; exists && status != "completed" {
			return false
		}
		switch kind {
		case "", "message":
			role, _ := item["role"].(string)
			if role != "user" && role != "assistant" && role != "system" && role != "developer" {
				return false
			}
			if !contextSummaryReadableText(item["content"]) {
				return false
			}
			hasUser = hasUser || role == "user"
		case "function_call", "custom_tool_call":
			id, _ := item["call_id"].(string)
			name, _ := item["name"].(string)
			if strings.TrimSpace(id) == "" || strings.TrimSpace(name) == "" || calls[id] != "" {
				return false
			}
			if kind == "function_call" {
				arguments, ok := item["arguments"].(string)
				if !ok || common.ValidateJSONNoDuplicateObjectKeys([]byte(arguments)) != nil {
					return false
				}
			} else if _, ok := item["input"].(string); !ok {
				return false
			}
			calls[id] = kind
		case "function_call_output", "custom_tool_call_output":
			id, _ := item["call_id"].(string)
			if calls[id] != strings.TrimSuffix(kind, "_output") || outputs[id] || !contextSummaryReadableText(item["output"]) {
				return false
			}
			outputs[id] = true
		default:
			return false
		}
	}
	return hasUser && len(calls) == len(outputs)
}

func contextSummaryReadableText(value any) bool {
	if _, ok := value.(string); ok {
		return true
	}
	parts, ok := value.([]any)
	if !ok || len(parts) == 0 {
		return false
	}
	for _, value := range parts {
		part, ok := value.(map[string]any)
		if !ok {
			return false
		}
		if kind := part["type"]; kind != "input_text" && kind != "output_text" && kind != "text" {
			return false
		}
		if _, ok := part["text"].(string); !ok {
			return false
		}
	}
	return true
}

func contextSummaryOpaqueInput(value any) bool {
	switch value := value.(type) {
	case map[string]any:
		for key, nested := range value {
			if key == "encrypted_content" || key == "encrypted_reasoning" || contextSummaryOpaqueInput(nested) {
				return true
			}
		}
	case []any:
		for _, nested := range value {
			if contextSummaryOpaqueInput(nested) {
				return true
			}
		}
	}
	return false
}

// BindContextSummaryDurableRuntime connects a verified source snapshot to the
// existing durable job engine after the channel has been selected. The engine
// still performs its own session/epoch check immediately before dispatch and
// never creates a model request from this admission helper.
func BindContextSummaryDurableRuntime(c *gin.Context, info *relaycommon.RelayInfo) {
	if c == nil || info == nil || info.ChannelMeta == nil {
		return
	}
	value, exists := c.Get(contextSummaryAdmissionKey)
	if !exists {
		return
	}
	admission, ok := value.(*contextSummaryAdmission)
	if !ok || admission == nil || admission.snapshot == nil {
		return
	}
	if _, selected := c.Get(contextSummaryV2SelectionKey); !selected {
		return
	}
	selectionValue, _ := c.Get(contextSummaryV2SelectionKey)
	selection, ok := selectionValue.(ContextSummaryV2Selection)
	if !ok || selection.UserID != info.UserId {
		return
	}
	targetModel := info.UpstreamModelName
	if strings.TrimSpace(targetModel) == "" {
		targetModel = info.OriginModelName
	}
	provider := strconv.Itoa(info.ChannelId)
	engine := &service.ContextSummaryEngine{
		Store:  admission.store,
		Cipher: admission.cipher,
		Generate: func(context.Context, service.ContextSummaryGeneration) (service.ContextSummaryGenerationResult, error) {
			return service.ContextSummaryGenerationResult{}, model.ErrContextSummaryInvalid
		},
		Authorize: func(ctx context.Context, scope model.ContextSummaryScope) error {
			if scope != admission.scope || admission.store == nil || admission.sourceError != nil || len(admission.sourceIdentities) == 0 {
				return model.ErrContextSummaryConflict
			}
			session, err := admission.store.Session(ctx, scope)
			if err != nil {
				return err
			}
			if session.LifecycleEpoch != admission.snapshot.LifecycleEpoch {
				return model.ErrContextSummaryConflict
			}
			// Admission and the actual single send can be separated by routing,
			// reservation or waits. Reclassification/revision changes revoke the
			// earlier snapshot even when its encrypted source bytes are unchanged.
			matched, err := admission.store.MatchVerifiedBackgroundSources(ctx, scope, admission.branch, admission.snapshot.LifecycleEpoch, admission.sourceIdentities)
			if err != nil {
				return err
			}
			for _, valid := range matched {
				if !valid {
					return model.ErrContextSummaryConflict
				}
			}
			return nil
		},
	}
	serviceRequest := service.ContextSummaryRunRequest{
		Scope: admission.scope, Branch: admission.branch, Snapshot: admission.snapshot,
		Original:                    service.ContextSummaryTarget{Model: targetModel, Provider: provider, Effort: info.ReasoningEffort},
		Purpose:                     model.ContextSummaryOrdinary,
		IdempotencyKey:              "v2:" + admission.snapshot.SourceDigest,
		Deadline:                    time.Now().Add(180 * time.Second),
		AcknowledgedSummaryRevision: selection.AcknowledgedSummaryRevision,
	}
	// Advanced generation is opt-in through server-owned route configuration.
	// The user must still have an authenticated, source-bound v2 selection, and
	// the current source set must cross the stable advanced-summary threshold.
	// If either platform route (Astra or the single allowed fallback) is absent,
	// keep the existing ordinary behavior unchanged.
	var preparationErr error
	if bundle, loadErr := service.LoadContextSummarySource(admission.cipher, admission.scope, admission.branch, admission.snapshot); loadErr == nil {
		if sources, sourceErr := service.ContextSummaryGenerationSources(bundle.Sources); sourceErr == nil {
			advancedCandidate := serviceRequest
			advancedCandidate.Purpose = model.ContextSummaryAdvanced
			if plan, planErr := service.PlanContextSummaryAdvanced(admission.cipher, advancedCandidate, admission.snapshot, sources, bundle.Sources); planErr == nil && plan.Due {
				astraChannelID, configured, routeErr := configuredContextSummaryAstraChannel(c, info, targetModel, provider)
				if configured {
					advancedCandidate.AstraProvider = strconv.Itoa(astraChannelID)
					advancedCandidate.IdempotencyKey = "advanced:" + admission.snapshot.SourceDigest
					serviceRequest = advancedCandidate
					preparationErr = routeErr
				}
			}
		}
	}
	SetContextSummaryDurableRuntime(c, ContextSummaryDurableRuntime{Engine: engine, Request: serviceRequest, PreparationError: preparationErr})
}

func configuredContextSummaryAstraChannel(c *gin.Context, info *relaycommon.RelayInfo, originalModel, originalProvider string) (int, bool, error) {
	if c == nil || info == nil || c.Request == nil || common.GetContextKeyInt(c, constant.ContextKeyUserId) != info.UserId {
		return 0, false, nil
	}
	configuredID := strings.TrimSpace(os.Getenv("CONTEXT_SUMMARY_ASTRA_CHANNEL_ID"))
	if configuredID == "" {
		return 0, false, nil
	}
	channelID, err := strconv.Atoi(configuredID)
	if err != nil || channelID <= 0 || strconv.Itoa(channelID) != configuredID {
		return 0, true, errors.New("CONTEXT_SUMMARY_ASTRA_CHANNEL_ID is invalid")
	}
	if !contextSummaryCPAChannelReady(c, channelID, model.ContextSummaryAstraModel, "high", originalModel, originalProvider, false) {
		return 0, true, errors.New("configured Astra route is not a verified platform CPA route")
	}
	// The engine's one fallback is pinned to the original request's exact
	// channel/model. It may run only if that exact target is also explicitly
	// configured as a platform-funded CPA route; otherwise Advanced is not
	// selected and the prior ordinary path remains in force.
	if !contextSummaryCPAChannelReady(c, info.ChannelId, originalModel, info.ReasoningEffort, originalModel, originalProvider, true) {
		return 0, true, errors.New("configured fallback route is not a verified platform CPA route")
	}
	return channelID, true, nil
}

func resolveContextSummaryAdmissionSources(ctx context.Context, admission *contextSummaryAdmission, records []contextsummary.Source) ([]model.ContextSummarySourceIdentity, error) {
	refs := make([]model.ContextSummarySourceReference, 0, len(records))
	background := make([]contextsummary.Source, 0, len(records))
	for _, record := range records {
		if !record.VerifiedBackground || record.ContainsCredentials || record.InactiveWork {
			continue
		}
		refs = append(refs, model.ContextSummarySourceReference{EventID: record.Ref, ContentSHA256: record.ContentSHA256})
		background = append(background, record)
	}
	resolved, err := admission.store.ResolveVerifiedBackgroundSources(ctx, admission.scope, admission.branch, admission.snapshot.LifecycleEpoch, refs)
	if err != nil {
		return nil, err
	}
	identities := make([]model.ContextSummarySourceIdentity, 0, len(resolved))
	for i, identity := range resolved {
		if identity == nil || (background[i].EventRevision != 0 && background[i].EventRevision != identity.EventRevision) || (background[i].ClassificationRevision != 0 && background[i].ClassificationRevision != identity.ClassificationRevision) {
			return nil, model.ErrContextSummaryConflict
		}
		identities = append(identities, *identity)
	}
	return identities, nil
}

func BindContextSummaryResponseObserver(c *gin.Context, info *relaycommon.RelayInfo, attemptID string) {
	if c != nil {
		delete(c.Keys, nativeGapContextKey)
		delete(c.Keys, nativeEnvelopeReadableKey)
		delete(c.Keys, nativeEnvelopeStreamKey)
	}
	if c == nil || info == nil {
		return
	}
	value, exists := c.Get(contextSummaryAdmissionKey)
	if !exists {
		return
	}
	admission, ok := value.(*contextSummaryAdmission)
	if !ok || admission == nil || admission.collector == nil {
		return
	}
	resetClientCheckpointCompletionInput(admission)
	mode := admission.nativeCheckpointMode
	if !service.NativeCheckpointCaptureEnabled() {
		mode = ""
	}
	observer, err := admission.collector.ResetNativeCheckpoint(attemptID, mode)
	if err != nil {
		return
	}
	admission.observer = observer
	admission.responseAttemptID = attemptID
	info.ContextSummaryResponseObserver = observer
	bindNativeCheckpointPortableRequest(c, admission)
	bindNativeHistoryGapRequest(c, admission)
}

func FinalizeContextSummaryAdmission(c *gin.Context, accepted bool) error {
	if c == nil {
		return nil
	}
	value, exists := c.Get(contextSummaryAdmissionKey)
	if !exists {
		return nil
	}
	admission, ok := value.(*contextSummaryAdmission)
	if !ok || admission == nil || admission.collector == nil {
		return nil
	}
	ctx := c.Request.Context()
	if accepted {
		// The accepted response may already have closed its HTTP connection. Keep
		// only its bounded persistence work alive; the collector still requires a
		// complete terminal candidate, and the commit retains all authority fences.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
	}
	return admission.collector.Finalize(ctx, accepted, func(ctx context.Context, sources []service.ContextSummaryCompletedSource) error {
		if admission.completionWitnessOnly {
			return service.ArchiveContextSummaryCompletionWitnesses(ctx, admission.store, admission.cipher, admission.scope, admission.branch, admission.epoch, sources)
		}
		var revision int64
		if admission.snapshot != nil {
			revision = admission.snapshot.Revision
		}
		input := admission.input
		if admission.responseAttemptID != "" && admission.completionAttemptID == admission.responseAttemptID && len(admission.completionInput) > 0 {
			input = admission.completionInput
		}
		return service.CommitContextSummaryCompletionAtVersion(ctx, admission.store, admission.cipher, admission.scope, admission.branch, admission.epoch, revision, input, sources, admission.lineage)
	})
}

func ResetContextSummaryAdmission(c *gin.Context) {
	if c == nil {
		return
	}
	delete(c.Keys, nativeReadableProofKey)
	delete(c.Keys, nativeGapContextKey)
	delete(c.Keys, nativeEnvelopeReadableKey)
	delete(c.Keys, nativeEnvelopeStreamKey)
	if value, exists := c.Get(contextSummaryAdmissionKey); exists {
		if admission, ok := value.(*contextSummaryAdmission); ok && admission != nil && admission.collector != nil {
			resetClientCheckpointCompletionInput(admission)
			admission.collector.Discard()
		}
	}
}

func contextSummarySessionID(c *gin.Context) string {
	if c == nil {
		return ""
	}
	first := strings.TrimSpace(c.GetHeader("X-CodexPP-Session-Id"))
	second := strings.TrimSpace(c.GetHeader("Session_id"))
	if first != "" && second != "" && first != second {
		return ""
	}
	if first == "" {
		first = second
	}
	if len(first) == 0 || len(first) > 256 || strings.ContainsAny(first, "\x00\r\n") {
		return ""
	}
	return first
}

func admitVerifiedSources(c *gin.Context, input []byte, records []contextsummary.Source, store *model.ContextSummaryStore, scope model.ContextSummaryScope, branch string, epoch int64, exact ...[]byte) {
	if len(records) == 0 || len(records) > model.ContextSummarySourceEventMaximum {
		return
	}
	var items []json.RawMessage
	if common.DecodeJsonStrict(input, &items) != nil {
		return
	}
	hashes := make([]string, len(items))
	canonicalHashes := make([]string, len(items))
	var witnesses map[string]json.RawMessage
	if len(exact) == 1 {
		witnesses = service.ContextSummaryHistoryWitnesses(&service.ContextSummarySourceBundle{Exact: exact[0], Sources: records})
	}
	for i, item := range items {
		sum := sha256.Sum256(item)
		hashes[i] = hex.EncodeToString(sum[:])
		canonical, err := service.CanonicalContextSummaryItem(item)
		if err != nil {
			return
		}
		if comparable, err := service.ContextSummaryHistoryComparableItem(item); err == nil {
			if witnessed, exists := witnesses[string(comparable)]; exists {
				canonical = witnessed
			}
		}
		canonicalSum := sha256.Sum256(canonical)
		canonicalHashes[i] = hex.EncodeToString(canonicalSum[:])
	}
	refs := make([]model.ContextSummarySourceReference, 0, len(records))
	sourceRecords := make(map[string]contextsummary.Source, len(records))
	for _, record := range records {
		if !record.VerifiedBackground || record.ContainsCredentials || record.InactiveWork || record.Ref == "" || len(record.ContentSHA256) != 64 {
			continue
		}
		refs = append(refs, model.ContextSummarySourceReference{EventID: record.Ref, ContentSHA256: record.ContentSHA256})
		sourceRecords[record.Ref] = record
	}
	if len(refs) == 0 {
		return
	}
	resolved, err := store.ResolveVerifiedBackgroundSources(c.Request.Context(), scope, branch, epoch, refs)
	if err != nil {
		return
	}
	selection := ContextSummaryV2Selection{UserID: scope.OwnerUserID}
	sum := sha256.Sum256(input)
	selection.InputSHA256 = hex.EncodeToString(sum[:])
	selected := make(map[int]bool)
	for _, identity := range resolved {
		if identity == nil {
			continue
		}
		record := sourceRecords[identity.EventID]
		if (record.EventRevision != 0 && record.EventRevision != identity.EventRevision) || (record.ClassificationRevision != 0 && record.ClassificationRevision != identity.ClassificationRevision) {
			continue
		}
		for index, itemHash := range hashes {
			if !selected[index] && (itemHash == identity.ContentSHA256 || canonicalHashes[index] == identity.ContentSHA256) {
				selection.Sources = append(selection.Sources, ContextSummaryV2Source{InputIndex: index, SourceRef: identity.EventID, ItemSHA256: itemHash})
				selected[index] = true
				break
			}
		}
		if len(selection.Sources) >= 256 {
			break
		}
	}
	if len(selection.Sources) > 0 {
		SetContextSummaryV2Selection(c, selection)
	}
}
