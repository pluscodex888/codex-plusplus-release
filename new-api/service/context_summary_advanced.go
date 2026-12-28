package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
)

// Completed summaries are data with their original source_refs, not source
// events or instructions. Only still-current eligible source fingerprints may
// support them; changed, deleted or reclassified sources invalidate their whole
// dependent segment, exactly as they do during ordinary incremental compaction.
type contextSummaryAdvancedInput struct {
	CompletedSummaries []*contextsummary.Body        `json:"completed_summaries"`
	Sources            []contextsummary.PromptSource `json:"sources"`
	SourceImportance   map[string]int                `json:"source_importance,omitempty"`
}

func prepareContextSummaryAdvancedInput(cipher *ContextSummaryCipher, request ContextSummaryRunRequest, snapshot *model.ContextSummarySnapshot, sources []contextsummary.PromptSource, records []contextsummary.Source, importance ...map[string]int) ([]byte, error) {
	if len(importance) > 1 {
		return nil, model.ErrContextSummaryInvalid
	}
	coverage, pending, err := planContextSummaryIncremental(cipher, request, snapshot, sources, records)
	if err != nil {
		return nil, err
	}
	input := contextSummaryAdvancedInput{CompletedSummaries: make([]*contextsummary.Body, 0, len(coverage.Segments)), Sources: pending}
	for _, segment := range coverage.Segments {
		input.CompletedSummaries = append(input.CompletedSummaries, segment.Body)
	}
	if len(importance) == 1 {
		input.SourceImportance = make(map[string]int)
		for _, source := range sources {
			if score := importance[0][source.Ref]; score > 0 && score <= contextsummary.MaxRelevanceScore {
				input.SourceImportance[source.Ref] = score
			}
		}
	}
	encoded, err := common.Marshal(input)
	if err != nil || len(encoded) > ContextSummaryGenerationMaxBytes {
		return nil, contextsummary.ErrSummaryTooLarge
	}
	return encoded, nil
}
