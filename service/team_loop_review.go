package service

import (
	"errors"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const TeamLoopReviewPolicy = "team-loop-contradiction-review/v1"
const TeamLoopReviewIntervalSeconds int64 = 30 * 60

// These are observations of a stable workflow, including registered external
// maintenance. They do not create a TeamRun, authorize tools or accept work.
type TeamLoopObservation struct {
	EventID             string   `json:"event_id"`
	ParentStage         string   `json:"parent_stage"`
	Node                string   `json:"node"`
	NodeOrdinal         int      `json:"node_ordinal"`
	AttemptID           string   `json:"attempt_id"`
	Action              string   `json:"action"`
	Outcome             string   `json:"outcome"`
	FailureCode         string   `json:"failure_code,omitempty"`
	RelevantInputDigest string   `json:"relevant_input_digest"`
	InputIdentityStatus string   `json:"input_identity_status,omitempty"`
	VersionDiagnostic   string   `json:"version_diagnostic,omitempty"`
	OccurredAt          int64    `json:"occurred_at"`
	EvidenceRefs        []string `json:"evidence_refs"`
}

type TeamLoopFinding struct {
	ID              string   `json:"id"`
	ParentStage     string   `json:"parent_stage"`
	Node            string   `json:"node"`
	Code            string   `json:"code"`
	State           string   `json:"state"`
	EvidenceRefs    []string `json:"evidence_refs"`
	AttemptIDs      []string `json:"attempt_ids"`
	NextAction      string   `json:"next_action"`
	AuthorityEffect string   `json:"authority_effect"`
}

type TeamLoopReviewResult struct {
	AttemptCoverage    string            `json:"attempt_coverage,omitempty"`
	OutcomeCorrections int               `json:"outcome_corrections,omitempty"`
	Policy             string            `json:"policy"`
	InputDigest        string            `json:"input_digest"`
	Findings           []TeamLoopFinding `json:"findings"`
	ObservationCount   int               `json:"observation_count"`
	ActualFailureCount int               `json:"actual_failure_count"`
	BlockedCount       int               `json:"blocked_count"`
	UnknownCount       int               `json:"unknown_count,omitempty"`
	ExecutionAuthority bool              `json:"execution_authority"`
}

// ReviewTeamWorkflowLoops analyzes bounded, already-scoped observations. The
// caller owns authentication, durable scheduling and provenance verification.
// This function cannot invoke models, rebuild, publish, or close findings.
func ReviewTeamWorkflowLoops(owner, project, workflow string, observations []TeamLoopObservation) (TeamLoopReviewResult, error) {
	result := TeamLoopReviewResult{Policy: TeamLoopReviewPolicy, Findings: []TeamLoopFinding{}}
	if workflow == teamLoopMaintenanceWorkflow {
		result.AttemptCoverage = "maintenance_failure_receipts_only"
	}
	if owner == "" || project == "" || workflow == "" || len(observations) > 128 {
		return result, errors.New("bounded owned workflow observations required")
	}
	rows := append([]TeamLoopObservation(nil), observations...)
	events := map[string]TeamLoopObservation{}
	for _, row := range rows {
		if row.EventID == "" || row.ParentStage == "" || row.Node == "" || row.AttemptID == "" || row.Action == "" || row.OccurredAt <= 0 || row.NodeOrdinal < 0 || row.NodeOrdinal > 10000 || len(row.EvidenceRefs) == 0 || len(row.EvidenceRefs) > 20 {
			return result, errors.New("loop observation identity or evidence missing")
		}
		if row.Outcome != "failed" && row.Outcome != "blocked" && row.Outcome != "passed" && row.Outcome != "unknown" {
			return result, errors.New("unknown loop observation outcome")
		}
		if row.InputIdentityStatus != "" && row.InputIdentityStatus != "unverified" {
			return result, errors.New("invalid input identity status")
		}
		if len(row.RelevantInputDigest) != 64 || strings.Trim(row.RelevantInputDigest, "0123456789abcdef") != "" {
			return result, errors.New("relevant input digest required; version is not input identity")
		}
		if row.Outcome == "failed" && row.FailureCode == "" {
			return result, errors.New("actual failure requires its original reason")
		}
		for _, ref := range row.EvidenceRefs {
			if strings.TrimSpace(ref) == "" || len(ref) > 2048 {
				return result, errors.New("invalid loop evidence reference")
			}
		}
		if prior, exists := events[row.EventID]; exists {
			left, err := common.Marshal(prior)
			if err != nil {
				return result, err
			}
			right, err := common.Marshal(row)
			if err != nil || string(left) != string(right) {
				return result, errors.New("same observation event has conflicting content")
			}
			continue
		}
		events[row.EventID] = row
	}
	rows = rows[:0]
	for _, row := range events {
		// A maintenance wrapper can fail while the underlying operation is
		// still unverified or legitimately waiting. Keep the immutable source
		// record and reason; normalize only this trusted diagnostic view.
		if workflow == teamLoopMaintenanceWorkflow && row.Outcome == "failed" {
			switch row.FailureCode {
			case "team_git_remote_verification_pending", "team_git_push_not_verified", "team_archive_receipt_read_pending", "team_archive_partition_completion_receipt_pending", "team_record_git_receipt_pending":
				row.Outcome = "unknown"
			case "team_archive_busy", "team_execution_archive_busy", "team_execution_archive_not_due", "team_execution_index_busy", "team_execution_index_not_due", "team_execution_git_busy", "team_execution_git_not_due", "team_record_git_busy", "team_record_git_not_due", "team_record_lookup_busy", "team_record_lookup_not_due", "team_fact_current_busy", "team_fact_copy_busy", "team_blob_restore_busy", "team_blob_lease_busy", "team_git_inventory_page_pending", "team_record_git_not_verified", "team_execution_git_not_verified", "team_record_git_execution_pending", "team_execution_archive_original_pending", "team_execution_archive_metadata_pending", "team_fact_original_preparation_pending":
				row.Outcome = "blocked"
			}
			if row.Outcome != "failed" {
				result.OutcomeCorrections++
			}
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].OccurredAt != rows[j].OccurredAt {
			return rows[i].OccurredAt < rows[j].OccurredAt
		}
		return rows[i].EventID < rows[j].EventID
	})
	raw, err := common.Marshal(rows)
	if err != nil {
		return result, err
	}
	result.InputDigest, result.ObservationCount = TeamBytesDigest(raw), len(rows)
	stages := map[string][]TeamLoopObservation{}
	for _, row := range rows {
		if row.Outcome == "unknown" {
			result.UnknownCount++
			continue
		}
		if row.Outcome == "blocked" {
			result.BlockedCount++
			continue // A propagated stop is not another actual failed attempt.
		}
		stages[row.ParentStage] = append(stages[row.ParentStage], row)
	}
	for stage, all := range stages {
		// Keep one first actual failure per physical attempt; propagated wrapper
		// failures must not manufacture a concentration within a single run.
		first := map[string]TeamLoopObservation{}
		for _, row := range all {
			prior, exists := first[row.AttemptID]
			if !exists || prior.Outcome != "failed" {
				first[row.AttemptID] = row
			}
		}
		attempts := []TeamLoopObservation{}
		for _, row := range first {
			attempts = append(attempts, row)
		}
		sort.Slice(attempts, func(i, j int) bool {
			if attempts[i].OccurredAt != attempts[j].OccurredAt {
				return attempts[i].OccurredAt < attempts[j].OccurredAt
			}
			return attempts[i].EventID < attempts[j].EventID
		})
		window := []TeamLoopObservation{}
		for i := len(attempts) - 1; i >= 0 && len(window) < 5; i-- {
			window = append(window, attempts[i])
		}
		byNode := map[string][]TeamLoopObservation{}
		byInput := map[string][]TeamLoopObservation{}
		for _, row := range window {
			if row.Outcome != "failed" {
				continue
			}
			result.ActualFailureCount++
			byNode[row.Node] = append(byNode[row.Node], row)
			key := teamScopeKey(row.Node, row.Action, row.FailureCode, row.RelevantInputDigest)
			if row.InputIdentityStatus != "unverified" {
				byInput[key] = append(byInput[key], row)
			}
		}
		for node, failures := range byNode {
			if len(failures) >= 2 {
				result.Findings = append(result.Findings, newTeamLoopFinding(owner, project, workflow, stage, node, "repeated_node_failure", failures,
					"Review the parent-stage constraints and actual consumer before another attempt; preserve the original resume point."))
			}
		}
		for _, failures := range byInput {
			if len(failures) >= 2 {
				result.Findings = append(result.Findings, newTeamLoopFinding(owner, project, workflow, stage, failures[0].Node, "unchanged_failed_action_repeated", failures,
					"Do not reschedule the identical failed maintenance action without a relevant repair or discriminating evidence; continue independent work."))
			}
		}
		for _, center := range window {
			// Missing successful attempts make this a failure sample, not a
			// complete last-five-attempt window. Do not invent concentration.
			if workflow == teamLoopMaintenanceWorkflow {
				break
			}
			nearby := []TeamLoopObservation{}
			for _, row := range window {
				if row.Outcome == "failed" && row.NodeOrdinal >= center.NodeOrdinal-1 && row.NodeOrdinal <= center.NodeOrdinal+1 {
					nearby = append(nearby, row)
				}
			}
			if len(nearby) >= 3 {
				result.Findings = append(result.Findings, newTeamLoopFinding(owner, project, workflow, stage, "adjacent-node-cluster", "adjacent_failure_concentration", nearby,
					"Inspect higher-level dependency, acceptance and recovery conflicts across these fixed nodes; do not restart the parent workflow."))
				break
			}
		}
	}
	merged := map[string]TeamLoopFinding{}
	for _, finding := range result.Findings {
		if prior, exists := merged[finding.ID]; exists {
			refs, attempts := map[string]bool{}, map[string]bool{}
			for _, ref := range append(prior.EvidenceRefs, finding.EvidenceRefs...) {
				refs[ref] = true
			}
			for _, attempt := range append(prior.AttemptIDs, finding.AttemptIDs...) {
				attempts[attempt] = true
			}
			finding.EvidenceRefs, finding.AttemptIDs = nil, nil
			for ref := range refs {
				finding.EvidenceRefs = append(finding.EvidenceRefs, ref)
			}
			for attempt := range attempts {
				finding.AttemptIDs = append(finding.AttemptIDs, attempt)
			}
			sort.Strings(finding.EvidenceRefs)
			sort.Strings(finding.AttemptIDs)
		}
		merged[finding.ID] = finding
	}
	result.Findings = result.Findings[:0]
	for _, finding := range merged {
		if workflow == teamLoopMaintenanceWorkflow {
			finding.NextAction = "Historical failure candidates only: verify successful and unknown attempts in the same time window before judging current frequency; reconcile pending outcomes without replaying business work."
		}
		result.Findings = append(result.Findings, finding)
	}
	sort.Slice(result.Findings, func(i, j int) bool { return result.Findings[i].ID < result.Findings[j].ID })
	return result, nil
}

func newTeamLoopFinding(owner, project, workflow, stage, node, code string, rows []TeamLoopObservation, action string) TeamLoopFinding {
	finding := TeamLoopFinding{ID: teamScopeKey(TeamLoopReviewPolicy, owner, project, workflow, stage, node, code),
		ParentStage: stage, Node: node, Code: code, State: "diagnosis_required", NextAction: action, AuthorityEffect: "none"}
	refs, attempts := map[string]bool{}, map[string]bool{}
	for _, row := range rows {
		attempts[row.AttemptID] = true
		for _, ref := range row.EvidenceRefs {
			refs[ref] = true
		}
	}
	for ref := range refs {
		finding.EvidenceRefs = append(finding.EvidenceRefs, ref)
	}
	for attempt := range attempts {
		finding.AttemptIDs = append(finding.AttemptIDs, attempt)
	}
	sort.Strings(finding.EvidenceRefs)
	sort.Strings(finding.AttemptIDs)
	return finding
}
