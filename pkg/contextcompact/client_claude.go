package contextcompact

import (
	"bytes"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/claudecompact"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
)

// IsClaudeNativeCompaction recognizes the signed protocol shape, not the
// signature's authenticity. Only an authenticated carried cycle or an actual
// upstream result may establish provenance; Claude validates its signature.
func IsClaudeNativeCompaction(item Object) bool {
	raw, err := common.Marshal(item)
	if err != nil {
		return false
	}
	_, err = claudecompact.ParseBlock(raw)
	return err == nil
}

// HistoryForClaude selects only the authenticated native result from this
// exact configured producer. New turns use their readable representation:
// foreign or context-bound thinking signatures are never copied across it.
func (v ClientHistoryView) HistoryForClaude(model, provider string) ([]Object, bool, error) {
	if v.cycle == nil || v.cycle.Validate() != nil || v.cycle.Native.Status != "ready" ||
		v.cycle.Native.Model != model || v.cycle.Native.Provider != provider ||
		len(v.cycle.Native.Items) == 0 || !IsClaudeNativeCompaction(v.cycle.Native.Items[0]) {
		return nil, false, nil
	}
	window := v.cycle.Native.Items
	if v.cycle.Common.Status == "ready" {
		// A separately completed portable fallback can shrink the delivery
		// without rewriting the original native result or its receipt. Keep
		// both summaries when native content could not prove v2 coverage.
		alternative := append([]Object{window[0]}, v.cycle.Common.Items...)
		originalRaw, originalErr := common.Marshal(window)
		alternativeRaw, alternativeErr := common.Marshal(alternative)
		if originalErr == nil && alternativeErr == nil && len(alternativeRaw) < len(originalRaw) {
			window = alternative
		}
	}
	items := []Object{window[0]}
	items = append(items, v.prefix.common...)
	items = append(items, window[1:]...)
	items = append(items, v.suffix.common...)
	raw, err := common.Marshal(items)
	if err != nil || len(raw) > maxCheckpointBytes {
		return nil, false, ErrClientCycleConflict
	}
	var cloned []Object
	if err := common.DecodeJsonStrict(raw, &cloned); err != nil {
		return nil, false, err
	}
	return cloned, true, nil
}

// ClaudeHistory uses the same coverage decision as Finish. Only the newly
// inserted common message is replaced by its signed native counterpart. Older
// partial summaries, uncovered sources and all exact records remain intact.
func (p ClientCommonPlan) ClaudeHistory(cycle ClientCycle, block Object, candidate []byte) ([]Object, error) {
	if !IsClaudeNativeCompaction(block) {
		return nil, ErrClientCycleConflict
	}
	items, err := p.Finish(cycle, candidate)
	if err != nil {
		return nil, err
	}
	refs := make([]string, 0, len(p.sources))
	for _, source := range p.sources {
		refs = append(refs, source.Ref)
	}
	body, err := contextsummary.ParseV2(candidate, refs, contextsummary.DefaultMaxBytes)
	if err != nil {
		return nil, err
	}
	rawBlock, err := common.Marshal(block)
	if err != nil {
		return nil, err
	}
	parsed, err := claudecompact.ParseBlock(rawBlock)
	if err != nil {
		return nil, err
	}
	projected, err := claudecompact.ProjectV2(parsed, refs, contextsummary.DefaultMaxBytes)
	canonical, marshalErr := common.Marshal(body)
	if err != nil || marshalErr != nil || !bytes.Equal(projected, canonical) {
		return nil, ErrClientCycleConflict
	}
	message, err := contextsummary.HistoricalMessage(p.ordinaryBody(body))
	if err != nil {
		return nil, err
	}
	encoded, err := common.Marshal(message)
	if err != nil {
		return nil, err
	}
	out := []Object{block}
	replaced := false
	for _, item := range items {
		raw, err := common.Marshal(item)
		if err != nil {
			return nil, err
		}
		if !replaced && bytes.Equal(raw, encoded) {
			replaced = true
			continue
		}
		out = append(out, item)
	}
	return out, nil
}
