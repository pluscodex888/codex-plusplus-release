package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
)

// ContextSummaryAdvancedPlan is a trusted, source-bound decision for choosing
// the platform-funded advanced summarizer. Counts are estimates from the same
// model-aware tokenizer used by NewAPI request accounting.
type ContextSummaryAdvancedPlan struct {
	Coverage            contextSummaryCoverage
	CoveredFingerprints map[string]string
	Pending             []contextsummary.PromptSource
	SummaryTokens       int
	NewBackgroundTokens int
	Due                 bool
}

// PlanContextSummaryAdvanced validates existing coverage against the current
// authenticated source set, then decides whether changed background warrants
// an advanced pass. Exact user records are not in sources and are not counted.
func PlanContextSummaryAdvanced(
	cipher *ContextSummaryCipher,
	request ContextSummaryRunRequest,
	snapshot *model.ContextSummarySnapshot,
	sources []contextsummary.PromptSource,
	records []contextsummary.Source,
) (ContextSummaryAdvancedPlan, error) {
	return planContextSummaryAdvancedWithCounter(cipher, request, snapshot, sources, records, CountTextToken)
}

// The counter seam keeps threshold policy tests deterministic. Production
// callers use PlanContextSummaryAdvanced and therefore NewAPI's tokenizer.
func planContextSummaryAdvancedWithCounter(
	cipher *ContextSummaryCipher,
	request ContextSummaryRunRequest,
	snapshot *model.ContextSummarySnapshot,
	sources []contextsummary.PromptSource,
	records []contextsummary.Source,
	countTokens func(string, string) int,
) (ContextSummaryAdvancedPlan, error) {
	plan := ContextSummaryAdvancedPlan{}
	if cipher == nil || snapshot == nil || countTokens == nil {
		return plan, model.ErrContextSummaryInvalid
	}
	coverage, pending, err := planContextSummaryIncremental(cipher, request, snapshot, sources, records)
	if err != nil {
		return plan, err
	}
	plan.Coverage, plan.Pending = coverage, pending
	plan.CoveredFingerprints = make(map[string]string)
	for _, segment := range coverage.Segments {
		for ref, fingerprint := range segment.Sources {
			plan.CoveredFingerprints[ref] = fingerprint
		}
	}
	if len(pending) == 0 {
		return plan, nil
	}
	completed := make([]*contextsummary.Body, 0, len(coverage.Segments))
	for _, segment := range coverage.Segments {
		completed = append(completed, segment.Body)
	}
	summaryInput, err := common.Marshal(struct {
		CompletedSummaries []*contextsummary.Body `json:"completed_summaries"`
	}{CompletedSummaries: completed})
	if err != nil {
		return ContextSummaryAdvancedPlan{}, err
	}
	backgroundInput, err := common.Marshal(struct {
		Sources []contextsummary.PromptSource `json:"sources"`
	}{Sources: pending})
	if err != nil {
		return ContextSummaryAdvancedPlan{}, err
	}
	// The policy always uses the Astra tokenizer, independent of the current
	// recipient model, so threshold decisions remain stable across model hops.
	plan.SummaryTokens = countTokens(string(summaryInput), model.ContextSummaryAstraModel)
	plan.NewBackgroundTokens = countTokens(string(backgroundInput), model.ContextSummaryAstraModel)
	if plan.SummaryTokens < 0 || plan.NewBackgroundTokens < 0 {
		return ContextSummaryAdvancedPlan{}, model.ErrContextSummaryInvalid
	}
	plan.Due = AdvancedSummaryDue(plan.SummaryTokens, plan.NewBackgroundTokens, true)
	return plan, nil
}
