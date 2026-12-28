package service

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Internal authorized maintenance action; never inferred from a refund alone.
type TeamPlannerCancellationResumeAuthorization struct {
	RunID           string `json:"run_id"`
	AttemptID       string `json:"attempt_id"`
	ReceiptSequence int64  `json:"receipt_sequence"`
	EvidenceDigest  string `json:"evidence_digest"`
	RecoveryID      string `json:"recovery_id"`
	IssuedAt        int64  `json:"issued_at"`
	ExpiresAt       int64  `json:"expires_at"`
}

type TeamPlannerCancellationResume struct {
	TeamPlannerCancellationResumeAuthorization
	Key             string `json:"key"`
	RunVersion      int64  `json:"run_version"`
	WorkerEpoch     int64  `json:"worker_epoch"`
	InputSnapshotID string `json:"input_snapshot_id"`
	TurnID          string `json:"turn_id"`
	ContinuationID  string `json:"continuation_id"`
	AlreadyResumed  bool   `json:"already_resumed"`
}

func plannerCancellationResumeKey(id string, sequence int64) string {
	return "resume-canceled:" + id + ":" + strconv.FormatInt(sequence, 10)
}
func plannerCancellationResumeInvalid() error {
	return teamProtocolError("team_planner_cancellation_resume_invalid", 409, "requires reconciled original planner, unchanged execution scope and bounded continuation authority")
}

func validCancellationAuthorization(a TeamPlannerCancellationResumeAuthorization) bool {
	return validTeamIdentifier(a.RunID) && validTeamIdentifier(a.AttemptID) && validTeamIdentifier(a.RecoveryID) && a.ReceiptSequence > 0 && validPlannerProofDigest(a.EvidenceDigest) && a.IssuedAt > 0 && a.ExpiresAt > a.IssuedAt && a.ExpiresAt-a.IssuedAt <= 600
}

func readPlannerCancellationResume(tx *gorm.DB, run model.TeamRun) (*TeamPlannerCancellationResume, error) {
	var event model.TeamRunEvent
	err := tx.Where("run_id = ? AND kind = ?", run.ID, "planner.cancellation_resume_authorized").Order("sequence desc").First(&event).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var marker TeamPlannerCancellationResume
	if common.DecodeJsonStrict([]byte(event.Payload), &marker) != nil || !validCancellationAuthorization(marker.TeamPlannerCancellationResumeAuthorization) || marker.RunID != run.ID || marker.ReceiptSequence >= event.Sequence || marker.Key != plannerCancellationResumeKey(marker.AttemptID, marker.ReceiptSequence) || marker.AlreadyResumed {
		return nil, plannerCancellationResumeInvalid()
	}
	if marker.RunVersion != run.Version || marker.WorkerEpoch != run.WorkerEpoch {
		return nil, nil
	}
	if marker.InputSnapshotID != run.InputSnapshotID || marker.TurnID != run.LatestTurnID || marker.ContinuationID != run.ContextContinuationID {
		return nil, plannerCancellationResumeInvalid()
	}
	return &marker, nil
}

// ResumeCanceledPlanner changes only the existing run's planning/control state.
// Prepare/Claim/Reserve keep their normal permission and budget checks. This
// method cannot send a request or reclassify the original sent request as unsent.
func (s TeamPlannerService) ResumeCanceledPlanner(ctx context.Context, owner TeamOwner, auth TeamPlannerCancellationResumeAuthorization) (*TeamPlannerCancellationResume, error) {
	invalid := plannerCancellationResumeInvalid()
	if !validCancellationAuthorization(auth) {
		return nil, invalid
	}
	run, err := (TeamRunService{DB: s.DB}).Read(ctx, owner, auth.RunID)
	if err != nil {
		return nil, err
	}
	var identity model.TeamPlannerAttempt
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ? AND owner_key = ?", auth.AttemptID, auth.RunID, run.OwnerKey).First(&identity).Error; err != nil {
		return nil, err
	}
	var result *TeamPlannerCancellationResume
	err = teamLifecycleTransaction(ctx, s.DB, auth.RunID, func(tx *gorm.DB) error {
		// Resuming (unlike historical accounting) requires current execution scope.
		current, step, attempt, err := lockPlannerUnsent(tx, identity)
		if err != nil {
			return err
		}
		if step.State != "failed" || step.ReservedQuota != 0 || step.BillingConfirmed == nil || !*step.BillingConfirmed {
			return invalid
		}
		var reconciled model.TeamRunEvent
		if err := tx.Where("run_id = ? AND sequence = ? AND kind = ?", current.ID, auth.ReceiptSequence, "planner.cancellation_reconciled").First(&reconciled).Error; err != nil {
			return err
		}
		var receipt TeamPlannerCancellationReconciliation
		if common.DecodeJsonStrict([]byte(reconciled.Payload), &receipt) != nil || receipt.RunID != current.ID || receipt.AttemptID != attempt.ID || receipt.EvidenceDigest != auth.EvidenceDigest || receipt.State != "failed" || receipt.RequestID == "" || receipt.AlreadyReconciled {
			return invalid
		}
		marker, err := readPlannerCancellationResume(tx, *current)
		if err != nil {
			return err
		}
		if marker != nil && marker.AttemptID == attempt.ID {
			if marker.TeamPlannerCancellationResumeAuthorization != auth || (current.State != "planning" && current.State != "awaiting_client_commit" && current.State != "running") {
				return invalid
			}
			marker.AlreadyResumed = true
			result = marker
			return nil
		}
		now := time.Now().Unix()
		if auth.IssuedAt > now || auth.ExpiresAt <= now || current.State != "paused" || current.InputSnapshotID != attempt.InputSnapshotID || current.LatestTurnID != attempt.TurnID {
			return invalid
		}
		if marker != nil && (attempt.IdempotencyKey != marker.Key || auth.RecoveryID == marker.RecoveryID || auth.ReceiptSequence <= marker.ReceiptSequence) {
			return invalid
		}
		var finished model.TeamRunEvent
		if err := tx.Where("run_id = ? AND kind = ?", current.ID, "planner.finished").Order("sequence desc").First(&finished).Error; err != nil {
			return err
		}
		var terminal struct {
			AttemptID   string `json:"attempt_id"`
			State       string `json:"state"`
			ActualQuota int64  `json:"actual_quota"`
			PauseOwned  bool   `json:"pause_owned_by_planner"`
		}
		if common.Unmarshal([]byte(finished.Payload), &terminal) != nil || terminal.AttemptID != attempt.ID || terminal.State != "unknown" || terminal.ActualQuota != 0 || !terminal.PauseOwned || finished.Sequence >= reconciled.Sequence {
			return invalid
		}
		var stops int64
		// Read-only observation and unrelated diagnostics do not reset progress.
		// Actual user controls and changed execution scope remain authoritative.
		if err := tx.Model(&model.TeamRunEvent{}).Where("run_id = ? AND sequence > ? AND kind IN ?", current.ID, finished.Sequence, []string{"run.paused", "run.pause_requested", "run.cancel_requested", "run.canceled", "turn.accepted"}).Count(&stops).Error; err != nil {
			return err
		}
		if stops != 0 {
			return invalid
		}
		if _, err := planningTeamContextContinuationTx(tx, *current); err != nil {
			return err
		}
		var active int64
		if err := tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND state IN ?", current.ID, []string{"prepared", "reserved", "sent", "unknown"}).Count(&active).Error; err != nil {
			return err
		}
		if active != 0 || current.StartedModelSteps >= current.MaxModelSteps || current.SettledQuota+current.ReservedQuota >= current.MaxCostQuota {
			return invalid
		}
		result = &TeamPlannerCancellationResume{TeamPlannerCancellationResumeAuthorization: auth, Key: plannerCancellationResumeKey(attempt.ID, reconciled.Sequence), RunVersion: current.Version, WorkerEpoch: current.WorkerEpoch, InputSnapshotID: current.InputSnapshotID, TurnID: current.LatestTurnID, ContinuationID: current.ContextContinuationID}
		current.State = "planning"
		current.NextAction = "planner_cancellation_resume_ready"
		current.NextCheckAt = 0
		current.UpdatedAt = now
		if err := tx.Save(current).Error; err != nil {
			return err
		}
		return persistTeamRunEventTx(tx, current, "planner.cancellation_resume_authorized", result)
	})
	return result, err
}
