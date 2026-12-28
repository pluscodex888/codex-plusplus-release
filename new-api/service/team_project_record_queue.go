package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// This is maintenance progress only. Verified does not accept a business task
// or imply that documents not yet imported were present in the frozen capture.
type TeamProjectRecordQueueAdvance struct {
	CaptureID      string                    `json:"capture_id"`
	Scope          string                    `json:"scope"`
	Stage          string                    `json:"stage"`
	Execution      *TeamProjectRecordAdvance `json:"execution,omitempty"`
	Actions        int                       `json:"actions"`
	PublishedSteps int64                     `json:"published_steps"`
	Verified       bool                      `json:"verified"`
	GitCommit      string                    `json:"git_commit,omitempty"`
	LookupReady    bool                      `json:"lookup_ready"`
}

// Use a keyset over all ready cuts, not just the active-capture selector.
// Publication rows retain failure history; waiting rows do not consume the
// queue's work slot. Identity and repository permission are rechecked on use.
func (s TeamProjectArchiveService) nextRecordQueueCut(ctx context.Context, after string) (*model.TeamProjectFactCapture, error) {
	now := s.now()
	query := s.DB.WithContext(ctx).Table("team_project_fact_captures AS c").Select("c.*").
		Joins("JOIN team_projects AS p ON p.id = c.project_id AND p.owner_key = c.owner_key AND p.user_id = c.user_id").
		Joins("JOIN team_project_repository_bindings AS b ON b.id = p.repository_binding_id AND b.id = c.binding_id AND b.revision = c.binding_revision AND b.owner_key = c.owner_key AND b.project_id = c.project_id").
		Joins("LEFT JOIN team_project_record_gits AS r ON r.capture_id = c.id AND r.owner_key = c.owner_key AND r.project_id = c.project_id AND r.binding_id = b.id AND r.binding_revision = b.revision").
		Joins("LEFT JOIN team_project_record_lookups AS l ON l.head_id = r.id").
		Joins("LEFT JOIN team_project_execution_gits AS e ON e.capture_id = c.id AND e.owner_key = c.owner_key AND e.project_id = c.project_id AND e.binding_id = b.id AND e.binding_revision = b.revision").
		Joins("LEFT JOIN team_project_execution_indices AS i ON i.capture_id = c.id").
		Where("c.state = ? AND c.cancel_requested = ? AND p.ai_enabled = ? AND b.private = ? AND b.authorization_ref <> '' AND b.state IN ?", "ready", false, true, true, []string{"authorized", "verified"}).
		Where("r.id IS NULL OR (r.state <> ? AND r.next_retry_at <= ? AND r.lease_until <= ? AND (r.state <> ? OR r.failed_implementation <> ?)) OR (r.state = ? AND (l.head_id IS NULL OR (l.state <> ? AND l.next_retry_at <= ? AND (l.state <> ? OR l.failed_implementation <> ?))))", "verified", now, now, "needs_review", recordGitImplementation, "verified", "indexed", now, "needs_review", recordLookupImplementation).
		Where("e.id IS NULL OR e.state = ? OR (e.next_retry_at <= ? AND e.lease_until <= ? AND (e.state <> ? OR e.failed_implementation <> ?))", "verified", now, now, "needs_review", executionGitImplementation).
		Where("i.capture_id IS NULL OR i.state = ? OR (i.next_retry_at <= ? AND i.lease_until <= ? AND (i.state <> ? OR i.failed_reader_revision <> ?))", "indexed", now, now, "needs_review", s.executionReaderRevision())
	var cut model.TeamProjectFactCapture
	if err := query.Session(&gorm.Session{}).Where("c.id > ?", after).Order("c.id").Limit(1).Find(&cut).Error; err != nil {
		return nil, err
	}
	if cut.ID == "" && after != "" {
		if err := query.Session(&gorm.Session{}).Order("c.id").Limit(1).Find(&cut).Error; err != nil {
			return nil, err
		}
	}
	if cut.ID == "" {
		return nil, nil
	}
	return &cut, nil
}

func (teamProjectArchiveMaintenanceHandler) advanceRecordQueue(ctx context.Context, s TeamProjectArchiveService, worker string, state *teamProjectArchiveMaintenanceState, checkpoint func() error) error {
	window, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	cut, err := s.nextRecordQueueCut(window, state.QueueAfterCaptureID)
	if err != nil {
		return err
	}
	state.UnifiedProgress = nil
	if cut == nil {
		state.QueueAfterCaptureID = ""
		return nil
	}
	state.QueueAfterCaptureID = cut.ID
	state.UnifiedProgress = &TeamProjectRecordQueueAdvance{CaptureID: cut.ID, Scope: "captured_project_records", Stage: "selected"}
	// Save before any upload: a timeout/crash must not restart at a failing
	// predecessor and starve the rest of the queue on every maintenance tick.
	if checkpoint != nil {
		if err = checkpoint(); err != nil {
			return errors.New("team_record_queue_cursor_not_saved")
		}
	}
	return s.advanceQueuedRecordCut(window, *cut, worker, state.UnifiedProgress)
}

func (s TeamProjectArchiveService) advanceQueuedRecordCut(ctx context.Context, cut model.TeamProjectFactCapture, worker string, out *TeamProjectRecordQueueAdvance) error {
	p, b, err := recordProjectScope(ctx, s, cut.UserID, cut.ProjectID)
	if err != nil {
		return err
	}
	if cut.OwnerKey != p.OwnerKey || cut.BindingID != b.ID || cut.BindingRevision != b.Revision || cut.CancelRequested {
		return errors.New("team_record_queue_scope_changed")
	}
	out.Stage = "execution_evidence"
	out.Execution, err = s.advanceRecordCut(ctx, *p, b, &cut, worker, true)
	if err != nil && (err.Error() == "team_execution_index_not_due" || err.Error() == "team_execution_index_busy" || err.Error() == "team_execution_git_busy") {
		out.Stage = "waiting"
		return nil
	}
	if err != nil || !out.Execution.Verified {
		return err
	}
	out.Stage = "project_records"
	for n := 0; n < 32; n++ {
		if ctx.Err() != nil {
			return nil
		}
		if end, ok := ctx.Deadline(); ok && time.Until(end) < 2*time.Second {
			return nil
		}
		var before model.TeamProjectRecordGit
		err = recordGitQuery(s.DB.WithContext(ctx), *p, b, cut.ID).First(&before).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		after, err := s.AdvanceProjectRecordGit(ctx, p.UserID, p.ID, cut.ID, worker)
		if err != nil {
			// A concurrent claim/retry is a wait, not another failed upload.
			if err.Error() == "team_record_git_not_due" || err.Error() == "team_record_git_busy" {
				out.Stage = "waiting"
				return nil
			}
			return err
		}
		out.Actions++
		out.PublishedSteps += after.StepCount - before.StepCount
		if after.State == "verified" {
			out.Stage, out.Verified, out.GitCommit = "verified", true, after.GitCommit
			lookup, e := s.AdvanceRecordLookup(ctx, p.UserID, p.ID, after.ID)
			if e != nil {
				return e
			}
			out.LookupReady = lookup.State == "indexed"
			if !out.LookupReady {
				out.Stage = "indexing_records"
			}
			return nil
		}
		if after.Revision == before.Revision || out.PublishedSteps >= 8 {
			return nil
		}
	}
	return nil
}
