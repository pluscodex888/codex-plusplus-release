package service

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
)

const contextSummaryCoverageVersion = "aiot.context-summary.coverage.v1"
const contextSummaryCoverageMaxBytes = 512 << 10

// This is encrypted cold metadata plus bounded completed summaries, not another
// copy of source text. A segment records its actual producer independently from
// the next recipient. The current aggregate remains a single portable summary.
type contextSummarySegment struct {
	NodeID       string                               `json:"node_id,omitempty"`
	Depth        int                                  `json:"depth,omitempty"`
	Children     []string                             `json:"children,omitempty"`
	Sources      map[string]string                    `json:"sources"`
	Body         *contextsummary.Body                 `json:"body"`
	JobID        string                               `json:"job_id"`
	InvocationID string                               `json:"invocation_id"`
	Model        string                               `json:"route_model"`
	Provider     string                               `json:"entry_provider"`
	Producer     model.ContextSummaryProducerIdentity `json:"producer"`
	BlockKey     string                               `json:"block_key,omitempty"`
}

type contextSummaryCoverage struct {
	Version  string                  `json:"version"`
	Segments []contextSummarySegment `json:"segments"`
	Nodes    []contextSummarySegment `json:"nodes,omitempty"`
}

func contextSummarySourceFingerprints(sources []contextsummary.PromptSource, records []contextsummary.Source) (map[string]string, error) {
	hashes := make(map[string]string, len(sources))
	identities := make(map[string]contextsummary.Source, len(records))
	for _, record := range records {
		if _, exists := identities[record.Ref]; exists {
			return nil, model.ErrContextSummaryInvalid
		}
		identities[record.Ref] = record
	}
	for _, source := range sources {
		if source.Ref == "" || hashes[source.Ref] != "" {
			return nil, model.ErrContextSummaryInvalid
		}
		identity, exists := identities[source.Ref]
		if !exists || identity.Text != source.Text {
			return nil, model.ErrContextSummaryConflict
		}
		raw, err := common.Marshal(struct {
			Source                                contextsummary.PromptSource
			ContentSHA256                         string
			EventRevision, ClassificationRevision int64
		}{source, identity.ContentSHA256, identity.EventRevision, identity.ClassificationRevision})
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(raw)
		hashes[source.Ref] = hex.EncodeToString(sum[:])
	}
	return hashes, nil
}

// A changed or removed source invalidates the segment that depended on it.
// Completed independent segments survive exact-record updates and destination
// switches. Never infer coverage from similar prose or from model identity.
func planContextSummaryIncremental(cipher *ContextSummaryCipher, request ContextSummaryRunRequest, snapshot *model.ContextSummarySnapshot, sources []contextsummary.PromptSource, records []contextsummary.Source) (contextSummaryCoverage, []contextsummary.PromptSource, error) {
	plan := contextSummaryCoverage{Version: contextSummaryCoverageVersion, Segments: []contextSummarySegment{}}
	if len(snapshot.SummaryCoverageCiphertext) == 0 {
		return plan, sources, nil
	}
	if len(snapshot.SummaryCoverageCiphertext) > 1<<20 {
		return plan, nil, contextsummary.ErrSummaryTooLarge
	}
	plain, err := cipher.Open(ContextSummaryBinding{Scope: request.Scope, Branch: request.Branch, LifecycleEpoch: snapshot.LifecycleEpoch, Revision: snapshot.SummarySourceRevision, Kind: "summary_coverage"}, string(snapshot.SummaryCoverageCiphertext))
	if err != nil {
		return plan, nil, err
	}
	var previous contextSummaryCoverage
	if len(plain) > contextSummaryCoverageMaxBytes || common.DecodeJsonStrict(plain, &previous) != nil || (previous.Version != contextSummaryCoverageVersion && previous.Version != contextSummaryTreeCoverageVersion) || len(previous.Segments) > contextsummary.MaxSourceRecords {
		return plan, nil, model.ErrContextSummaryInvalid
	}
	hashes, err := contextSummarySourceFingerprints(sources, records)
	if err != nil {
		return plan, nil, err
	}
	if previous.Version == contextSummaryTreeCoverageVersion {
		plan, err = planContextSummaryTree(previous, hashes)
		if err != nil {
			return plan, nil, err
		}
		covered := contextSummaryCoverageFingerprints(plan)
		pending := make([]contextsummary.PromptSource, 0, len(sources))
		for _, source := range sources {
			if covered[source.Ref] != hashes[source.Ref] {
				pending = append(pending, source)
			}
		}
		return plan, pending, nil
	}
	if len(previous.Nodes) != 0 {
		return plan, nil, model.ErrContextSummaryInvalid
	}
	covered := make(map[string]bool)
	for _, segment := range previous.Segments {
		if len(segment.Sources) == 0 || len(segment.Sources) > contextsummary.MaxSourceRecords || segment.Body == nil || segment.JobID == "" || segment.InvocationID == "" {
			return plan, nil, model.ErrContextSummaryInvalid
		}
		valid := true
		refs := make([]string, 0, len(segment.Sources))
		for ref, digest := range segment.Sources {
			refs = append(refs, ref)
			if hashes[ref] != digest || covered[ref] {
				valid = false
			}
		}
		if !valid {
			continue
		}
		raw, marshalErr := common.Marshal(segment.Body)
		if marshalErr != nil {
			return plan, nil, marshalErr
		}
		if _, err := contextsummary.ParseV2(raw, refs, contextsummary.DefaultMaxBytes); err != nil {
			return plan, nil, err
		}
		plan.Segments = append(plan.Segments, segment)
		for ref := range segment.Sources {
			covered[ref] = true
		}
	}
	pending := make([]contextsummary.PromptSource, 0, len(sources))
	for _, source := range sources {
		if !covered[source.Ref] {
			pending = append(pending, source)
		}
	}
	return plan, pending, nil
}

func (coverage contextSummaryCoverage) merged() (*contextsummary.Body, error) {
	body := &contextsummary.Body{SchemaVersion: contextsummary.SchemaVersion, BackgroundFacts: []contextsummary.Fact{}, Decisions: []contextsummary.Fact{}, Uncertainties: []contextsummary.Fact{}, OmittedDetails: []contextsummary.Fact{}}
	refs := make([]string, 0)
	for _, segment := range coverage.Segments {
		if body.Language == "" {
			body.Language = segment.Body.Language
		} else if body.Language != segment.Body.Language {
			body.Language = "mul"
		}
		body.BackgroundFacts = append(body.BackgroundFacts, segment.Body.BackgroundFacts...)
		body.Decisions = append(body.Decisions, segment.Body.Decisions...)
		body.Uncertainties = append(body.Uncertainties, segment.Body.Uncertainties...)
		body.OmittedDetails = append(body.OmittedDetails, segment.Body.OmittedDetails...)
		for ref := range segment.Sources {
			refs = append(refs, ref)
		}
	}
	raw, err := common.Marshal(body)
	if err != nil {
		return nil, err
	}
	return contextsummary.ParseV2(raw, refs, contextsummary.DefaultMaxBytes)
}

func sealContextSummaryCoverage(cipher *ContextSummaryCipher, request ContextSummaryRunRequest, snapshot *model.ContextSummarySnapshot, coverage contextSummaryCoverage) (*contextsummary.Body, string, string, error) {
	if coverage.Version == contextSummaryTreeCoverageVersion {
		var err error
		coverage, err = normalizeContextSummaryTreeCoverage(coverage)
		if err != nil {
			return nil, "", "", err
		}
	}
	body, err := coverage.merged()
	if err != nil {
		return nil, "", "", err
	}
	rawCoverage, err := common.Marshal(coverage)
	if err != nil || len(rawCoverage) > contextSummaryCoverageMaxBytes || len(coverage.Segments) > contextsummary.MaxSourceRecords {
		return nil, "", "", contextsummary.ErrSummaryTooLarge
	}
	raw, err := common.Marshal(body)
	if err != nil {
		return nil, "", "", err
	}
	binding := ContextSummaryBinding{Scope: request.Scope, Branch: request.Branch, LifecycleEpoch: snapshot.LifecycleEpoch, Revision: snapshot.Revision, Kind: "summary"}
	sealed, err := cipher.Seal(binding, raw)
	if err != nil {
		return nil, "", "", err
	}
	binding.Kind = "summary_coverage"
	sealedCoverage, err := cipher.Seal(binding, rawCoverage)
	return body, sealed, sealedCoverage, err
}
