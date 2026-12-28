package service

import (
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamPatrolExecutionContractPending = "awaiting_execution_contract"

// Called only in the admitted report's run-locked transaction. It creates no
// credentials and sends no model request. A reserved task lives only in the
// report until execution admission exists; it is not a mainline obligation.
func (s TeamRunService) produceTeamGoalPatrolTask(run *model.TeamRun, report *model.TeamGoalPatrolReport) error {
	if run.UserID <= 0 || run.AnswerUserID == "" || run.OwnerKey != teamScopeKey(run.UserID, run.AnswerUserID) {
		return nil // Legacy administrative reports are still displayed, not authorized.
	}
	if report.ExpertQueueState != "" {
		return nil
	}
	activity := ReadTeamPatrolActivity(s.DB, run.UserID, time.Now().Unix())
	if !activity.AllowModelReview {
		report.ExpertState, report.ExpertQueueState = "pending", activity.State
		return s.DB.Save(report).Error
	}
	stagnationDecomposition := report.StagnationDetected && report.StagnationEpisodeKey != "" && report.StagnationEpisodeKey == run.StagnationEpisodeKey
	// A later hourly report may observe the same stalled episode while the
	// original expert task is queued or already settled. Record that observation
	// without minting a second task; a changed evidence baseline creates a new
	// episode and is the only way to re-arm the escalation.
	if stagnationDecomposition && (run.StagnationEscalationState == "queued" || run.StagnationEscalationState == "completed") {
		report.ExpertState = "pending"
		report.ExpertQueueState = "stagnation_episode_already_handled"
		return s.DB.Save(report).Error
	}
	var taskReviewCount int64
	if s.DB.Migrator().HasTable(&model.TeamTaskResultReviewEpisode{}) {
		if err := s.DB.Model(&model.TeamTaskResultReviewEpisode{}).Where("owner_key = ? AND project_id = ? AND run_id = ? AND active_slot IS NOT NULL AND report_id = ? AND reason_code <> ?", run.OwnerKey, run.ProjectID, run.ID, "", "expert_self_timeout_no_recursion").Count(&taskReviewCount).Error; err != nil {
			return err
		}
	}
	if taskReviewCount == 0 && (run.WorkstreamKind == "intake" || run.ParentRunID != "" || run.CreatedAt <= 0 || report.WindowEnd-run.CreatedAt < int64(TeamGoalPatrolInterval.Seconds())) {
		return teamProtocolError("team_patrol_claim_conflict", 409, "patrol report does not authorize a task")
	}
	// A new hourly structural report must not mint another expert assignment
	// while a previous queued or unknown one still owns this run's patrol slot.
	if err := s.retireStaleTeamPatrolReservations(run); err != nil {
		return err
	}
	var previous []model.TeamGoalPatrolReport
	if err := s.DB.Where("owner_key = ? AND project_id = ? AND run_id = ? AND id <> ? AND expert_scheduled_task_id <> ''", run.OwnerKey, run.ProjectID, run.ID, report.ID).Find(&previous).Error; err != nil {
		return err
	}
	for _, root := range previous {
		effective, err := effectiveTeamPatrolReport(s.DB, root)
		if err != nil {
			return err
		}
		if effective.ExpertState != "completed" && effective.ExpertState != "failed" && effective.ExpertState != "canceled" {
			report.ExpertState, report.ExpertQueueState = "pending", "prior_patrol_pending"
			return s.DB.Save(report).Error
		}
	}
	body, gaps, err := buildTeamPatrolCompleteInput(s.DB, *run, report)
	if err != nil {
		return err
	}
	var config model.TeamExecutionConfig
	var snapshot model.TeamExecutionSnapshot
	var role model.TeamExecutionRole
	if len(gaps) == 0 {
		err = s.DB.Where("id = ? AND team_id = ? AND user_id = ?", run.ConfigSnapshotID, run.TeamID, run.UserID).First(&snapshot).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err != nil || snapshot.Digest != run.ConfigSnapshotDigest || TeamBytesDigest([]byte(snapshot.ConfigJSON)) != snapshot.Digest || common.DecodeJsonStrict([]byte(snapshot.ConfigJSON), &config) != nil || config.SchemaVersion != 1 || config.TeamID != run.TeamID || config.ExecutionConfigRevision != snapshot.ExecutionConfigRevision || config.TemplateRevision != snapshot.TemplateRevision {
			gaps = append(gaps, "trusted_expert_configuration_required")
		} else {
			for _, candidate := range config.Roles {
				if candidate.RoleKey == model.TeamRoleTechnicalExpert {
					role = candidate
				}
			}
			if role.RoleKey == "" || role.EffectiveModel == "" || role.ContractVersion != model.TeamRoleContractVersion {
				gaps = append(gaps, "frozen_technical_expert_role_required")
			}
		}
	}
	report.ExpertState = "pending"
	if len(gaps) > 0 {
		report.ExpertQueueState = "input_missing"
		for _, missing := range gaps {
			gap := TeamRegisteredGap{GapKey: "patrol:" + report.ID + ":" + TeamBytesDigest([]byte(missing))[:16], Kind: "input_missing", MissingItem: missing, Impact: "expert patrol requires complete accepted project inputs; ordinary work remains owned", ResolutionOwner: model.TeamRoleAssistant, Coordinator: model.TeamRoleAssistant, NextAction: "assistant supplies the missing document or context in a new accepted receipt", ResumeCondition: "a later admitted patrol has complete verified original/current inputs", State: "open", Evidence: []string{"goal-patrol:" + report.ID}}
			if err = registerTeamGap(s.DB, *run, model.TeamTask{AcceptanceOwner: model.TeamRoleAssistant}, gap, report.WindowEnd); err != nil {
				return err
			}
		}
		if err = s.DB.Save(report).Error; err != nil {
			return err
		}
		return appendTeamRunEvent(s.DB, run, "goal.patrol_inputs_missing", map[string]any{"report_id": report.ID, "gap_count": len(gaps), "resolution_owner": model.TeamRoleAssistant})
	}
	ref := "goal-patrol:" + report.ID
	taskKey := "patrol-" + report.ID
	goal := "Evaluate the original and current objectives, task boundaries, dispatch and the previous hour of work using the frozen patrol input; report good and bad findings to the assistant."
	acceptanceCriteria := []string{"evaluate goal alignment, task boundaries, recent progress and cost/quality risks without replacing implementation or declaring project completion"}
	escalationReason := ""
	var frozenInput teamPatrolCompleteInput
	if err := common.DecodeJsonStrict(body, &frozenInput); err != nil {
		return err
	}
	if frozenInput.TaskResultReviewPolicy == teamTaskResultReviewPolicy {
		stagnationDecomposition = false
	}
	if stagnationDecomposition {
		goal = "Perform a second decomposition of only the stalled parent task into 2 to 4 independently verifiable steps. Preserve the parent task ID, original elapsed time, budget, completed results and failure evidence; do not redispatch or replay any executed or uncertain operation."
		acceptanceCriteria = []string{
			"identify the stalled parent task and cite the durable last verified progress timestamp",
			"split only the unfinished parent work into 2 to 4 independently verifiable steps with an acceptance check for each",
			"preserve the parent ID, original elapsed time, budget, completed results and failure episode",
			"return the next bounded step and owner without replaying executed or uncertain tools",
		}
		escalationReason = "five_hour_verified_step_stagnation"
	}
	spec := dto.TeamPlannedTask{TaskKey: taskKey, RoleKey: model.TeamRoleTechnicalExpert, Purpose: teamGoalPatrolTask, Goal: goal, GoalAnchorDigest: run.GoalAnchorDigest, ActivityKind: "discovery", InputRefs: []string{ref}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "escalation_evidence", Ref: ref}}, AcceptanceCriteria: acceptanceCriteria, AcceptanceIDs: []string{taskKey + ":evaluation"}, AllowedTools: []string{}, WritePaths: []string{}, MaxModelSteps: 1, EscalationReason: escalationReason}
	if len(frozenInput.TaskResultReviews) > 0 {
		spec.Goal = "Review every due task and its frozen nearest five tasks for execution, dependency and scope conflicts; decide whether each needs decomposition, preserving lineage, timing, results and budget."
		spec.AcceptanceCriteria = []string{"review each frozen task exactly once: split_recommended, keep_scope or evidence_insufficient; cite actual evidence and next action; no forced decomposition"}
		spec.EscalationReason = teamTaskResultReviewPolicy
	}
	specJSON, err := common.Marshal(spec)
	if err != nil {
		return err
	}
	report.ExpertScheduledTaskID, report.ExpertModel, report.ExpertReasoningEffort = common.GetUUID(), role.EffectiveModel, role.ReasoningEffort
	report.ExpertTaskSpecJSON, report.ExpertTaskSpecDigest = model.TeamDocument(specJSON), TeamBytesDigest(specJSON)
	report.ExpertQueueState, report.ExpertInputJSON, report.ExpertInputDigest = teamPatrolExecutionContractPending, model.TeamDocument(body), TeamBytesDigest(body)
	if err = s.DB.Save(report).Error; err != nil {
		return err
	}
	if err = linkTeamTaskResultReviews(s.DB, *report); err != nil {
		return err
	}
	if stagnationDecomposition {
		run.StagnationEscalationState = "queued"
		run.StagnationEscalationAt = report.WindowEnd
		if err = s.DB.Model(&model.TeamRun{}).Where("id = ? AND stagnation_episode_key = ?", run.ID, report.StagnationEpisodeKey).Updates(map[string]any{"stagnation_escalation_state": "queued", "stagnation_escalation_at": report.WindowEnd}).Error; err != nil {
			return err
		}
	}
	return appendTeamRunEvent(s.DB, run, "goal.patrol_task_queued", map[string]any{"report_id": report.ID, "reserved_task_id": report.ExpertScheduledTaskID, "input_digest": report.ExpertInputDigest, "state": report.ExpertQueueState, "ordinary_help_quota_consumed": false, "stagnation_episode_key": report.StagnationEpisodeKey, "stagnation_decomposition": stagnationDecomposition, "stagnation_seconds": report.StagnationSeconds})
}

// Patrol claims require the admitted server reservation and its exact frozen
// bundle. An unadmitted reservation cannot fall through to ordinary help claims.
func validateTeamPatrolQueueClaim(tx *gorm.DB, run model.TeamRun, task model.TeamTask) error {
	denied := teamProtocolError("team_patrol_claim_conflict", 409, "patrol task has no matching server queue claim")
	report, err := readTeamPatrolReportForTask(tx, run, task.ID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return denied
		}
		return err
	}
	reserved, err := teamPatrolReservedTask(tx, run, report)
	if err != nil {
		return err
	}
	if task.ReasoningEffort != reserved.ReasoningEffort || task.Specification != reserved.Specification || task.Model != reserved.Model || task.RoleKey != reserved.RoleKey || task.Purpose != reserved.Purpose || task.RunID != run.ID || task.PlanVersion != run.Version || task.WorkerEpoch != run.WorkerEpoch || task.GoalAnchorDigest != run.GoalAnchorDigest {
		return denied
	}
	if report.ExpertQueueState == teamPatrolExecutionContractPending {
		return teamProtocolError("team_patrol_dispatch_pending", 409, "patrol input is queued; authenticated execution admission is required")
	}
	if report.ExpertQueueState != teamPatrolAdmitted || report.ExpertTaskID != task.ID || report.ExpertBundleID == "" || !teamSHA256Digest(report.ExpertBundleDigest) || task.State != "ready" && task.State != "running" && task.State != "waiting_tool" {
		return denied
	}
	_, _, bundle, err := readTeamPatrolAssignment(tx, run, report, task.ID)
	if err != nil {
		return err
	}
	if bundle.ID != report.ExpertBundleID || bundle.Digest != report.ExpertBundleDigest {
		return denied
	}
	return nil
}
