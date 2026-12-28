package contextsummary

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"

	"github.com/QuantumNous/new-api/common"
)

var ErrInvalidBudgetView = errors.New("context_summary_budget_view_invalid")
var ErrBudgetMeasurement = errors.New("context_summary_budget_measurement_unavailable")

// BudgetNode is a projection of authenticated cold records, not another store.
// A source leaf is exact background; a summary replaces its complete child
// coverage. Goals, permissions and unresolved tool pairs belong in Exact.
type BudgetNode struct {
	ID    string
	Depth int
	// Importance is derived recall priority, never permission/task authority.
	// Smaller values prefer earlier compression; even zero retains coverage.
	Importance int
	Children   []string
	Sources    map[string]string
	Source     *PromptSource
	Summary    *Body
}

type BudgetProjection struct {
	Exact json.RawMessage
	Nodes []BudgetNode
}

type BudgetViewRequest struct {
	// Sources binds current eligible background by source-event fingerprint.
	Sources   map[string]string
	Nodes     []BudgetNode
	Preferred []string
	Exact     json.RawMessage
	MaxTokens int
	// Measure must count the whole candidate, including its real protocol
	// framing. Additive per-fragment counts or bytes are not a substitute.
	Model   string
	Method  string
	Measure func(BudgetProjection) (int, error)
}

type BudgetViewResult struct {
	Projection   BudgetProjection
	Tokens       int
	Fits         bool
	Reused       bool // complete preferred frontier was retained unchanged
	Measurements int
	Model        string
	Method       string
	Invalidated  []string
}

// SelectBudgetView never generates, drops a source, truncates Exact or changes
// task state. Without positive relevance it reuses a fitting existing frontier.
// With relevance it rebuilds once from current raw leaves, compressing lower
// priority background first so a task switch can restore relevant detail.
// It considers bounded summary levels, replacing only full coverage
// and only when the measured whole request shrinks. An over-budget result
// retains a complete view; it is not proof that arbitrary compression cannot
// help, and does not authorize sending it or dispatching a paid summary.
func SelectBudgetView(request BudgetViewRequest) (BudgetViewResult, error) {
	result := BudgetViewResult{Model: request.Model, Method: request.Method}
	if request.MaxTokens < 0 || request.Model == "" || request.Method == "" || request.Measure == nil {
		return result, ErrBudgetMeasurement
	}
	if len(request.Sources) > MaxSourceRecords || len(request.Nodes) > 2*MaxSourceRecords || len(request.Exact) > 2<<20 {
		return result, ErrSummaryTooLarge
	}
	if len(request.Exact) > 0 && common.ValidateJSONNoDuplicateObjectKeys(request.Exact) != nil {
		return result, ErrInvalidBudgetView
	}
	nodes, valid, leaves, err := validateBudgetNodes(request)
	if err != nil {
		return result, err
	}
	for id := range nodes {
		if !valid[id] {
			result.Invalidated = append(result.Invalidated, id)
		}
	}
	sort.Strings(result.Invalidated)
	ordered := make([]BudgetNode, 0, len(nodes))
	for id, node := range nodes {
		if valid[id] && node.Summary != nil {
			ordered = append(ordered, node)
		}
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].Importance != ordered[j].Importance {
			return ordered[i].Importance < ordered[j].Importance
		}
		if ordered[i].Depth != ordered[j].Depth {
			return ordered[i].Depth < ordered[j].Depth
		}
		return ordered[i].ID < ordered[j].ID
	})
	// Larger preferred ranges win over any accidentally repeated child IDs.
	preferred := make([]BudgetNode, 0, len(request.Preferred))
	seen := map[string]bool{}
	var recoverPreferred func(string)
	recoverPreferred = func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		if valid[id] {
			preferred = append(preferred, nodes[id])
			return
		}
		// A revised source invalidates its ancestors, not independent completed
		// siblings. Reuse any still-current child before restoring raw leaves.
		for _, child := range nodes[id].Children {
			recoverPreferred(child)
		}
	}
	for _, id := range request.Preferred {
		recoverPreferred(id)
	}
	sort.Slice(preferred, func(i, j int) bool {
		if len(preferred[i].Sources) != len(preferred[j].Sources) {
			return len(preferred[i].Sources) > len(preferred[j].Sources)
		}
		return preferred[i].ID < preferred[j].ID
	})
	frontier := map[string]BudgetNode{}
	covered := map[string]bool{}
	for _, node := range preferred {
		overlap := false
		for ref := range node.Sources {
			overlap = overlap || covered[ref]
		}
		if overlap {
			continue
		}
		frontier[node.ID] = node
		for ref := range node.Sources {
			covered[ref] = true
		}
	}
	for ref, leaf := range leaves {
		if !covered[ref] {
			frontier[leaf.ID] = leaf
		}
	}
	measure := func(view map[string]BudgetNode) (BudgetProjection, int, error) {
		projection := BudgetProjection{Exact: append(json.RawMessage(nil), request.Exact...), Nodes: make([]BudgetNode, 0, len(view))}
		for _, node := range view {
			projection.Nodes = append(projection.Nodes, node)
		}
		sort.Slice(projection.Nodes, func(i, j int) bool { return projection.Nodes[i].ID < projection.Nodes[j].ID })
		result.Measurements++
		tokens, measureErr := request.Measure(projection)
		if measureErr != nil {
			return BudgetProjection{}, 0, measureErr
		}
		if tokens < 0 {
			return BudgetProjection{}, 0, ErrBudgetMeasurement
		}
		return projection, tokens, nil
	}
	projection, tokens, err := measure(frontier)
	if err != nil {
		return result, err
	}
	result.Projection, result.Tokens, result.Fits = projection, tokens, tokens <= request.MaxTokens
	preferredProjection := projection
	completePreferred := len(request.Preferred) > 0 && len(covered) == len(request.Sources)
	result.Reused = result.Fits && completePreferred
	prioritized := false
	for _, leaf := range leaves {
		prioritized = prioritized || leaf.Importance > 0
	}
	if result.Fits && !prioritized {
		return result, nil
	}
	// Re-enter at detail leaves exactly once. This also lets a newly selected
	// task reclaim detail by condensing lower-priority old-task background.
	// Compression never expands again, so task switching cannot oscillate.
	frontier = map[string]BudgetNode{}
	for _, leaf := range leaves {
		frontier[leaf.ID] = leaf
	}
	projection, tokens, err = measure(frontier)
	if err != nil {
		return result, err
	}
	if tokens < result.Tokens {
		result.Projection, result.Tokens = projection, tokens
	}
	if tokens <= request.MaxTokens {
		result.Projection, result.Tokens, result.Fits = projection, tokens, true
		result.Reused = completePreferred && sameBudgetFrontier(projection, preferredProjection)
		return result, nil
	}
	for _, candidate := range ordered {
		next := map[string]BudgetNode{}
		coveredCount := 0
		partial := false
		for id, node := range frontier {
			intersection := 0
			for ref := range node.Sources {
				if _, ok := candidate.Sources[ref]; ok {
					intersection++
				}
			}
			if intersection != 0 && intersection != len(node.Sources) {
				partial = true
				break
			}
			if intersection == 0 {
				next[id] = node
			} else {
				coveredCount += intersection
			}
		}
		if partial {
			continue
		}
		if coveredCount != len(candidate.Sources) {
			return result, ErrInvalidBudgetView
		}
		next[candidate.ID] = candidate
		view, count, measureErr := measure(next)
		if measureErr != nil {
			return result, measureErr
		}
		if count >= tokens {
			continue
		}
		frontier, tokens = next, count
		if count < result.Tokens {
			result.Projection, result.Tokens = view, count
		}
		if count <= request.MaxTokens {
			// A fitting detailed view wins even when the old preferred parent
			// used fewer tokens. Token minimum is not the recall objective.
			result.Projection, result.Tokens, result.Fits = view, count, true
			result.Reused = completePreferred && sameBudgetFrontier(view, preferredProjection)
			return result, nil
		}
	}
	return result, nil
}

func sameBudgetFrontier(left, right BudgetProjection) bool {
	if len(left.Nodes) != len(right.Nodes) {
		return false
	}
	for i := range left.Nodes {
		if left.Nodes[i].ID != right.Nodes[i].ID {
			return false
		}
	}
	return true
}

func validateBudgetNodes(request BudgetViewRequest) (map[string]BudgetNode, map[string]bool, map[string]BudgetNode, error) {
	nodes, valid, leaves := map[string]BudgetNode{}, map[string]bool{}, map[string]BudgetNode{}
	fail := func() (map[string]BudgetNode, map[string]bool, map[string]BudgetNode, error) {
		return nil, nil, nil, ErrInvalidBudgetView
	}
	digestOK := func(value string) bool { raw, err := hex.DecodeString(value); return err == nil && len(raw) == 32 }
	for ref, digest := range request.Sources {
		if ref == "" || !digestOK(digest) {
			return fail()
		}
	}
	for _, node := range request.Nodes {
		if node.ID == "" || len(node.ID) > 256 || nodes[node.ID].ID != "" || len(node.Sources) == 0 || len(node.Sources) > MaxSourceRecords || node.Depth < 0 || node.Depth > MaxSourceRecords || node.Importance < 0 || (node.Source == nil) == (node.Summary == nil) {
			return fail()
		}
		current := true
		refs := make([]string, 0, len(node.Sources))
		for ref, digest := range node.Sources {
			if ref == "" || !digestOK(digest) {
				return fail()
			}
			refs = append(refs, ref)
			current = current && request.Sources[ref] == digest
		}
		if node.Source != nil {
			if node.Depth != 0 || len(node.Children) != 0 || len(node.Sources) != 1 || node.Source.Ref == "" || node.Source.Text == "" || node.Sources[node.Source.Ref] == "" {
				return fail()
			}
			if current {
				if _, duplicate := leaves[node.Source.Ref]; duplicate {
					return fail()
				}
				leaves[node.Source.Ref] = node
			}
		} else {
			if node.Depth < 1 || (node.Depth == 1) != (len(node.Children) == 0) {
				return fail()
			}
			raw, err := common.Marshal(node.Summary)
			if err != nil {
				return fail()
			}
			if _, err = ParseV2(raw, refs, DefaultMaxBytes); err != nil {
				return nil, nil, nil, err
			}
		}
		nodes[node.ID], valid[node.ID] = node, current
	}
	if len(leaves) != len(request.Sources) {
		return fail()
	}
	for _, node := range nodes {
		if !valid[node.ID] {
			continue
		}
		for ref := range node.Sources {
			if node.Importance < leaves[ref].Importance {
				return fail()
			}
		}
	}
	for _, node := range nodes {
		if len(node.Children) == 0 {
			continue
		}
		union, maxDepth := map[string]string{}, 0
		for _, id := range node.Children {
			child, ok := nodes[id]
			if !ok || id == node.ID || child.Depth >= node.Depth {
				return fail()
			}
			if child.Depth > maxDepth {
				maxDepth = child.Depth
			}
			for ref, digest := range child.Sources {
				if union[ref] != "" || node.Sources[ref] != digest {
					return fail()
				}
				union[ref] = digest
			}
		}
		if node.Depth != maxDepth+1 || len(union) != len(node.Sources) {
			return fail()
		}
	}
	// A+B and B+C parents are not a tree. Do not silently guess which history
	// to omit; bounded laminar ranges allow deterministic complete frontiers.
	for i, left := range request.Nodes {
		if !valid[left.ID] {
			continue
		}
		for _, right := range request.Nodes[i+1:] {
			if !valid[right.ID] {
				continue
			}
			intersection := 0
			for ref := range left.Sources {
				if _, ok := right.Sources[ref]; ok {
					intersection++
				}
			}
			if intersection > 0 && intersection != len(left.Sources) && intersection != len(right.Sources) {
				return fail()
			}
		}
	}
	return nodes, valid, leaves, nil
}
