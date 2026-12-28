package service

import (
	"context"
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// This supplemental check uses only the bounded, authenticated current snapshot.
// It does not scan session history or change the durable exact-witness index.
// Current citations/logprobs remain verbatim in the disposable delivery view.
func portableReadableMetadataWitness(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, input []byte) (bool, error) {
	bundle, err := LoadContextSummarySource(cipher, scope, branch, snapshot)
	if err != nil {
		return false, err
	}
	var saved, current []json.RawMessage
	if common.DecodeJsonStrict(bundle.Exact, &saved) != nil || common.DecodeJsonStrict(input, &current) != nil {
		return false, model.ErrContextSummaryInvalid
	}
	identities := make(map[string]model.ContextSummarySourceIdentity, len(bundle.Sources))
	for _, source := range bundle.Sources {
		identities[source.ContentSHA256] = model.ContextSummarySourceIdentity{EventID: source.Ref, EventRevision: source.EventRevision, ContentSHA256: source.ContentSHA256, SourceKind: model.ContextSummarySourceAssistant, ClassificationRevision: source.ClassificationRevision}
	}
	readable := make(map[string]model.ContextSummarySourceIdentity)
	for _, item := range saved {
		canonical, e := CanonicalContextSummaryItem(item)
		if e != nil {
			return false, e
		}
		if identity, known := identities[nativeDigest(canonical)]; known {
			if key := portableReadableMetadataKey(item); key != "" {
				readable[key] = identity
			}
		}
	}
	for _, item := range current {
		key := portableReadableMetadataKey(item)
		if identity, known := readable[key]; key != "" && known {
			if err := nativeGapMatchDeclaredSources(ctx, store, scope, branch, snapshot.LifecycleEpoch, []model.ContextSummarySourceIdentity{identity}); err != nil {
				return false, err
			}
			return true, nil
		}
	}
	return false, nil
}

// Only message output_text annotations/logprobs are representation metadata.
// Text, item identity, role, unknown fields and every other content part remain
// exact. The returned key is never a completed-source or summary identity.
func portableReadableMetadataKey(raw []byte) string {
	comparable, err := ContextSummaryHistoryComparableItem(raw)
	if err != nil {
		return ""
	}
	var item map[string]any
	if common.DecodeJsonStrict(comparable, &item) != nil || item["type"] != "message" || item["role"] != "assistant" {
		return ""
	}
	if _, readable := completedSourceText(comparable, true); !readable {
		return ""
	}
	parts, ok := item["content"].([]any)
	if !ok || len(parts) == 0 {
		return ""
	}
	for _, value := range parts {
		part, ok := value.(map[string]any)
		if !ok || part["type"] != "output_text" {
			return ""
		}
		for _, name := range []string{"annotations", "logprobs"} {
			if value, present := part[name]; present && value != nil {
				if _, ok := value.([]any); !ok {
					return ""
				}
			}
			delete(part, name)
		}
	}
	out, err := common.Marshal(item)
	if err != nil {
		return ""
	}
	return nativeDigest(out)
}
