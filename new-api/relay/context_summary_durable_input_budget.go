package relay

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
)

// The ordinary engine validates generated.Text against its own block input,
// independently of finish's whole-history reduction check. The dispatch hint
// must satisfy both limits; envelope savings must not advertise a larger body
// that the engine will reject after a paid generation.
func limitContextSummaryOrdinaryInputBudget(budget contextSummaryTextBudget, pending []contextsummary.PromptSource) (contextSummaryTextBudget, error) {
	input, err := common.Marshal(struct {
		Sources []contextsummary.PromptSource `json:"sources"`
	}{pending})
	if err != nil {
		return budget, err
	}
	budget.NewSummaryJSONMaxBytes = min(budget.NewSummaryJSONMaxBytes, len(input)-1)
	if len(pending) == 0 || budget.NewSummaryJSONMaxBytes <= 0 {
		return budget, errContextSummaryNoTextBudget
	}
	// Only a lower-bound feasibility check. This text is never sent, returned,
	// or persisted as a generated summary.
	for _, source := range pending {
		for collection := 0; collection < 3; collection++ {
			minimum := mergeContextSummaryBudgetBody(nil, source.Ref, collection)
			raw, err := common.Marshal(minimum)
			if err != nil {
				return budget, err
			}
			if len(raw) <= budget.NewSummaryJSONMaxBytes {
				return budget, nil
			}
		}
	}
	return budget, errContextSummaryNoTextBudget
}
