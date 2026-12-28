package service

import (
	"context"
	"encoding/hex"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

// Status describes observation only; State remains the actual issue state.
// Missing metadata is explicit and never turns a recorded tool result into a
// failed operation. Infrastructure/evidence errors are separately retryable by
// the caller without re-executing the already journaled tool.
type TeamIssueToolObservation struct {
	IssueID           string   `json:"issue_id,omitempty"`
	AcceptanceVersion string   `json:"acceptance_version,omitempty"`
	State             string   `json:"state"`
	Status            string   `json:"status"` // registered, attempt_recorded, not_eligible
	Reason            string   `json:"reason,omitempty"`
	MissingFields     []string `json:"missing_fields,omitempty"`
}

type TeamProjectIssueProjection struct {
	IssueID                            string `json:"issue_id"`
	FaultFingerprint                   string `json:"fault_fingerprint"`
	AcceptanceVersion                  string `json:"acceptance_version"`
	State                              string `json:"state"`
	Version                            int64  `json:"version"`
	InitialInputSnapshotID             string `json:"initial_input_snapshot_id"`
	SourceTaskID                       string `json:"source_task_id"`
	EvidenceRef                        string `json:"evidence_ref"`
	EvidenceDigest                     string `json:"evidence_digest"`
	LastEscalationEvidenceDigest       string `json:"last_escalation_evidence_digest,omitempty"`
	EvidenceChangedSinceLastEscalation bool   `json:"evidence_changed_since_last_escalation"`
	ValidFailedAttempts                int    `json:"valid_failed_attempts"`
	EffectiveSeconds                   int64  `json:"effective_seconds"`
	RecentNoProgressRounds             int    `json:"recent_no_progress_rounds"`
	CurrentReproductionFailing         bool   `json:"current_reproduction_failing"`
	LatestCodeVersion                  string `json:"latest_code_version,omitempty"`
	LatestHypothesis                   string `json:"latest_hypothesis,omitempty"`
	LatestActionRef                    string `json:"latest_action_ref,omitempty"`
	LatestResultRef                    string `json:"latest_result_ref,omitempty"`
	LatestEnvironmentBlocked           bool   `json:"latest_environment_blocked"`
	ActiveEscalationID                 string `json:"active_escalation_id,omitempty"`
	EscalationEpoch                    int64  `json:"escalation_epoch"`
}

// ObserveTeamIssueToolResult is called after RecordToolResult succeeds. It only
// reads that persisted outcome; this API cannot supply replacement tool facts.
// A fault fingerprint comes from the trusted journal producer's stable failure
// signature, never from a task name, run ID, code revision or model description.
func (s TeamRunService) ObserveTeamIssueToolResult(ctx context.Context, owner TeamOwner, operationID string) (*TeamIssueToolObservation, error) {
	observation := &TeamIssueToolObservation{State: "not_eligible", Status: "not_eligible"}
	op, run, facts, annotated, err := s.readObservedIssueOperation(ctx, owner, operationID)
	if err != nil {
		return observation, err
	}
	if op.State != "completed" && op.State != "failed" {
		observation.Reason = "operation_not_terminal"
		return observation, nil
	}
	if !annotated {
		observation.Reason = "issue_metadata_missing"
		observation.MissingFields = []string{"fault_fingerprint_or_issue_id"}
		return observation, nil
	}
	var action model.TeamToolOperation
	var actionFacts TeamExpertToolJournal
	var actionRun *model.TeamRun
	if facts.ActionOperationID != "" {
		var actionAnnotated bool
		action, actionRun, actionFacts, actionAnnotated, err = s.readObservedIssueOperation(ctx, owner, facts.ActionOperationID)
		if err != nil {
			return observation, err
		}
		if actionRun.ProjectID != run.ProjectID {
			return observation, teamProtocolError("team_issue_evidence_invalid", 409, "action and result belong to different projects")
		}
		if action.State != "completed" || !actionAnnotated {
			observation.Reason = "action_not_eligible"
			return observation, nil
		}
	}
	issueID := facts.IssueID
	if actionFacts.IssueID != "" {
		if issueID != "" && issueID != actionFacts.IssueID {
			return observation, teamProtocolError("team_issue_evidence_invalid", 409, "result cannot reassign an existing action to another issue")
		}
		issueID = actionFacts.IssueID
	}
	var issue *model.TeamIssue
	if issueID != "" {
		issue, err = s.ReadIssue(ctx, owner, issueID)
		if err != nil {
			return observation, err
		}
		if issue.ProjectID != run.ProjectID {
			return observation, teamProtocolError("team_issue_evidence_invalid", 409, "tool result belongs to another issue project")
		}
		observation.IssueID, observation.AcceptanceVersion, observation.State = issue.ID, issue.AcceptanceVersion, issue.State
		if facts.FaultFingerprint != "" && facts.FaultFingerprint != issue.FaultFingerprint || actionFacts.FaultFingerprint != "" && actionFacts.FaultFingerprint != issue.FaultFingerprint {
			return observation, teamProtocolError("team_issue_fingerprint_conflict", 409, "an existing issue keeps its stable fault fingerprint")
		}
	} else {
		if facts.FaultFingerprint == "" {
			observation.Reason, observation.MissingFields = "issue_metadata_missing", []string{"fault_fingerprint_or_issue_id"}
			return observation, nil
		}
		if facts.TestOutcome != "fail" || facts.EnvironmentBlocked {
			observation.Reason = "actual_failure_required"
			return observation, nil
		}
		fingerprint, e := hex.DecodeString(facts.FaultFingerprint)
		if e != nil || len(fingerprint) != 32 || strings.ToLower(facts.FaultFingerprint) != facts.FaultFingerprint {
			observation.Reason = "stable_fault_fingerprint_required"
			observation.MissingFields = []string{"fault_fingerprint"}
			return observation, nil
		}
		var task model.TeamTask
		if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", op.TaskID, run.ID).First(&task).Error; err != nil {
			return observation, err
		}
		baseline, e := teamIssueAcceptanceVersion(task)
		if e != nil {
			return observation, e
		}
		if facts.AcceptanceVersion != "" && facts.AcceptanceVersion != baseline {
			return observation, teamProtocolError("team_issue_baseline_conflict", 409, "journal acceptance differs from the actual source task")
		}
		issue, err = s.OpenIssue(ctx, owner, TeamIssueOpenInput{RunID: run.ID, TaskID: op.TaskID, FaultFingerprint: facts.FaultFingerprint, EvidenceOperationID: op.ID})
		if err != nil {
			return observation, err
		}
		observation.IssueID, observation.AcceptanceVersion, observation.State, observation.Status = issue.ID, issue.AcceptanceVersion, issue.State, "registered"
		if issue.State != "open" {
			observation.Status, observation.Reason = "not_eligible", "issue_not_open"
		}
		return observation, nil
	}
	if issue.State != "open" {
		observation.Reason = "issue_not_open"
		return observation, nil
	}
	for _, field := range []struct{ name, value string }{{"issue_id", facts.IssueID}, {"acceptance_version", facts.AcceptanceVersion}, {"action_operation_id", facts.ActionOperationID}, {"code_version", facts.CodeVersion}} {
		if field.value == "" {
			observation.MissingFields = append(observation.MissingFields, field.name)
		}
	}
	if len(observation.MissingFields) != 0 {
		observation.Reason = "verification_metadata_missing"
		return observation, nil
	}
	if facts.AcceptanceVersion != issue.AcceptanceVersion {
		return observation, teamProtocolError("team_issue_baseline_conflict", 409, "verification does not match the issue acceptance baseline")
	}
	for _, field := range []struct{ name, value string }{{"action.issue_id", actionFacts.IssueID}, {"action.acceptance_version", actionFacts.AcceptanceVersion}, {"action.action_kind", actionFacts.ActionKind}, {"action.hypothesis", actionFacts.Hypothesis}, {"action.code_version", actionFacts.CodeVersion}} {
		if field.value == "" {
			observation.MissingFields = append(observation.MissingFields, field.name)
		}
	}
	if actionFacts.ActionKind == "repair" && facts.TestOutcome != "fail" && facts.TestOutcome != "pass" {
		observation.MissingFields = append(observation.MissingFields, "test_outcome")
	}
	if len(observation.MissingFields) != 0 {
		observation.Reason = "action_metadata_missing"
		return observation, nil
	}
	if actionFacts.ActionKind != "repair" && actionFacts.ActionKind != "diagnosis" {
		observation.Reason = "action_kind_not_eligible"
		return observation, nil
	}
	if _, err = s.RecordIssueAttempt(ctx, owner, TeamIssueAttemptInput{IssueID: issue.ID, ActionOperationID: action.ID, ResultOperationID: op.ID}); err != nil {
		return observation, err
	}
	observation.Status = "attempt_recorded"
	return observation, nil
}

func (s TeamRunService) readObservedIssueOperation(ctx context.Context, owner TeamOwner, id string) (model.TeamToolOperation, *model.TeamRun, TeamExpertToolJournal, bool, error) {
	var op model.TeamToolOperation
	var facts TeamExpertToolJournal
	if err := s.DB.WithContext(ctx).Where("id = ?", id).First(&op).Error; err != nil {
		return op, nil, facts, false, err
	}
	run, err := s.Read(ctx, owner, op.RunID)
	if err != nil {
		return op, nil, facts, false, err
	}
	if op.State != "completed" && op.State != "failed" {
		return op, run, facts, false, nil
	}
	digest, err := TeamJSONDigest([]byte(op.ResultJSON))
	if err != nil || digest != op.ResultDigest {
		return op, run, facts, false, teamProtocolError("team_issue_evidence_invalid", 409, "persisted tool result digest does not match")
	}
	if common.Unmarshal([]byte(op.ResultJSON), &facts) != nil {
		return op, run, facts, false, nil
	}
	annotated := facts.IssueID != "" || facts.FaultFingerprint != "" || facts.ActionOperationID != ""
	return op, run, facts, annotated, nil
}

// ProjectIssueProjection supplies planner references and verified progress,
// not an authorization to call the expert. The claim policy still rechecks
// actual evidence, current inputs, model availability, quote and budget.
func (s TeamRunService) ProjectIssueProjection(ctx context.Context, owner TeamOwner, runID string) ([]TeamProjectIssueProjection, error) {
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	var issues []model.TeamIssue
	if err = s.DB.WithContext(ctx).Where("owner_key = ? AND project_id = ? AND state = ?", run.OwnerKey, run.ProjectID, "open").Order("created_at, id").Find(&issues).Error; err != nil {
		return nil, err
	}
	result := make([]TeamProjectIssueProjection, 0, len(issues))
	for _, issue := range issues {
		input, e := s.ReadExpertIssueInput(ctx, owner, issue.ID)
		if e != nil {
			return nil, e
		}
		var evidence struct {
			Attempts   []model.TeamIssueAttempt `json:"attempts"`
			Operations []struct {
				Ref     string `json:"ref"`
				Journal string `json:"journal"`
			} `json:"operations"`
		}
		if e = common.Unmarshal([]byte(input.Body), &evidence); e != nil {
			return nil, e
		}
		projection := TeamProjectIssueProjection{IssueID: issue.ID, FaultFingerprint: issue.FaultFingerprint, AcceptanceVersion: issue.AcceptanceVersion, State: issue.State, Version: issue.Version, InitialInputSnapshotID: issue.InitialInputSnapshotID, SourceTaskID: issue.InitialTaskID, EvidenceRef: input.Source, EvidenceDigest: input.Version, ActiveEscalationID: issue.ActiveEscalationID, EscalationEpoch: issue.EscalationEpoch}
		projection.LastEscalationEvidenceDigest = issue.LatestEvidenceDigest
		projection.EvidenceChangedSinceLastEscalation = input.Version != issue.LatestEvidenceDigest
		for _, operation := range evidence.Operations {
			if operation.Ref == "operation:"+issue.InitialEvidenceID {
				var facts TeamExpertToolJournal
				if e = common.Unmarshal([]byte(operation.Journal), &facts); e != nil {
					return nil, e
				}
				projection.CurrentReproductionFailing = facts.TestOutcome == "fail" && !facts.EnvironmentBlocked
			}
		}
		for _, attempt := range evidence.Attempts {
			projection.SourceTaskID, projection.LatestCodeVersion, projection.LatestHypothesis = attempt.TaskID, attempt.CodeVersion, string(attempt.Hypothesis)
			projection.LatestActionRef, projection.LatestResultRef = "operation:"+attempt.ActionOperationID, "operation:"+attempt.ResultOperationID
			projection.LatestEnvironmentBlocked = attempt.EnvironmentBlocked
			if attempt.AcceptanceVersion != issue.AcceptanceVersion || attempt.EnvironmentBlocked || attempt.Kind != "repair" && attempt.Kind != "diagnosis" {
				continue
			}
			if attempt.EffectiveMilliseconds < 0 || attempt.EffectiveMilliseconds/1000 > math.MaxInt64-projection.EffectiveSeconds {
				return nil, teamProtocolError("team_issue_evidence_invalid", 409, "persisted issue duration is invalid")
			}
			projection.EffectiveSeconds += attempt.EffectiveMilliseconds / 1000
			if attempt.Kind == "repair" {
				projection.CurrentReproductionFailing = attempt.ResultState == "failed"
				if projection.CurrentReproductionFailing {
					projection.ValidFailedAttempts++
				}
			}
			var progress []string
			if e = common.Unmarshal([]byte(attempt.ProgressJSON), &progress); e != nil {
				return nil, e
			}
			if len(progress) == 0 {
				projection.RecentNoProgressRounds++
			} else {
				projection.RecentNoProgressRounds = 0
			}
		}
		var current model.TeamIssue
		if e = s.DB.WithContext(ctx).Select("id, version, state").Where("id = ? AND owner_key = ? AND project_id = ?", issue.ID, run.OwnerKey, run.ProjectID).First(&current).Error; e != nil {
			return nil, e
		}
		if current.Version != issue.Version || current.State != issue.State {
			return nil, teamProtocolError("team_issue_conflict", 409, "issue evidence changed while preparing the planner projection")
		}
		result = append(result, projection)
	}
	body, err := common.Marshal(result)
	if err != nil {
		return nil, err
	}
	if len(body) > dto.TeamContextByteBudget {
		return nil, teamProtocolError("team_issue_projection_too_large", 409, "complete open issue projection exceeds the planner input budget")
	}
	return result, nil
}
