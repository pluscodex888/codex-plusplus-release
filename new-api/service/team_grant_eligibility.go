package service

import (
	"time"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// These existing first-grant checks are read-only. The run-lock caller alone
// leases a dispatch, creates a grant and advances the task after they pass.
// Patrol opportunity projection reuses them without granting authority.
func validateTeamNewGrantExecutionTx(tx *gorm.DB, run model.TeamRun, task model.TeamTask, bundle TeamRoleBundle) ([]model.TeamVisualGrantBinding, error) {
	visualBindings, err := authorizeTeamVisualTaskTx(tx, run, task, "")
	if err != nil {
		return nil, err
	}
	if err = validateTeamWorkstreamWriteScope(tx, run, task); err != nil {
		return nil, err
	}
	if err = ValidateExpertTaskClaimLocked(tx, run, task); err != nil {
		return nil, err
	}
	if bundle.Deadline <= time.Now().Unix() {
		return nil, teamProtocolError("team_role_quote_expired", 409, "role execution quote or deadline has expired")
	}
	var active []model.TeamTask
	if err = teamOrdinaryTasks(tx, run).Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("run_id = ? AND state IN ?", run.ID, []string{"running", "waiting_tool", "result_ready", "awaiting_client_commit"}).Order("id").Find(&active).Error; err != nil {
		return nil, err
	}
	if len(active) != 0 {
		return nil, teamProtocolError("team_project_busy", 409, "another role has not handed over the workspace")
	}
	var deps []model.TeamTaskDependency
	if err = tx.Where("run_id = ? AND task_id = ?", run.ID, task.ID).Find(&deps).Error; err != nil {
		return nil, err
	}
	for _, dep := range deps {
		var completed []model.TeamTask
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ? AND run_id = ? AND (state = ? OR (state = ? AND acceptance_owner = ?))", dep.DependsOnID, run.ID, "succeeded", "handed_off", task.RoleKey).Find(&completed).Error; err != nil {
			return nil, err
		}
		if len(completed) != 1 {
			return nil, teamProtocolError("team_task_not_ready", 409, "dependency handoff is not accepted")
		}
	}
	return visualBindings, nil
}
