package service

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const teamPlannerDeadlineWait = "planner_deadline_review"

// A system Finish may pause before the deadline observer runs. Only the exact
// last terminal event for this attempt permits taking ownership of that pause.
// User pause/cancel and unrelated control events must retain their meaning.
func teamPlannerOwnsPausedRun(tx *gorm.DB, run model.TeamRun, attempt model.TeamPlannerAttempt) (bool, error) {
	var event model.TeamRunEvent
	err := tx.Where("run_id = ? AND sequence = ?", run.ID, run.EventSequence).First(&event).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var body struct {
		AttemptID           string `json:"attempt_id"`
		State               string `json:"state"`
		PauseOwnedByPlanner bool   `json:"pause_owned_by_planner"`
	}
	if common.Unmarshal([]byte(event.Payload), &body) != nil || body.AttemptID != attempt.ID {
		return false, nil
	}
	if event.Kind == "planner.deadline_exhausted" && run.NextAction == "assistant_review_planner_deadline" {
		return true, nil
	}
	return event.Kind == "planner.finished" && body.State == "unknown" && body.PauseOwnedByPlanner, nil
}

// This is an observation obligation, never a model execution authorization.
// It is committed with the original deadline event; failure rolls both back.
func recordTeamPlannerDeadlineWait(tx *gorm.DB, run model.TeamRun, attempt model.TeamPlannerAttempt, now int64) error {
	if !common.GetEnvOrDefaultBool("TEAM_WAIT_SUPERVISOR_ENABLED", false) {
		return nil
	}
	var event model.TeamRunEvent
	if err := tx.Where("run_id = ? AND kind = ?", run.ID, "planner.deadline_exhausted").Order("sequence DESC").First(&event).Error; err != nil {
		return err
	}
	var body struct {
		AttemptID  string `json:"attempt_id"`
		ObservedAt int64  `json:"observed_at"`
	}
	if common.Unmarshal([]byte(event.Payload), &body) != nil || body.AttemptID != attempt.ID {
		return errors.New("planner wait source identity mismatch")
	}
	started := body.ObservedAt
	if started <= 0 {
		started = event.CreatedAt
	}
	if started <= 0 {
		return errors.New("planner wait source time unavailable")
	}
	row := teamWaitBase(run, teamPlannerDeadlineWait, attempt.ID, now)
	row.SourceEventID, row.EvidenceRef = event.ID, fmt.Sprintf("team-run-event:%d", event.ID)
	row.SourceKind, row.SourceID = "team_planner_request_digest", attempt.RequestDigest
	row.StartedAt, row.DeadlineAt, row.NextCheckAt = started, started+60, now
	row.ReasonCode, row.NextAction = "planner_deadline_review_pending", "reconcile_original_planner_without_replay"
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
}

// Read authoritative state at most once per due row. A fixed observation
// deadline never slides. Exhausted observation becomes needs_attention and
// leaves the fast lane; it does not authorize Claim, repair, refunds or retry.
func (s TeamWaitService) refreshPlannerDeadline(db *gorm.DB, row model.TeamWaitRecord, now int64) error {
	missing := func(source string) error {
		// Missing original evidence is a durable diagnostic gap. Do not leave
		// this row at the front of every bounded scanner batch indefinitely.
		return db.Model(&model.TeamWaitRecord{}).Where("id = ? AND revision = ?", row.ID, row.Revision).Updates(map[string]any{
			"state": "needs_attention", "reason_code": "planner_review_source_" + source + "_unavailable",
			"next_action": "restore_original_planner_evidence_without_replay", "observed_at": now,
			"next_check_at": 0, "revision": row.Revision + 1,
		}).Error
	}
	var run model.TeamRun
	if err := db.Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ?", row.RunID, row.OwnerKey, row.UserID, row.AnswerUserID).First(&run).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return missing("run")
		}
		return err
	}
	state, reason, next := "pending", "planner_deadline_review_pending", "reconcile_original_planner_without_replay"
	nextCheck := now + 15
	if run.SessionID != row.SessionID || run.WorkspaceEpoch != row.WorkspaceEpoch || run.Version != row.RunVersion || run.WorkerEpoch != row.WorkerEpoch || run.State != "paused" || run.NextAction != "assistant_review_planner_deadline" {
		state, reason, next, nextCheck = "superseded", "planner_review_scope_or_control_changed", "read_current_authorized_run", 0
	} else {
		var attempt model.TeamPlannerAttempt
		if err := db.Where("id = ? AND run_id = ? AND owner_key = ?", row.SubjectID, run.ID, run.OwnerKey).First(&attempt).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return missing("attempt")
			}
			return err
		}
		var step model.TeamModelStep
		if err := db.Where("id = ? AND run_id = ?", attempt.ID, run.ID).First(&step).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return missing("step")
			}
			return err
		}
		requestDigest, digestErr := TeamJSONDigest([]byte(attempt.RequestJSON))
		if digestErr != nil || requestDigest != row.SourceID || attempt.RunVersion != row.RunVersion || attempt.WorkerEpoch != row.WorkerEpoch || row.SourceKind != "team_planner_request_digest" || attempt.RequestDigest != row.SourceID || step.RequestDigest != row.SourceID || step.RequestJSON != attempt.RequestJSON {
			state, reason = "needs_attention", "planner_review_identity_conflict"
		} else {
			switch step.State {
			case "prepared":
				if step.SentAt != 0 || step.ReservedQuota != 0 {
					state, reason = "unknown", "planner_unexpected_send_or_reservation"
				} else if attempt.ClaimID != "" && attempt.ClaimExpiresAt >= now {
					reason, next = "planner_original_claim_active", "observe_original_planner_claim"
				} else {
					reason, next = "planner_unsent_deadline_exhausted", "request_new_authorized_turn_after_review"
				}
			case "completed":
				digest, err := TeamJSONDigest([]byte(step.ResponseJSON))
				if err != nil || step.ResponseDigest == "" || digest != step.ResponseDigest || step.BillingConfirmed == nil || !*step.BillingConfirmed {
					state, reason = "needs_attention", "planner_completion_evidence_invalid"
				} else {
					reason, next = "planner_completed_stored_deadline_exhausted", "review_original_stored_plan_with_existing_fences"
				}
			case "unknown", "sent", "reserved":
				state, reason = "unknown", "planner_outcome_reconciliation_required"
			default:
				reason, next = "planner_terminal_review_required", "read_original_planner_terminal_receipt"
			}
		}
		if now >= row.DeadlineAt {
			state = "needs_attention"
		}
		if state == "needs_attention" {
			nextCheck = 0
		}
	}
	return db.Model(&model.TeamWaitRecord{}).Where("id = ? AND revision = ?", row.ID, row.Revision).Updates(map[string]any{
		"state": state, "reason_code": reason, "next_action": next,
		"observed_at": now, "next_check_at": nextCheck, "revision": row.Revision + 1,
	}).Error
}
