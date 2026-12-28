package service

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type TeamExpertClaimObservation struct {
	IssueID      string `json:"issue_id"`
	EscalationID string `json:"escalation_id"`
	State        string `json:"state"`
	Reason       string `json:"reason,omitempty"`
}

// ReconcileExpertClaimsForRun observes durable execution facts. It does not
// execute, fabricate a terminal result, resolve an issue or release unknown work.
// A caller may retry it after ACK or operation reconciliation without redoing any
// tool or model request. FinishExpertClaim rechecks the thin slot/fence in a lock.
func (s TeamRunService) ReconcileExpertClaimsForRun(ctx context.Context, owner TeamOwner, runID string) ([]TeamExpertClaimObservation, error) {
	run, err := s.Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	var claims []model.TeamExpertEscalation
	if err = s.DB.WithContext(ctx).Where("owner_key = ? AND run_id = ? AND state = ?", run.OwnerKey, run.ID, "claimed").Order("created_at, id").Find(&claims).Error; err != nil {
		return nil, err
	}
	observations := make([]TeamExpertClaimObservation, 0, len(claims))
	for _, claim := range claims {
		observation := TeamExpertClaimObservation{IssueID: claim.IssueID, EscalationID: claim.ID, State: "claimed"}
		var pending int64
		if err = s.DB.WithContext(ctx).Model(&model.TeamToolOperation{}).Where("run_id = ? AND state IN ?", run.ID, []string{"admitted", "unknown"}).Count(&pending).Error; err != nil {
			return observations, err
		}
		if pending == 0 {
			if err = s.DB.WithContext(ctx).Model(&model.TeamModelStep{}).Where("run_id = ? AND state IN ?", run.ID, []string{"prepared", "reserved", "sent", "unknown"}).Count(&pending).Error; err != nil {
				return observations, err
			}
		}
		if pending != 0 {
			observation.Reason = "operations_unresolved"
			observations = append(observations, observation)
			continue
		}
		finish := TeamExpertClaimFinish{IssueID: claim.IssueID, EscalationID: claim.ID, Epoch: claim.Epoch, ExpectedVersion: claim.Version}
		if run.State == "cancel_requested" || run.State == "canceled" || run.State == "awaiting_quiescence" || run.Version != claim.RunVersion || run.WorkerEpoch != claim.WorkerEpoch {
			finish.State = "canceled"
		} else if claim.ExpertTaskID != "" {
			var submission model.TeamRoleSubmission
			err = s.DB.WithContext(ctx).Where("run_id = ? AND task_id = ? AND state IN ?", run.ID, claim.ExpertTaskID, []string{"locally_committed", "accepted"}).First(&submission).Error
			if err == nil {
				finish.State, finish.ResultSubmissionID = "diagnosed", submission.ID
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return observations, err
			} else {
				var step model.TeamModelStep
				err = s.DB.WithContext(ctx).Where("run_id = ? AND task_id = ?", run.ID, claim.ExpertTaskID).Order("sequence DESC, created_at DESC, id DESC").First(&step).Error
				if err == nil && step.State == "failed" {
					finish.State, finish.ResultStepID = "failed", step.ID
				} else if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					return observations, err
				}
			}
		}
		if finish.State == "" {
			observation.Reason = "terminal_evidence_required"
		} else {
			if err = s.FinishExpertClaim(ctx, owner, finish); err != nil {
				return observations, err
			}
			observation.State = finish.State
		}
		observations = append(observations, observation)
	}
	return observations, nil
}
