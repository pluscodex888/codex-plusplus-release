package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
)

// Loaded views are disposable projections, not publications or new task state.
// A caller still checks the returned fence at dispatch, through its existing
// admission/lease path. A successful read never authorizes a model request.
type ContextSummaryLoadedBudgetView struct {
	View            ContextSummaryBudgetView
	Snapshot        *model.ContextSummarySnapshot
	Scores          []contextsummary.RelevanceScore
	RelevanceReason string
}

type ContextSummaryLoadedDetail struct {
	NodeID   string
	Depth    int
	Children []string
	Sources  map[string]string
	Body     *contextsummary.Body
	Snapshot *model.ContextSummarySnapshot
}

// LoadBudgetView derives retrieval priorities from the server's authenticated
// resolver, then measures the complete intended payload using caller policy.
// An unavailable optional relevance projection does not discard any history.
// Exact goals, approval state and tool pairs remain outside summary selection.
func (e *ContextSummaryEngine) LoadBudgetView(ctx context.Context, request ContextSummaryRunRequest, policy ContextSummaryBudgetViewPolicy) (ContextSummaryLoadedBudgetView, error) {
	var result ContextSummaryLoadedBudgetView
	snapshot, err := e.currentContextSummaryRead(ctx, request)
	if err != nil {
		return result, err
	}
	request.Snapshot = snapshot
	policy.SourceImportance = nil // Only the resolver below can supply weights.
	if policy.Measure == nil {
		return result, model.ErrContextSummaryInvalid
	}
	measure := policy.Measure
	policy.Measure = func(payload ContextSummaryBudgetProjection) (int, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		return measure(payload)
	}
	bundle, err := LoadContextSummarySource(e.Cipher, request.Scope, request.Branch, snapshot)
	if err != nil {
		return result, err
	}
	relevance, err := e.resolveContextSummaryRelevance(ctx, request, bundle.Sources)
	if err != nil {
		return result, err
	}
	policy.SourceImportance = relevance.Importance
	result.Scores, result.RelevanceReason = relevance.Scores, relevance.Reason
	result.View, err = PlanContextSummaryBudgetView(e.Cipher, request, policy)
	if err != nil {
		return ContextSummaryLoadedBudgetView{}, err
	}
	if _, err = e.currentContextSummaryRead(ctx, request); err != nil {
		return ContextSummaryLoadedBudgetView{}, err
	}
	result.Snapshot = snapshot
	return result, nil
}

func (e *ContextSummaryEngine) resolveContextSummaryRelevance(ctx context.Context, request ContextSummaryRunRequest, sources []contextsummary.Source) (ContextSummaryRelevanceResult, error) {
	empty := ContextSummaryRelevanceResult{Reason: "metadata_unavailable"}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if e.ResolveRelevance == nil {
		return empty, nil
	}
	project, metadata, err := e.ResolveRelevance(ctx, request.Scope, request.Branch, request.Snapshot)
	if ctx.Err() != nil {
		return empty, ctx.Err()
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return empty, err
	}
	if err != nil {
		return empty, nil
	}
	now := time.Now()
	if e.Now != nil {
		now = e.Now()
	}
	return DeriveContextSummarySourceImportance(request, sources, project, metadata, now), nil
}

func (e *ContextSummaryEngine) checkGenerationBudget(ctx context.Context, target ContextSummaryTarget, purpose, instructions, input string) (ContextSummaryModelBudgetResult, error) {
	var policy *ContextSummaryModelBudgetPolicy
	if e.ResolveGenerationBudget != nil {
		var err error
		policy, err = e.ResolveGenerationBudget(ctx, target, purpose)
		if err != nil {
			return ContextSummaryModelBudgetResult{}, err
		}
	}
	return CheckContextSummaryGenerationBudget(ctx, target, purpose, instructions, input, policy)
}

// LoadDetail restores an existing source-bound summary node without invoking a
// model. Node IDs are only lookup keys: current ownership and source identities
// must still match. Changed source descendants cannot return a stale ancestor.
func (e *ContextSummaryEngine) LoadDetail(ctx context.Context, request ContextSummaryRunRequest, nodeID string) (ContextSummaryLoadedDetail, error) {
	var result ContextSummaryLoadedDetail
	if len(nodeID) != 64 {
		return result, model.ErrContextSummaryInvalid
	}
	snapshot, err := e.currentContextSummaryRead(ctx, request)
	if err != nil {
		return result, err
	}
	request.Snapshot = snapshot
	bundle, err := LoadContextSummarySource(e.Cipher, request.Scope, request.Branch, snapshot)
	if err != nil {
		return result, err
	}
	sources, err := ContextSummaryQualifiedSources(bundle.Sources)
	if err != nil {
		return result, err
	}
	coverage, _, err := planContextSummaryIncremental(e.Cipher, request, snapshot, sources, bundle.Sources)
	if err != nil {
		return result, err
	}
	coverage, err = normalizeContextSummaryTreeCoverage(coverage)
	if err != nil {
		return result, err
	}
	for _, node := range coverage.Nodes {
		if node.NodeID != nodeID {
			continue
		}
		if _, err = e.currentContextSummaryRead(ctx, request); err != nil {
			return result, err
		}
		return ContextSummaryLoadedDetail{NodeID: node.NodeID, Depth: node.Depth, Children: node.Children,
			Sources: node.Sources, Body: node.Body, Snapshot: snapshot}, nil
	}
	return result, model.ErrContextSummaryNotFound
}

func (e *ContextSummaryEngine) currentContextSummaryRead(ctx context.Context, request ContextSummaryRunRequest) (*model.ContextSummarySnapshot, error) {
	if e == nil || e.Store == nil || e.Cipher == nil || e.Authorize == nil || request.Snapshot == nil {
		return nil, model.ErrContextSummaryInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := e.Authorize(ctx, request.Scope); err != nil {
		return nil, err
	}
	current, err := e.Store.Current(ctx, request.Scope, request.Branch)
	if err != nil {
		return nil, err
	}
	expected := request.Snapshot
	if current.LifecycleEpoch != expected.LifecycleEpoch || current.Revision != expected.Revision ||
		current.SourceDigest != expected.SourceDigest || current.SummaryRevision != expected.SummaryRevision ||
		current.SummarySourceRevision != expected.SummarySourceRevision {
		return nil, model.ErrContextSummaryConflict
	}
	return current, nil
}
