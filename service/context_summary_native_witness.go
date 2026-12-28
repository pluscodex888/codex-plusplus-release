package service

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
	"github.com/tidwall/gjson"
)

type contextSummaryCompletedWitness struct {
	Source model.ContextSummarySourceIdentity `json:"source"`
	Item   json.RawMessage                    `json:"item"`
}

func sealCompletedSourceWitness(cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, epoch int64, source ContextSummaryCompletedSource, registration model.ContextSummarySourceEventRegistration) (model.ContextSummarySourceEventRegistration, error) {
	canonical, err := CanonicalContextSummaryItem(source.CanonicalItem)
	if err != nil || nativeDigest(canonical) != source.Identity.ContentSHA256 {
		return registration, model.ErrContextSummaryConflict
	}
	comparable, err := ContextSummaryHistoryComparableItem(canonical)
	if err != nil {
		return registration, err
	}
	plain, err := common.Marshal(contextSummaryCompletedWitness{Source: source.Identity, Item: canonical})
	if err != nil {
		return registration, err
	}
	sealed, err := cipher.Seal(ContextSummaryBinding{Scope: scope, Branch: branch, LifecycleEpoch: epoch, Revision: source.Identity.EventRevision, Kind: "source_witness", SourceEventSHA256: model.ContextSummarySourceEventKey(source.Identity.EventID)}, plain)
	if err != nil {
		return registration, err
	}
	return model.WithContextSummarySourceWitness(registration, model.ContextSummarySourceWitnessWrite{ComparableSHA256: nativeDigest(comparable), SHA256: nativeDigest(plain), Bytes: len(plain), Ciphertext: sealed})
}

// These maps are solely for lossless native capture. Restoring provenance never
// adds an old record to the current prompt/background selection or copies text
// into history. Only current request items with an exact comparable match can
// receive an authenticated witness; unknown and ambiguous items remain unknown.
func nativeCheckpointCaptureEvidence(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, epoch int64, input []byte, hotRecords map[string]contextsummary.Source, hotObserved map[string]json.RawMessage) (map[string]contextsummary.Source, map[string]json.RawMessage, error) {
	return nativeCompletedWitnessEvidence(ctx, store, cipher, scope, branch, epoch, input, hotRecords, hotObserved)
}

// Shared exact provenance lookup for capture and disposable portable views.
// Records returned here are protected and cannot become summary background.
func nativeCompletedWitnessEvidence(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, epoch int64, input []byte, hotRecords map[string]contextsummary.Source, hotObserved map[string]json.RawMessage) (map[string]contextsummary.Source, map[string]json.RawMessage, error) {
	items, _, err := canonicalNativeHistoryItems(input)
	if err != nil {
		return nil, nil, err
	}
	requested := map[string][]byte{}
	var hashes []string
	for _, item := range items {
		value := gjson.ParseBytes(item)
		switch value.Get("type").String() {
		case "message", "agent_message":
			if value.Get("role").String() != "assistant" {
				continue
			}
		case "reasoning", "compaction", "function_call", "custom_tool_call", "web_search_call":
		default:
			continue
		}
		comparable, e := ContextSummaryHistoryComparableItem(item)
		if e != nil {
			return nil, nil, e
		}
		canonical := item
		if original, found := hotObserved[string(comparable)]; found {
			canonical = original
		}
		if _, found := hotRecords[nativeDigest(canonical)]; found {
			continue
		}
		hash := nativeDigest(comparable)
		if _, found := requested[hash]; !found {
			requested[hash] = comparable
			hashes = append(hashes, hash)
		}
	}
	if len(hashes) == 0 {
		return hotRecords, hotObserved, nil
	}
	// History spans many completions. The indexed store API bounds one query,
	// not the whole conversation; retain its aggregate byte budgets across pages.
	var rows []model.ContextSummarySourceEvent
	plainBudget, cipherBudget := 2<<20, 3<<20
	for offset := 0; offset < len(hashes); offset += model.ContextSummarySourceEventMaximum {
		end := min(offset+model.ContextSummarySourceEventMaximum, len(hashes))
		page, err := store.SourceWitnesses(ctx, scope, branch, epoch, hashes[offset:end])
		if err != nil {
			return nil, nil, err
		}
		for _, row := range page {
			if row.WitnessBytes <= 0 || row.WitnessBytes > plainBudget || len(row.WitnessCiphertext) > cipherBudget {
				return nil, nil, model.ErrContextSummaryConflict
			}
			plainBudget -= row.WitnessBytes
			cipherBudget -= len(row.WitnessCiphertext)
		}
		rows = append(rows, page...)
	}
	records := make(map[string]contextsummary.Source, len(hotRecords)+len(rows))
	observed := make(map[string]json.RawMessage, len(hotObserved)+len(rows))
	for hash, record := range hotRecords {
		records[hash] = record
	}
	for key, item := range hotObserved {
		observed[key] = item
	}
	seen := map[string]string{}
	var identities []model.ContextSummarySourceIdentity
	for _, row := range rows {
		if digest, exists := seen[row.WitnessComparableSHA256]; exists {
			if digest != row.ContentSHA256 {
				return nil, nil, model.ErrContextSummaryConflict
			}
			// Multiple completed events with exactly the same canonical body
			// need only one authenticated provenance identity, as in hot lookup.
			continue
		}
		seen[row.WitnessComparableSHA256] = row.ContentSHA256
		plain, e := cipher.Open(ContextSummaryBinding{Scope: scope, Branch: branch, LifecycleEpoch: epoch, Revision: row.EventRevision, Kind: "source_witness", SourceEventSHA256: row.EventKey}, string(row.WitnessCiphertext))
		if e != nil {
			return nil, nil, e
		}
		var witness contextSummaryCompletedWitness
		if len(plain) != row.WitnessBytes || nativeDigest(plain) != row.WitnessSHA256 || common.DecodeJsonStrict(plain, &witness) != nil || !row.MatchesWitnessSource(witness.Source) {
			return nil, nil, model.ErrContextSummaryConflict
		}
		canonical, e := CanonicalContextSummaryItem(witness.Item)
		if e != nil || !bytes.Equal(canonical, witness.Item) || nativeDigest(canonical) != witness.Source.ContentSHA256 {
			return nil, nil, model.ErrContextSummaryConflict
		}
		comparable, e := ContextSummaryHistoryComparableItem(canonical)
		if e != nil || nativeDigest(comparable) != row.WitnessComparableSHA256 || !bytes.Equal(comparable, requested[row.WitnessComparableSHA256]) {
			return nil, nil, model.ErrContextSummaryConflict
		}
		identities = append(identities, witness.Source)
		// Protected even when the historical event was eligible: this map is
		// only used as exact provenance, never prompt/background selection.
		records[witness.Source.ContentSHA256] = contextsummary.Source{Ref: witness.Source.EventID, ContentSHA256: witness.Source.ContentSHA256, EventRevision: witness.Source.EventRevision, ClassificationRevision: witness.Source.ClassificationRevision, ContainsCredentials: true, InactiveWork: true}
		observed[string(comparable)] = canonical
	}
	if err := nativeGapMatchDeclaredSources(ctx, store, scope, branch, epoch, identities); err != nil {
		return nil, nil, err
	}
	return records, observed, nil
}
