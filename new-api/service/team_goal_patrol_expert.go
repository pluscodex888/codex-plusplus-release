package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// This purpose is reserved for the patrol producer. Its separate grant
// admission never consumes the ordinary assistant-requested help allowance.
const teamGoalPatrolTask = "goal_patrol"

// BindTeamGoalPatrolExpertTask is a server coordinator boundary, not an HTTP
// operation. It freezes the report's already persisted assignment before any
// model step exists. It neither sends a model request nor claims issue-help quota.
func (s TeamRunService) BindTeamGoalPatrolExpertTask(ctx context.Context, owner TeamOwner, runID, reportID, taskID string) error {
	if !validTeamIdentifier(runID) || !validTeamIdentifier(reportID) || !validTeamIdentifier(taskID) {
		return teamProtocolError("team_patrol_execution_required", 409, "patrol requires a server-bound expert assignment")
	}
	return teamLifecycleTransaction(ctx, s.DB, runID, func(tx *gorm.DB) error {
		run, err := lockTeamPatrolResultRun(tx, owner, runID)
		if err != nil {
			return err
		}
		var report model.TeamGoalPatrolReport
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND owner_key = ?", reportID, runID, run.OwnerKey).First(&report).Error; err != nil {
			return err
		}
		report, err = effectiveTeamPatrolReport(tx, report)
		if err != nil {
			return err
		}
		if report.ExpertScheduledTaskID != "" && report.ExpertScheduledTaskID != taskID {
			return teamProtocolError("team_patrol_claim_conflict", 409, "patrol task belongs to another reservation")
		}
		task, _, row, err := readTeamPatrolAssignment(tx, *run, report, taskID)
		if err != nil {
			return err
		}
		if report.ExpertTaskID != "" {
			if report.ExpertTaskID == task.ID && report.ExpertBundleID == row.ID && report.ExpertBundleDigest == row.Digest && report.ExpertModel == task.Model {
				return nil
			}
			return teamProtocolError("team_patrol_result_conflict", 409, "patrol assignment is already frozen")
		}
		if report.ExpertState != "pending" || run.State != "running" || task.State != "ready" || task.StartedModelSteps != 0 {
			return teamProtocolError("team_patrol_result_conflict", 409, "patrol assignment must be bound before execution")
		}
		var count int64
		if err = tx.Model(&model.TeamModelStep{}).Where("task_id = ?", task.ID).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return teamProtocolError("team_patrol_result_conflict", 409, "patrol assignment must be bound before execution")
		}
		if err = tx.Model(&model.TeamGoalPatrolReport{}).Where("expert_task_id = ? AND id <> ?", task.ID, report.ID).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return teamProtocolError("team_patrol_result_conflict", 409, "patrol assignment belongs to another report")
		}
		// Legacy reports predate queued model/task reservations. Their first
		// verified bundle binding records the model, exactly as before; an
		// existing reservation or replacement never changes its frozen model.
		if report.ExpertScheduledTaskID == "" && report.ActiveAttemptID == "" {
			if err = updateTeamPatrolExecutionRow(tx.Model(&model.TeamGoalPatrolReport{}).Where("id = ? AND owner_key = ? AND (active_attempt_id = '' OR active_attempt_id IS NULL) AND (expert_scheduled_task_id = '' OR expert_scheduled_task_id IS NULL)", report.ID, run.OwnerKey), map[string]any{"expert_model": task.Model}); err != nil {
				return err
			}
		}
		report.ExpertTaskID, report.ExpertBundleID, report.ExpertBundleDigest = task.ID, row.ID, row.Digest
		report.ExpertModel, report.UpdatedAt = task.Model, time.Now().Unix()
		if err = updateTeamPatrolExecution(tx, report, map[string]any{"expert_task_id": report.ExpertTaskID, "expert_bundle_id": report.ExpertBundleID, "expert_bundle_digest": report.ExpertBundleDigest, "updated_at": report.UpdatedAt}); err != nil {
			return err
		}
		return appendTeamRunEvent(tx, run, "goal.patrol_expert_bound", map[string]any{"report_id": report.ID, "task_id": task.ID, "bundle_id": row.ID, "bundle_digest": row.Digest})
	})
}

// Run-before-report order also serializes different reports trying to claim the
// same task. The no-op write precedes reads for SQLite and MySQL snapshot safety.
func lockTeamPatrolResultRun(tx *gorm.DB, owner TeamOwner, runID string) (*model.TeamRun, error) {
	key := teamScopeKey(owner.UserID, owner.AnswerUserID)
	if err := tx.Model(&model.TeamRun{}).Where("id = ? AND owner_key = ?", runID, key).UpdateColumn("event_sequence", gorm.Expr("event_sequence")).Error; err != nil {
		return nil, err
	}
	var run model.TeamRun
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", runID, key).First(&run).Error; err != nil {
		return nil, err
	}
	return &run, nil
}

func readTeamPatrolAssignment(tx *gorm.DB, run model.TeamRun, report model.TeamGoalPatrolReport, taskID string) (*model.TeamTask, *TeamRoleBundle, *model.TeamRoleBundleRecord, error) {
	missing := teamProtocolError("team_patrol_execution_required", 409, "patrol requires a server-bound expert assignment")
	conflict := teamProtocolError("team_patrol_result_conflict", 409, "patrol assignment changed")
	if taskID == "" {
		return nil, nil, nil, missing
	}
	if run.WorkstreamKind == "intake" || run.State != "running" && run.State != "awaiting_quiescence" || report.OwnerKey != run.OwnerKey || report.ProjectID != run.ProjectID || report.RunID != run.ID || report.SessionID != run.SessionID || report.InputSnapshotID != run.InputSnapshotID || report.RunVersion <= 0 || report.RunVersion != run.Version || report.WorkerEpoch != run.WorkerEpoch || report.WorkspaceEpoch == "" || report.WorkspaceEpoch != run.WorkspaceEpoch {
		return nil, nil, nil, conflict
	}
	if !teamSHA256Digest(report.GoalAnchorDigest) || report.GoalAnchorDigest != run.GoalAnchorDigest {
		return nil, nil, nil, conflict
	}
	var task model.TeamTask
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", taskID, run.ID).First(&task).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, nil, missing
		}
		return nil, nil, nil, err
	}
	if task.RoleKey != model.TeamRoleTechnicalExpert || task.Purpose != teamGoalPatrolTask || task.PlanVersion != run.Version || task.WorkerEpoch != run.WorkerEpoch || task.GoalAnchorDigest != report.GoalAnchorDigest || task.State != "ready" && task.State != "running" && task.State != "waiting_tool" {
		return nil, nil, nil, conflict
	}
	bundle, row, err := readTeamBundle(tx, run, task)
	if err != nil {
		return nil, nil, nil, err
	}
	if row.InputSnapshotID != report.InputSnapshotID || bundle.ProjectID != run.ProjectID || bundle.WorkspaceEpoch != report.WorkspaceEpoch || bundle.Purpose != teamGoalPatrolTask || bundle.RoleSnapshot.RoleKey != task.RoleKey || bundle.RoleSnapshot.EffectiveModel != task.Model || bundle.RoleSnapshot.ReasoningEffort != task.ReasoningEffort || len(bundle.WritePaths) != 0 || bundle.ActivityKind != "discovery" && bundle.ActivityKind != "draft" {
		return nil, nil, nil, conflict
	}
	boundReport := false
	expectedInput := report.ObjectiveAuditJSON // Already bound legacy reports retain their original contract.
	if report.ExpertInputJSON != "" || report.ExpertInputDigest != "" {
		if !teamSHA256Digest(report.ExpertInputDigest) || TeamBytesDigest([]byte(report.ExpertInputJSON)) != report.ExpertInputDigest {
			return nil, nil, nil, conflict
		}
		expectedInput = report.ExpertInputJSON
	}
	for _, input := range bundle.Inputs {
		if input.Key == "escalation_evidence" && input.Source == "goal-patrol:"+report.ID && input.State == "loaded" && input.Body == string(expectedInput) && input.Digest == TeamBytesDigest([]byte(expectedInput)) {
			boundReport = true
		}
	}
	if !boundReport {
		return nil, nil, nil, conflict
	}
	var receipt model.TeamContextReceipt
	if err = tx.Where("id = ? AND owner_key = ? AND project_id = ? AND session_id = ?", report.InputSnapshotID, run.OwnerKey, run.ProjectID, run.SessionID).First(&receipt).Error; err != nil {
		return nil, nil, nil, err
	}
	if receipt.WorkspaceEpoch != run.WorkspaceEpoch || bundle.InputDigest != receipt.Digest || verifyTeamContextMirror(receipt) != nil {
		return nil, nil, nil, conflict
	}
	return &task, bundle, row, nil
}

func readTeamPatrolCompletedStep(tx *gorm.DB, run model.TeamRun, task model.TeamTask, bundle *TeamRoleBundle, body []byte) (*model.TeamModelStep, error) {
	denied := teamProtocolError("team_patrol_terminal_required", 409, "patrol requires its matching complete relay response")
	if task.State != "running" && task.State != "waiting_tool" {
		return nil, denied
	}
	var pending int64
	if err := tx.Model(&model.TeamToolOperation{}).Where("run_id = ? AND state NOT IN ?", run.ID, []string{"completed", "failed", "canceled"}).Count(&pending).Error; err != nil {
		return nil, err
	}
	if pending != 0 {
		return nil, denied
	}
	if err := tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND state IN ?", run.ID, []string{"prepared", "reserved", "sent", "unknown"}).Count(&pending).Error; err != nil {
		return nil, err
	}
	if pending != 0 {
		return nil, denied
	}
	var step model.TeamModelStep
	if err := tx.Where("run_id = ? AND task_id = ?", run.ID, task.ID).Order("sequence DESC, id DESC").First(&step).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, denied
		}
		return nil, err
	}
	if !teamStepContainsJSON(step, body) {
		return nil, denied
	}
	var attempt model.TeamRoleRelayAttempt
	if err := tx.Where("id = ? AND run_id = ?", step.ID, run.ID).First(&attempt).Error; err != nil || !validTeamIdentifier(attempt.ClaimID) || len(attempt.WireDigest) != 64 || !teamSHA256Digest(attempt.WireDigest) || attempt.WireProtocol == "" {
		return nil, denied
	}
	var grant model.TeamGrant
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ?", step.GrantID, run.ID, task.ID).First(&grant).Error; err != nil || grant.RunVersion != run.Version || grant.WorkerEpoch != run.WorkerEpoch || grant.State != "active" {
		return nil, denied
	}
	requestDigest, err := TeamJSONDigest([]byte(step.RequestJSON))
	var request struct {
		Model     string `json:"model"`
		Reasoning struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
	}
	if err != nil || requestDigest != step.RequestDigest || common.Unmarshal([]byte(step.RequestJSON), &request) != nil || request.Model != bundle.RoleSnapshot.EffectiveModel || request.Reasoning.Effort != bundle.RoleSnapshot.ReasoningEffort {
		return nil, denied
	}
	return &step, nil
}
