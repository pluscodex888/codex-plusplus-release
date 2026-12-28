package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TeamPlannerRecoverySummary is intentionally small and contains no owner,
// prompt or authorization material. It is safe to put in the SystemTask
// result and is useful for operator diagnostics.
type TeamPlannerRecoverySummary struct {
	Scanned  int  `json:"scanned"`
	Marked   int  `json:"marked"`
	Skipped  int  `json:"skipped"`
	Disabled bool `json:"disabled,omitempty"`
}

const teamPlannerRecoveryStaleAfter = TeamPlannerRecoveryInterval

// RecoverStalePlanningRuns records a durable wake for planning runs whose
// planner attempt is missing or has remained prepared/completed past the
// bounded handoff window. It never claims, sends, bills, or replays a model
// request. A later authenticated POST /plan supplies the current credential
// and uses the existing idempotent Prepare/Claim/ProposeStored path.
func (s TeamPlannerService) RecoverStalePlanningRuns(ctx context.Context, limit int) (TeamPlannerRecoverySummary, error) {
	if s.DB == nil {
		return TeamPlannerRecoverySummary{}, errors.New("team planner recovery database is required")
	}
	if limit <= 0 || limit > 128 {
		limit = 128
	}
	var runs []model.TeamRun
	if err := s.DB.WithContext(ctx).
		Where("state = ?", "planning").
		Order("updated_at asc, id asc").
		Limit(limit).
		Find(&runs).Error; err != nil {
		return TeamPlannerRecoverySummary{}, err
	}
	summary := TeamPlannerRecoverySummary{Scanned: len(runs)}
	for i := range runs {
		marked, err := s.markStalePlannerWake(ctx, runs[i].ID, time.Now().Unix())
		if err != nil {
			return summary, err
		}
		if marked {
			summary.Marked++
		} else {
			summary.Skipped++
		}
	}
	return summary, nil
}

// HasStalePlanningRuns is a read-only scheduler hint. It mirrors the same
// classification used by RecoverStalePlanningRuns so an active model worker
// does not create a new SystemTask every poll interval. The final decision is
// still made under the run lock by markStalePlannerWake.
func (s TeamPlannerService) HasStalePlanningRuns(ctx context.Context, now int64, limit int) (bool, error) {
	if s.DB == nil {
		return false, errors.New("team planner recovery database is required")
	}
	if limit <= 0 || limit > 128 {
		limit = 128
	}
	var runs []model.TeamRun
	if err := s.DB.WithContext(ctx).Where("state = ? AND next_action <> ?", "planning", "planner_resume_required").Order("updated_at asc, id asc").Limit(limit).Find(&runs).Error; err != nil {
		return false, err
	}
	for i := range runs {
		reason, _, err := plannerWakeReason(s.DB.WithContext(ctx), runs[i], now)
		if err != nil {
			return false, err
		}
		if reason != "" {
			return true, nil
		}
	}
	return false, nil
}

func (s TeamPlannerService) markStalePlannerWake(ctx context.Context, runID string, now int64) (bool, error) {
	marked := false
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var run model.TeamRun
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", runID).First(&run).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		if run.State != "planning" {
			return nil
		}
		reason, attemptID, err := plannerWakeReason(tx, run, now)
		if err != nil || reason == "" {
			return err
		}
		if reason == "root_deadline_expired" || reason == "attempt_deadline_expired" || reason == "insufficient_attempt_window" || reason == "execution_clock_regressed" {
			var attempt model.TeamPlannerAttempt
			if err := tx.Where("id = ? AND run_id = ? AND owner_key = ?", attemptID, run.ID, run.OwnerKey).First(&attempt).Error; err != nil {
				return err
			}
			if err := stopTeamPlannerDeadline(tx, &run, attempt, reason, now); err != nil {
				return err
			}
			marked = true
			return nil
		}
		nextCheck := now + int64(TeamPlannerRecoveryInterval/time.Second)
		run.NextAction = "planner_resume_required"
		run.NextCheckAt = nextCheck
		run.UpdatedAt = now
		if err := tx.Save(&run).Error; err != nil {
			return err
		}
		if err := persistTeamRunEventTx(tx, &run, "planner.resume_required", map[string]any{
			"reason":        reason,
			"next_action":   run.NextAction,
			"next_check_at": nextCheck,
			"attempt_id":    attemptID,
			"coordinator":   model.TeamRoleAssistant,
		}); err != nil {
			return err
		}
		marked = true
		return nil
	})
	return marked, err
}

func plannerWakeReason(tx *gorm.DB, run model.TeamRun, now int64) (string, string, error) {
	if run.State != "planning" || run.NextAction == "planner_resume_required" && run.NextCheckAt > now {
		return "", "", nil
	}
	var attempt model.TeamPlannerAttempt
	attemptErr := tx.Where("run_id = ?", run.ID).Order("created_at desc, id desc").First(&attempt).Error
	switch {
	case errors.Is(attemptErr, gorm.ErrRecordNotFound):
		// A process can die after the Run transaction commits but before
		// Prepare. Wait out the initial request handoff window first.
		if now-run.CreatedAt < int64(teamPlannerRecoveryStaleAfter/time.Second) {
			return "", "", nil
		}
		return "planner_attempt_missing", "", nil
	case attemptErr != nil:
		return "", "", attemptErr
	}
	var step model.TeamModelStep
	if err := tx.Where("id = ? AND run_id = ?", attempt.ID, run.ID).First(&step).Error; err != nil {
		return "", attempt.ID, err
	}
	stored, policy, err := loadTeamPlannerDeadline(tx, attempt)
	if err != nil {
		return "", attempt.ID, err
	}
	if reason := teamPlannerDeadlineReason(stored, policy, now, step.State == "prepared" && stored.AttemptStartedAt == 0); reason != "" {
		return reason, attempt.ID, nil
	}
	if now-attempt.CreatedAt < int64(teamPlannerRecoveryStaleAfter/time.Second) {
		return "", attempt.ID, nil
	}
	switch step.State {
	case "prepared":
		// An unexpired claim belongs to a live request; never signal a
		// second worker while that request may still be in flight.
		if attempt.ClaimID != "" && attempt.ClaimExpiresAt >= now {
			return "", attempt.ID, nil
		}
		return "planner_prepared_unclaimed", attempt.ID, nil
	case "completed":
		// The model response is already charged and stored; recovery only
		// needs an authenticated caller to ProposeStored it.
		return "planner_completed_unproposed", attempt.ID, nil
	default:
		return "", attempt.ID, nil
	}
}
