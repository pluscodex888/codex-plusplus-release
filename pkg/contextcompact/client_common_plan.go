package contextcompact

import (
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
)

// ClientCommonPlan summarizes ordinary assistant background with explicitly
// bound attachment evidence from the frozen cycle. Exact original messages and
// receipts stay in order. This is not a source-store lookup or dispatch permit.
type ClientCommonPlan struct {
	cycleID, sourceSHA string
	original           []Object
	sources            []contextsummary.PromptSource
	selected           map[int]string
	recompact          map[int]map[int]string
	media              []ClientCommonMediaSource
	mediaRefs          map[int]string
	mediaBytes         int
	mediaCovered       map[string]bool
	mediaUnavailable   map[string]bool
	excluded           map[string]bool
}

var ErrClientCommonNoReduction = failure("context_compaction_client_no_reduction", "Keep the current readable history: no smaller safe common representation is available")

// promptBytes is the host's budget for this actual generation target. It is not
// the model's context-window limit or a global 64K ceiling. Unselected items
// remain available; exhausting this budget never truncates the current history.
func BuildClientCommonPlan(cycle ClientCycle, promptBytes int) (ClientCommonPlan, error) {
	return BuildClientCommonPlanExcluding(cycle, promptBytes, nil)
}

// Exclusions belong to earlier batches of this same immutable source. They
// prevent repeatedly paying to summarize the beginning of a large history.
func BuildClientCommonPlanExcluding(cycle ClientCycle, promptBytes int, excluded map[string]bool) (ClientCommonPlan, error) {
	var empty ClientCommonPlan
	if cycle.Validate() != nil || cycle.Common.Status == "ready" || promptBytes <= 0 || promptBytes > maxCheckpointBytes {
		return empty, ErrClientCycleConflict
	}
	original, err := cycle.SelectHistory(false, false, nil)
	if err != nil {
		return empty, err
	}
	plan := ClientCommonPlan{cycleID: cycle.ID, sourceSHA: cycle.SourceSHA256, original: original, selected: make(map[int]string), recompact: make(map[int]map[int]string)}
	plan.excluded = excluded
	// Deduplicate only this plan's actual evidence. An earlier model fact is
	// not proof that every visible detail in that attachment was captured.
	plan.mediaCovered = make(map[string]bool)
	for index, item := range original {
		// A common-only terminal has no native body from which to recover its
		// exact output boundary. Keep this newest accepted tail intact until a
		// real new input freezes another cycle; older background still shrinks.
		if cycle.CommonTerminal != nil && index >= len(original)-cycle.CommonTerminal.ReadableOutputCount {
			continue
		}
		if err := plan.addMediaSource(item, promptBytes); err != nil {
			return empty, err
		}
		if body, canonical := clientCommonSummaryBody(item); canonical {
			for factIndex, fact := range body.BackgroundFacts {
				if !clientCommonRecompactEligible(fact.Text) {
					continue
				}
				ref, err := clientCommonFactRef(index, factIndex, item, fact)
				if err != nil {
					return empty, err
				}
				added, err := plan.addSource(contextsummary.PromptSource{Ref: ref, Text: fact.Text}, promptBytes)
				if err != nil {
					return empty, err
				}
				if added {
					if plan.recompact[index] == nil {
						plan.recompact[index] = make(map[int]string)
					}
					plan.recompact[index][factIndex] = ref
				}
			}
			continue
		}
		text, eligible := clientHistoryAssistantText(item)
		if !eligible || contextsummary.RequiresExactSummaryText(text) || len(plan.sources) >= contextsummary.MaxSourceRecords {
			continue
		}
		ref := "client:" + strconv.Itoa(index) + ":" + clientWindowDigest([]Object{item})
		source := contextsummary.PromptSource{Ref: ref, Text: text}
		added, err := plan.addSource(source, promptBytes)
		if err != nil {
			return empty, err
		}
		if added {
			plan.selected[index] = ref
		}
	}
	return plan, nil
}

func (p *ClientCommonPlan) addSource(source contextsummary.PromptSource, promptBytes int) (bool, error) {
	if p.excluded[source.Ref] {
		return false, nil
	}
	if len(p.sources) >= contextsummary.MaxSourceRecords {
		return false, nil
	}
	candidate := append(append([]contextsummary.PromptSource(nil), p.sources...), source)
	raw, err := common.Marshal(candidate)
	if err != nil || len(raw)+p.mediaBytes > promptBytes {
		return false, err
	}
	p.sources = candidate
	return true, nil
}

func (p ClientCommonPlan) Sources() []contextsummary.PromptSource {
	return append([]contextsummary.PromptSource(nil), p.sources...)
}

// HasReductionOpportunity rules out a paid generation only when no generated
// fact can replace a source and the existing media projection cannot shrink
// the history either. Attachment evidence alone is not replaceable history:
// its captions do not authorize removing an image or a completed tool receipt.
// This is not a promise that a model's eventual candidate will be accepted.
func (p ClientCommonPlan) HasReductionOpportunity() (bool, error) {
	if len(p.selected) > 0 || len(p.recompact) > 0 {
		return true, nil
	}
	projected, err := projectHistoricalMedia(p.original, historicalMediaKeepRounds)
	if err != nil {
		return false, err
	}
	before, err := common.Marshal(p.original)
	if err != nil {
		return false, err
	}
	after, err := common.Marshal(projected)
	return err == nil && len(after) < len(before), err
}

// The generic 4096-token ceiling is not a useful shrinking target for a small
// source batch. This soft generation target includes schema/reference overhead;
// adoption still measures the actual full history and retains every unshrunk
// source. It is never a hard transport truncation or permission to omit facts.
func (p ClientCommonPlan) GenerationInstructions() string {
	sourceBytes := 0
	for _, source := range p.sources {
		sourceBytes += len(source.Text)
	}
	target := sourceBytes / 2
	if target < 256 {
		target = 256
	}
	if target > contextsummary.DefaultMaxBytes/2 {
		target = contextsummary.DefaultMaxBytes / 2
	}
	return "This is incremental compression, not a fresh long report. Aim for at most " + strconv.Itoa(target) +
		" UTF-8 bytes for the entire JSON including source_refs and schema fields, while preserving supported information. " +
		"Do not expand a short source into longer prose or repeat the same fact across collections. " +
		"Each client-fact: source is one existing background fact: return its shorter faithful wording as exactly one background_facts entry with only that source_ref. " +
		"Do not merge client-fact: sources with each other or with client: sources, and do not reclassify them into decisions, uncertainties or omitted_details. " +
		"If faithful shortening is unavailable, retain that source wording; the caller will preserve the original rather than drop information."
}

// Finish accepts only the selected source references. A source merely listed
// as omitted is retained, as is any source missing from the returned facts.
// It does not alter the cycle: the host must correlate actual result/usage and
// call WithResult before publishing. A rejected candidate keeps the old window.
func (p ClientCommonPlan) Finish(cycle ClientCycle, raw []byte) ([]Object, error) {
	if cycle.Validate() != nil || cycle.ID != p.cycleID || cycle.SourceSHA256 != p.sourceSHA ||
		clientWindowDigest(cycle.Common.Items) != clientWindowDigest(p.original) {
		return nil, ErrClientCycleConflict
	}
	if len(p.sources) == 0 {
		return nil, ErrClientCommonNoReduction
	}
	refs := make([]string, 0, len(p.sources))
	for _, source := range p.sources {
		refs = append(refs, source.Ref)
	}
	body, err := contextsummary.ParseV2(raw, refs, contextsummary.DefaultMaxBytes)
	if err != nil {
		return nil, err
	}
	if body.Language != "en" && !strings.HasPrefix(body.Language, "en-") {
		return nil, failure("context_compaction_client_summary_language", "New common history must use the negotiated English structured representation")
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
	var message Object
	if len(covered) > 0 {
		message, err = contextsummary.HistoricalMessage(ordinary)
		if err != nil {
			return nil, err
		}
	}
	result := make([]Object, 0, len(p.original))
	inserted := false
	for index, item := range p.original {
		if selected := p.recompact[index]; len(selected) > 0 {
			replacement, _, err := clientCommonRecompactItem(item, selected, body)
			if err != nil {
				return nil, err
			}
			result = append(result, replacement)
			continue
		}
		ref, selected := p.selected[index]
		if selected && covered[ref] {
			if !inserted {
				result = append(result, message)
				inserted = true
			}
			continue
		}
		result = append(result, item)
	}
	if !retainsProtectedClientHistory(p.original, result) {
		return nil, ErrClientCycleConflict
	}
	// Keep only the newest five rounds' inline attachment payloads in the
	// client-carried result. The projection is local JSON work; it does not
	// read files, videos, URLs, or provider objects.
	result, err = projectHistoricalMedia(result, historicalMediaKeepRounds)
	if err != nil {
		return nil, err
	}
	before, _ := common.Marshal(p.original)
	after, err := common.Marshal(result)
	if err != nil || len(after) >= len(before) {
		return nil, ErrClientCommonNoReduction
	}
	var cloned []Object
	if common.DecodeJsonStrict(after, &cloned) != nil {
		return nil, ErrClientCycleConflict
	}
	return cloned, nil
}
