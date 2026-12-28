package service

import (
	"context"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// TeamReportSuccessorReadiness is an observation, never an execution grant.
// Consumers use its current counters; historical reconciliation counters are
// not the baseline of a later execution window. Internal rows stay here.
type TeamReportSuccessorReadiness struct {
	State                 string `json:"state"`
	RunID                 string `json:"run_id"`
	TaskID                string `json:"task_id"`
	SuccessorID           string `json:"successor_id"`
	EventSequence         int64  `json:"event_sequence"`
	RunStartedModelSteps  int    `json:"run_started_model_steps"`
	TaskStartedModelSteps int    `json:"task_started_model_steps"`
}

// ReadReportSuccessorReadiness encapsulates the recovery component's internal
// state checks. An expired lease may be renewed by the existing authenticated
// command; this read does not renew it, send a request, or change any budget.
func (s TeamRunService) ReadReportSuccessorReadiness(ctx context.Context, owner TeamOwner, runID, taskID, correctionID string) (*TeamReportSuccessorReadiness, error) {
	var result *TeamReportSuccessorReadiness
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		run, err := (TeamRunService{DB: tx}).Read(ctx, owner, runID)
		if err != nil {
			return err
		}
		var task model.TeamTask
		var row model.TeamReportCorrectionSuccessor
		var grant model.TeamGrant
		if tx.Where("id = ? AND run_id = ?", taskID, runID).First(&task).Error != nil ||
			tx.Where("correction_id = ? AND run_id = ? AND task_id = ?", correctionID, runID, taskID).First(&row).Error != nil ||
			tx.Where("id = ? AND run_id = ? AND task_id = ?", row.GrantID, runID, taskID).First(&grant).Error != nil {
			return reportSuccessorDenied()
		}
		if run.ReservedQuota != 0 || task.State != "running" || row.OwnerKey != run.OwnerKey || row.ClientInstanceID != run.ClientInstanceID ||
			row.RunVersion != run.Version || row.WorkerEpoch != run.WorkerEpoch || row.TaskRevision != task.Version ||
			row.ActivatedAt <= 0 || row.ActivationNonce == "" || row.NewRequestKey == "" || row.NewClientCanonicalDigest == "" ||
			grant.State != "active" || grant.ReportCorrectionSuccessorID != row.ID || grant.ReportCorrectionID != row.CorrectionID ||
			grant.RunVersion != run.Version || grant.WorkerEpoch != run.WorkerEpoch {
			return reportSuccessorDenied()
		}
		if err = requireRoleTransportRecoveryQuiescent(tx, runID); err != nil {
			return err
		}
		state := ""
		switch {
		case run.State == "running" && row.State == "active" && row.FirstModelStepID == "":
			if run.StartedModelSteps != row.RunStartedModelSteps || task.StartedModelSteps != row.TaskStartedModelSteps {
				return reportSuccessorDenied()
			}
			var count int64
			if err = tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND (idempotency_key = ? OR grant_id = ?)", runID, row.NewRequestKey, row.GrantID).Count(&count).Error; err != nil {
				return err
			}
			if count != 0 {
				return reportSuccessorDenied()
			}
			state = "active_unreserved"
		case run.State == "paused" && row.State == "consumed" && row.FirstModelStepID != "":
			if run.StartedModelSteps != row.RunStartedModelSteps+1 || task.StartedModelSteps != row.TaskStartedModelSteps+1 {
				return reportSuccessorDenied()
			}
			var failed model.TeamModelStep
			if tx.Where("id = ? AND run_id = ? AND task_id = ? AND grant_id = ? AND idempotency_key = ?", row.FirstModelStepID, runID, taskID, row.GrantID, row.NewRequestKey).First(&failed).Error != nil || failed.Sequence != run.StartedModelSteps {
				return reportSuccessorDenied()
			}
			if err = knownUnsentReportStep(tx, failed, row); err != nil {
				return err
			}
			state = "failed_unsent"
		default:
			return reportSuccessorDenied()
		}
		result = &TeamReportSuccessorReadiness{State: state, RunID: runID, TaskID: taskID, SuccessorID: row.ID, EventSequence: run.EventSequence, RunStartedModelSteps: run.StartedModelSteps, TaskStartedModelSteps: task.StartedModelSteps}
		return nil
	})
	return result, err
}
