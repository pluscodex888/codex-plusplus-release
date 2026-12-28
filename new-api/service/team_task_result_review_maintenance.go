package service

import (
	"context"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"time"
)

type teamTaskResultReviewHandler struct{}

func RegisterTeamTaskResultReviewMaintenance() {
	RegisterSystemTaskHandler(teamTaskResultReviewHandler{})
}
func (teamTaskResultReviewHandler) Type() string { return "team_task_result_review" }

// Observation has no production/model side effects and remains enabled while
// execution is OFF. All dispatch still uses the original execution gates.
func (teamTaskResultReviewHandler) Enabled() bool           { return true }
func (teamTaskResultReviewHandler) Interval() time.Duration { return time.Minute }
func (teamTaskResultReviewHandler) NewPayload() any         { return nil }
func (h teamTaskResultReviewHandler) ScheduledPayload(now time.Time, latest *model.SystemTask) (any, bool) {
	if latest != nil && now.Unix()-latest.UpdatedAt < 60 || model.DB == nil {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var task model.TeamTask
	liveRuns := model.DB.WithContext(ctx).Model(&model.TeamRun{}).Select("id").Where("state NOT IN ?", []string{"canceled", "completed", "succeeded"})
	err := model.DB.WithContext(ctx).Select("id").Where("(result_review_due_at IS NULL OR result_review_due_at <= ?) AND state NOT IN ? AND run_id IN (?)", now.Unix(), []string{"succeeded", "canceled", "superseded"}, liveRuns).Limit(1).Find(&task).Error
	if err != nil {
		common.SysError("task_result_review_probe_failed: " + err.Error())
		return nil, false
	}
	return nil, task.ID != ""
}
func (teamTaskResultReviewHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	result, err := (TeamRunService{DB: model.DB}).ScanTaskResultReviews(ctx, time.Now().Unix(), teamTaskResultReviewBatch)
	status, message := model.SystemTaskStatusSucceeded, ""
	if err != nil {
		status, message = model.SystemTaskStatusFailed, "task_result_review_scan_deferred"
		common.SysError(message + ": " + err.Error())
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	if err = model.FinishSystemTaskWithContext(finish, task.TaskID, runnerID, status, result, message); err != nil {
		common.SysError("task_result_review_receipt_deferred: " + err.Error())
	}
}
