package contextcompact

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
)

// Each batch is bound to the same frozen original, never to another model's
// output. Only verified, shrinking batches may contribute replacements.
type ClientCommonBatch struct {
	Plan      ClientCommonPlan
	Candidate []byte
}

func FinishClientCommonBatches(cycle ClientCycle, batches []ClientCommonBatch) ([]Object, error) {
	if len(batches) == 0 {
		return nil, ErrClientCommonNoReduction
	}
	if len(batches) == 1 {
		return batches[0].Plan.Finish(cycle, batches[0].Candidate)
	}
	original := batches[0].Plan.original
	removed := make(map[int]bool)
	insertions := make(map[int][]Object)
	factSelections := make(map[int]map[int]string)
	factBodies := make(map[int]*contextsummary.Body)
	seen := make(map[string]bool)
	for _, batch := range batches {
		p := batch.Plan
		if _, err := p.Finish(cycle, batch.Candidate); err != nil {
			return nil, err
		}
		refs := make([]string, 0, len(p.sources))
		for _, source := range p.sources {
			if seen[source.Ref] {
				return nil, ErrClientCycleConflict
			}
			seen[source.Ref] = true
			refs = append(refs, source.Ref)
		}
		body, err := contextsummary.ParseV2(batch.Candidate, refs, contextsummary.DefaultMaxBytes)
		if err != nil {
			return nil, err
		}
		ordinary := p.ordinaryBody(body)
		covered := make(map[string]bool)
		for _, facts := range [][]contextsummary.Fact{ordinary.BackgroundFacts, ordinary.Decisions, ordinary.Uncertainties} {
			for _, fact := range facts {
				for _, ref := range fact.SourceRefs {
					covered[ref] = true
				}
			}
		}
		first := -1
		for index, ref := range p.selected {
			if covered[ref] {
				removed[index] = true
				if first < 0 || index < first {
					first = index
				}
			}
		}
		if first >= 0 {
			message, err := contextsummary.HistoricalMessage(ordinary)
			if err != nil {
				return nil, err
			}
			insertions[first] = append(insertions[first], message)
		}
		for index, selection := range p.recompact {
			if factSelections[index] == nil {
				factSelections[index] = make(map[int]string)
				factBodies[index] = &contextsummary.Body{SchemaVersion: contextsummary.SchemaVersion, Language: "en"}
			}
			for fact, ref := range selection {
				factSelections[index][fact] = ref
			}
			factBodies[index].BackgroundFacts = append(factBodies[index].BackgroundFacts, body.BackgroundFacts...)
			factBodies[index].Decisions = append(factBodies[index].Decisions, body.Decisions...)
			factBodies[index].Uncertainties = append(factBodies[index].Uncertainties, body.Uncertainties...)
			factBodies[index].OmittedDetails = append(factBodies[index].OmittedDetails, body.OmittedDetails...)
		}
	}
	result := make([]Object, 0, len(original))
	for index, item := range original {
		result = append(result, insertions[index]...)
		if removed[index] {
			continue
		}
		if selected := factSelections[index]; len(selected) > 0 {
			replacement, _, err := clientCommonRecompactItem(item, selected, factBodies[index])
			if err != nil {
				return nil, err
			}
			item = replacement
		}
		result = append(result, item)
	}
	if !retainsProtectedClientHistory(original, result) {
		return nil, ErrClientCycleConflict
	}
	result, err := projectHistoricalMedia(result, historicalMediaKeepRounds)
	if err != nil {
		return nil, err
	}
	before, err := common.Marshal(original)
	if err != nil {
		return nil, err
	}
	after, err := common.Marshal(result)
	if err != nil {
		return nil, err
	}
	if len(after) >= len(before) {
		return nil, ErrClientCommonNoReduction
	}
	var copied []Object
	if err = common.DecodeJsonStrict(after, &copied); err != nil {
		return nil, err
	}
	return copied, nil
}
