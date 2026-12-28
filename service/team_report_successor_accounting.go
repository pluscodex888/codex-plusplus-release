package service

import (
	"context"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// TeamReportUnsentResult is a persisted failure classification, not an
// authorization to retry and not a successful business result.
type TeamReportUnsentResult struct {
	RunID      string `json:"run_id"`
	TaskID     string `json:"task_id"`
	StepID     string `json:"step_id"`
	Sequence   int    `json:"sequence"`
	State      string `json:"state"`
	StepDigest string `json:"step_digest"`
}

// ReadReportSuccessorUnsentResult also supports earlier attempts after the
// successor advanced. Their original grant and claim remain the authority;
// a later lease must not erase their budget consumption or failed terminal.
func (s TeamRunService) ReadReportSuccessorUnsentResult(ctx context.Context, owner TeamOwner, runID, taskID, correctionID, stepID string) (*TeamReportUnsentResult, error) {
	var result *TeamReportUnsentResult
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		run, err := (TeamRunService{DB: tx}).Read(ctx, owner, runID)
		if err != nil {
			return err
		}
		var row model.TeamReportCorrectionSuccessor
		var step model.TeamModelStep
		if tx.Where("correction_id = ? AND run_id = ? AND task_id = ?", correctionID, runID, taskID).First(&row).Error != nil ||
			tx.Where("id = ? AND run_id = ? AND task_id = ?", stepID, runID, taskID).First(&step).Error != nil ||
			row.OwnerKey != run.OwnerKey || row.ClientInstanceID != run.ClientInstanceID || step.Sequence <= 0 || step.Sequence > run.StartedModelSteps {
			return reportSuccessorDenied()
		}
		if err = knownUnsentReportStep(tx, step, row); err != nil {
			return err
		}
		raw, err := common.Marshal(step)
		if err != nil {
			return err
		}
		result = &TeamReportUnsentResult{RunID: runID, TaskID: taskID, StepID: stepID, Sequence: step.Sequence, State: "failed_unsent", StepDigest: TeamBytesDigest(raw)}
		return nil
	})
	return result, err
}
