package service

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamPatrolAdmitted = "admitted"

// A projection only. A GET never creates a task, quote, grant or model request.
func (s TeamRunService) PendingTeamPatrolTasks(ctx context.Context, owner TeamOwner, runID string, authorize ...func(string) error) ([]model.TeamTask, error) {
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	if run.State != "running" || run.WorkstreamKind == "intake" || run.ParentRunID != "" {
		return nil, nil
	}
	if !ReadTeamPatrolActivity(s.DB.WithContext(ctx), owner.UserID, time.Now().Unix()).AllowModelReview {
		return nil, nil
	}
	var reports []model.TeamGoalPatrolReport
	if err = s.DB.WithContext(ctx).Where("owner_key = ? AND project_id = ? AND run_id = ?", run.OwnerKey, run.ProjectID, run.ID).Where("expert_state = ? OR active_attempt_id <> ''", "pending").Order("window_end, id").Find(&reports).Error; err != nil {
		return nil, err
	}
	if len(reports) == 0 {
		return nil, nil
	}
	if run.PatrolOrdinaryYieldPending && len(authorize) > 0 && authorize[0] != nil {
		candidates, err := s.prepareTeamPatrolOrdinaryCandidates(ctx, owner, *run, authorize[0])
		if err != nil {
			return nil, err
		}
		opportunity, err := teamPatrolOrdinaryOpportunityTx(s.DB.WithContext(ctx), *run, candidates)
		if err != nil || opportunity {
			return nil, err
		}
	}
	if err = teamPatrolIdle(s.DB.WithContext(ctx), *run); err != nil {
		var protocol *dto.TeamProtocolError
		if errors.As(err, &protocol) {
			return nil, nil
		}
		return nil, err
	}
	tasks := []model.TeamTask{}
	for _, root := range reports {
		report, e := effectiveTeamPatrolReport(s.DB.WithContext(ctx), root)
		if e != nil {
			return nil, e
		}
		if report.ExpertState != "pending" || report.ExpertQueueState != teamPatrolExecutionContractPending {
			continue
		}
		var recent int64
		if e = s.DB.WithContext(ctx).Model(&model.TeamGoalPatrolReport{}).Where("owner_key = ? AND project_id = ? AND run_id = ? AND id <> ? AND expert_admitted_at > ?", run.OwnerKey, run.ProjectID, run.ID, report.ID, time.Now().Unix()-int64(TeamGoalPatrolInterval.Seconds())).Count(&recent).Error; e != nil {
			return nil, e
		}
		if recent != 0 {
			continue
		}
		task, e := teamPatrolReservedTask(s.DB.WithContext(ctx), *run, report)
		if e != nil {
			var protocol *dto.TeamProtocolError
			if errors.As(e, &protocol) {
				continue // A stale reservation is not current permission to execute.
			}
			return nil, e
		}
		tasks = append(tasks, *task)
	}
	return tasks, nil
}

func teamPatrolIdle(tx *gorm.DB, run model.TeamRun) error {
	for _, query := range []struct {
		model  any
		states []string
	}{
		{&model.TeamTask{}, []string{"running", "waiting_tool", "result_ready", "awaiting_client_commit"}},
		{&model.TeamModelStep{}, []string{"prepared", "reserved", "sent", "unknown"}},
		{&model.TeamToolOperation{}, []string{"admitted", "unknown"}},
	} {
		var n int64
		if err := tx.Model(query.model).Where("run_id = ? AND state IN ?", run.ID, query.states).Count(&n).Error; err != nil {
			return err
		}
		if n != 0 {
			return teamProtocolError("team_project_busy", 409, "patrol waits for the current role and operations to settle")
		}
	}
	return nil
}

func teamPatrolReservedTask(tx *gorm.DB, run model.TeamRun, report model.TeamGoalPatrolReport) (*model.TeamTask, error) {
	denied := teamProtocolError("team_patrol_claim_conflict", 409, "patrol reservation does not match current accepted inputs")
	var spec dto.TeamPlannedTask
	var input teamPatrolCompleteInput
	taskKey := "patrol-" + report.ID
	if report.ActiveAttemptID != "" {
		taskKey = fmt.Sprintf("%s-%d", taskKey, report.ActiveAttemptGeneration)
	}
	if report.ExpertState != "pending" || report.OwnerKey != run.OwnerKey || report.ProjectID != run.ProjectID || report.RunID != run.ID || report.SessionID != run.SessionID || report.RunVersion != run.Version || report.WorkerEpoch != run.WorkerEpoch || report.WorkspaceEpoch != run.WorkspaceEpoch || report.InputSnapshotID != run.InputSnapshotID || report.GoalAnchorDigest != run.GoalAnchorDigest || !validTeamIdentifier(report.ExpertScheduledTaskID) || !teamSHA256Digest(report.ExpertInputDigest) || TeamBytesDigest([]byte(report.ExpertInputJSON)) != report.ExpertInputDigest || TeamBytesDigest([]byte(report.ExpertTaskSpecJSON)) != report.ExpertTaskSpecDigest || common.DecodeJsonStrict([]byte(report.ExpertInputJSON), &input) != nil || common.DecodeJsonStrict([]byte(report.ExpertTaskSpecJSON), &spec) != nil {
		return nil, denied
	}
	if input.Schema != "team-goal-patrol-input/v1" && input.Schema != teamPatrolInputV2 || input.ReportID != report.ID || input.RunID != run.ID || input.ProjectID != run.ProjectID || input.SessionID != run.SessionID || input.RunVersion != run.Version || input.WorkerEpoch != run.WorkerEpoch || input.WorkspaceEpoch != run.WorkspaceEpoch || input.ConfigSnapshotID != run.ConfigSnapshotID || input.ConfigSnapshotDigest != run.ConfigSnapshotDigest || input.Current.ReceiptID != run.InputSnapshotID || input.WindowStart != report.WindowStart || input.WindowEnd != report.WindowEnd || report.WindowEnd > time.Now().Unix() || report.WindowEnd-run.CreatedAt < int64(TeamGoalPatrolInterval.Seconds()) && !teamPatrolHasTaskResultReview(report) || spec.TaskKey != taskKey || spec.RoleKey != model.TeamRoleTechnicalExpert || spec.Purpose != teamGoalPatrolTask || spec.GoalAnchorDigest != run.GoalAnchorDigest || spec.ActivityKind != "discovery" || len(spec.AllowedTools) != 0 || len(spec.WritePaths) != 0 || len(spec.Dependencies) != 0 || spec.MaxModelSteps != 1 || len(spec.InputBindings) != 1 || spec.InputBindings[0].Key != "escalation_evidence" || spec.InputBindings[0].Ref != "goal-patrol:"+report.ID {
		return nil, denied
	}
	var snapshot model.TeamExecutionSnapshot
	if validateTeamPatrolFrozenRequirements(input) != nil {
		return nil, denied
	}
	if validateTeamPatrolCoverageRecord(report, input) != nil {
		return nil, denied
	}
	if err := tx.Where("id = ? AND user_id = ? AND team_id = ?", run.ConfigSnapshotID, run.UserID, run.TeamID).First(&snapshot).Error; err != nil {
		return nil, err
	}
	var config model.TeamExecutionConfig
	if snapshot.Digest != run.ConfigSnapshotDigest || TeamBytesDigest([]byte(snapshot.ConfigJSON)) != snapshot.Digest || common.DecodeJsonStrict([]byte(snapshot.ConfigJSON), &config) != nil {
		return nil, denied
	}
	matched := false
	for _, role := range config.Roles {
		if role.RoleKey == model.TeamRoleTechnicalExpert && role.EffectiveModel == report.ExpertModel && role.ReasoningEffort == report.ExpertReasoningEffort && role.ContractVersion == model.TeamRoleContractVersion {
			matched = true
		}
	}
	if !matched {
		return nil, denied
	}
	return &model.TeamTask{ID: report.ExpertScheduledTaskID, RunID: run.ID, TaskKey: spec.TaskKey, PlanVersion: run.Version, RoleKey: model.TeamRoleTechnicalExpert, Purpose: teamGoalPatrolTask, CoordinatorRole: model.TeamRoleAssistant, AcceptanceOwner: model.TeamRoleAssistant, NextAction: "prepare_role_inputs", Model: report.ExpertModel, ReasoningEffort: report.ExpertReasoningEffort, Specification: report.ExpertTaskSpecJSON, State: "ready", Version: 1, WorkerEpoch: run.WorkerEpoch, MaxModelSteps: 1, GoalAnchorDigest: run.GoalAnchorDigest, CreatedAt: report.WindowEnd, UpdatedAt: report.WindowEnd}, nil
}

// Called from TokenAuth control/grant admissions. authorize checks the actual
// token's access to the frozen model; neither the client nor a timer supplies it.
// Ordinary task IDs return nil without invoking authorize or altering their path.
func (s TeamRunService) AdmitTeamPatrolReservation(ctx context.Context, owner TeamOwner, runID, taskID, clientID string, authorize func(string) error) (*model.TeamGoalPatrolReport, error) {
	before, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	initial, err := readTeamPatrolReportForTask(s.DB.WithContext(ctx), *before, taskID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var candidates []teamPatrolOrdinaryCandidate
	if initial.ExpertQueueState != teamPatrolAdmitted {
		candidates, err = s.prepareTeamPatrolOrdinaryCandidates(ctx, owner, *before, authorize)
		if err != nil {
			return nil, err
		}
	}
	var report model.TeamGoalPatrolReport
	var found bool
	err = teamLifecycleTransaction(ctx, s.DB, runID, func(tx *gorm.DB) error {
		run, err := lockTeamPatrolResultRun(tx, owner, runID)
		if err != nil {
			return err
		}
		report, err = readTeamPatrolReportForTask(tx, *run, taskID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		if run.State != "running" || run.ClientInstanceID != clientID || authorize == nil {
			return teamProtocolError("team_patrol_dispatch_pending", 409, "patrol waits for the owned running session")
		}
		if report.ExpertQueueState != teamPatrolAdmitted {
			if err := requireTeamPatrolActivity(tx, owner.UserID, time.Now().Unix()); err != nil {
				return err
			}
		}
		task, err := teamPatrolReservedTask(tx, *run, report)
		if err != nil {
			return err
		}
		if err = authorize(task.Model); err != nil {
			return err
		}
		if report.ExpertQueueState == teamPatrolAdmitted {
			var existing model.TeamTask
			if err = tx.Where("id = ? AND run_id = ?", taskID, runID).First(&existing).Error; err != nil {
				return err
			}
			if existing.Specification != task.Specification || existing.Model != task.Model || existing.ReasoningEffort != task.ReasoningEffort || existing.Purpose != teamGoalPatrolTask || existing.PlanVersion != task.PlanVersion || existing.WorkerEpoch != task.WorkerEpoch {
				return teamProtocolError("team_patrol_claim_conflict", 409, "patrol admission changed")
			}
			return nil
		}
		if report.ExpertQueueState != teamPatrolExecutionContractPending {
			return teamProtocolError("team_patrol_claim_conflict", 409, "patrol is not queued for admission")
		}
		if err = teamPatrolIdle(tx, *run); err != nil {
			return err
		}
		opportunity, err := teamPatrolOrdinaryOpportunityTx(tx, *run, candidates)
		if err != nil {
			return err
		}
		if opportunity {
			return teamProtocolError("team_patrol_ordinary_pending", 409, "ordinary work has the next new grant opportunity")
		}
		now := time.Now().Unix()
		var recent int64
		if err = tx.Model(&model.TeamGoalPatrolReport{}).Where("owner_key = ? AND project_id = ? AND run_id = ? AND id <> ? AND expert_admitted_at > ?", run.OwnerKey, run.ProjectID, run.ID, report.ID, now-int64(TeamGoalPatrolInterval.Seconds())).Count(&recent).Error; err != nil {
			return err
		}
		if recent != 0 {
			return teamProtocolError("team_patrol_rate_limited", 409, "one expert patrol admission is allowed per rolling hour")
		}
		if err = tx.Create(task).Error; err != nil {
			return err
		}
		if err = recordTeamTaskReadyTx(tx, *run, *task, teamTaskReadySource{Kind: "patrol_admission", ID: report.ID, ReceiptID: report.InputSnapshotID}); err != nil {
			return err
		}
		if report.ExpertAdmittedAt == 0 {
			if err = tx.Model(&model.TeamGoalPatrolReport{}).Where("id = ? AND owner_key = ? AND expert_admitted_at = 0", report.ID, run.OwnerKey).Update("expert_admitted_at", now).Error; err != nil {
				return err
			}
			report.ExpertAdmittedAt = now
		}
		report.ExpertQueueState, report.UpdatedAt = teamPatrolAdmitted, now
		if err = updateTeamPatrolExecution(tx, report, map[string]any{"expert_queue_state": teamPatrolAdmitted, "updated_at": now}); err != nil {
			return err
		}
		return appendTeamRunEvent(tx, run, "goal.patrol_admitted", map[string]any{"report_id": report.ID, "task_id": task.ID, "input_digest": report.ExpertInputDigest})
	})
	if err != nil || !found {
		return nil, err
	}
	return &report, nil
}

// Only the report's own admitted task can load the full frozen input.
func (s TeamRunService) ReadTeamPatrolRoleInput(ctx context.Context, owner TeamOwner, runID, taskID string) (*TeamRoleInput, error) {
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	report, err := readTeamPatrolReportForTask(s.DB.WithContext(ctx), *run, taskID)
	if err != nil {
		return nil, err
	}
	if report.ExpertQueueState != teamPatrolAdmitted {
		return nil, teamProtocolError("team_patrol_dispatch_pending", 409, "patrol is not admitted")
	}
	if _, err = teamPatrolReservedTask(s.DB.WithContext(ctx), *run, report); err != nil {
		return nil, err
	}
	return &TeamRoleInput{Key: "escalation_evidence", Source: "goal-patrol:" + report.ID, Version: report.ExpertInputDigest, State: "loaded", Body: string(report.ExpertInputJSON), Digest: report.ExpertInputDigest}, nil
}

// A quote/bundle failure before grant delivery must not leave a ready control
// task blocking the project. Refuse cleanup once a grant or step may be in use.
func (s TeamRunService) AbandonUnsentTeamPatrolAdmission(ctx context.Context, owner TeamOwner, runID, taskID string) error {
	return teamLifecycleTransaction(ctx, s.DB, runID, func(tx *gorm.DB) error {
		run, err := lockTeamPatrolResultRun(tx, owner, runID)
		if err != nil {
			return err
		}
		var task model.TeamTask
		if err = tx.Where("run_id = ? AND id = ? AND purpose = ? AND state = ?", runID, taskID, teamGoalPatrolTask, "ready").First(&task).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, table := range []any{&model.TeamGrant{}, &model.TeamModelStep{}, &model.TeamToolOperation{}} {
			var count int64
			if err = tx.Model(table).Where("run_id = ? AND task_id = ?", runID, taskID).Count(&count).Error; err != nil {
				return err
			}
			if count != 0 {
				return nil
			}
		}
		if err = tx.Model(&task).Updates(map[string]any{"state": "failed", "next_action": "none", "waiting_reason": "patrol_admission_failed", "next_check_at": 0}).Error; err != nil {
			return err
		}
		if err = cancelTeamUnissuedDispatchesTx(tx, *run, task, "patrol_admission_failed"); err != nil {
			return err
		}
		report, err := readTeamPatrolReportForTask(tx, *run, taskID)
		if err != nil {
			return err
		}
		if report.ExpertQueueState == teamPatrolAdmitted {
			if err = updateTeamPatrolExecution(tx, report, map[string]any{"expert_state": "failed", "expert_queue_state": "admission_failed", "updated_at": time.Now().Unix()}); err != nil {
				return err
			}
		}
		return appendTeamRunEvent(tx, run, "goal.patrol_admission_failed", map[string]any{"task_id": taskID})
	})
}

// Run inside the admitted hourly-report transaction. Stale reservations with
// any model step are retained for explicit reconciliation; no unknown send is
// relabeled canceled and no frozen input is silently replaced.
func (s TeamRunService) retireStaleTeamPatrolReservations(run *model.TeamRun) error {
	var reports []model.TeamGoalPatrolReport
	if err := s.DB.Where("owner_key = ? AND project_id = ? AND run_id = ? AND expert_state = ? AND expert_scheduled_task_id <> ''", run.OwnerKey, run.ProjectID, run.ID, "pending").Find(&reports).Error; err != nil {
		return err
	}
	for _, root := range reports {
		report, err := effectiveTeamPatrolReport(s.DB, root)
		if err != nil {
			return err
		}
		if report.ExpertState != "pending" {
			continue
		}
		// Same-epoch receipt drift is handled by authenticated replacement;
		// the timer must not retire the only owner of this hourly reservation.
		if report.RunVersion == run.Version && report.WorkerEpoch == run.WorkerEpoch && report.WorkspaceEpoch == run.WorkspaceEpoch && report.GoalAnchorDigest == run.GoalAnchorDigest {
			continue
		}
		unissued := true
		for _, row := range []any{&model.TeamGrant{}, &model.TeamModelStep{}, &model.TeamToolOperation{}} {
			var count int64
			if err := s.DB.Model(row).Where("run_id = ? AND task_id = ?", run.ID, report.ExpertScheduledTaskID).Count(&count).Error; err != nil {
				return err
			}
			unissued = unissued && count == 0
		}
		if !unissued {
			continue
		}
		if err := s.DB.Model(&model.TeamTask{}).Where("run_id = ? AND id = ? AND purpose = ?", run.ID, report.ExpertScheduledTaskID, teamGoalPatrolTask).Updates(map[string]any{"state": "canceled", "next_action": "none", "waiting_reason": "patrol_input_changed", "next_check_at": 0}).Error; err != nil {
			return err
		}
		var task model.TeamTask
		err = s.DB.Where("run_id = ? AND id = ?", run.ID, report.ExpertScheduledTaskID).First(&task).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			if err = cancelTeamUnissuedDispatchesTx(s.DB, *run, task, "patrol_input_changed"); err != nil {
				return err
			}
		}
		report.ExpertState, report.ExpertQueueState, report.UpdatedAt = "canceled", "stale_before_send", time.Now().Unix()
		if err := updateTeamPatrolExecution(s.DB, report, map[string]any{"expert_state": report.ExpertState, "expert_queue_state": report.ExpertQueueState, "updated_at": report.UpdatedAt}); err != nil {
			return err
		}
		if err := appendTeamRunEvent(s.DB, run, "goal.patrol_reservation_retired", map[string]any{"report_id": report.ID, "reason": "accepted_input_changed_before_send"}); err != nil {
			return err
		}
	}
	return nil
}

// A trusted known failure releases only the patrol's control task. Unknown
// operations retain the normal global stop fence and are never replayed here.
func finishTeamPatrolControlStep(tx *gorm.DB, run *model.TeamRun, step model.TeamModelStep) (bool, error) {
	var task model.TeamTask
	if err := tx.Where("id = ? AND run_id = ?", step.TaskID, run.ID).First(&task).Error; err != nil {
		return false, err
	}
	if task.Purpose != teamGoalPatrolTask {
		return false, nil
	}
	if step.State != "failed" && step.State != "discarded" {
		return true, nil
	}
	state := "failed"
	if step.State == "discarded" {
		state = "canceled"
	}
	if err := tx.Model(&task).Updates(map[string]any{"state": state, "next_action": "none", "waiting_reason": "patrol_" + state, "next_check_at": 0, "updated_at": time.Now().Unix()}).Error; err != nil {
		return true, err
	}
	if err := tx.Model(&model.TeamGrant{}).Where("run_id = ? AND task_id = ? AND state = ?", run.ID, task.ID, "active").Update("state", "revoked").Error; err != nil {
		return true, err
	}
	report, err := readTeamPatrolReportForTask(tx, *run, task.ID)
	if err != nil {
		return true, err
	}
	if report.ExpertState == "pending" {
		if err = updateTeamPatrolExecution(tx, report, map[string]any{"expert_state": state, "expert_queue_state": state, "updated_at": time.Now().Unix()}); err != nil {
			return true, err
		}
	}
	var grant model.TeamGrant
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ?", step.GrantID, run.ID, task.ID).First(&grant).Error; err != nil {
		return true, err
	}
	// Patrol admission permits exactly one model step and no tools. This
	// trusted terminal closes that assignment; unknown never reaches here.
	errorCode := ""
	if state == TeamDispatchFailed {
		errorCode = "team_patrol_execution_failed"
	}
	if err := advanceTeamDispatchTx(tx, *run, task, grant, state, errorCode, map[string]any{"task_id": task.ID, "model_step_id": step.ID, "model_outcome": step.State}); err != nil {
		return true, err
	}
	return true, appendTeamRunEvent(tx, run, "goal.patrol_execution_closed", map[string]any{"task_id": task.ID, "model_step_id": step.ID, "state": state})
}
