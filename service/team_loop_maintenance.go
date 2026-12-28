package service

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

type teamLoopMaintenanceHandler struct{}

func RegisterTeamLoopMaintenance()                         { RegisterSystemTaskHandler(teamLoopMaintenanceHandler{}) }
func (teamLoopMaintenanceHandler) Type() string            { return "team_workflow_loop_review" }
func (teamLoopMaintenanceHandler) Enabled() bool           { return true }
func (teamLoopMaintenanceHandler) Interval() time.Duration { return time.Minute }
func (teamLoopMaintenanceHandler) NewPayload() any         { return teamLoopMaintenanceCollection{} }

// The minute probe drains bounded batches; each workflow has its own durable
// thirty-minute due clock. No report/heartbeat resets that clock.
func (h teamLoopMaintenanceHandler) ScheduledPayload(now time.Time, latest *model.SystemTask) (any, bool) {
	if model.DB == nil || latest != nil && now.Unix()-latest.UpdatedAt < 60 {
		return nil, false
	}
	state := teamLoopMaintenanceCollection{}
	if latest != nil {
		raw := latest.Payload
		if latest.Result != "" && latest.Result != "null" {
			raw = latest.Result
		}
		if raw != "" && raw != "null" && common.Unmarshal([]byte(raw), &state) != nil {
			common.SysError("team_loop_maintenance_cursor_invalid")
			return nil, false
		}
	}
	state.Collected, state.Rejected = 0, nil
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var row model.TeamLoopWorkflow
	projects := model.DB.WithContext(ctx).Model(&model.TeamProject{}).Select("id").Where("ai_enabled = ?", true)
	err := model.DB.WithContext(ctx).Select("id").Where("next_poll_at <= ? AND project_id IN (?)", now.Unix(), projects).Limit(1).Find(&row).Error
	if err != nil {
		common.SysError("team_loop_probe_failed")
		return nil, false
	}
	if row.ID != "" {
		return state, true
	}
	var run model.TeamRun
	if err = teamLoopPendingRuns(model.DB.WithContext(ctx), now.Unix()).Select("r.id").Limit(1).Find(&run).Error; err != nil {
		common.SysError("team_loop_collection_probe_failed")
		return nil, false
	}
	if run.ID != "" {
		return state, true
	}
	var source model.SystemTask
	if !state.Initialized || state.BackfillAfterID < state.BackfillUntilID {
		return state, true
	}
	if err = model.DB.WithContext(ctx).Where("type = ? AND id > ?", teamProjectArchiveTaskType, state.AfterID).Order("id").Limit(1).Find(&source).Error; err != nil {
		common.SysError("team_loop_maintenance_source_probe_failed")
		return nil, false
	}
	return state, source.ID != 0 && (source.Status == model.SystemTaskStatusSucceeded || source.Status == model.SystemTaskStatusFailed)
}

func (h teamLoopMaintenanceHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	s := TeamLoopObservationService{DB: model.DB}
	maintenance := teamLoopMaintenanceCollection{}
	maintenanceErr := task.DecodePayload(&maintenance)
	if maintenanceErr == nil {
		maintenance, maintenanceErr = s.collectMaintenanceWindows(ctx, maintenance, time.Now().Unix())
	}
	collection, collectErr := s.Collect(ctx, time.Now().Unix())
	scan, err := s.Scan(ctx, time.Now().Unix())
	result := struct {
		TeamLoopScanResult
		teamLoopMaintenanceCollection
		Collection TeamLoopCollectionResult `json:"collection"`
	}{scan, maintenance, collection}
	status, message := model.SystemTaskStatusSucceeded, ""
	if err != nil || collectErr != nil || maintenanceErr != nil || len(maintenance.Rejected) > 0 || len(collection.Failed) > 0 || len(result.Failed) > 0 {
		status, message = model.SystemTaskStatusFailed, "team_loop_observation_deferred"
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	if e := model.FinishSystemTaskWithContext(finish, task.TaskID, runnerID, status, result, message); e != nil {
		common.SysError("team_loop_receipt_deferred")
	}
}
