package service

import (
	"context"
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/tidwall/gjson"
)

// A client can echo the same provider-owned reasoning state with different
// visible/transport metadata. Only the opaque fields are matched here. Current
// IDs, visible text and extensions remain literal client input, never completed
// provenance. This intermediate view is usable only after complete checkpoint
// restoration and the final epoch/version fence succeed.
func portableBoundReasoning(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, input []byte) ([]byte, bool, error) {
	items, _, err := canonicalNativeHistoryItems(input)
	if err != nil {
		return input, false, err
	}
	hasCheckpoint := false
	for _, item := range items {
		hasCheckpoint = hasCheckpoint || gjson.GetBytes(item, "type").String() == "compaction"
	}
	if !hasCheckpoint {
		return input, false, nil
	}
	bundle, err := LoadContextSummarySource(cipher, scope, branch, snapshot)
	if err != nil {
		return input, false, err
	}
	bindings, err := resolveNativeCheckpointClosure(ctx, store, cipher, scope, branch, snapshot.LifecycleEpoch, snapshot.Revision, bundle.NativeCheckpoints, items)
	if err != nil {
		return input, false, err
	}
	known := map[string]model.ContextSummarySourceIdentity{}
	for _, binding := range bindings {
		witnesses := map[string]model.ContextSummarySourceIdentity{}
		for _, w := range binding.ObservedSources {
			witnesses[w.InputSHA256] = w.Source
		}
		var original []json.RawMessage
		if common.Unmarshal(binding.Input, &original) != nil {
			return input, false, model.ErrContextSummaryInvalid
		}
		for _, item := range original {
			canonical, e := CanonicalContextSummaryItem(item)
			if e != nil {
				return input, false, e
			}
			identity, ok := witnesses[nativeDigest(canonical)]
			if !ok {
				continue
			}
			key := portableReasoningStateKey(item)
			if key != "" {
				known[key] = identity
			}
		}
	}
	var indexes []int
	var identities []model.ContextSummarySourceIdentity
	for i, item := range items {
		if identity, ok := known[portableReasoningStateKey(item)]; ok {
			indexes = append(indexes, i)
			identities = append(identities, identity)
		}
	}
	if len(indexes) == 0 {
		return input, false, nil
	}
	if err = nativeGapMatchDeclaredSources(ctx, store, scope, branch, snapshot.LifecycleEpoch, identities); err != nil {
		return input, false, err
	}
	for _, i := range indexes {
		var fields map[string]json.RawMessage
		if err = common.Unmarshal(items[i], &fields); err != nil {
			return input, false, err
		}
		delete(fields, "encrypted_content")
		delete(fields, "encrypted_reasoning")
		items[i], err = common.Marshal(fields)
		if err != nil {
			return input, false, err
		}
	}
	out, err := common.Marshal(items)
	return out, true, err
}

func portableReasoningStateKey(item []byte) string {
	v := gjson.ParseBytes(item)
	if v.Get("type").String() != "reasoning" {
		return ""
	}
	fields := map[string]string{}
	for _, name := range []string{"encrypted_content", "encrypted_reasoning"} {
		value := v.Get(name)
		if !value.Exists() {
			continue
		}
		if value.Type != gjson.String || value.String() == "" {
			return ""
		}
		fields[name] = value.String()
	}
	if len(fields) == 0 {
		return ""
	}
	raw, err := common.Marshal(fields)
	if err != nil {
		return ""
	}
	return nativeDigest(raw)
}
