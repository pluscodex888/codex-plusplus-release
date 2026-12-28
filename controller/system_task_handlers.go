package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

// RegisterScheduledSystemTasks wires the periodic channel test, upstream model
// update, and async task polling (Midjourney / Suno / video) jobs into the
// system task framework so a DB lease dedups execution across multiple master
// instances and each run is recorded as one task row. Call this before
// service.StartSystemTaskRunner.
func RegisterScheduledSystemTasks() {
	service.RegisterSystemTaskHandler(channelTestHandler{})
	service.RegisterSystemTaskHandler(modelUpdateHandler{})
	service.RegisterSystemTaskHandler(midjourneyPollHandler{})
	service.RegisterSystemTaskHandler(asyncTaskPollHandler{})
	service.RegisterSystemTaskHandler(userLastUsedHandler{})
	service.RegisterSystemTaskHandler(pro20QuotaScanHandler{})
	service.RegisterSystemTaskHandler(topUpExpiryHandler{})
	service.RegisterSystemTaskHandler(userRetentionHandler{})
	service.RegisterSystemTaskHandler(userLevelHandler{})
	service.RegisterSystemTaskHandler(teamGoalPatrolHandler{})
	service.RegisterSystemTaskHandler(teamPlannerRecoveryHandler{})
	service.RegisterTeamVisualGatewayMaintenance()
	service.RegisterTeamVisualRevocationMaintenance()
	service.RegisterTeamWaitMaintenance()
	service.RegisterTeamTaskResultReviewMaintenance()
	service.RegisterTeamLoopMaintenance()
	service.RegisterTeamProjectArchiveMaintenance()
}

// teamPlannerRecoveryHandler is deliberately a durable wake pass rather than
// a model worker. Authentication material for the planner is request-scoped
// and is never persisted in SystemTask or reconstructed after a restart.
// An authenticated client resumes the recorded prepared/completed attempt via
// POST /api/team/runs/:run_id/plan.
type teamPlannerRecoveryHandler struct{}

func (teamPlannerRecoveryHandler) Type() string { return model.SystemTaskTypeTeamPlannerRecovery }
func (teamPlannerRecoveryHandler) Enabled() bool {
	return common.GetEnvOrDefaultBool("TEAM_EXECUTION_ENABLED", false) &&
		common.GetEnvOrDefaultBool("TEAM_PLANNER_ENABLED", false)
}
func (teamPlannerRecoveryHandler) Interval() time.Duration {
	return service.TeamPlannerRecoveryInterval
}
func (teamPlannerRecoveryHandler) NewPayload() any { return nil }
func (teamPlannerRecoveryHandler) ScheduledPayload(now time.Time, _ *model.SystemTask) (any, bool) {
	if !(teamPlannerRecoveryHandler{}).Enabled() {
		return nil, false
	}
	stale, err := (service.TeamPlannerService{DB: model.DB}).HasStalePlanningRuns(context.Background(), now.Unix(), 128)
	if err != nil {
		common.SysLog("team planner recovery scheduler query failed: " + err.Error())
		return nil, false
	}
	return nil, stale
}
func (teamPlannerRecoveryHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	// A row left over from an earlier opt-in must not become a backdoor when
	// either gate is later disabled. Finish it as a durable no-op; the ordinary
	// team and direct model paths remain untouched.
	if !(teamPlannerRecoveryHandler{}).Enabled() {
		finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusSucceeded, service.TeamPlannerRecoverySummary{Disabled: true}, nil)
		return
	}
	summary, err := (service.TeamPlannerService{DB: model.DB}).RecoverStalePlanningRuns(ctx, 128)
	if err != nil {
		finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusFailed, summary, err)
		return
	}
	finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusSucceeded, summary, nil)
}

// teamGoalPatrolHandler is a once-per-hour project-control pass. It is opt-in
// while team execution gates remain closed; enabling it does not enable team
// execution or affect direct model requests. It writes a positive/negative
// report and, when needed, a pending read-only expert patrol request. The
// patrol request has its own hourly quota and is not an ordinary issue help.
type teamGoalPatrolHandler struct{}

func (teamGoalPatrolHandler) Type() string { return model.SystemTaskTypeTeamGoalPatrol }
func (teamGoalPatrolHandler) Enabled() bool {
	return common.GetEnvOrDefaultBool("TEAM_GOAL_PATROL_ENABLED", false)
}
func (teamGoalPatrolHandler) Interval() time.Duration { return service.TeamGoalPatrolInterval }
func (teamGoalPatrolHandler) NewPayload() any         { return nil }
func (teamGoalPatrolHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	summary, err := (service.TeamRunService{DB: model.DB}).PatrolTeamGoals(ctx, 128)
	if err != nil {
		finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusFailed, summary, err)
		return
	}
	finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusSucceeded, summary, nil)
}

type userRetentionHandler struct{}

type userRetentionTaskPayload struct {
	AsOfDate string `json:"as_of_date"`
}

const userRetentionRetryInterval = 15 * time.Minute

func (userRetentionHandler) Type() string { return model.SystemTaskTypeUserRetention }
func (userRetentionHandler) Enabled() bool {
	return strings.TrimSpace(os.Getenv("ANSWER_RETENTION_EXPORT_BASE_URL")) != "" &&
		strings.TrimSpace(os.Getenv("NEW_API_RETENTION_EXPORT_HMAC_KEY_FILE")) != ""
}
func (userRetentionHandler) Interval() time.Duration { return userRetentionRetryInterval }
func (userRetentionHandler) NewPayload() any         { return nil }
func (userRetentionHandler) ScheduledPayload(now time.Time, latest *model.SystemTask) (any, bool) {
	location := retentionTaskLocation()
	localNow := now.In(location)
	boundary := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 10, 0, 0, location)
	if localNow.Before(boundary) {
		boundary = boundary.AddDate(0, 0, -1)
	}
	target := boundary.AddDate(0, 0, -1).Format("2006-01-02")
	payload := userRetentionTaskPayload{AsOfDate: target}
	if latest == nil {
		return payload, true
	}
	latestTarget := retentionTaskAsOfDate(latest)
	if latest.Status == model.SystemTaskStatusSucceeded && latestTarget >= target {
		return nil, false
	}
	if latest.Status == model.SystemTaskStatusFailed && latestTarget == target && now.Unix()-latest.UpdatedAt < int64(userRetentionRetryInterval.Seconds()) {
		return nil, false
	}
	return payload, true
}

func retentionTaskLocation() *time.Location {
	location, err := time.LoadLocation(model.RetentionBusinessTimezone)
	if err != nil {
		return time.FixedZone("Asia/Shanghai", 8*60*60)
	}
	return location
}

func retentionTaskAsOfDate(task *model.SystemTask) string {
	if task == nil {
		return ""
	}
	var payload userRetentionTaskPayload
	if strings.TrimSpace(task.Payload) != "" && task.DecodePayload(&payload) == nil && payload.AsOfDate != "" {
		return payload.AsOfDate
	}
	var result struct {
		AsOfDate string `json:"as_of_date"`
	}
	if strings.TrimSpace(task.Result) != "" && json.Unmarshal([]byte(task.Result), &result) == nil {
		return result.AsOfDate
	}
	return ""
}
func (userRetentionHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	var payload userRetentionTaskPayload
	if strings.TrimSpace(task.Payload) != "" {
		if err := task.DecodePayload(&payload); err != nil {
			finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusFailed, nil, err)
			return
		}
	}
	result, err := service.BuildRetentionSnapshots(ctx, payload.AsOfDate)
	if err != nil {
		finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusFailed, nil, err)
		return
	}
	finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusSucceeded, result, nil)
}

const epayPendingTopUpLifetime = 24 * time.Hour

type topUpExpiryHandler struct{}

func (topUpExpiryHandler) Type() string { return model.SystemTaskTypeTopUpExpiry }

func (topUpExpiryHandler) Enabled() bool { return true }

func (topUpExpiryHandler) Interval() time.Duration { return time.Hour }

func (topUpExpiryHandler) NewPayload() any { return nil }

func (topUpExpiryHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	cutoff := time.Now().Add(-epayPendingTopUpLifetime).Unix()
	expired, err := model.ExpirePendingTopUps(ctx, model.PaymentProviderEpay, cutoff, 1000)
	result := map[string]any{
		"payment_provider": model.PaymentProviderEpay,
		"cutoff":           cutoff,
		"expired_count":    expired,
	}
	if err != nil {
		finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusFailed, result, err)
		return
	}
	finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusSucceeded, result, nil)
}

type pro20QuotaScanHandler struct{}

func (pro20QuotaScanHandler) Type() string { return model.SystemTaskTypePro20QuotaScan }

func (pro20QuotaScanHandler) Enabled() bool { return true }

func (pro20QuotaScanHandler) Interval() time.Duration { return 5 * time.Minute }

func (pro20QuotaScanHandler) NewPayload() any { return nil }

func (pro20QuotaScanHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	summary, err := service.ScanPro20Quota(ctx)
	if err != nil {
		finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusFailed, summary, err)
		return
	}
	finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusSucceeded, summary, nil)
}

// userLastUsedHandler keeps the admin-visible activity timestamp close to the
// user's last billed request. The overlap avoids gaps after delayed execution.
type userLastUsedHandler struct{}

func (userLastUsedHandler) Type() string { return model.SystemTaskTypeUserLastUsed }

func (userLastUsedHandler) Enabled() bool { return true }

func (userLastUsedHandler) Interval() time.Duration { return time.Hour }

func (userLastUsedHandler) NewPayload() any { return nil }

func (userLastUsedHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	summary, err := model.SyncUserLastUsedAtSince(ctx, time.Now().Add(-2*time.Hour).Unix())
	if err != nil {
		finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusFailed, summary, err)
		return
	}
	finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusSucceeded, summary, nil)
}

// channelTestHandler runs the scheduled "test all channels" job. Enablement and
// cadence still come from the monitor settings; only the execution path moved
// into the system task runner.
type channelTestHandler struct{}

func (channelTestHandler) Type() string { return model.SystemTaskTypeChannelTest }

func (channelTestHandler) Enabled() bool {
	return operation_setting.GetMonitorSetting().AutoTestChannelEnabled
}

func (channelTestHandler) Interval() time.Duration {
	minutes := operation_setting.GetMonitorSetting().AutoTestChannelMinutes
	if minutes <= 0 {
		minutes = 10
	}
	return time.Duration(minutes * float64(time.Minute))
}

func (channelTestHandler) NewPayload() any { return nil }

// channelTestTaskPayload controls one channel_test run. A nil/empty payload is a
// scheduled run, which uses the configured monitor ChannelTestMode and does not
// notify. A manual "test all channels" trigger sets Mode=scheduled_all and
// Notify=true to reproduce the legacy manual behavior (test every channel and
// notify root on completion).
type channelTestTaskPayload struct {
	Mode   string `json:"mode,omitempty"`
	Notify bool   `json:"notify,omitempty"`
}

func (channelTestHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	payload := channelTestTaskPayload{}
	if err := task.DecodePayload(&payload); err != nil {
		finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusFailed, nil, err)
		return
	}
	summary, err := runChannelTestTask(ctx, payload.Mode, payload.Notify, service.NewSystemTaskProgressReporter(task, runnerID))
	if err != nil {
		finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusFailed, nil, err)
		return
	}
	finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusSucceeded, summary, nil)
}

// modelUpdateHandler runs the scheduled upstream model update detection job.
type modelUpdateHandler struct{}

func (modelUpdateHandler) Type() string { return model.SystemTaskTypeModelUpdate }

func (modelUpdateHandler) Enabled() bool {
	return common.GetEnvOrDefaultBool("CHANNEL_UPSTREAM_MODEL_UPDATE_TASK_ENABLED", false)
}

func (modelUpdateHandler) Interval() time.Duration {
	intervalMinutes := common.GetEnvOrDefault(
		"CHANNEL_UPSTREAM_MODEL_UPDATE_TASK_INTERVAL_MINUTES",
		channelUpstreamModelUpdateTaskDefaultIntervalMinutes,
	)
	if intervalMinutes < 1 {
		intervalMinutes = channelUpstreamModelUpdateTaskDefaultIntervalMinutes
	}
	return time.Duration(intervalMinutes) * time.Minute
}

func (modelUpdateHandler) NewPayload() any { return nil }

// modelUpdateTaskPayload controls one model_update run. A scheduled run
// (Manual=false) respects the per-channel minimum check interval and may
// auto-apply detected models when a channel has auto-sync enabled. A manual
// "detect all" trigger sets Manual=true to reproduce the legacy detect-all
// semantics: force a re-check regardless of the interval and never auto-apply,
// so the admin reviews and applies changes explicitly.
type modelUpdateTaskPayload struct {
	Manual bool `json:"manual,omitempty"`
}

func (modelUpdateHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	payload := modelUpdateTaskPayload{}
	if err := task.DecodePayload(&payload); err != nil {
		finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusFailed, nil, err)
		return
	}
	summary := runChannelUpstreamModelUpdateTaskOnce(ctx, payload.Manual, !payload.Manual, service.NewSystemTaskProgressReporter(task, runnerID))
	finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusSucceeded, summary, nil)
}

// midjourneyPollHandler runs one Midjourney polling pass per scheduled run.
// Enabled() folds the "are there unfinished tasks?" check into enablement so the
// scheduler creates no row when the system is idle; only when at least one
// Midjourney task is in progress does a row get scheduled.
type midjourneyPollHandler struct{}

func (midjourneyPollHandler) Type() string { return model.SystemTaskTypeMidjourneyPoll }

func (midjourneyPollHandler) Enabled() bool {
	return constant.UpdateTask && model.HasUnfinishedMidjourneyTasks()
}

func (midjourneyPollHandler) Interval() time.Duration { return 15 * time.Second }

func (midjourneyPollHandler) NewPayload() any { return nil }

func (midjourneyPollHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	summary := runMidjourneyTaskUpdateOnce(ctx, service.NewSystemTaskProgressReporter(task, runnerID))
	finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusSucceeded, summary, nil)
}

// asyncTaskPollHandler runs one async-task (Suno/video) polling pass per
// scheduled run. Like midjourneyPollHandler, Enabled() folds in the unfinished
// task existence check so an idle system schedules no rows.
type asyncTaskPollHandler struct{}

func (asyncTaskPollHandler) Type() string { return model.SystemTaskTypeAsyncTaskPoll }

func (asyncTaskPollHandler) Enabled() bool {
	return constant.UpdateTask && model.HasUnfinishedSyncTasks()
}

func (asyncTaskPollHandler) Interval() time.Duration { return 15 * time.Second }

func (asyncTaskPollHandler) NewPayload() any { return nil }

func (asyncTaskPollHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	summary := service.RunTaskPollingOnce(ctx, service.NewSystemTaskProgressReporter(task, runnerID))
	finishSystemTaskHandler(task, runnerID, model.SystemTaskStatusSucceeded, summary, nil)
}

func finishSystemTaskHandler(task *model.SystemTask, runnerID string, status model.SystemTaskStatus, result any, runErr error) {
	errorMessage := ""
	if runErr != nil {
		errorMessage = runErr.Error()
	}
	if err := model.FinishSystemTask(task.TaskID, runnerID, status, result, errorMessage); err != nil {
		common.SysLog(fmt.Sprintf("system task %s failed to persist result: %v", task.TaskID, err))
	}
}
