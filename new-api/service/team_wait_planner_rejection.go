package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const teamPlannerRejectionWait = "planner_rejection_review"

// The rejection is the work item, even before the first child task exists.
// NOT EXISTS makes restart/backfill bounded without repeatedly visiting handled
// failures. User pause/cancel, newer events, and other owners are not eligible.
func unreviewedPlannerRejections(db *gorm.DB) *gorm.DB {
	return db.Model(&model.TeamRunEvent{}).
		Joins("JOIN team_runs AS r ON r.id = team_run_events.run_id AND r.event_sequence = team_run_events.sequence").
		Where("team_run_events.kind = ? AND r.state = ? AND r.next_action = ?", "planner.rejected", "paused", "review_planner_result").
		Where("NOT EXISTS (SELECT 1 FROM team_wait_records AS w WHERE w.run_id = r.id AND w.owner_key = r.owner_key AND w.kind = ? AND w.source_event_id = team_run_events.id)", teamPlannerRejectionWait)
}

// ObservePlannerRejections is deterministic assistant work: consume the saved
// failure, classify the next action, and persist the result. No tokens, retry,
// budget mutation, task creation, or business acceptance is authorized here.
// It is also usable by a local runner with only TeamWaitRecord migrated.
func (s TeamWaitService) ObservePlannerRejections(ctx context.Context, limit int) (int, error) {
	if s.DB == nil {
		return 0, errors.New("planner rejection observation database is required")
	}
	if limit < 1 || limit > teamWaitBatchLimit {
		limit = teamWaitBatchLimit
	}
	var events []model.TeamRunEvent
	if err := unreviewedPlannerRejections(s.DB.WithContext(ctx)).Select("team_run_events.*").Order("team_run_events.id").Limit(limit).Find(&events).Error; err != nil {
		return 0, err
	}
	processed := 0
	for _, event := range events {
		err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var run model.TeamRun
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&run, "id = ?", event.RunID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return nil
				}
				return err
			}
			if run.State != "paused" || run.NextAction != "review_planner_result" || run.EventSequence != event.Sequence {
				return nil
			}
			return recordTeamPlannerRejectionReview(tx, run, event, s.now().Unix())
		})
		if err != nil {
			return processed, err
		}
		processed++
	}
	return processed, nil
}

func recordTeamPlannerRejectionReview(tx *gorm.DB, run model.TeamRun, event model.TeamRunEvent, now int64) error {
	var body struct {
		AttemptID string `json:"attempt_id"`
	}
	validBody := common.Unmarshal([]byte(event.Payload), &body) == nil && body.AttemptID != ""
	row := teamWaitBase(run, teamPlannerRejectionWait, body.AttemptID, now)
	row.ID = teamScopeKey(row.ID, event.ID)
	row.SourceEventID, row.EvidenceRef = event.ID, fmt.Sprintf("team-run-event:%d", event.ID)
	row.StartedAt, row.DeadlineAt = event.CreatedAt, event.CreatedAt
	row.State, row.NextCheckAt = "needs_attention", 0
	row.ReasonCode, row.NextAction = "planner_rejection_source_invalid", "restore_saved_planner_evidence_without_replay"
	// Do not read changing facts or slide timestamps after this failure has
	// already been handled. A new authorized outcome creates a new source event.
	var count int64
	if err := tx.Model(&model.TeamWaitRecord{}).Where("id = ?", row.ID).Count(&count).Error; err != nil || count > 0 {
		return err
	}
	if validBody && event.CreatedAt > 0 {
		var attempt model.TeamPlannerAttempt
		err := tx.Where("id = ? AND run_id = ? AND owner_key = ?", body.AttemptID, run.ID, run.OwnerKey).First(&attempt).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil {
			row.SourceKind, row.SourceID = "team_planner_request_digest", attempt.RequestDigest
			reason, next, err := classifyTeamPlannerRejection(tx, run, attempt)
			if err != nil {
				return err
			}
			row.ReasonCode, row.NextAction = reason, next
		}
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
}

func classifyTeamPlannerRejection(tx *gorm.DB, run model.TeamRun, attempt model.TeamPlannerAttempt) (string, string, error) {
	invalid := func() (string, string, error) {
		return "planner_rejection_source_invalid", "restore_saved_planner_evidence_without_replay", nil
	}
	var step model.TeamModelStep
	if err := tx.Where("id = ? AND run_id = ?", attempt.ID, run.ID).First(&step).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return invalid()
		}
		return "", "", err
	}
	if attempt.RunVersion != run.Version || attempt.WorkerEpoch != run.WorkerEpoch || attempt.InputSnapshotID != run.InputSnapshotID || attempt.TurnID != "" && attempt.TurnID != run.LatestTurnID {
		return invalid()
	}
	if step.State != "completed" || step.BillingConfirmed == nil || !*step.BillingConfirmed {
		return "planner_rejection_outcome_unreconciled", "reconcile_original_planner_without_replay", nil
	}
	diagnostics, err := teamPlannerPinnedDiagnostics(tx, run, attempt)
	if err != nil {
		var protocol *dto.TeamProtocolError
		if errors.As(err, &protocol) || errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, model.ErrTeamSnapshotInvalid) {
			return invalid()
		}
		return "", "", err
	}
	for _, d := range diagnostics {
		if d.Reason == "task_budget_total_exceeds_remaining" || d.Reason == "mandatory_reviews_and_reports_exceed_remaining" {
			return "planner_rejection_budget_conflict", "resolve_saved_plan_budget_before_any_model_retry", nil
		}
	}
	if attempt.RepairGeneration > 0 || attempt.ParentAttemptID != "" {
		return "planner_rejection_repair_exhausted", "review_saved_failure_without_recursive_repair", nil
	}
	return "planner_rejection_review_ready", "prepare_bounded_repair_using_existing_authorization", nil
}
