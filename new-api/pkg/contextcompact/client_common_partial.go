package contextcompact

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
)

func commonFactCollections(body *contextsummary.Body) [][]contextsummary.Fact {
	return [][]contextsummary.Fact{body.BackgroundFacts, body.Decisions, body.Uncertainties, body.OmittedDetails}
}

func emptyCommonBody(body *contextsummary.Body) *contextsummary.Body {
	return &contextsummary.Body{SchemaVersion: body.SchemaVersion, Language: body.Language,
		BackgroundFacts: []contextsummary.Fact{}, Decisions: []contextsummary.Fact{},
		Uncertainties: []contextsummary.Fact{}, OmittedDetails: []contextsummary.Fact{}}
}

func appendCommonFact(body *contextsummary.Body, category int, fact contextsummary.Fact) {
	switch category {
	case 0:
		body.BackgroundFacts = append(body.BackgroundFacts, fact)
	case 1:
		body.Decisions = append(body.Decisions, fact)
	case 2:
		body.Uncertainties = append(body.Uncertainties, fact)
	case 3:
		body.OmittedDetails = append(body.OmittedDetails, fact)
	}
}

// A generated candidate is not all-or-nothing. Keep a jointly useful result as
// is; otherwise adopt only independent source components which shrink including
// the entire historical-message/schema overhead. Facts joined by references are
// indivisible: this never fabricates coverage or removes half a merged fact.
// Unadopted sources remain in the original window, in their original positions.
func (p ClientCommonPlan) smallerOrdinaryParts(body *contextsummary.Body) *contextsummary.Body {
	smaller := func(candidate *contextsummary.Body) bool {
		covered := map[string]bool{}
		for _, facts := range commonFactCollections(candidate)[:3] {
			for _, fact := range facts {
				for _, ref := range fact.SourceRefs {
					covered[ref] = true
				}
			}
		}
		var replaced []Object
		for index, item := range p.original {
			if covered[p.selected[index]] {
				replaced = append(replaced, item)
			}
		}
		if len(replaced) == 0 {
			return false
		}
		message, err := contextsummary.HistoricalMessage(candidate)
		if err != nil {
			return false
		}
		before, err := common.Marshal(replaced)
		if err != nil {
			return false
		}
		after, err := common.Marshal([]Object{message})
		return err == nil && len(after) < len(before)
	}
	if smaller(body) {
		return body
	}
	parents := map[string]string{}
	var find func(string) string
	find = func(ref string) string {
		parent, found := parents[ref]
		if !found {
			parents[ref] = ref
			return ref
		}
		if parent != ref {
			parents[ref] = find(parent)
		}
		return parents[ref]
	}
	for _, facts := range commonFactCollections(body) {
		for _, fact := range facts {
			for _, ref := range fact.SourceRefs[1:] {
				parents[find(ref)] = find(fact.SourceRefs[0])
			}
		}
	}
	parts := map[string]*contextsummary.Body{}
	for category, facts := range commonFactCollections(body) {
		for _, fact := range facts {
			key := find(fact.SourceRefs[0])
			if parts[key] == nil {
				parts[key] = emptyCommonBody(body)
			}
			appendCommonFact(parts[key], category, fact)
		}
	}
	accepted := map[string]bool{}
	for key, part := range parts {
		accepted[key] = smaller(part)
	}
	result := emptyCommonBody(body)
	// Iterate original order, not maps, so the adopted bytes are deterministic.
	for category, facts := range commonFactCollections(body) {
		for _, fact := range facts {
			if accepted[find(fact.SourceRefs[0])] {
				appendCommonFact(result, category, fact)
			}
		}
	}
	return result
}
