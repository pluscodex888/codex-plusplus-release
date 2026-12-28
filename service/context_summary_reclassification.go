package service

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// ReclassifyContextSummaryBackgroundAtVersion is an internal versioned update,
// not a public classification API. Its caller must select one existing
// completion. It accepts no replacement text or client
// classification: the source snapshot and encrypted completion witness supply
// all content. Only the version-one English-substring false positive is eligible.
// The existing source/event transaction publishes the changed revisions together.
func ReclassifyContextSummaryBackgroundAtVersion(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, expectedEpoch, expectedRevision int64, identity model.ContextSummarySourceIdentity) (*model.ContextSummarySnapshot, error) {
	if ctx == nil || store == nil || cipher == nil || expectedEpoch < 1 || expectedRevision < 1 ||
		identity.SourceKind != model.ContextSummarySourceAssistant || identity.ClassificationRevision != 1 ||
		identity.EventRevision < 1 || identity.EventRevision == math.MaxInt64 {
		return nil, model.ErrContextSummaryInvalid
	}
	current, err := store.Current(ctx, scope, branch)
	if err != nil {
		return nil, err
	}
	if current.LifecycleEpoch != expectedEpoch || current.Revision != expectedRevision {
		return nil, model.ErrContextSummaryConflict
	}
	bundle, err := LoadContextSummarySource(cipher, scope, branch, current)
	if err != nil {
		return nil, err
	}
	// Native mappings retain exact prior source revisions. Until migration of
	// those references is implemented, preserve their classification unchanged.
	// Cold mappings are checked again in the event-publication transaction.
	if len(bundle.NativeCheckpoints) != 0 {
		return nil, model.ErrContextSummaryConflict
	}
	index := -1
	for i, source := range bundle.Sources {
		if source.Ref != identity.EventID {
			continue
		}
		if index >= 0 || source.ContentSHA256 != identity.ContentSHA256 || source.EventRevision != identity.EventRevision ||
			source.ClassificationRevision != identity.ClassificationRevision || source.VerifiedBackground ||
			!source.ContainsCredentials || !source.InactiveWork {
			return nil, model.ErrContextSummaryConflict
		}
		index = i
	}
	if index < 0 {
		return nil, model.ErrContextSummaryConflict
	}
	var items []json.RawMessage
	if common.DecodeJsonStrict(bundle.Exact, &items) != nil {
		return nil, model.ErrContextSummaryConflict
	}
	var exact json.RawMessage
	for _, item := range items {
		canonical, e := CanonicalContextSummaryItem(item)
		if e != nil {
			return nil, e
		}
		if nativeDigest(canonical) == identity.ContentSHA256 {
			if exact != nil {
				return nil, model.ErrContextSummaryConflict
			}
			exact = canonical
		}
	}
	if exact == nil {
		return nil, model.ErrContextSummaryConflict
	}
	comparable, err := ContextSummaryHistoryComparableItem(exact)
	if err != nil {
		return nil, err
	}
	rows, err := store.SourceWitnesses(ctx, scope, branch, expectedEpoch, []string{nativeDigest(comparable)})
	if err != nil {
		return nil, err
	}
	var matched *model.ContextSummarySourceEvent
	for i := range rows {
		if rows[i].MatchesWitnessSource(identity) {
			if matched != nil || rows[i].Classification != model.ContextSummarySourceProtected {
				return nil, model.ErrContextSummaryConflict
			}
			matched = &rows[i]
		}
	}
	if matched == nil {
		return nil, model.ErrContextSummaryConflict
	}
	plain, err := cipher.Open(ContextSummaryBinding{Scope: scope, Branch: branch, LifecycleEpoch: expectedEpoch, Revision: identity.EventRevision,
		Kind: "source_witness", SourceEventSHA256: matched.EventKey}, string(matched.WitnessCiphertext))
	if err != nil {
		return nil, err
	}
	var witness contextSummaryCompletedWitness
	if len(plain) != matched.WitnessBytes || nativeDigest(plain) != matched.WitnessSHA256 ||
		common.DecodeJsonStrict(plain, &witness) != nil || !matched.MatchesWitnessSource(witness.Source) || !bytes.Equal(witness.Item, exact) {
		return nil, model.ErrContextSummaryConflict
	}
	var fields map[string]json.RawMessage
	if common.DecodeJsonStrict(exact, &fields) != nil {
		return nil, model.ErrContextSummaryConflict
	}
	_, responses := fields["type"]
	text, ok := completedSourceText(exact, responses)
	if !ok || text != bundle.Sources[index].Text || !autoClassifyBackground(text) {
		return nil, model.ErrContextSummaryConflict
	}
	if !contextSummaryLegacyWordFalsePositive(text) {
		return nil, model.ErrContextSummaryConflict
	}
	updated := identity
	updated.EventRevision++
	updated.ClassificationRevision = contextSummaryBackgroundClassificationRevision
	registration, err := model.NewReclassifiedBackgroundSummarySource(updated, identity.EventRevision)
	if err != nil {
		return nil, err
	}
	registration, err = sealCompletedSourceWitness(cipher, scope, branch, expectedEpoch,
		ContextSummaryCompletedSource{Identity: updated, CanonicalItem: exact, Responses: responses}, registration)
	if err != nil {
		return nil, err
	}
	source := &bundle.Sources[index]
	source.EventRevision, source.ClassificationRevision = updated.EventRevision, updated.ClassificationRevision
	source.VerifiedBackground, source.ContainsCredentials, source.InactiveWork = true, false, false
	return saveContextSummarySource(ctx, store, cipher, scope, branch, expectedRevision, *bundle,
		[]model.ContextSummarySourceEventRegistration{registration}, expectedEpoch)
}

func contextSummaryLegacyWordFalsePositive(text string) bool {
	if !autoClassifyBackground(text) {
		return false
	}
	text = strings.ToLower(text)
	for _, marker := range []string{"todo", "deadline", "permission", "progress", "completed", "incomplete", "must", "should", "do not"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// TryReclassifyContextSummaryBackground examines only this request's already
// loaded scope, never a global history scan. At most one matching legacy source
// is attempted. Incoming items merely limit which stored completion is relevant;
// they cannot replace the authenticated snapshot/witness used by the update.
// A conflict or unavailable witness keeps the original protected snapshot and
// is not a new business-request error. The bool lets admission suppress a second
// attempt when it is prepared again after native checkpoint expansion.
func TryReclassifyContextSummaryBackground(ctx context.Context, store *model.ContextSummaryStore, cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, input []byte) (*model.ContextSummarySnapshot, bool) {
	if ctx == nil || store == nil || cipher == nil || snapshot == nil || len(input) == 0 || len(input) > ContextSummaryCompletionMaxBytes {
		return snapshot, false
	}
	bundle, err := LoadContextSummarySource(cipher, scope, branch, snapshot)
	if err != nil {
		return snapshot, false
	}
	candidates := make(map[string]model.ContextSummarySourceIdentity)
	for _, source := range bundle.Sources {
		if source.ClassificationRevision == 1 && !source.VerifiedBackground && source.ContainsCredentials && source.InactiveWork &&
			contextSummaryLegacyWordFalsePositive(source.Text) {
			candidates[source.ContentSHA256] = model.ContextSummarySourceIdentity{EventID: source.Ref, EventRevision: source.EventRevision,
				ContentSHA256: source.ContentSHA256, SourceKind: model.ContextSummarySourceAssistant, ClassificationRevision: source.ClassificationRevision}
		}
	}
	if len(candidates) == 0 {
		return snapshot, false
	}
	var incoming, saved []json.RawMessage
	if common.DecodeJsonStrict(input, &incoming) != nil || common.DecodeJsonStrict(bundle.Exact, &saved) != nil {
		return snapshot, false
	}
	present := make(map[string]bool)
	for _, item := range incoming {
		comparable, e := ContextSummaryHistoryComparableItem(item)
		if e != nil {
			return snapshot, false
		}
		present[nativeDigest(comparable)] = true
	}
	for _, item := range saved {
		canonical, e := CanonicalContextSummaryItem(item)
		if e != nil {
			return snapshot, false
		}
		identity, candidate := candidates[nativeDigest(canonical)]
		if !candidate {
			continue
		}
		comparable, e := ContextSummaryHistoryComparableItem(canonical)
		if e != nil || !present[nativeDigest(comparable)] {
			continue
		}
		updated, e := ReclassifyContextSummaryBackgroundAtVersion(ctx, store, cipher, scope, branch, snapshot.LifecycleEpoch, snapshot.Revision, identity)
		if e != nil {
			return snapshot, true
		}
		return updated, true
	}
	return snapshot, false
}
