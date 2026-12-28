package service

import (
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
)

const (
	contextSummaryChunkMaxBytes    = 48 << 10
	contextSummaryChunkSourceBytes = 2 << 20
)

// ContextSummaryChunkBinding comes from authenticated cold state. Destination
// provider/model and the full snapshot revision deliberately do not identify a
// block: changing either must not require unchanged source bytes to be generated
// again. Authorization, expiry and current-source CAS remain the caller's job.
type ContextSummaryChunkBinding struct {
	Scope          model.ContextSummaryScope
	Branch         string
	LifecycleEpoch int64
}

type ContextSummaryChunk struct {
	Key                string
	Sources            []contextsummary.PromptSource
	SourceIndices      []int
	SourceFingerprints map[string]string
	EncodedSourceBytes int
}

type ContextSummaryChunkPlan struct {
	Blocks []ContextSummaryChunk
	// Only previously completed, authenticated coverage enters this list.
	CoveredSourceIndices []int
	// Planning does not authorize removing any of these original messages,
	// including messages assigned to a block that has not yet completed.
	PreservedSourceIndices []int
	// A source larger than one prompt remains whole. This first planner does
	// not invent fragment refs or claim partial-message coverage.
	OversizeSourceIndices []int
}

// PlanContextSummaryChunks is a pure bounded planner, not a runtime dispatcher.
// records must already have trusted ingestion classification; completed must
// come from authenticated, validated cold coverage, never client JSON. All
// dependencies of a completed segment must still match before any member is
// included: flattening old segment maps then matching refs independently would
// incorrectly reuse a mixed summary whose other source has changed. It does
// not infer whether arbitrary text contains a goal, credential or tool result.
// The caller must still enforce the whole source-bundle budget including Exact.
// A persisted block is reused before packing pending sources, including a short
// completed tail block after append. Unfinished candidates may be repacked;
// their key always identifies the exact source membership and versions.
func PlanContextSummaryChunks(binding ContextSummaryChunkBinding, records []contextsummary.Source, completed map[string]string) (*ContextSummaryChunkPlan, error) {
	return planContextSummaryChunks(binding, records, completed, false)
}

func planContextSummaryGenerationChunks(binding ContextSummaryChunkBinding, records []contextsummary.Source, completed map[string]string) (*ContextSummaryChunkPlan, error) {
	return planContextSummaryChunks(binding, records, completed, true)
}

func planContextSummaryChunks(binding ContextSummaryChunkBinding, records []contextsummary.Source, completed map[string]string, generation bool) (*ContextSummaryChunkPlan, error) {
	if binding.Scope.OwnerUserID <= 0 || len(binding.Scope.SessionID) == 0 || len(binding.Scope.SessionID) > 256 || len(binding.Branch) == 0 || len(binding.Branch) > 256 || binding.LifecycleEpoch <= 0 {
		return nil, model.ErrContextSummaryInvalid
	}
	if len(records) > contextsummary.MaxSourceRecords {
		return nil, contextsummary.ErrSummaryTooLarge
	}
	remaining := contextSummaryChunkSourceBytes
	indices := make(map[string]int, len(records))
	for index, record := range records {
		// Include protected records in the memory bound, without copying their
		// text into the summary prompt or accepting duplicate source identities.
		if len(record.Ref) > remaining || len(record.Text) > remaining-len(record.Ref) {
			return nil, contextsummary.ErrSummaryTooLarge
		}
		remaining -= len(record.Ref) + len(record.Text)
		if len(record.ContentSHA256) > remaining {
			return nil, contextsummary.ErrSummaryTooLarge
		}
		remaining -= len(record.ContentSHA256)
		if !utf8.ValidString(record.Ref) {
			return nil, model.ErrContextSummaryInvalid
		}
		if _, exists := indices[record.Ref]; exists {
			return nil, model.ErrContextSummaryInvalid
		}
		indices[record.Ref] = index
	}
	encodedRecords, err := common.Marshal(records)
	if err != nil || len(encodedRecords) > contextSummaryChunkSourceBytes {
		return nil, contextsummary.ErrSummaryTooLarge
	}
	// Qualification is shared with the existing summary contract. Its byte
	// argument here bounds all candidates; each actual prompt is bounded below.
	sources, err := contextsummary.BackgroundSources(records, contextSummaryChunkSourceBytes)
	if err != nil {
		return nil, err
	}
	fingerprints, err := contextSummarySourceFingerprints(sources, records)
	if err != nil {
		return nil, err
	}
	plan := &ContextSummaryChunkPlan{Blocks: []ContextSummaryChunk{}, CoveredSourceIndices: []int{}, PreservedSourceIndices: []int{}, OversizeSourceIndices: []int{}}
	covered := make(map[int]bool, len(sources))
	for _, source := range sources {
		if completed[source.Ref] == fingerprints[source.Ref] {
			covered[indices[source.Ref]] = true
		}
	}
	for index := range records {
		if covered[index] {
			plan.CoveredSourceIndices = append(plan.CoveredSourceIndices, index)
		} else {
			plan.PreservedSourceIndices = append(plan.PreservedSourceIndices, index)
		}
	}
	block := ContextSummaryChunk{EncodedSourceBytes: 2, SourceFingerprints: map[string]string{}}
	flush := func() error {
		if len(block.Sources) == 0 {
			return nil
		}
		// JSON map keys are canonicalized by the shared encoder. Binding the
		// member fingerprints, rather than an ordinal, prevents key collisions
		// after edits/deletions and excludes recipient routing from identity.
		key, err := model.ContextSummaryBlockKey(binding.Scope, binding.Branch, binding.LifecycleEpoch, block.SourceFingerprints)
		if err != nil {
			return err
		}
		block.Key = key
		plan.Blocks = append(plan.Blocks, block)
		block = ContextSummaryChunk{EncodedSourceBytes: 2, SourceFingerprints: map[string]string{}}
		return nil
	}
	for _, source := range sources {
		index := indices[source.Ref]
		if covered[index] || (generation && contextsummary.RequiresExactSummaryText(source.Text)) {
			continue
		}
		raw, err := common.Marshal(source)
		if err != nil {
			return nil, err
		}
		if len(raw)+2 > contextSummaryChunkMaxBytes {
			plan.OversizeSourceIndices = append(plan.OversizeSourceIndices, index)
			continue
		}
		separator := 0
		if len(block.Sources) != 0 {
			separator = 1
		}
		if block.EncodedSourceBytes+separator+len(raw) > contextSummaryChunkMaxBytes {
			if err := flush(); err != nil {
				return nil, err
			}
			separator = 0
		}
		block.Sources = append(block.Sources, source)
		block.SourceIndices = append(block.SourceIndices, index)
		block.SourceFingerprints[source.Ref] = fingerprints[source.Ref]
		block.EncodedSourceBytes += separator + len(raw)
	}
	if err := flush(); err != nil {
		return nil, err
	}
	return plan, nil
}
