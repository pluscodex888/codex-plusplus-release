package contextcompact

import (
	"bytes"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
)

// A canonical carrier is historical data, never permission or proof that its
// prose is true. The host authenticates the client cycle before planning. Old
// source_refs are preserved data: only fresh item/fact-bound refs authorize a
// replacement within this frozen plan, never removal of another history item.
func clientCommonSummaryBody(item Object) (*contextsummary.Body, bool) {
	text, ok := contextsummary.HistoricalMessageText(item)
	if !ok {
		return nil, false
	}
	raw := []byte(strings.TrimPrefix(text, contextsummary.HistoricalMessagePrefix))
	if len(raw) > contextsummary.DefaultMaxBytes {
		return nil, false
	}
	var shape contextsummary.Body
	if common.DecodeJsonStrict(raw, &shape) != nil {
		return nil, false
	}
	var refs []string
	for _, facts := range [][]contextsummary.Fact{shape.BackgroundFacts, shape.Decisions, shape.Uncertainties, shape.OmittedDetails} {
		for _, fact := range facts {
			refs = append(refs, fact.SourceRefs...)
		}
	}
	body, err := contextsummary.ParseV2(raw, refs, contextsummary.DefaultMaxBytes)
	if err != nil || body.Language != "en" && !strings.HasPrefix(body.Language, "en-") {
		return nil, false
	}
	canonical, err := common.Marshal(body)
	if err != nil || !bytes.Equal(raw, canonical) {
		return nil, false
	}
	return body, true
}

func clientCommonRecompactEligible(text string) bool {
	return !contextsummary.RequiresExactSummaryText(text) && contextsummary.CanCompressEnglishText(text)
}

func clientCommonFactRef(itemIndex, factIndex int, item Object, fact contextsummary.Fact) (string, error) {
	raw, err := common.Marshal(fact)
	if err != nil {
		return "", err
	}
	return "client-fact:" + strconv.Itoa(itemIndex) + ":" + clientWindowDigest([]Object{item}) + ":" +
		strconv.Itoa(factIndex) + ":" + clientBytesDigest(raw), nil
}

func clientCommonSummaryWithBody(item Object, body *contextsummary.Body) (Object, error) {
	raw, err := common.Marshal(item)
	if err != nil {
		return nil, err
	}
	var copy Object
	if common.DecodeJsonStrict(raw, &copy) != nil {
		return nil, ErrClientCycleConflict
	}
	bodyRaw, err := common.Marshal(body)
	if err != nil {
		return nil, err
	}
	text := contextsummary.HistoricalMessagePrefix + string(bodyRaw)
	if len(copy) == 2 {
		copy["content"] = text
	} else {
		// Callers already required HistoricalMessageText's exact legacy shape.
		parts := copy["content"].([]any)
		parts[0].(map[string]any)["text"] = text
	}
	return copy, nil
}

// This is the only exception to whole-item retention for an existing summary.
// Every envelope field, fact position, source ref and non-background category
// remains identical. Both old and new text must pass the conservative relation
// guard. This proves structural retention, not semantic equivalence of prose.
func validClientCommonSummaryReplacement(before, after Object) bool {
	oldBody, oldOK := clientCommonSummaryBody(before)
	newBody, newOK := clientCommonSummaryBody(after)
	if !oldOK || !newOK || len(oldBody.BackgroundFacts) != len(newBody.BackgroundFacts) {
		return false
	}
	expected := *oldBody
	expected.BackgroundFacts = append([]contextsummary.Fact(nil), oldBody.BackgroundFacts...)
	changed := false
	for index, oldFact := range oldBody.BackgroundFacts {
		newText := newBody.BackgroundFacts[index].Text
		if oldFact.Text == newText {
			continue
		}
		if !clientCommonRecompactEligible(oldFact.Text) || !clientCommonRecompactEligible(newText) || len(newText) >= len(oldFact.Text) {
			return false
		}
		expected.BackgroundFacts[index].Text = newText
		changed = true
	}
	if !changed {
		return false
	}
	expectedRaw, err := common.Marshal(&expected)
	if err != nil {
		return false
	}
	actualRaw, err := common.Marshal(newBody)
	if err != nil || !bytes.Equal(expectedRaw, actualRaw) {
		return false
	}
	expectedItem, err := clientCommonSummaryWithBody(before, &expected)
	return err == nil && clientWindowDigest([]Object{expectedItem}) == clientWindowDigest([]Object{after})
}

// Each old fact needs one unambiguous background-fact result referring only to
// that fresh source. A merged, omitted, duplicated or reclassified reference
// keeps the old fact instead of guessing which part of it survived.
func clientCommonRecompactItem(item Object, selected map[int]string, generated *contextsummary.Body) (Object, bool, error) {
	body, ok := clientCommonSummaryBody(item)
	if !ok {
		return nil, false, ErrClientCycleConflict
	}
	counts := make(map[string]int)
	for _, facts := range [][]contextsummary.Fact{generated.BackgroundFacts, generated.Decisions, generated.Uncertainties, generated.OmittedDetails} {
		for _, fact := range facts {
			for _, ref := range fact.SourceRefs {
				counts[ref]++
			}
		}
	}
	candidates := make(map[string]string)
	for _, fact := range generated.BackgroundFacts {
		if len(fact.SourceRefs) == 1 && counts[fact.SourceRefs[0]] == 1 {
			candidates[fact.SourceRefs[0]] = fact.Text
		}
	}
	changed := false
	for index, ref := range selected {
		if index < 0 || index >= len(body.BackgroundFacts) {
			return nil, false, ErrClientCycleConflict
		}
		old := body.BackgroundFacts[index].Text
		text, exists := candidates[ref]
		if !exists || !clientCommonRecompactEligible(old) || !clientCommonRecompactEligible(text) || len(text) >= len(old) {
			continue
		}
		body.BackgroundFacts[index].Text = text
		changed = true
	}
	if !changed {
		return item, false, nil
	}
	replacement, err := clientCommonSummaryWithBody(item, body)
	if err != nil {
		return nil, false, err
	}
	if !validClientCommonSummaryReplacement(item, replacement) {
		return nil, false, ErrClientCycleConflict
	}
	return replacement, true, nil
}

// Do not duplicate fact-recompression output in the new ordinary-prose summary.
// A model fact mixing both source families covers neither replacement here.
func clientCommonOrdinaryBody(body *contextsummary.Body, selected map[int]string) *contextsummary.Body {
	allowed := make(map[string]bool, len(selected))
	for _, ref := range selected {
		allowed[ref] = true
	}
	out := &contextsummary.Body{SchemaVersion: body.SchemaVersion, Language: body.Language}
	for index, facts := range [][]contextsummary.Fact{body.BackgroundFacts, body.Decisions, body.Uncertainties, body.OmittedDetails} {
		kept := make([]contextsummary.Fact, 0, len(facts))
		for _, fact := range facts {
			all := true
			for _, ref := range fact.SourceRefs {
				all = all && allowed[ref]
			}
			if all {
				kept = append(kept, fact)
			}
		}
		switch index {
		case 0:
			out.BackgroundFacts = kept
		case 1:
			out.Decisions = kept
		case 2:
			out.Uncertainties = kept
		case 3:
			out.OmittedDetails = kept
		}
	}
	return out
}
