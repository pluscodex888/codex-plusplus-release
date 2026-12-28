package contextcompact

import "github.com/QuantumNous/new-api/common"

// BuildPlanWithBudget bounds each summarizer input and the number of requests.
// Whole completed rounds are selected; oversized or excess rounds remain in
// the original history. This permits partial progress on a very long thread
// without cutting a tool payload or promising every thread can be reduced.
func BuildPlanWithBudget(input []any, maxSummaryBytes, maxBatches int) (Plan, error) {
	plan, err := BuildPlanWithAudit(input)
	if err != nil {
		return plan, err
	}
	if maxSummaryBytes <= 0 || maxBatches <= 0 {
		return plan, failure("context_compaction_invalid", "Compaction batch limits must be positive")
	}
	// Calculate exact JSON byte weights once; do not serialize the complete
	// long history again for every possible unit. This is a byte budget, not a
	// promise about a provider-specific tokenizer or advertised model window.
	weights := make([]int, len(plan.original))
	for i, item := range plan.original {
		raw, err := common.Marshal(item)
		if err != nil {
			return plan, err
		}
		weights[i] = len(raw)
	}
	inputSize := func(selection []int) int {
		indices := plan.batchIndices(selection)
		size := len(indices) + 1
		for index := range indices {
			size += weights[index]
		}
		return size
	}
	// Unite assistant rounds and every call-to-result interval. A parallel
	// group or a call spanning a boundary must not be split into two requests.
	endAt := make([]int, len(plan.original))
	calls := map[string]int{}
	for i, item := range plan.original {
		start := plan.roundStart[i]
		if endAt[start] < i+1 {
			endAt[start] = i + 1
		}
		kind, _ := item["type"].(string)
		call, result := toolItemKind(kind)
		id, _ := item["call_id"].(string)
		if call {
			calls[id] = i
		}
		if callIndex, ok := calls[id]; result && ok {
			start = plan.roundStart[callIndex]
			if endAt[start] < i+1 {
				endAt[start] = i + 1
			}
		}
	}
	var units [][]int
	for start := 0; start < len(plan.original); {
		end := start + 1
		for i := start; i < end; i++ {
			if endAt[i] > end {
				end = endAt[i]
			}
		}
		var unit []int
		for i := start; i < end; i++ {
			if !plan.keep[i] {
				unit = append(unit, i)
			}
		}
		if len(unit) > 0 {
			units = append(units, unit)
		}
		start = end
	}
	var selections [][]int
	selectedBytes := -1
	omitConstraints := false
	for attempt := 0; attempt < 2; attempt++ {
		// Retained constraints are not being summarized. Prefer including them
		// as context, but do not let repeated framework instructions consume the
		// entire history budget. This changes neither the caller's constraints
		// nor security inspection of the original request. Originating user
		// tasks and complete tool rounds remain mandatory in both passes.
		plan.omitRetainedConstraints = attempt == 1
		var candidateSelections [][]int
		var current []int
		for _, unit := range units {
			if inputSize(unit) > maxSummaryBytes {
				continue
			}
			candidate := append(append([]int(nil), current...), unit...)
			if inputSize(candidate) > maxSummaryBytes {
				candidateSelections = append(candidateSelections, current)
				current = nil
				if len(candidateSelections) >= maxBatches {
					break
				}
				candidate = append([]int(nil), unit...)
			}
			current = candidate
		}
		if len(current) > 0 && len(candidateSelections) < maxBatches {
			candidateSelections = append(candidateSelections, current)
		}
		// A tiny old user message may fit with retained constraints even when
		// every completed tool round does not. Compare actual selected history
		// bytes, excluding repeated context, before choosing the bounded plan.
		// Keep constraints in the private input when coverage is equal.
		coverage := 0
		for _, selection := range candidateSelections {
			for _, index := range selection {
				coverage += weights[index]
			}
		}
		if coverage > selectedBytes {
			selections = candidateSelections
			selectedBytes = coverage
			omitConstraints = plan.omitRetainedConstraints
		}
	}
	plan.omitRetainedConstraints = omitConstraints
	plan.SummaryBatches = nil
	plan.SummaryInput = nil
	plan.Retained = nil
	plan.summaryCount = 0
	plan.batchFor = make([]int, len(plan.original))
	for i := range plan.keep {
		plan.keep[i] = true
		plan.batchFor[i] = -1
	}
	for batch, selection := range selections {
		plan.SummaryBatches = append(plan.SummaryBatches, plan.batchInput(selection))
		for _, index := range selection {
			plan.keep[index] = false
			plan.batchFor[index] = batch
			plan.summaryCount++
		}
	}
	for i, item := range plan.original {
		if plan.keep[i] {
			plan.Retained = append(plan.Retained, item)
		}
	}
	if plan.summaryCount == 0 {
		return plan, failure("context_compaction_no_reduction", "No completed history round fits the compaction input budget")
	}
	// Legacy callers must not accidentally send concatenated unbounded batches.
	// Finish rejects a single summary when more than one batch was selected.
	plan.SummaryInput = plan.SummaryBatches[0]
	return plan, nil
}

func (p Plan) batchInput(selection []int) []Object {
	if len(selection) == 0 {
		return nil
	}
	selected := p.batchIndices(selection)
	var input []Object
	for i, item := range p.original {
		if selected[i] {
			input = append(input, item)
		}
	}
	return input
}

// Each batch needs the instructions for its own rounds, not every old user
// message in the thread. Old completed user tasks can themselves be summarized;
// the latest user and all system/developer constraints remain in the checkpoint.
func (p Plan) batchIndices(selection []int) map[int]bool {
	indices := make(map[int]bool, len(selection))
	for _, index := range selection {
		indices[index] = true
		if user := p.taskUser[index]; user >= 0 {
			indices[user] = true
		}
	}
	if !p.omitRetainedConstraints {
		for i, item := range p.original {
			if item["role"] == "system" || item["role"] == "developer" {
				indices[i] = true
			}
		}
	}
	return indices
}
