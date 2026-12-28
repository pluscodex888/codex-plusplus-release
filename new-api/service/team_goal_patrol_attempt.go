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

// The returned value is a read projection, never a row to Save. Only execution
// fields come from the attempt; identity, hourly window and quota stay rooted.
func effectiveTeamPatrolReport(tx *gorm.DB, root model.TeamGoalPatrolReport) (model.TeamGoalPatrolReport, error) {
	if root.ActiveAttemptID == "" {
		return root, nil
	}
	var attempt model.TeamGoalPatrolAttempt
	if err := tx.Where("id = ? AND report_id = ?", root.ActiveAttemptID, root.ID).First(&attempt).Error; err != nil {
		return root, err
	}
	if attempt.Generation < 1 || attempt.RunVersion != root.RunVersion || attempt.WorkerEpoch != root.WorkerEpoch || attempt.WorkspaceEpoch != root.WorkspaceEpoch || attempt.GoalAnchorDigest != root.GoalAnchorDigest || attempt.ExpertModel != root.ExpertModel || attempt.ExpertReasoningEffort != root.ExpertReasoningEffort {
		return root, teamProtocolError("team_patrol_claim_conflict", 409, "patrol attempt is outside its original audit scope")
	}
	root.InputSnapshotID = attempt.InputSnapshotID
	root.ActiveAttemptGeneration = attempt.Generation
	root.ExpertScheduledTaskID = attempt.ID
	root.ExpertInputJSON, root.ExpertInputDigest = attempt.ExpertInputJSON, attempt.ExpertInputDigest
	root.ExpertTaskSpecJSON, root.ExpertTaskSpecDigest = attempt.ExpertTaskSpecJSON, attempt.ExpertTaskSpecDigest
	root.ExpertCoverageJSON, root.ExpertCoverageDigest = attempt.ExpertCoverageJSON, attempt.ExpertCoverageDigest
	root.ExpertQueueState, root.ExpertState = attempt.ExpertQueueState, attempt.ExpertState
	root.ExpertTaskID, root.ExpertBundleID, root.ExpertBundleDigest = attempt.ExpertTaskID, attempt.ExpertBundleID, attempt.ExpertBundleDigest
	root.ExpertModelStepID, root.ExpertResponseDigest = attempt.ExpertModelStepID, attempt.ExpertResponseDigest
	root.ExpertResultJSON, root.ExpertResultDigest = attempt.ExpertResultJSON, attempt.ExpertResultDigest
	root.ObjectiveAuditJSON, root.Quality = attempt.ObjectiveAuditJSON, attempt.Quality
	root.GoalCommitID, root.GoalReceiptID, root.UpdatedAt = attempt.GoalCommitID, attempt.GoalReceiptID, attempt.UpdatedAt
	return root, nil
}

func readTeamPatrolReportForTask(tx *gorm.DB, run model.TeamRun, taskID string) (model.TeamGoalPatrolReport, error) {
	var root model.TeamGoalPatrolReport
	err := tx.Where("owner_key = ? AND project_id = ? AND run_id = ? AND (expert_scheduled_task_id = ? OR active_attempt_id = ? OR ((expert_scheduled_task_id = '' OR expert_scheduled_task_id IS NULL) AND (active_attempt_id = '' OR active_attempt_id IS NULL) AND expert_task_id = ?))", run.OwnerKey, run.ProjectID, run.ID, taskID, taskID, taskID).First(&root).Error
	if err != nil {
		return root, err
	}
	report, err := effectiveTeamPatrolReport(tx, root)
	if err == nil && report.ExpertScheduledTaskID != "" && report.ExpertScheduledTaskID != taskID {
		err = teamProtocolError("team_patrol_claim_conflict", 409, "patrol reservation has been explicitly replaced")
	}
	return report, err
}

// Every caller holds the run lock. Frozen columns deliberately have no writer
// here, and an attempt projection can never overwrite the root's original row.
func updateTeamPatrolExecution(tx *gorm.DB, report model.TeamGoalPatrolReport, values map[string]any) error {
	for key := range values {
		switch key {
		case "expert_queue_state", "expert_state", "expert_task_id", "expert_bundle_id", "expert_bundle_digest", "expert_model_step_id", "expert_response_digest", "expert_result_json", "expert_result_digest", "objective_audit_json", "quality", "goal_commit_id", "goal_receipt_id", "updated_at":
		default:
			return teamProtocolError("team_patrol_claim_conflict", 409, "patrol execution update cannot change frozen inputs")
		}
	}
	if report.ActiveAttemptID == "" {
		return updateTeamPatrolExecutionRow(tx.Model(&model.TeamGoalPatrolReport{}).Where("id = ? AND owner_key = ? AND (active_attempt_id = '' OR active_attempt_id IS NULL)", report.ID, report.OwnerKey), values)
	}
	var count int64
	if err := tx.Model(&model.TeamGoalPatrolReport{}).Where("id = ? AND owner_key = ? AND active_attempt_id = ?", report.ID, report.OwnerKey, report.ActiveAttemptID).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return teamProtocolError("team_patrol_claim_conflict", 409, "patrol attempt changed before its execution update")
	}
	return updateTeamPatrolExecutionRow(tx.Model(&model.TeamGoalPatrolAttempt{}).Where("id = ? AND report_id = ?", report.ActiveAttemptID, report.ID), values)
}

func updateTeamPatrolExecutionRow(scoped *gorm.DB, values map[string]any) error {
	result := scoped.Session(&gorm.Session{}).Updates(values)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 1 {
		return nil
	}
	// MySQL may report changed rows rather than matched rows. A same-value
	// retry is valid only if the exact scoped row contains every wanted value.
	var count int64
	if result.RowsAffected == 0 {
		if err := scoped.Session(&gorm.Session{}).Where(values).Count(&count).Error; err != nil {
			return err
		}
		if count == 1 {
			return nil
		}
	}
	return teamProtocolError("team_patrol_claim_conflict", 409, "patrol assignment changed before its execution update")
}

// ListTeamPatrolReports is read-only, including for old completed attempts.
func (s TeamRunService) ListTeamPatrolReports(ctx context.Context, owner TeamOwner, runID string, limit int) ([]model.TeamGoalPatrolReport, error) {
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	if limit < 1 || limit > 256 {
		return nil, teamProtocolError("team_control_invalid", 400, "invalid patrol report page size")
	}
	var reports []model.TeamGoalPatrolReport
	tx := s.DB.WithContext(ctx)
	if err = tx.Where("owner_key = ? AND project_id = ? AND run_id = ?", run.OwnerKey, run.ProjectID, run.ID).Order("window_end DESC, id DESC").Limit(limit).Find(&reports).Error; err != nil {
		return nil, err
	}
	for i := range reports {
		reports[i], err = effectiveTeamPatrolReport(tx, reports[i])
		if err != nil {
			return nil, err
		}
	}
	return reports, nil
}

// RequireTeamPatrolPriorityLocked applies only to a new ordinary grant. The
// caller must replay existing grants first and hold the run lock throughout.
func RequireTeamPatrolPriorityLocked(tx *gorm.DB, run model.TeamRun, task model.TeamTask) error {
	if task.Purpose == teamGoalPatrolTask {
		return nil
	}
	var roots []model.TeamGoalPatrolReport
	if err := tx.Where("owner_key = ? AND project_id = ? AND run_id = ? AND run_version = ? AND worker_epoch = ? AND session_id = ? AND workspace_epoch = ? AND goal_anchor_digest = ?", run.OwnerKey, run.ProjectID, run.ID, run.Version, run.WorkerEpoch, run.SessionID, run.WorkspaceEpoch, run.GoalAnchorDigest).
		Where("expert_state = ? OR active_attempt_id <> ''", "pending").Find(&roots).Error; err != nil {
		return err
	}
	for _, root := range roots {
		report, err := effectiveTeamPatrolReport(tx, root)
		if err != nil {
			return err
		}
		if report.ExpertState != "pending" || report.ExpertQueueState != teamPatrolAdmitted || report.InputSnapshotID != run.InputSnapshotID {
			continue
		}
		var count int64
		if err = teamOrdinaryTasks(tx, run).Where("id = ? AND run_id = ? AND plan_version = ? AND worker_epoch = ? AND purpose = ? AND state IN ?", report.ExpertScheduledTaskID, run.ID, run.Version, run.WorkerEpoch, teamGoalPatrolTask, []string{"ready", "running", "waiting_tool", "result_ready", "awaiting_client_commit"}).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return teamProtocolError("team_patrol_pending", 409, "an admitted patrol must settle before starting another role")
		}
	}
	return nil
}

// RefreshTeamPatrolReservation runs only at authenticated control admission.
// Even an expired grant is execution evidence, never proof of quiescence.
func (s TeamRunService) RefreshTeamPatrolReservation(ctx context.Context, owner TeamOwner, runID, clientID string, authorize func(string) error) error {
	return teamLifecycleTransaction(ctx, s.DB, runID, func(tx *gorm.DB) error {
		run, err := lockTeamPatrolResultRun(tx, owner, runID)
		if err != nil {
			return err
		}
		if run.State != "running" || run.ClientInstanceID != clientID || authorize == nil {
			return teamProtocolError("team_patrol_dispatch_pending", 409, "patrol replacement requires the owned running session")
		}
		if run.ParentRunID != "" || run.WorkstreamKind == "intake" {
			return nil
		}
		if err = teamPatrolIdle(tx, *run); err != nil {
			var protocol *dto.TeamProtocolError
			if errors.As(err, &protocol) && protocol.Code == "team_project_busy" {
				return nil
			}
			return err
		}
		var roots []model.TeamGoalPatrolReport
		if err = tx.Where("owner_key = ? AND project_id = ? AND run_id = ? AND session_id = ? AND run_version = ? AND worker_epoch = ? AND workspace_epoch = ? AND goal_anchor_digest = ? AND expert_scheduled_task_id <> ''", run.OwnerKey, run.ProjectID, run.ID, run.SessionID, run.Version, run.WorkerEpoch, run.WorkspaceEpoch, run.GoalAnchorDigest).Order("window_end, id").Find(&roots).Error; err != nil {
			return err
		}
		for _, root := range roots {
			report, e := effectiveTeamPatrolReport(tx, root)
			if e != nil {
				return e
			}
			if report.ExpertState != "pending" || report.InputSnapshotID == run.InputSnapshotID || report.ExpertQueueState != teamPatrolAdmitted && report.ExpertQueueState != teamPatrolExecutionContractPending {
				continue
			}
			var attempts []model.TeamGoalPatrolAttempt
			if err = tx.Where("report_id = ?", root.ID).Order("generation").Find(&attempts).Error; err != nil {
				return err
			}
			taskIDs := []string{root.ExpertScheduledTaskID}
			for _, attempt := range attempts {
				taskIDs = append(taskIDs, attempt.ID)
			}
			unissued := true
			for _, row := range []any{&model.TeamGrant{}, &model.TeamModelStep{}, &model.TeamToolOperation{}} {
				var n int64
				if err = tx.Model(row).Where("run_id = ? AND task_id IN ?", run.ID, taskIDs).Count(&n).Error; err != nil {
					return err
				}
				unissued = unissued && n == 0
			}
			if !unissued {
				continue
			}
			// Validate the old frozen reservation against its own immutable input,
			// then build a new snapshot. Receipt drift is the only waived fence.
			oldRun := *run
			oldRun.InputSnapshotID = report.InputSnapshotID
			if _, err = teamPatrolReservedTask(tx, oldRun, report); err != nil {
				return err
			}
			if err = authorize(report.ExpertModel); err != nil {
				return teamProtocolError("team_model_access_denied", 403, "the authenticated token cannot prepare the patrol model")
			}
			var existing model.TeamTask
			err = tx.Where("id = ? AND run_id = ?", report.ExpertScheduledTaskID, run.ID).First(&existing).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if err == nil && (existing.State != "ready" || existing.Purpose != teamGoalPatrolTask || existing.Version != 1 || existing.StartedModelSteps != 0) {
				continue
			}
			generation := int64(1)
			if len(attempts) != 0 {
				generation = attempts[len(attempts)-1].Generation + 1
			}
			if generation <= 0 {
				return teamProtocolError("team_patrol_claim_conflict", 409, "patrol attempt generation exhausted")
			}
			fresh := root
			fresh.InputSnapshotID = run.InputSnapshotID
			body, gaps, err := buildTeamPatrolCompleteInput(tx, *run, &fresh)
			if err != nil {
				return err
			}
			if len(gaps) != 0 {
				for _, missing := range gaps {
					gap := TeamRegisteredGap{GapKey: "patrol-refresh:" + root.ID + ":" + TeamBytesDigest([]byte(missing))[:16], Kind: "input_missing", MissingItem: missing, Impact: "patrol replacement requires complete accepted inputs; ordinary work remains owned", ResolutionOwner: model.TeamRoleAssistant, Coordinator: model.TeamRoleAssistant, NextAction: "assistant supplies the missing context in a new accepted receipt", ResumeCondition: "the same patrol reservation can freeze complete verified inputs", State: "open", Evidence: []string{"goal-patrol:" + root.ID}}
					if err = registerTeamGap(tx, *run, model.TeamTask{AcceptanceOwner: model.TeamRoleAssistant}, gap, time.Now().Unix()); err != nil {
						return err
					}
				}
				return nil
			}
			var spec dto.TeamPlannedTask
			if err = common.DecodeJsonStrict([]byte(report.ExpertTaskSpecJSON), &spec); err != nil {
				return err
			}
			spec.TaskKey = fmt.Sprintf("patrol-%s-%d", root.ID, generation)
			spec.AcceptanceIDs = []string{spec.TaskKey + ":evaluation"}
			specBody, err := common.Marshal(spec)
			if err != nil {
				return err
			}
			now := time.Now().Unix()
			attempt := model.TeamGoalPatrolAttempt{ID: common.GetUUID(), ReportID: root.ID, Generation: generation, PreviousTaskID: report.ExpertScheduledTaskID, InputSnapshotID: run.InputSnapshotID, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, WorkspaceEpoch: run.WorkspaceEpoch, GoalAnchorDigest: run.GoalAnchorDigest, ExpertModel: report.ExpertModel, ExpertReasoningEffort: report.ExpertReasoningEffort, ExpertInputJSON: model.TeamDocument(body), ExpertInputDigest: TeamBytesDigest(body), ExpertTaskSpecJSON: model.TeamDocument(specBody), ExpertTaskSpecDigest: TeamBytesDigest(specBody), ExpertCoverageJSON: fresh.ExpertCoverageJSON, ExpertCoverageDigest: fresh.ExpertCoverageDigest, ExpertQueueState: teamPatrolExecutionContractPending, ExpertState: "pending", ObjectiveAuditJSON: root.ObjectiveAuditJSON, Quality: root.Quality, CreatedAt: now, UpdatedAt: now}
			if err = tx.Create(&attempt).Error; err != nil {
				return err
			}
			if err = tx.Model(&model.TeamTask{}).Where("id = ? AND run_id = ? AND state = ?", report.ExpertScheduledTaskID, run.ID, "ready").Updates(map[string]any{"state": "canceled", "next_action": "none", "waiting_reason": "patrol_input_replaced", "next_check_at": 0}).Error; err != nil {
				return err
			}
			if existing.ID != "" {
				if err = cancelTeamUnissuedDispatchesTx(tx, *run, existing, "patrol_input_replaced"); err != nil {
					return err
				}
			}
			if root.ActiveAttemptID != "" {
				if err = updateTeamPatrolExecution(tx, report, map[string]any{"expert_state": "canceled", "expert_queue_state": "replaced_before_admission", "updated_at": now}); err != nil {
					return err
				}
			}
			if err = tx.Model(&model.TeamGoalPatrolReport{}).Where("id = ? AND owner_key = ?", root.ID, run.OwnerKey).Updates(map[string]any{"active_attempt_id": attempt.ID, "updated_at": now}).Error; err != nil {
				return err
			}
			fresh.ExpertInputJSON, fresh.ExpertScheduledTaskID, fresh.WindowEnd = attempt.ExpertInputJSON, attempt.ID, now
			if err = linkTeamTaskResultReviews(tx, fresh); err != nil {
				return err
			}
			return appendTeamRunEvent(tx, run, "goal.patrol_reservation_replaced", map[string]any{"report_id": root.ID, "previous_task_id": report.ExpertScheduledTaskID, "task_id": attempt.ID, "generation": generation, "input_digest": attempt.ExpertInputDigest, "hourly_admitted_at": root.ExpertAdmittedAt})
		}
		return nil
	})
}
