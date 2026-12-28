package service

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
)

// This is a delivery projection of the existing encrypted source/coverage.
// Exact never enters the background summarizer. Callers assemble it through
// their existing ledger/history path, not as a new instruction or authority.
type ContextSummaryBudgetProjection struct {
	Exact              json.RawMessage               `json:"exact"`
	CompletedSummaries []*contextsummary.Body        `json:"completed_summaries"`
	Sources            []contextsummary.PromptSource `json:"sources"`
}

type ContextSummaryBudgetViewPolicy struct {
	MaxTokens int
	Model     string
	Method    string
	// Derived by relevance policy from authenticated source metadata. It is
	// not a client-supplied authority and never causes source deletion.
	SourceImportance map[string]int
	// Count the complete intended delivery, including exact records and all
	// wrappers/tools/reserves assigned to this budget. CountTextToken with the
	// actual destination model is one explicitly labelled estimate, not proof
	// of the provider's context window. No implicit byte-based counter exists.
	Measure func(ContextSummaryBudgetProjection) (int, error)
}

type ContextSummaryBudgetView struct {
	Selection contextsummary.BudgetViewResult
	Payload   ContextSummaryBudgetProjection
}

// PlanContextSummaryBudgetView is read-only. The ordinary/advanced engine keeps
// exclusive job, fee, source and publication authority. A Fits=false result
// retains complete source coverage and exact bytes and grants no model call.
// Call only with the caller's authenticated, currently fenced snapshot.
func PlanContextSummaryBudgetView(cipher *ContextSummaryCipher, request ContextSummaryRunRequest, policy ContextSummaryBudgetViewPolicy) (ContextSummaryBudgetView, error) {
	var result ContextSummaryBudgetView
	if cipher == nil || request.Snapshot == nil || policy.Measure == nil {
		return result, model.ErrContextSummaryInvalid
	}
	bundle, err := LoadContextSummarySource(cipher, request.Scope, request.Branch, request.Snapshot)
	if err != nil {
		return result, err
	}
	sources, err := ContextSummaryQualifiedSources(bundle.Sources)
	if err != nil {
		return result, err
	}
	hashes, err := contextSummarySourceFingerprints(sources, bundle.Sources)
	if err != nil {
		return result, err
	}
	coverage, _, err := planContextSummaryIncremental(cipher, request, request.Snapshot, sources, bundle.Sources)
	if err != nil {
		return result, err
	}
	coverage, err = normalizeContextSummaryTreeCoverage(coverage)
	if err != nil {
		return result, err
	}
	input := contextsummary.BudgetViewRequest{Sources: hashes, Exact: append(json.RawMessage(nil), bundle.Exact...),
		MaxTokens: policy.MaxTokens, Model: policy.Model, Method: policy.Method}
	leaves := make(map[string]string, len(sources))
	for _, source := range sources {
		identity, marshalErr := common.Marshal([]string{source.Ref, hashes[source.Ref]})
		if marshalErr != nil {
			return result, marshalErr
		}
		id := summaryLineageHash(append([]byte("aiot.context-summary.raw-leaf.v1\x00"), identity...))
		leaves[source.Ref] = id
		copy := source
		input.Nodes = append(input.Nodes, contextsummary.BudgetNode{ID: id, Source: &copy, Importance: policy.SourceImportance[source.Ref], Sources: map[string]string{source.Ref: hashes[source.Ref]}})
	}
	byID := make(map[string]contextSummarySegment, len(coverage.Nodes))
	for _, node := range coverage.Nodes {
		byID[node.NodeID] = node
	}
	for _, node := range coverage.Nodes {
		children := append([]string(nil), node.Children...)
		covered := make(map[string]bool)
		importance := 0
		for _, id := range children {
			child, exists := byID[id]
			if !exists {
				return result, model.ErrContextSummaryInvalid
			}
			for ref, digest := range child.Sources {
				if covered[ref] || node.Sources[ref] != digest {
					return result, model.ErrContextSummaryConflict
				}
				covered[ref] = true
			}
		}
		for ref, digest := range node.Sources {
			if hashes[ref] != digest || leaves[ref] == "" {
				return result, model.ErrContextSummaryConflict
			}
			// A higher parent may also cover newly arrived raw background.
			// Only this authenticated difference becomes a direct source leaf;
			// a missing named summary child is never treated as raw fallback.
			if node.Depth > 1 && !covered[ref] {
				children = append(children, leaves[ref])
			}
			if policy.SourceImportance[ref] > importance {
				importance = policy.SourceImportance[ref]
			}
		}
		input.Nodes = append(input.Nodes, contextsummary.BudgetNode{ID: node.NodeID, Depth: node.Depth,
			Importance: importance, Children: children, Sources: node.Sources, Summary: node.Body})
	}
	for _, segment := range coverage.Segments {
		input.Preferred = append(input.Preferred, segment.NodeID)
	}
	input.Measure = func(projection contextsummary.BudgetProjection) (int, error) {
		return policy.Measure(contextSummaryBudgetPayload(projection))
	}
	result.Selection, err = contextsummary.SelectBudgetView(input)
	if err != nil {
		return ContextSummaryBudgetView{}, err
	}
	result.Payload = contextSummaryBudgetPayload(result.Selection.Projection)
	return result, nil
}

func contextSummaryBudgetPayload(projection contextsummary.BudgetProjection) ContextSummaryBudgetProjection {
	result := ContextSummaryBudgetProjection{Exact: append(json.RawMessage(nil), projection.Exact...),
		CompletedSummaries: []*contextsummary.Body{}, Sources: []contextsummary.PromptSource{}}
	for _, node := range projection.Nodes {
		if node.Summary != nil {
			result.CompletedSummaries = append(result.CompletedSummaries, node.Summary)
		}
		if node.Source != nil {
			result.Sources = append(result.Sources, *node.Source)
		}
	}
	return result
}
