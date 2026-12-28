package service

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
)

func summaryLineageHash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ContextSummaryCheckpointBinding only binds a published summary to its cold
// authority. It does not infer provenance from plaintext or a provider token.
func ContextSummaryCheckpointBinding(cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot) (*contextcompact.SummaryBinding, error) {
	if snapshot == nil || snapshot.SummaryRevision <= 0 || snapshot.SummarySourceRevision <= 0 || len(snapshot.SummaryCoverageCiphertext) == 0 {
		return nil, model.ErrContextSummaryInvalid
	}
	plain, err := cipher.Open(ContextSummaryBinding{Scope: scope, Branch: branch, LifecycleEpoch: snapshot.LifecycleEpoch, Revision: snapshot.SummarySourceRevision, Kind: "summary"}, string(snapshot.SummaryCiphertext))
	if err != nil {
		return nil, err
	}
	if _, err = parseCommittedContextSummary(plain); err != nil {
		return nil, err
	}
	coveragePlain, err := cipher.Open(ContextSummaryBinding{Scope: scope, Branch: branch, LifecycleEpoch: snapshot.LifecycleEpoch, Revision: snapshot.SummarySourceRevision, Kind: "summary_coverage"}, string(snapshot.SummaryCoverageCiphertext))
	if err != nil {
		return nil, err
	}
	var coverage contextSummaryCoverage
	if len(coveragePlain) > contextSummaryCoverageMaxBytes || common.DecodeJsonStrict(coveragePlain, &coverage) != nil || (coverage.Version != contextSummaryCoverageVersion && coverage.Version != contextSummaryTreeCoverageVersion) {
		return nil, model.ErrContextSummaryInvalid
	}
	if coverage.Version == contextSummaryTreeCoverageVersion {
		coverage, err = normalizeContextSummaryTreeCoverage(coverage)
		if err != nil {
			return nil, err
		}
		frontier, mergeErr := coverage.merged()
		if mergeErr != nil {
			return nil, mergeErr
		}
		frontierRaw, marshalErr := common.Marshal(frontier)
		if marshalErr != nil {
			return nil, model.ErrContextSummaryConflict
		}
		if summaryLineageHash(frontierRaw) != summaryLineageHash(plain) {
			// Older writers labelled a mixed frontier with the last segment's
			// language. Accept only those exact legacy serialized bytes; facts,
			// order, refs and every other field must still match the sealed body.
			// The binding below keeps the original stored digest unchanged.
			if len(coverage.Segments) == 0 {
				return nil, model.ErrContextSummaryConflict
			}
			frontier.Language = coverage.Segments[len(coverage.Segments)-1].Body.Language
			legacyRaw, legacyErr := common.Marshal(frontier)
			if legacyErr != nil || summaryLineageHash(legacyRaw) != summaryLineageHash(plain) {
				return nil, model.ErrContextSummaryConflict
			}
		}
	} else if len(coverage.Nodes) != 0 {
		return nil, model.ErrContextSummaryInvalid
	}
	fingerprints := make(map[string]string)
	for _, segment := range coverage.Segments {
		for ref, hash := range segment.Sources {
			if _, exists := fingerprints[ref]; exists {
				return nil, model.ErrContextSummaryConflict
			}
			fingerprints[ref] = hash
		}
	}
	if len(fingerprints) == 0 || len(fingerprints) > contextsummary.MaxSourceRecords {
		return nil, model.ErrContextSummaryInvalid
	}
	return &contextcompact.SummaryBinding{SessionSHA256: summaryLineageHash([]byte(scope.SessionID)), Branch: branch, Epoch: snapshot.LifecycleEpoch, SourceRevision: snapshot.SummarySourceRevision, SummaryRevision: snapshot.SummaryRevision, SummarySHA256: summaryLineageHash(plain), SourceFingerprints: fingerprints}, nil
}

// ResolveContextSummaryLineage requires an authenticated owned checkpoint and
// still-current source identities. An older carried summary remains usable
// after a newer publish whose response was lost; future versions, changed
// sources and other branches/sessions cannot inherit it.
func ResolveContextSummaryLineage(cipher *ContextSummaryCipher, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot, proof *contextcompact.SummaryBinding, carried ...*contextsummary.Body) ([]contextsummary.Source, map[string]any, error) {
	if proof == nil || snapshot == nil || proof.SessionSHA256 != summaryLineageHash([]byte(scope.SessionID)) || proof.Branch != branch || proof.Epoch != snapshot.LifecycleEpoch || proof.SourceRevision < 1 || proof.SourceRevision > snapshot.Revision || proof.SummaryRevision < 1 || proof.SummaryRevision > snapshot.SummaryRevision || len(proof.SourceFingerprints) == 0 || len(proof.SourceFingerprints) > contextsummary.MaxSourceRecords || len(carried) > 1 {
		return nil, nil, model.ErrContextSummaryConflict
	}
	bundle, err := LoadContextSummarySource(cipher, scope, branch, snapshot)
	if err != nil {
		return nil, nil, err
	}
	sources, err := ContextSummaryQualifiedSources(bundle.Sources)
	if err != nil {
		return nil, nil, err
	}
	currentHashes, err := contextSummarySourceFingerprints(sources, bundle.Sources)
	if err != nil {
		return nil, nil, err
	}
	refs := make([]string, 0, len(proof.SourceFingerprints))
	for ref, hash := range proof.SourceFingerprints {
		if hash == "" || currentHashes[ref] != hash {
			return nil, nil, model.ErrContextSummaryConflict
		}
		refs = append(refs, ref)
	}
	var body *contextsummary.Body
	if len(carried) == 1 {
		body = carried[0]
	}
	if body == nil {
		plain, openErr := cipher.Open(ContextSummaryBinding{Scope: scope, Branch: branch, LifecycleEpoch: snapshot.LifecycleEpoch, Revision: snapshot.SummarySourceRevision, Kind: "summary"}, string(snapshot.SummaryCiphertext))
		if openErr != nil {
			return nil, nil, openErr
		}
		body, err = contextsummary.ParseV2(plain, refs, contextsummary.DefaultMaxBytes)
		if err != nil {
			return nil, nil, err
		}
	}
	raw, err := common.Marshal(body)
	if err != nil || summaryLineageHash(raw) != proof.SummarySHA256 {
		return nil, nil, model.ErrContextSummaryConflict
	}
	if _, err := contextsummary.ParseV2(raw, refs, contextsummary.DefaultMaxBytes); err != nil {
		return nil, nil, err
	}
	retained := make([]contextsummary.Source, 0, len(refs))
	for _, record := range bundle.Sources {
		if proof.SourceFingerprints[record.Ref] != "" {
			retained = append(retained, record)
		}
	}
	message, err := contextsummary.HistoricalMessage(body)
	return retained, message, err
}

// CarriedContextSummaryBody matches the exact summary fingerprint in an
// authenticated binding. Matching prose alone never creates a binding.
func CarriedContextSummaryBody(input []byte, proof *contextcompact.SummaryBinding) (*contextsummary.Body, error) {
	if proof == nil || len(proof.SourceFingerprints) == 0 {
		return nil, model.ErrContextSummaryInvalid
	}
	var items []json.RawMessage
	if common.DecodeJsonStrict(input, &items) != nil {
		return nil, model.ErrContextSummaryInvalid
	}
	refs := make([]string, 0, len(proof.SourceFingerprints))
	for ref := range proof.SourceFingerprints {
		refs = append(refs, ref)
	}
	for _, raw := range items {
		var item map[string]any
		if common.DecodeJsonStrict(raw, &item) != nil {
			continue
		}
		text, recognized := contextsummary.HistoricalMessageText(item)
		if !recognized {
			continue
		}
		plain := []byte(strings.TrimPrefix(text, contextsummary.HistoricalMessagePrefix))
		if summaryLineageHash(plain) != proof.SummarySHA256 {
			continue
		}
		body, err := contextsummary.ParseV2(plain, refs, contextsummary.DefaultMaxBytes)
		if err != nil {
			return nil, err
		}
		message, err := contextsummary.HistoricalMessage(body)
		if err != nil {
			return nil, err
		}
		if contextsummary.EquivalentHistoricalMessage(item, message) {
			return body, nil
		}
	}
	return nil, model.ErrContextSummaryConflict
}
