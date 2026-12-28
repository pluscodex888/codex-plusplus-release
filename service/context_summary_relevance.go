package service

import (
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
)

// ContextSummaryRelevanceSource is trusted index metadata bound to a current
// decrypted source. Revision/CurrentRevision describe the existing semantic
// record's authority version, separately from source event/classification.
// Never populate it from HTTP weights, model output or summary repetitions.
type ContextSummaryRelevanceSource struct {
	Ref                    string
	Fingerprint            string
	EventRevision          int64
	ClassificationRevision int64
	TaskID                 string
	Revision               uint64
	CurrentRevision        uint64
	Disposition            contextsummary.RelevanceDisposition
	Terms                  []contextsummary.RelevanceTerm
	Events                 []contextsummary.RelevanceEvent
}

// This is an internal projection of existing source/task indexes, not a new
// task database. ProjectID is server-resolved; empty denotes session-only
// scope. It must match the independently resolved projectID argument.
type ContextSummaryRelevanceMetadata struct {
	Scope          model.ContextSummaryScope
	ProjectID      string
	Branch         string
	LifecycleEpoch int64
	SourceRevision int64
	SourceDigest   string
	TaskID         string
	ExplicitRefs   []string
	Terms          []contextsummary.RelevanceTerm
	Records        []ContextSummaryRelevanceSource
}

type ContextSummaryRelevanceResult struct {
	Importance map[string]int
	Scores     []contextsummary.RelevanceScore
	Reason     string
}

// DeriveContextSummarySourceImportance accepts only a caller-authenticated
// request and its already decrypted source records. The engine owns that
// loading boundary. Optional metadata absence/mismatch yields zero priority,
// never a request error, deletion, replacement source or execution authority.
func DeriveContextSummarySourceImportance(request ContextSummaryRunRequest, sources []contextsummary.Source, projectID string, metadata *ContextSummaryRelevanceMetadata, now time.Time) ContextSummaryRelevanceResult {
	result := ContextSummaryRelevanceResult{Importance: map[string]int{}, Reason: "metadata_absent"}
	qualified, err := ContextSummaryQualifiedSources(sources)
	if err != nil {
		result.Reason = "source_identity_unavailable"
		return result
	}
	hashes, err := contextSummarySourceFingerprints(qualified, sources)
	if err != nil {
		result.Reason = "source_identity_unavailable"
		return result
	}
	for ref := range hashes {
		result.Importance[ref] = 0
	}
	if metadata == nil {
		return result
	}
	snapshot := request.Snapshot
	if snapshot == nil || request.Scope.OwnerUserID <= 0 || request.Scope.SessionID == "" || request.Branch == "" ||
		request.Branch != snapshot.BranchID || metadata.Scope != request.Scope || metadata.ProjectID != projectID ||
		metadata.Branch != request.Branch || metadata.LifecycleEpoch != snapshot.LifecycleEpoch ||
		metadata.SourceRevision != snapshot.Revision || metadata.SourceDigest != snapshot.SourceDigest {
		result.Reason = "metadata_scope_or_version_mismatch"
		return result
	}
	if len(metadata.Records) > contextsummary.MaxSourceRecords || len(metadata.Terms) > 32 || len(metadata.ExplicitRefs) > contextsummary.MaxSourceRecords {
		result.Reason = "metadata_limit"
		return result
	}
	identity, err := common.Marshal([]any{request.Scope.OwnerUserID, projectID, request.Scope.SessionID, request.Branch, snapshot.LifecycleEpoch})
	if err != nil {
		result.Reason = "metadata_scope_unavailable"
		return result
	}
	scope := summaryLineageHash(identity)
	current := make(map[string]contextsummary.Source, len(sources))
	for _, source := range sources {
		current[source.Ref] = source
	}
	counts := make(map[string]int, len(metadata.Records))
	for _, record := range metadata.Records {
		counts[record.Ref]++
	}
	records := make([]contextsummary.RelevanceRecord, 0, len(metadata.Records))
	skipped := false
	for _, record := range metadata.Records {
		source, exists := current[record.Ref]
		if !exists || hashes[record.Ref] == "" || counts[record.Ref] != 1 || record.Fingerprint != hashes[record.Ref] ||
			record.EventRevision != source.EventRevision || record.ClassificationRevision != source.ClassificationRevision {
			skipped = true
			continue
		}
		records = append(records, contextsummary.RelevanceRecord{Ref: record.Ref, Scope: scope, TaskID: record.TaskID,
			Revision: record.Revision, CurrentRevision: record.CurrentRevision, Disposition: record.Disposition,
			Terms: record.Terms, Events: record.Events})
	}
	result.Scores = contextsummary.DeriveRelevance(contextsummary.RelevanceQuery{Scope: scope, TaskID: metadata.TaskID,
		ExplicitRefs: metadata.ExplicitRefs, Terms: metadata.Terms}, records, now)
	for _, score := range result.Scores {
		if score.Eligible {
			result.Importance[score.Ref] = score.Score
		}
	}
	result.Reason = "derived_only"
	if skipped {
		result.Reason = "partial_metadata_ignored"
	}
	return result
}
