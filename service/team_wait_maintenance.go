package service

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const teamWaitMaintenanceTask = "team_wait_supervision"

func RegisterTeamWaitMaintenance() { RegisterSystemTaskHandler(teamWaitMaintenanceHandler{}) }

type teamWaitMaintenanceHandler struct{}

func (teamWaitMaintenanceHandler) Type() string { return teamWaitMaintenanceTask }
func (teamWaitMaintenanceHandler) Enabled() bool {
	return common.GetEnvOrDefaultBool("TEAM_WAIT_SUPERVISOR_ENABLED", false)
}
func (teamWaitMaintenanceHandler) Interval() time.Duration { return 15 * time.Second }
func (teamWaitMaintenanceHandler) NewPayload() any         { return nil }
func (h teamWaitMaintenanceHandler) ScheduledPayload(now time.Time, latest *model.SystemTask) (any, bool) {
	if !h.Enabled() || latest != nil && now.Unix()-latest.UpdatedAt < 15 {
		return nil, false
	}
	if model.DB == nil {
		common.SysError("team_wait_observation_probe_failed: database_unavailable")
		return nil, false
	}
	// One bounded indexed probe avoids manufacturing idle scan tasks. The
	// durable cursor in Scan, not a payload or process cache, owns pagination.
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	db := model.DB.WithContext(ctx)
	var rejection model.TeamRunEvent
	if err := unreviewedPlannerRejections(db).Select("team_run_events.id").Limit(1).Find(&rejection).Error; err != nil {
		common.SysError("team_wait_observation_probe_failed: planner_rejection_query")
		return nil, false
	}
	if rejection.ID != 0 {
		return nil, true
	}
	var cursor model.TeamWaitScanCursor
	if err := db.Where("id = ?", teamWaitCursorID).Limit(1).Find(&cursor).Error; err != nil {
		common.SysError("team_wait_observation_probe_failed: cursor_query")
		return nil, false
	}
	var ready model.TeamTaskReadyFact
	if err := db.Select("id").Where("id > ?", cursor.AfterReadyID).Order("id").Limit(1).Find(&ready).Error; err != nil {
		common.SysError("team_wait_observation_probe_failed: ready_query")
		return nil, false
	}
	if ready.ID != 0 {
		return nil, true
	}
	var event model.TeamDispatchEvent
	if err := db.Select("id").Where("id > ? AND state IN ?", cursor.AfterEventID, []string{TeamDispatchSucceeded, TeamDispatchFailed, TeamDispatchCanceled}).Order("id").Limit(1).Find(&event).Error; err != nil {
		common.SysError("team_wait_observation_probe_failed: event_query")
		return nil, false
	}
	if event.ID != 0 {
		return nil, true
	}
	var pending model.TeamWaitRecord
	if err := db.Select("id").Where("(kind IN ? AND state IN ?) OR (kind = ? AND state = ?)", []string{"dispatch_completion_ack", "task_ready_dispatch", teamPlannerDeadlineWait}, []string{"pending", "overdue", "unknown"}, teamTaskBudgetWait, "deferred").Where("next_check_at <= ?", now.Unix()).Limit(1).Find(&pending).Error; err != nil {
		common.SysError("team_wait_observation_probe_failed: pending_query")
		return nil, false
	}
	if pending.ID != "" {
		return nil, true
	}
	var run model.TeamRun
	if err := db.Select("id").Where("state IN ? AND created_at > 0 AND created_at <= ?", []string{"planning", "awaiting_client_commit", "running", "awaiting_quiescence", "awaiting_user"}, now.Unix()-3600).Where("(parent_run_id IS NULL OR parent_run_id = '') AND (workstream_kind IS NULL OR workstream_kind <> 'intake')").Limit(1).Find(&run).Error; err != nil {
		common.SysError("team_wait_observation_probe_failed: run_query")
		return nil, false
	}
	return nil, run.ID != ""
}
func (h teamWaitMaintenanceHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	result := TeamWaitScanSummary{Disabled: !h.Enabled()}
	var err error
	if !result.Disabled {
		result, err = (TeamWaitService{DB: model.DB}).Scan(ctx, teamWaitBatchLimit)
	}
	status, message := model.SystemTaskStatusSucceeded, ""
	if err != nil {
		status, message = model.SystemTaskStatusFailed, "team_wait_observation_deferred"
		common.SysError(message + ": " + err.Error())
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	if e := model.FinishSystemTaskWithContext(finish, task.TaskID, runnerID, status, result, message); e != nil {
		common.SysError("team wait observation receipt deferred: " + e.Error())
	}
}
