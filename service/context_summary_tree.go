package service

import (
	"encoding/hex"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
)

const contextSummaryTreeCoverageVersion = "aiot.context-summary.coverage.v2"
const contextSummaryTreeMaxDepth = 16

// Nodes live inside the existing authenticated encrypted coverage, with the
// same scope, lifecycle and publication CAS as the summary. Segments is the
// active frontier; Nodes also retains its older detail. Neither contains goals,
// credentials or execution state. This is not a second source/event authority.
func normalizeContextSummaryNode(segment contextSummarySegment) (contextSummarySegment, error) {
	if len(segment.Sources) == 0 || len(segment.Sources) > contextsummary.MaxSourceRecords || segment.Body == nil || segment.JobID == "" || segment.InvocationID == "" || !validContextSummaryTreeNodeMetadata(segment) {
		return segment, model.ErrContextSummaryInvalid
	}
	if segment.Depth == 0 && len(segment.Children) == 0 {
		segment.Depth = 1 // Legacy flat summaries sit above their raw source leaves.
	}
	if segment.Depth < 1 || segment.Depth > contextSummaryTreeMaxDepth || len(segment.Children) > contextsummary.MaxSourceRecords {
		return segment, model.ErrContextSummaryInvalid
	}
	refs := make([]string, 0, len(segment.Sources))
	for ref, fingerprint := range segment.Sources {
		if ref == "" || len(fingerprint) != 64 {
			return segment, model.ErrContextSummaryInvalid
		}
		if _, err := hex.DecodeString(fingerprint); err != nil {
			return segment, model.ErrContextSummaryInvalid
		}
		refs = append(refs, ref)
	}
	raw, err := common.Marshal(segment.Body)
	if err != nil {
		return segment, err
	}
	if _, err = contextsummary.ParseV2(raw, refs, contextsummary.DefaultMaxBytes); err != nil {
		return segment, err
	}
	provided := segment.NodeID
	segment.NodeID = ""
	raw, err = common.Marshal(segment)
	if err != nil {
		return segment, err
	}
	segment.NodeID = summaryLineageHash(append([]byte("aiot.context-summary.node.v1\x00"), raw...))
	if provided != "" && provided != segment.NodeID {
		return segment, model.ErrContextSummaryConflict
	}
	return segment, nil
}

// The union of a parent's summary children may be smaller than its Sources:
// the difference is newly summarized raw background, never missing children.
func normalizeContextSummaryTreeCoverage(coverage contextSummaryCoverage) (contextSummaryCoverage, error) {
	out := contextSummaryCoverage{Version: contextSummaryTreeCoverageVersion, Segments: []contextSummarySegment{}, Nodes: []contextSummarySegment{}}
	if len(coverage.Nodes) > contextsummary.MaxSourceRecords || len(coverage.Segments) > contextsummary.MaxSourceRecords {
		return out, contextsummary.ErrSummaryTooLarge
	}
	nodes := map[string]contextSummarySegment{}
	for _, group := range [][]contextSummarySegment{coverage.Nodes, coverage.Segments} {
		for _, original := range group {
			node, err := normalizeContextSummaryNode(original)
			if err != nil {
				return out, err
			}
			if _, exists := nodes[node.NodeID]; !exists {
				nodes[node.NodeID] = node
				out.Nodes = append(out.Nodes, node)
			}
		}
	}
	if len(nodes) > contextsummary.MaxSourceRecords {
		return out, contextsummary.ErrSummaryTooLarge
	}
	for _, node := range out.Nodes {
		seen, covered, maximumDepth := map[string]bool{}, map[string]bool{}, 0
		for _, childID := range node.Children {
			child, exists := nodes[childID]
			if !exists || childID == node.NodeID || seen[childID] || child.Depth >= node.Depth {
				return out, model.ErrContextSummaryInvalid
			}
			seen[childID] = true
			if child.Depth > maximumDepth {
				maximumDepth = child.Depth
			}
			for ref, fingerprint := range child.Sources {
				if covered[ref] || node.Sources[ref] != fingerprint {
					return out, model.ErrContextSummaryConflict
				}
				covered[ref] = true
			}
		}
		if node.Depth != maximumDepth+1 {
			return out, model.ErrContextSummaryInvalid
		}
	}
	covered := map[string]bool{}
	for _, original := range coverage.Segments {
		node, err := normalizeContextSummaryNode(original)
		if err != nil {
			return out, err
		}
		for ref := range node.Sources {
			if covered[ref] {
				return out, model.ErrContextSummaryConflict
			}
			covered[ref] = true
		}
		out.Segments = append(out.Segments, node)
	}
	return out, nil
}

// Invalidating a parent does not discard an independent, still-current child.
// Only exact authenticated source fingerprints determine validity. Similar
// prose, a matching model or a caller's node ID never establishes ownership.
func planContextSummaryTree(previous contextSummaryCoverage, current map[string]string) (contextSummaryCoverage, error) {
	normalized, err := normalizeContextSummaryTreeCoverage(previous)
	if err != nil {
		return contextSummaryCoverage{}, err
	}
	byID, valid := map[string]contextSummarySegment{}, map[string]bool{}
	for _, node := range normalized.Nodes {
		byID[node.NodeID] = node
		valid[node.NodeID] = true
		for ref, hash := range node.Sources {
			if current[ref] != hash {
				valid[node.NodeID] = false
				break
			}
		}
	}
	out := contextSummaryCoverage{Version: contextSummaryTreeCoverageVersion, Segments: []contextSummarySegment{}, Nodes: []contextSummarySegment{}}
	var restore func(contextSummarySegment)
	restore = func(node contextSummarySegment) {
		if valid[node.NodeID] {
			out.Segments = append(out.Segments, node)
			return
		}
		for _, childID := range node.Children {
			restore(byID[childID])
		}
	}
	for _, node := range normalized.Segments {
		restore(node)
	}
	for _, node := range normalized.Nodes {
		if valid[node.NodeID] {
			out.Nodes = append(out.Nodes, node)
		}
	}
	return out, nil
}

func condenseContextSummaryCoverage(previous contextSummaryCoverage, parent contextSummarySegment) (contextSummaryCoverage, error) {
	previous, err := normalizeContextSummaryTreeCoverage(previous)
	if err != nil {
		return previous, err
	}
	parent.NodeID, parent.Depth, parent.Children = "", 1, nil
	for _, child := range previous.Segments {
		for ref, hash := range child.Sources {
			if parent.Sources[ref] != hash {
				return previous, model.ErrContextSummaryConflict
			}
		}
		parent.Children = append(parent.Children, child.NodeID)
		if child.Depth >= parent.Depth {
			parent.Depth = child.Depth + 1
		}
	}
	parent, err = normalizeContextSummaryNode(parent)
	if err != nil {
		return previous, err
	}
	previous.Segments = []contextSummarySegment{parent}
	return normalizeContextSummaryTreeCoverage(previous)
}
