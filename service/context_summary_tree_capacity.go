package service

import (
	"encoding/hex"
	"errors"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
)

// ErrContextSummaryTreeCapacity is returned before a paid summary invocation
// when sealing the resulting authenticated tree would exceed its established
// depth, node, or encoded-coverage limits.
var ErrContextSummaryTreeCapacity = errors.New("context_summary_tree_capacity")

// validContextSummaryTreeNodeMetadata supplies hard bounds for every free-form
// node identity that is not bounded by a database constraint at completion
// time. These limits mirror the persisted model fields; gorm:size is not a
// runtime validator for SQLite. Source refs remain measured exactly in the
// candidate envelope, and children are content-addressed 64-byte node IDs.
func validContextSummaryTreeNodeMetadata(segment contextSummarySegment) bool {
	return len(segment.NodeID) <= 64 && len(segment.JobID) <= 64 && len(segment.InvocationID) <= 64 &&
		len(segment.Model) <= 128 && len(segment.Provider) <= 128 && len(segment.BlockKey) <= 64 &&
		len(segment.Producer.Kind) <= 32 && len(segment.Producer.RequestID) <= 128 &&
		len(segment.Producer.ProviderID) <= 128 && len(segment.Producer.ActualModel) <= 128 &&
		len(segment.Producer.UpstreamModel) <= 128 && len(segment.Producer.ReceiptDigest) <= 64 &&
		len(strconv.FormatInt(int64(segment.Producer.StageIndex), 10)) <= 20 &&
		len(segment.Children) <= contextsummary.MaxSourceRecords && allContextSummaryTreeChildIDsBounded(segment.Children)
}

func allContextSummaryTreeChildIDsBounded(children []string) bool {
	for _, child := range children {
		if len(child) > 64 {
			return false
		}
	}
	return true
}

// checkContextSummaryTreeCapacity reserves room for one new summary node and
// its duplicate active-frontier entry. incoming contains the exact source
// fingerprints covered by the proposed summary block. For condense, it must
// include every source in the current frontier; for an independent block, its
// refs must not overlap the active frontier.
//
// Legacy flat ordinary summaries do not acquire tree limits unless they are
// being condensed. New tree summaries reserve two full maximum-sized bodies
// (Nodes and Segments) and metadata serialized with the maximum lengths of
// the existing model fields. The request has already been authenticated by
// its caller; this helper neither mutates nor deletes the old coverage.
func checkContextSummaryTreeCapacity(coverage contextSummaryCoverage, incoming map[string]string, condense bool) error {
	if coverage.Version == contextSummaryCoverageVersion && !condense {
		return nil
	}
	if coverage.Version != contextSummaryCoverageVersion && coverage.Version != contextSummaryTreeCoverageVersion {
		return model.ErrContextSummaryInvalid
	}
	if len(incoming) == 0 || len(incoming) > contextsummary.MaxSourceRecords {
		return ErrContextSummaryTreeCapacity
	}
	for ref, digest := range incoming {
		if ref == "" || len(digest) != 64 {
			return model.ErrContextSummaryInvalid
		}
		if _, err := hex.DecodeString(digest); err != nil {
			return model.ErrContextSummaryInvalid
		}
	}
	normalized, err := normalizeContextSummaryTreeCoverage(coverage)
	if err != nil {
		return err
	}
	if len(normalized.Nodes) >= contextsummary.MaxSourceRecords {
		return ErrContextSummaryTreeCapacity
	}

	parentSources := make(map[string]string, len(incoming))
	for ref, digest := range incoming {
		parentSources[ref] = digest
	}
	maxChildDepth := 0
	for _, segment := range normalized.Segments {
		if segment.Depth > maxChildDepth {
			maxChildDepth = segment.Depth
		}
		for ref, digest := range segment.Sources {
			if condense {
				if existing, ok := parentSources[ref]; ok && existing != digest {
					return model.ErrContextSummaryConflict
				}
				parentSources[ref] = digest
			} else if _, overlap := parentSources[ref]; overlap {
				return model.ErrContextSummaryConflict
			}
		}
	}
	if condense {
		for _, segment := range normalized.Segments {
			for ref, digest := range segment.Sources {
				if incoming[ref] != digest {
					return model.ErrContextSummaryConflict
				}
			}
		}
	}
	if len(parentSources) == 0 || len(parentSources) > contextsummary.MaxSourceRecords {
		return ErrContextSummaryTreeCapacity
	}
	newDepth := 1
	if condense && maxChildDepth > 0 {
		newDepth = maxChildDepth + 1
	}
	if newDepth > contextSummaryTreeMaxDepth {
		return ErrContextSummaryTreeCapacity
	}

	children := []string{}
	newSegments := append([]contextSummarySegment(nil), normalized.Segments...)
	if condense {
		children = make([]string, 0, len(normalized.Segments))
		for _, segment := range normalized.Segments {
			children = append(children, segment.NodeID)
		}
		newSegments = []contextSummarySegment{}
	}
	// NUL has the largest JSON escaping expansion for a one-byte input (six
	// encoded bytes as "\\u0000"). These maxima mirror persisted model widths;
	// the minimum signed int reserves the widest JSON StageIndex encoding.
	minInt := -int(^uint(0)>>1) - 1
	placeholder := contextSummarySegment{
		NodeID: strings.Repeat("\x00", 64), Depth: newDepth, Children: children, Sources: parentSources,
		JobID: strings.Repeat("\x00", 64), InvocationID: strings.Repeat("\x00", 64),
		Model: strings.Repeat("\x00", 128), Provider: strings.Repeat("\x00", 128),
		BlockKey: strings.Repeat("\x00", 64),
		Producer: model.ContextSummaryProducerIdentity{
			Kind: strings.Repeat("\x00", 32), RequestID: strings.Repeat("\x00", 128),
			ProviderID: strings.Repeat("\x00", 128), ActualModel: strings.Repeat("\x00", 128),
			UpstreamModel: strings.Repeat("\x00", 128), ReceiptDigest: strings.Repeat("\x00", 64),
			StageIndex: minInt,
		},
	}
	prospective := contextSummaryCoverage{
		Version:  contextSummaryTreeCoverageVersion,
		Nodes:    append(append([]contextSummarySegment(nil), normalized.Nodes...), placeholder),
		Segments: append(newSegments, placeholder),
	}
	metadata, err := common.Marshal(prospective)
	if err != nil {
		return model.ErrContextSummaryInvalid
	}
	// placeholder.Body is nil and encodes as "null" in each copy. Replacing
	// each null with any valid body up to DefaultMaxBytes cannot add more bytes
	// than the body limit, so this remains a conservative encoded-size bound.
	reserved := len(metadata) + 2*contextsummary.DefaultMaxBytes
	if reserved > contextSummaryCoverageMaxBytes {
		return ErrContextSummaryTreeCapacity
	}
	return nil
}
