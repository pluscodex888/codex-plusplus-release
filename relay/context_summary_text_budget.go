package relay

import (
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
	"github.com/gin-gonic/gin"
)

var errContextSummaryNoTextBudget = errors.New("context_summary_v2_no_text_budget")

const contextSummaryV2TextPlanKey = "context_summary_v2_text_budget_plan"
const contextSummaryV2TextBudgetKey = "context_summary_v2_text_budget"

// This is a dispatch hint for an already authenticated plan, not new source
// authority or a replacement for ParseV2/finish. All lengths use the same
// canonical JSON and UTF-8 bytes as finish, never rune or token counts.
type contextSummaryTextBudget struct {
	HistoricalMessageMaxBytes       int
	HistoricalMessageFixedBytes     int
	RetainedSummaryContribution     int
	RetainedSummaryJSONContribution int
	NewSummaryJSONStringMaxBytes    int
	NewSummaryJSONMaxBytes          int
	MinimumMergedHistoricalBytes    int
	MergeSeparatorCollections       []string
}

// textBudget covers the union that this publication would replace. pending is
// only the current new model block; retained is authenticated, completed
// coverage that the engine will merge with it. The engine must attempt its
// completed-result reuse paths before asking whether a NEW call has room.
//
// nil coverage has the existing direct-generator meaning (all selected
// sources). Non-nil coverage retains finish's partial/inherited-item rule.
// Hash values are not interpreted here: their authentication remains with
// the durable engine, while this helper uses only that verified ref set.
func (plan contextSummaryV2Plan) textBudget(coverage map[string]string, retained *contextsummary.Body, pending []contextsummary.PromptSource) (contextSummaryTextBudget, error) {
	var budget contextSummaryTextBudget
	if coverage != nil && len(coverage) == 0 {
		return budget, errors.New("context_summary_v2_no_covered_sources")
	}
	allowed := make(map[string]bool, len(plan.allowed))
	for _, ref := range plan.allowed {
		allowed[ref] = true
	}
	for ref := range coverage {
		if !allowed[ref] {
			return budget, contextsummary.ErrUntrustedSource
		}
	}
	pendingRefs := make(map[string]bool, len(pending))
	for _, source := range pending {
		if !allowed[source.Ref] || pendingRefs[source.Ref] {
			return budget, contextsummary.ErrUntrustedSource
		}
		if coverage != nil {
			if _, exists := coverage[source.Ref]; !exists {
				return budget, contextsummary.ErrUntrustedSource
			}
		}
		pendingRefs[source.Ref] = true
	}
	if len(pendingRefs) == 0 {
		return budget, contextsummary.ErrUntrustedSource
	}

	// One null occupies exactly the future HistoricalMessage slot. Retained
	// envelopes and separators are measured instead of estimated from text.
	projected := make([]contextcompact.Object, 0, len(plan.original))
	inserted := false
	for index, item := range plan.original {
		replace := plan.selected[index]
		if replace && coverage != nil {
			replace = false
			for _, ref := range plan.selectedRefs[index] {
				if _, exists := coverage[ref]; exists {
					replace = true
					break
				}
			}
		}
		if !replace {
			projected = append(projected, item)
			continue
		}
		if !inserted {
			projected = append(projected, nil)
			inserted = true
		}
		_, hasPhase := item["phase"]
		_, hasMetadata := item["internal_chat_message_metadata_passthrough"]
		if hasPhase || hasMetadata {
			envelope := make(contextcompact.Object, len(item))
			for field, value := range item {
				envelope[field] = value
			}
			envelope["content"] = []any{map[string]any{"type": "output_text", "text": contextSummaryV2EnvelopeNotice}}
			projected = append(projected, envelope)
		}
	}
	if !inserted {
		return budget, errors.New("context_summary_v2_no_covered_sources")
	}
	rawProjection, err := common.Marshal(projected)
	if err != nil {
		return budget, err
	}
	budget.HistoricalMessageMaxBytes = plan.originalBytes - len(rawProjection) + len("null") - 1

	empty := emptyContextSummaryBudgetBody()
	emptyBytes, err := contextSummaryHistoricalBytes(empty)
	if err != nil {
		return budget, err
	}
	emptyQuotedBytes, err := contextSummaryJSONStringBytes(empty)
	if err != nil {
		return budget, err
	}
	budget.HistoricalMessageFixedBytes = emptyBytes - emptyQuotedBytes
	if retained != nil {
		raw, err := common.Marshal(retained)
		if err != nil {
			return budget, err
		}
		// The caller supplies authenticated coverage. Still reject a malformed
		// summary or refs that this particular publication does not cover.
		refs := make([]string, 0, len(allowed))
		for ref := range allowed {
			if coverage == nil {
				refs = append(refs, ref)
			} else if _, exists := coverage[ref]; exists {
				refs = append(refs, ref)
			}
		}
		if _, err := contextsummary.ParseV2(raw, refs, 32<<10); err != nil {
			return budget, err
		}
		for index, facts := range contextSummaryBudgetCollections(retained) {
			if len(facts) != 0 {
				budget.MergeSeparatorCollections = append(budget.MergeSeparatorCollections, contextSummaryBudgetCollectionNames[index])
			}
			for _, fact := range facts {
				for _, ref := range fact.SourceRefs {
					if pendingRefs[ref] {
						return budget, contextsummary.ErrUntrustedSource
					}
				}
			}
		}
		// The ordinary coverage merge takes language from the newest block.
		// Reserve only old facts; neither charge nor retain its old language.
		reserved := *retained
		reserved.Language = ""
		reservedBytes, err := contextSummaryHistoricalBytes(&reserved)
		if err != nil {
			return budget, err
		}
		budget.RetainedSummaryContribution = reservedBytes - emptyBytes
		reservedJSON, err := common.Marshal(&reserved)
		if err != nil {
			return budget, err
		}
		emptyJSON, err := common.Marshal(empty)
		if err != nil {
			return budget, err
		}
		budget.RetainedSummaryJSONContribution = len(reservedJSON) - len(emptyJSON)
	}
	budget.NewSummaryJSONStringMaxBytes = budget.HistoricalMessageMaxBytes - budget.HistoricalMessageFixedBytes - budget.RetainedSummaryContribution
	budget.NewSummaryJSONMaxBytes = min((32<<10)-budget.RetainedSummaryJSONContribution, budget.NewSummaryJSONStringMaxBytes)
	// A single nonblank ASCII byte and the smallest allowed ref give a lower
	// bound, not invented model content. Test every substantive collection so
	// a retained-array comma cannot cause a false "no budget" decision.
	minimum := 0
	canFit := false
	for _, source := range pending {
		for collection := 0; collection < 3; collection++ {
			body := mergeContextSummaryBudgetBody(retained, source.Ref, collection)
			size, err := contextSummaryHistoricalBytes(body)
			if err != nil {
				return budget, err
			}
			if minimum == 0 || size < minimum {
				minimum = size
			}
			raw, err := common.Marshal(body)
			if err != nil {
				return budget, err
			}
			canFit = canFit || (size <= budget.HistoricalMessageMaxBytes && len(raw) <= 32<<10)
		}
	}
	budget.MinimumMergedHistoricalBytes = minimum
	if !canFit {
		return budget, errContextSummaryNoTextBudget
	}
	return budget, nil
}

var contextSummaryBudgetCollectionNames = [...]string{"background_facts", "decisions", "uncertainties", "omitted_details"}

func emptyContextSummaryBudgetBody() *contextsummary.Body {
	return &contextsummary.Body{
		SchemaVersion:   contextsummary.SchemaVersion,
		BackgroundFacts: []contextsummary.Fact{}, Decisions: []contextsummary.Fact{},
		Uncertainties: []contextsummary.Fact{}, OmittedDetails: []contextsummary.Fact{},
	}
}

func contextSummaryBudgetCollections(body *contextsummary.Body) [][]contextsummary.Fact {
	return [][]contextsummary.Fact{body.BackgroundFacts, body.Decisions, body.Uncertainties, body.OmittedDetails}
}

func contextSummaryHistoricalBytes(body *contextsummary.Body) (int, error) {
	message, err := contextsummary.HistoricalMessage(body)
	if err != nil {
		return 0, err
	}
	raw, err := common.Marshal(message)
	return len(raw), err
}

// The summary JSON is itself a string inside HistoricalMessage. Its quotes,
// backslashes, escaped newlines and non-ASCII UTF-8 must use that actual encoding.
func contextSummaryJSONStringBytes(body *contextsummary.Body) (int, error) {
	raw, err := common.Marshal(body)
	if err != nil {
		return 0, err
	}
	quoted, err := common.Marshal(string(raw))
	return len(quoted) - 2, err
}

func mergeContextSummaryBudgetBody(retained *contextsummary.Body, ref string, collection int) *contextsummary.Body {
	body := emptyContextSummaryBudgetBody()
	body.Language = "x" // one-byte lower bound; never sent or published
	if retained != nil {
		body.BackgroundFacts = append(body.BackgroundFacts, retained.BackgroundFacts...)
		body.Decisions = append(body.Decisions, retained.Decisions...)
		body.Uncertainties = append(body.Uncertainties, retained.Uncertainties...)
		body.OmittedDetails = append(body.OmittedDetails, retained.OmittedDetails...)
	}
	fact := contextsummary.Fact{Text: "x", SourceRefs: []string{ref}}
	switch collection {
	case 0:
		body.BackgroundFacts = append(body.BackgroundFacts, fact)
	case 1:
		body.Decisions = append(body.Decisions, fact)
	case 2:
		body.Uncertainties = append(body.Uncertainties, fact)
	}
	return body
}

// instructions only adds a private visible-output constraint. It deliberately
// does not change max_output_tokens: that provider limit also includes hidden
// reasoning and cannot be derived by dividing the visible byte budget by four.
func (budget contextSummaryTextBudget) instructions() string {
	separators := "none"
	if len(budget.MergeSeparatorCollections) != 0 {
		separators = strings.Join(budget.MergeSeparatorCollections, ", ")
	}
	return fmt.Sprintf(
		" Net byte budget for this new summary only: the entire compact JSON object, including schema, language, all arrays and source_refs, must be at most %d UTF-8 bytes. "+
			"When that compact JSON is encoded as a JSON string (excluding its surrounding quotes), it must fit %d UTF-8 bytes; quotes, backslashes and control escapes count. "+
			"Subtract one further byte from both limits for each of these collections that you make nonempty: %s. Existing completed summaries and protected metadata have already been reserved separately. "+
			"These are byte limits, not character or token counts. Keep the required schema and source_refs, preserve uncertainty, and express the verified background concisely. "+
			"The final historical message including existing completed summaries must fit %d UTF-8 bytes; generation completion alone does not satisfy that check.",
		budget.NewSummaryJSONMaxBytes, budget.NewSummaryJSONStringMaxBytes, separators, budget.HistoricalMessageMaxBytes)
}

func contextSummaryV2BudgetInstructions(c *gin.Context) (string, error) {
	value, present := c.Get(contextSummaryV2TextBudgetKey)
	if !present {
		return contextSummaryV2Instructions, nil
	}
	budget, ok := value.(contextSummaryTextBudget)
	if !ok || budget.NewSummaryJSONMaxBytes <= 0 || budget.NewSummaryJSONStringMaxBytes <= 0 ||
		budget.MinimumMergedHistoricalBytes > budget.HistoricalMessageMaxBytes {
		return "", errContextSummaryNoTextBudget
	}
	return contextSummaryV2Instructions + budget.instructions(), nil
}
