package service

import (
	"encoding/json"
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"strings"
)

type teamTaskResultReviewInput struct {
	EpisodeID          string                   `json:"episode_id"`
	TaskID             string                   `json:"task_id"`
	Policy             string                   `json:"policy"`
	ResultAnchor       string                   `json:"result_anchor"`
	StartedAt          int64                    `json:"started_at"`
	DetectedAt         int64                    `json:"detected_at"`
	NeighborhoodDigest string                   `json:"neighborhood_digest"`
	Neighborhood       []teamTaskReviewNeighbor `json:"neighborhood"`
}
type teamTaskResultReviewDecision struct {
	EpisodeID          string                             `json:"episode_id"`
	NeighborhoodDigest string                             `json:"neighborhood_digest"`
	Tasks              []teamTaskResultReviewTaskDecision `json:"tasks"`
}
type teamTaskResultReviewTaskDecision struct {
	TaskID       string   `json:"task_id"`
	Decision     string   `json:"decision"`
	Reason       string   `json:"reason"`
	NextAction   string   `json:"next_action"`
	EvidenceRefs []string `json:"evidence_refs"`
}
type teamTaskResultReviewDispositionInput struct {
	EpisodeID      string          `json:"episode_id"`
	DecisionRef    string          `json:"decision_ref"`
	DecisionDigest string          `json:"decision_digest"`
	Decision       json.RawMessage `json:"decision"`
}
type teamTaskResultReviewDisposition struct {
	EpisodeID      string `json:"episode_id"`
	DecisionRef    string `json:"decision_ref"`
	DecisionDigest string `json:"decision_digest"`
	Disposition    string `json:"disposition"`
	Reason         string `json:"reason"`
	NextAction     string `json:"next_action"`
}
type teamAssistantTaskReviewEvaluation struct {
	dto.TeamAssistantFlowEvaluation
	LoopDispositions       []teamLoopAssistantDisposition    `json:"loop_dispositions,omitempty"`
	LoopFollowups          []teamLoopFollowupDecision        `json:"loop_followups,omitempty"`
	TaskResultDispositions []teamTaskResultReviewDisposition `json:"task_result_dispositions,omitempty"`
}

// Only newly constructed reports use this policy. Previously frozen attempts
// retain their old bytes and pending reservation; no old report is relabeled.
func freezeTeamTaskResultReviews(tx *gorm.DB, run model.TeamRun, input *teamPatrolCompleteInput) error {
	if !tx.Migrator().HasTable(&model.TeamTaskResultReviewEpisode{}) {
		return nil
	}
	input.TaskResultReviewPolicy = teamTaskResultReviewPolicy
	var rows []model.TeamTaskResultReviewEpisode
	if err := tx.Where("owner_key = ? AND project_id = ? AND run_id = ? AND active_slot IS NOT NULL AND (report_id = ? OR report_id = ?) AND decision_ref = ? AND reason_code <> ?", run.OwnerKey, run.ProjectID, run.ID, "", input.ReportID, "", "expert_self_timeout_no_recursion").Order("detected_at,id").Limit(8).Find(&rows).Error; err != nil {
		return err
	}
	for _, e := range rows {
		var neighbors []teamTaskReviewNeighbor
		if common.DecodeJsonStrict([]byte(e.NeighborhoodJSON), &neighbors) != nil || TeamBytesDigest([]byte(e.NeighborhoodJSON)) != e.NeighborhoodDigest {
			return errors.New("task review neighborhood integrity mismatch")
		}
		input.TaskResultReviews = append(input.TaskResultReviews, teamTaskResultReviewInput{EpisodeID: e.ID, TaskID: e.TaskID, Policy: e.PolicyVersion, ResultAnchor: e.ResultAnchor, StartedAt: e.StartedAt, DetectedAt: e.DetectedAt, NeighborhoodDigest: e.NeighborhoodDigest, Neighborhood: neighbors})
	}
	rows = nil
	if err := tx.Where("owner_key = ? AND project_id = ? AND run_id = ? AND active_slot IS NOT NULL AND decision_ref <> '' AND assistant_disposition_ref = ?", run.OwnerKey, run.ProjectID, run.ID, "").Order("detected_at,id").Limit(8).Find(&rows).Error; err != nil {
		return err
	}
	for _, e := range rows {
		input.TaskResultDispositions = append(input.TaskResultDispositions, teamTaskResultReviewDispositionInput{EpisodeID: e.ID, DecisionRef: e.DecisionRef, DecisionDigest: TeamBytesDigest([]byte(e.DecisionJSON)), Decision: json.RawMessage(e.DecisionJSON)})
	}
	return nil
}

func linkTeamTaskResultReviews(tx *gorm.DB, report model.TeamGoalPatrolReport) error {
	var input teamPatrolCompleteInput
	if common.DecodeJsonStrict([]byte(report.ExpertInputJSON), &input) != nil {
		return errors.New("task review frozen input invalid")
	}
	for _, e := range input.TaskResultReviews {
		changed := tx.Model(&model.TeamTaskResultReviewEpisode{}).Where("id = ? AND owner_key = ? AND project_id = ? AND run_id = ? AND (report_id = ? OR report_id = ?) AND decision_ref = ? AND active_slot IS NOT NULL AND neighborhood_digest = ?", e.EpisodeID, report.OwnerKey, report.ProjectID, report.RunID, "", report.ID, "", e.NeighborhoodDigest).Updates(map[string]any{"report_id": report.ID, "expert_task_id": report.ExpertScheduledTaskID, "state": "reserved", "reason_code": "awaiting_original_flow_execution", "updated_at": report.WindowEnd, "revision": gorm.Expr("revision + 1")})
		if changed.Error != nil {
			return changed.Error
		}
		if changed.RowsAffected != 1 {
			return errors.New("task review reservation conflict")
		}
	}
	return nil
}

func validateTeamTaskResultReviewDecisions(input teamPatrolCompleteInput, decisions []teamTaskResultReviewDecision) error {
	invalid := teamProtocolError("team_task_review_incomplete", 422, "review must cover the exact frozen current task and neighbors")
	if len(decisions) != len(input.TaskResultReviews) {
		return invalid
	}
	byID := map[string]teamTaskResultReviewInput{}
	for _, r := range input.TaskResultReviews {
		byID[r.EpisodeID] = r
	}
	seen := map[string]bool{}
	for _, d := range decisions {
		r, ok := byID[d.EpisodeID]
		if !ok || seen[d.EpisodeID] || r.Policy != teamTaskResultReviewPolicy || d.NeighborhoodDigest != r.NeighborhoodDigest || len(d.Tasks) != len(r.Neighborhood) {
			return invalid
		}
		seen[d.EpisodeID] = true
		want := map[string]bool{}
		for _, n := range r.Neighborhood {
			want[n.TaskID] = true
		}
		for _, t := range d.Tasks {
			if !want[t.TaskID] || t.Decision != "split_recommended" && t.Decision != "keep_scope" && t.Decision != "evidence_insufficient" || strings.TrimSpace(t.Reason) == "" || strings.TrimSpace(t.NextAction) == "" || len(t.Reason) > 8192 || len(t.NextAction) > 8192 || len(t.EvidenceRefs) == 0 || len(t.EvidenceRefs) > 16 {
				return invalid
			}
			delete(want, t.TaskID)
			for _, ref := range t.EvidenceRefs {
				if ref != "goal-patrol:"+input.ReportID {
					return invalid
				}
			}
		}
	}
	return nil
}

func recordTeamTaskResultReviewDecisions(tx *gorm.DB, run model.TeamRun, report model.TeamGoalPatrolReport, taskID, stepID, resultDigest string, decisions []teamTaskResultReviewDecision, now int64) error {
	var input teamPatrolCompleteInput
	if common.DecodeJsonStrict([]byte(report.ExpertInputJSON), &input) != nil {
		return errors.New("task review input invalid")
	}
	if err := validateTeamTaskResultReviewDecisions(input, decisions); err != nil {
		return err
	}
	for _, d := range decisions {
		body, err := common.Marshal(map[string]any{"schema": teamTaskResultReviewPolicy, "decision": d, "expert_task_id": taskID, "model_step_id": stepID, "result_digest": resultDigest, "report_id": report.ID})
		if err != nil {
			return err
		}
		ref := "role-result:" + stepID + ":" + resultDigest
		var e model.TeamTaskResultReviewEpisode
		if err = tx.Where("id = ? AND owner_key = ? AND project_id = ? AND run_id = ? AND report_id = ?", d.EpisodeID, run.OwnerKey, run.ProjectID, run.ID, report.ID).First(&e).Error; err != nil {
			return err
		}
		if e.DecisionRef != "" {
			if e.DecisionRef != ref || string(e.DecisionJSON) != string(body) {
				return errors.New("task review result conflict")
			}
			continue
		}
		// Preserve the active slot: an expert opinion is not business progress.
		state, reason := "reviewed", "assistant_disposition_pending"
		if e.ActiveSlot == nil {
			state, reason = e.State, e.ReasonCode
		}
		if err = tx.Model(&e).Updates(map[string]any{"decision_ref": ref, "decision_json": model.TeamDocument(body), "expert_task_id": taskID, "state": state, "reason_code": reason, "updated_at": now, "revision": gorm.Expr("revision + 1")}).Error; err != nil {
			return err
		}
	}
	return nil
}

func validateTeamTaskResultDispositions(input teamPatrolCompleteInput, dispositions []teamTaskResultReviewDisposition) error {
	invalid := teamProtocolError("team_task_review_disposition_invalid", 422, "assistant disposition must cite the frozen actual expert decision")
	if len(dispositions) != len(input.TaskResultDispositions) {
		return invalid
	}
	want := map[string]teamTaskResultReviewDispositionInput{}
	for _, d := range input.TaskResultDispositions {
		want[d.EpisodeID] = d
	}
	for _, d := range dispositions {
		source, ok := want[d.EpisodeID]
		if !ok || d.DecisionRef != source.DecisionRef || d.DecisionDigest != source.DecisionDigest || d.Disposition != "adopt" && d.Disposition != "reject" && d.Disposition != "defer" || strings.TrimSpace(d.Reason) == "" || strings.TrimSpace(d.NextAction) == "" || len(d.Reason) > 8192 || len(d.NextAction) > 8192 {
			return invalid
		}
		delete(want, d.EpisodeID)
	}
	return nil
}

func recordTeamTaskReviewFlowResult(tx *gorm.DB, source *teamFlowResultSource, result dto.TeamRoleResult, submission model.TeamRoleSubmission, now int64) error {
	if source.Check.Kind == TeamExpertFlowCheck {
		evaluation, err := decodeTeamPatrolRoleEvaluation(source.Task, result)
		if err != nil {
			return err
		}
		run := model.TeamRun{ID: source.Check.CanonicalRootID, OwnerKey: source.Check.OwnerKey, ProjectID: source.Check.ProjectID}
		if err = recordTeamTaskResultReviewDecisions(tx, run, source.Report, source.Task.ID, source.Step.ID, submission.ResultDigest, evaluation.TaskResultReviews, now); err != nil {
			return err
		}
		return recordTeamLoopPatrolResults(tx, run, source.Report, "role-result:"+source.Step.ID+":"+submission.ResultDigest, evaluation.LoopReviews, nil, true, now)
	}
	var evaluation teamAssistantTaskReviewEvaluation
	var input teamPatrolCompleteInput
	if common.DecodeJsonStrict([]byte(result.Decisions[0]), &evaluation) != nil || common.DecodeJsonStrict([]byte(source.Report.ExpertInputJSON), &input) != nil {
		return errors.New("task review assistant input invalid")
	}
	if err := validateTeamTaskResultDispositions(input, evaluation.TaskResultDispositions); err != nil {
		return err
	}
	if err := recordTeamLoopPatrolResults(tx, model.TeamRun{ID: source.Check.CanonicalRootID, OwnerKey: source.Check.OwnerKey, ProjectID: source.Check.ProjectID}, source.Report, "role-submission:"+submission.ID, nil, evaluation.LoopDispositions, false, now); err != nil {
		return err
	}
	if err := recordTeamLoopFollowups(tx, source.Report, "role-submission:"+submission.ID, evaluation.LoopFollowups, now); err != nil {
		return err
	}
	for _, d := range evaluation.TaskResultDispositions {
		body, err := common.Marshal(map[string]any{"schema": teamTaskResultReviewPolicy, "disposition": d, "assistant_task_id": source.Task.ID, "model_step_id": source.Step.ID, "submission_id": submission.ID, "result_digest": submission.ResultDigest, "implementation_verified": false})
		if err != nil {
			return err
		}
		var e model.TeamTaskResultReviewEpisode
		if err = tx.Where("id = ? AND owner_key = ? AND project_id = ? AND run_id = ?", d.EpisodeID, source.Check.OwnerKey, source.Check.ProjectID, source.Check.CanonicalRootID).First(&e).Error; err != nil {
			return err
		}
		if e.DecisionRef != d.DecisionRef || TeamBytesDigest([]byte(e.DecisionJSON)) != d.DecisionDigest {
			return errors.New("task review decision changed")
		}
		if e.AssistantDispositionRef != "" {
			continue
		}
		state, reason := "assistant_disposition_recorded", "implementation_verification_pending"
		if e.ActiveSlot == nil {
			state, reason = e.State, e.ReasonCode
		}
		if err = tx.Model(&e).Updates(map[string]any{"assistant_disposition_ref": "role-submission:" + submission.ID, "assistant_disposition_json": model.TeamDocument(body), "state": state, "reason_code": reason, "updated_at": now, "revision": gorm.Expr("revision + 1")}).Error; err != nil {
			return err
		}
	}
	return nil
}

const teamTaskResultReviewInstruction = `team-task-no-result-review/v1: Review each frozen task_result_reviews episode, its current task and every frozen neighbor (at most five). Decide independently per task split_recommended, keep_scope or evidence_insufficient, with reason, next_action and evidence_refs=[the actual goal-patrol input source]. Return task_result_reviews in the sole typed evaluation decision: [{episode_id,neighborhood_digest,tasks:[{task_id,decision,reason,next_action,evidence_refs}]}]. Never force splitting simply because six hours elapsed. Check nearby dependency/acceptance/authority conflicts. A review is not a fix and never resets original task lineage, result anchor, clock, authorization or budget. Do not recursively request an expert to review a stalled expert. This task-level policy supersedes older five-hour forced decomposition instructions for newly frozen inputs only.`

const teamTaskResultDispositionInstruction = `For every frozen task_result_dispositions entry return task_result_dispositions in the sole assistant evaluation: [{episode_id,decision_ref,decision_digest,disposition:adopt|reject|defer,reason,next_action}]. Cite the exact expert decision. This records your actual judgment, not implemented splitting or a verified fix. Preserve the original parent/lineage, timing, budget and completed evidence; apply any adopted change through the existing authorized planning path and record its actual result separately.`
