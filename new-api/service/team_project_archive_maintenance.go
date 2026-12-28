package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const teamProjectArchiveTaskType = "team_project_record_maintenance"

type teamProjectArchiveMaintenanceState struct {
	QueueAfterCaptureID  string                         `json:"queue_after_capture_id"`
	UnifiedProgress      *TeamProjectRecordQueueAdvance `json:"unified_progress,omitempty"`
	RecordAfterProjectID string                         `json:"record_after_project_id"`
	RecordProgress       *TeamProjectRecordAdvance      `json:"record_progress,omitempty"`
	AfterProjectID       string                         `json:"after_project_id"`
	Observed             int                            `json:"observed"`
	Frozen               int                            `json:"frozen"`
	DocumentPages        int                            `json:"document_pages"`
	LoopFeeds            int                            `json:"loop_feeds"`
	Verified             int                            `json:"verified"`
	PartsPublished       int                            `json:"parts_published"`
	PreparationSteps     int                            `json:"preparation_steps"`
	Deferred             []string                       `json:"deferred"`
}

type teamProjectArchiveMaintenanceHandler struct{}

func RegisterTeamProjectArchiveMaintenance() {
	RegisterSystemTaskHandler(teamProjectArchiveMaintenanceHandler{})
}
func (teamProjectArchiveMaintenanceHandler) Type() string            { return teamProjectArchiveTaskType }
func (teamProjectArchiveMaintenanceHandler) Enabled() bool           { return true }
func (teamProjectArchiveMaintenanceHandler) Interval() time.Duration { return time.Minute }
func (teamProjectArchiveMaintenanceHandler) NewPayload() any {
	return teamProjectArchiveMaintenanceState{}
}
func (h teamProjectArchiveMaintenanceHandler) ScheduledPayload(now time.Time, latest *model.SystemTask) (any, bool) {
	if model.DB == nil || latest != nil && now.Unix()-latest.UpdatedAt < 60 {
		return nil, false
	}
	state := teamProjectArchiveMaintenanceState{}
	if latest != nil {
		raw := latest.State
		if (latest.Status == model.SystemTaskStatusSucceeded || latest.Status == model.SystemTaskStatusFailed) && latest.Result != "" && latest.Result != "null" {
			raw = latest.Result
		}
		if raw != "" {
			if common.Unmarshal([]byte(raw), &state) != nil {
				state.AfterProjectID = ""
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var p model.TeamProject
	err := model.DB.WithContext(ctx).Select("id").Where("ai_enabled = ?", true).Limit(1).Find(&p).Error
	if err != nil {
		common.SysError("team_project_record_probe_failed")
		return nil, false
	}
	return teamProjectArchiveMaintenanceState{AfterProjectID: state.AfterProjectID, RecordAfterProjectID: state.RecordAfterProjectID, QueueAfterCaptureID: state.QueueAfterCaptureID}, p.ID != ""
}

func (h teamProjectArchiveMaintenanceHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	window, cancel := context.WithTimeout(ctx, 75*time.Second)
	defer cancel()
	state := teamProjectArchiveMaintenanceState{Deferred: []string{}}
	if err := task.DecodePayload(&state); err != nil {
		state.Deferred = append(state.Deferred, "invalid_maintenance_cursor")
		h.finish(ctx, task, runnerID, state, true)
		return
	}
	var projects []model.TeamProject
	err := model.DB.WithContext(window).Where("ai_enabled = ? AND id > ?", true, state.AfterProjectID).Order("id").Limit(20).Find(&projects).Error
	if err != nil {
		state.Deferred = append(state.Deferred, "project_query_failed")
		h.finish(ctx, task, runnerID, state, true)
		return
	}
	s := TeamProjectArchiveService{DB: model.DB}
	registry, registryErr := LoadTeamProjectRepositoryRegistry()
	if registryErr != nil {
		state.Deferred = append(state.Deferred, "repository_registry_unavailable")
	}
	observation, cancelObservation := context.WithTimeout(window, 30*time.Second)
	defer cancelObservation()
	for _, p := range projects {
		if observation.Err() != nil {
			break
		}
		if registryErr == nil && p.RepositoryBindingID != "" {
			// The measured cold path includes branch lookup, filtered fetch and
			// lazy blob retrieval (~6s). Keep it bounded within the 30s parent,
			// without imposing an impossible five-second success condition.
			feedContext, cancelFeed := context.WithTimeout(observation, 10*time.Second)
			feed, feedErr := (TeamProjectDocumentImportService{DB: model.DB, Registry: registry}).ImportLoopObservationFeed(feedContext, p.UserID, p.ID)
			cancelFeed()
			if feedErr != nil {
				state.Deferred = append(state.Deferred, "loop_feed_deferred:"+p.ID+":"+teamProjectArchiveErrorCode(feedErr))
			} else if feed != nil && !feed.Reused {
				if feed.State == "accepted" {
					state.LoopFeeds++
				}
				if feed.State == "rejected" {
					state.Deferred = append(state.Deferred, "loop_feed_rejected:"+p.ID+":"+feed.Reason)
				}
			}
			pageContext, cancelPage := context.WithTimeout(observation, 10*time.Second)
			_, importErr := (TeamProjectDocumentImportService{DB: model.DB, Registry: registry}).ImportNextPage(pageContext, p.UserID, p.ID)
			cancelPage()
			if importErr != nil {
				state.Deferred = append(state.Deferred, "document_import_deferred:"+p.ID+":"+teamProjectArchiveErrorCode(importErr))
			} else {
				state.DocumentPages++
			}
		}
		if _, err = s.Freeze(observation, p.UserID, p.ID, task.TaskID); err != nil {
			state.Deferred = append(state.Deferred, "snapshot_deferred:"+p.ID+":"+teamProjectArchiveErrorCode(err))
		} else {
			state.Frozen++
		}
		state.Observed++
		state.AfterProjectID = p.ID
		if err = model.UpdateSystemTaskStateWithContext(window, task.TaskID, runnerID, state); err != nil {
			state.Deferred = append(state.Deferred, "maintenance_cursor_receipt_pending")
			h.finish(ctx, task, runnerID, state, true)
			return
		}
	}
	if len(projects) < 20 && state.Observed == len(projects) {
		state.AfterProjectID = ""
	}
	if registryErr == nil {
		s.Registry = registry
		cancelObservation()
		if err = h.advanceProjectRecords(window, s, runnerID+":"+task.TaskID, &state); err != nil {
			state.Deferred = append(state.Deferred, "records_deferred:"+state.RecordAfterProjectID+":"+teamRecordSafeError(err))
		}
		if err = model.UpdateSystemTaskStateWithContext(window, task.TaskID, runnerID, state); err != nil {
			state.Deferred = append(state.Deferred, "record_cursor_receipt_pending")
		}
		if err = h.advanceRecordQueue(window, s, runnerID+":"+task.TaskID, &state, func() error {
			return model.UpdateSystemTaskStateWithContext(window, task.TaskID, runnerID, state)
		}); err != nil {
			state.Deferred = append(state.Deferred, "unified_records_deferred:"+state.QueueAfterCaptureID+":"+teamRecordSafeError(err))
		}
		var due model.TeamProjectProgressSnapshot
		err = model.DB.WithContext(window).Where("archive_state <> ? AND binding_id <> '' AND next_retry_at <= ? AND lease_until <= ?", "verified", s.now(), s.now()).Order("next_retry_at, created_at, id").Limit(1).Find(&due).Error
		if err != nil {
			state.Deferred = append(state.Deferred, "archive_query_failed")
		} else if due.ID != "" {
			if err = h.advanceArchive(window, s, due, runnerID+":"+task.TaskID, &state); err != nil {
				state.Deferred = append(state.Deferred, "archive_deferred:"+due.ID+":"+teamProjectArchiveErrorCode(err))
			}
		}
	}
	h.finish(ctx, task, runnerID, state, len(state.Deferred) > 0)
}

// Advance one project per invocation, independently of the legacy observation
// cursor. A deferred project cannot monopolize every subsequent invocation.
func (teamProjectArchiveMaintenanceHandler) advanceProjectRecords(ctx context.Context, s TeamProjectArchiveService, worker string, state *teamProjectArchiveMaintenanceState) error {
	window, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var project model.TeamProject
	query := s.DB.WithContext(window).Where("ai_enabled = ? AND repository_binding_id <> ''", true)
	if err := query.Where("id > ?", state.RecordAfterProjectID).Order("id").Limit(1).Find(&project).Error; err != nil {
		return err
	}
	if project.ID == "" && state.RecordAfterProjectID != "" {
		if err := s.DB.WithContext(window).Where("ai_enabled = ? AND repository_binding_id <> ''", true).Order("id").Limit(1).Find(&project).Error; err != nil {
			return err
		}
	}
	if project.ID == "" {
		state.RecordAfterProjectID = ""
		return nil
	}
	state.RecordAfterProjectID = project.ID
	result, err := s.advanceCurrentRecordCapture(window, project.UserID, project.ID, worker)
	state.RecordProgress = result
	return err
}

// The handler still selects just one due snapshot in its existing fair order.
// Cheap committed preparation items may advance together; becoming publishable
// ends this window rather than silently spending another Git upload window.
func (teamProjectArchiveMaintenanceHandler) advanceArchive(ctx context.Context, s TeamProjectArchiveService, due model.TeamProjectProgressSnapshot, worker string, state *teamProjectArchiveMaintenanceState) error {
	read := func(readContext context.Context) (model.TeamProjectProgressSnapshot, error) {
		var row model.TeamProjectProgressSnapshot
		if err := s.DB.WithContext(readContext).Select("id, revision, archive_state, partition_receipts_json").First(&row, "id = ?", due.ID).Error; err != nil {
			return row, errors.New("team_archive_receipt_read_pending")
		}
		return row, nil
	}
	if teamProjectArchiveIsPreparing(due.ArchiveState) {
		window, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		for steps := 0; steps < 32 && teamProjectArchiveIsPreparing(due.ArchiveState); steps++ {
			if window.Err() != nil {
				return nil
			}
			if err := s.PrepareOne(window, due.ID, worker); err != nil {
				return err
			}
			current, err := read(window)
			if err != nil {
				return err
			}
			if current.Revision <= due.Revision {
				return nil
			}
			state.PreparationSteps++
			due = current
		}
		return nil
	}
	if err := s.Publish(ctx, due.ID, worker); err != nil {
		return err
	}
	published, err := read(ctx)
	if err != nil {
		return err
	}
	if published.PartitionReceiptsJSON != due.PartitionReceiptsJSON {
		state.PartsPublished++
	}
	if published.ArchiveState == "verified" {
		state.Verified++
	}
	return nil
}

func (teamProjectArchiveMaintenanceHandler) finish(ctx context.Context, task *model.SystemTask, runnerID string, state teamProjectArchiveMaintenanceState, failed bool) {
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	status, message := model.SystemTaskStatusSucceeded, ""
	if failed {
		status, message = model.SystemTaskStatusFailed, "project_records_partially_deferred"
	}
	if err := model.FinishSystemTaskWithContext(finish, task.TaskID, runnerID, status, state, message); err != nil {
		common.SysError("team_project_record_receipt_deferred")
	}
}
