package relay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// A native GPT checkpoint can remain native for ordinary generation, but the
// private v2 text summarizer needs its authenticated readable source. Prepare
// only this summary attempt; the canonical admission/collector still owns
// completion persistence and must never be reset by derived-history selection.
func prepareNativeCheckpointSummary(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, selection ContextSummaryV2Selection) (*dto.OpenAIResponsesRequest, ContextSummaryV2Selection, func(), error) {
	unchanged := func() {}
	if request == nil {
		return request, selection, unchanged, model.ErrContextSummaryInvalid
	}
	native := false
	for _, item := range gjson.ParseBytes(request.Input).Array() {
		native = native || item.Get("type").String() == "compaction"
	}
	if !native {
		return request, selection, unchanged, nil
	}
	digest := sha256.Sum256(request.Input)
	if c == nil || c.Request == nil || info == nil || info.UserId <= 0 ||
		selection.UserID != info.UserId || selection.InputSHA256 != hex.EncodeToString(digest[:]) {
		return request, selection, unchanged, model.ErrContextSummaryConflict
	}
	value, exists := c.Get(contextSummaryAdmissionKey)
	admission, ok := value.(*contextSummaryAdmission)
	if !exists || !ok || admission == nil || admission.store == nil || admission.cipher == nil ||
		admission.snapshot == nil || admission.snapshotReadError != nil || admission.sourceError != nil ||
		admission.scope.OwnerUserID != info.UserId || admission.scope.SessionID != contextSummarySessionID(c) ||
		admission.epoch != admission.snapshot.LifecycleEpoch {
		return request, selection, unchanged, model.ErrContextSummaryConflict
	}
	// This reader checks the complete registered replacement prefix, current
	// source revision, lifecycle and accepted-attempt provenance. It does not
	// decrypt provider ciphertext or authorize an arbitrary matching token.
	restored, err := restoreNativeCheckpointSummaryHistory(c.Request.Context(), admission, request.Input)
	if err != nil {
		if errors.Is(err, service.ErrNativeCheckpointBindingNotFound) && contextSummaryNativeCarrierEnabled() {
			restore, carrierErr := prepareProtectedNativeCarrier(c, request.Input)
			if carrierErr == nil {
				return request, selection, restore, nil
			}
			return request, selection, unchanged, carrierErr
		}
		return request, selection, unchanged, err
	}
	bundle, err := service.LoadContextSummarySource(admission.cipher, admission.scope, admission.branch, admission.snapshot)
	if err != nil {
		return request, selection, unchanged, err
	}

	// Prefix expansion changes indexes and length. Recompute eligibility from
	// the same authenticated bundle rather than moving the previous indexes or
	// treating restored protected records as newly verified background.
	derivedContext := c.Copy()
	delete(derivedContext.Keys, contextSummaryV2SelectionKey)
	delete(derivedContext.Keys, contextSummaryDurableKey)
	derived := *admission
	derived.input = restored
	// Revalidate any already authenticated lineage against the derived input
	// below. A restored message alone cannot manufacture a new lineage proof.
	derived.sourceIdentities, derived.sourceError = resolveContextSummaryAdmissionSources(c.Request.Context(), &derived, bundle.Sources)
	if derived.sourceError != nil {
		return request, selection, unchanged, derived.sourceError
	}
	derivedContext.Set(contextSummaryAdmissionKey, &derived)
	admitVerifiedSources(derivedContext, derived.input, bundle.Sources, admission.store, admission.scope,
		admission.branch, admission.snapshot.LifecycleEpoch, bundle.Exact)
	admitContextSummaryLineage(derivedContext, &derived)
	nextValue, selected := derivedContext.Get(contextSummaryV2SelectionKey)
	next, valid := nextValue.(ContextSummaryV2Selection)
	if !selected || !valid || next.UserID != info.UserId {
		return request, selection, unchanged, model.ErrContextSummaryConflict
	}
	BindContextSummaryDurableRuntime(derivedContext, info)
	runtime, bound := derivedContext.Get(contextSummaryDurableKey)
	if !bound {
		return request, selection, unchanged, model.ErrContextSummaryConflict
	}

	priorSelection, hadSelection := c.Get(contextSummaryV2SelectionKey)
	priorRuntime, hadRuntime := c.Get(contextSummaryDurableKey)
	c.Set(contextSummaryV2SelectionKey, next)
	c.Set(contextSummaryDurableKey, runtime)
	restore := func() {
		if hadSelection {
			c.Set(contextSummaryV2SelectionKey, priorSelection)
		} else {
			delete(c.Keys, contextSummaryV2SelectionKey)
		}
		if hadRuntime {
			c.Set(contextSummaryDurableKey, priorRuntime)
		} else {
			delete(c.Keys, contextSummaryDurableKey)
		}
	}
	copyRequest := *request
	copyRequest.Input = derived.input
	return &copyRequest, next, restore, nil
}

// Only the private typed summary accepts a checkpoint following current
// protected messages. The general native reader keeps its exact-prefix
// contract. A failed identity/version/witness check must never enter this path.
func restoreNativeCheckpointSummaryHistory(ctx context.Context, admission *contextSummaryAdmission, input []byte) ([]byte, error) {
	restored, changed, err := service.RestoreNativeCheckpointSummaryHistory(ctx, admission.store, admission.cipher,
		admission.scope, admission.branch, admission.snapshot, input)
	if err == nil {
		if !changed {
			return nil, model.ErrContextSummaryConflict
		}
		return restored, nil
	}
	if !errors.Is(err, service.ErrNativeCheckpointBindingNotFound) {
		return nil, err
	}
	bindingErr := err
	var items []json.RawMessage
	if len(input) > service.ContextSummaryCompletionMaxBytes || common.DecodeJsonStrict(input, &items) != nil ||
		len(items) > service.ContextSummaryHistoryMaxItems {
		return nil, service.ErrContextSummaryCompletionInvalid
	}
	checkpoint := -1
	for index, item := range items {
		if gjson.GetBytes(item, "type").String() == "compaction" {
			if checkpoint >= 0 {
				return nil, bindingErr
			}
			checkpoint = index
		}
	}
	if checkpoint <= 0 {
		return nil, bindingErr
	}
	for _, item := range items[:checkpoint] {
		if !nativeSummaryProtectedPrefixMessage(item) {
			return nil, bindingErr
		}
	}
	suffix, err := common.Marshal(items[checkpoint:])
	if err != nil {
		return nil, err
	}
	// The complete registered replacement must match this suffix. The reader
	// still verifies the same snapshot, accepted attempt and source witnesses.
	restored, changed, err = service.RestoreNativeCheckpointSummaryHistory(ctx, admission.store, admission.cipher,
		admission.scope, admission.branch, admission.snapshot, suffix)
	if err != nil {
		return nil, err
	}
	if !changed {
		return nil, model.ErrContextSummaryConflict
	}
	var expanded []json.RawMessage
	if common.DecodeJsonStrict(restored, &expanded) != nil || checkpoint+len(expanded) > service.ContextSummaryHistoryMaxItems {
		return nil, service.ErrContextSummaryCompletionInvalid
	}
	// Preserve both current and historical protected records in their original
	// order. Similar IDs/text are not permission to deduplicate or overwrite.
	combined := append(append([]json.RawMessage(nil), items[:checkpoint]...), expanded...)
	out, err := common.Marshal(combined)
	if err != nil || len(out) > service.ContextSummaryCompletionMaxBytes {
		return nil, service.ErrContextSummaryCompletionInvalid
	}
	// Recheck the complete derived view, not merely the recovered suffix. No
	// tool call is dispatched here, and a missing/duplicate receipt is fatal.
	pending, completed := map[string]string{}, map[string]bool{}
	for _, item := range combined {
		value := gjson.ParseBytes(item)
		kind, id := value.Get("type").String(), value.Get("call_id").String()
		switch kind {
		case "function_call", "custom_tool_call":
			if id == "" || pending[id] != "" || completed[id] {
				return nil, service.ErrContextSummaryCompletionTools
			}
			pending[id] = kind
		case "function_call_output", "custom_tool_call_output":
			if id == "" || pending[id]+"_output" != kind || completed[id] || !value.Get("output").Exists() {
				return nil, service.ErrContextSummaryCompletionTools
			}
			if status := value.Get("status"); status.Exists() && status.String() != "completed" {
				return nil, service.ErrContextSummaryCompletionTools
			}
			delete(pending, id)
			completed[id] = true
		}
	}
	if len(pending) != 0 {
		return nil, service.ErrContextSummaryCompletionTools
	}
	return out, nil
}

func nativeSummaryProtectedPrefixMessage(raw []byte) bool {
	return service.ContextSummaryNativeProtectedPrefixMessage(raw)
}
