package service

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const reportSuccessorUnsentRetried = "task.report_successor_unsent_retried"

func latestReportSuccessorRetryEvent(tx *gorm.DB, row model.TeamReportCorrectionSuccessor) (*model.TeamRunEvent, error) {
	var events []model.TeamRunEvent
	if err := tx.Where("run_id = ? AND kind = ?", row.RunID, reportSuccessorUnsentRetried).Order("sequence DESC").Limit(4097).Find(&events).Error; err != nil {
		return nil, err
	}
	for i, event := range events {
		if i == 4096 {
			return nil, reportSuccessorDenied()
		}
		var receipt dto.TeamReportSuccessorUnsentRetryReceipt
		if common.Unmarshal([]byte(event.Payload), &receipt) != nil {
			return nil, reportSuccessorDenied()
		}
		if receipt.SuccessorID == row.ID {
			return &event, nil
		}
	}
	return nil, gorm.ErrRecordNotFound
}

func attachReportSuccessorRetryReceipt(tx *gorm.DB, result *dto.TeamExecutionGrant, row model.TeamReportCorrectionSuccessor) error {
	event, err := latestReportSuccessorRetryEvent(tx, row)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	var receipt dto.TeamReportSuccessorUnsentRetryReceipt
	if common.Unmarshal([]byte(event.Payload), &receipt) != nil || receipt.SuccessorID != row.ID || receipt.NewRequestKey != row.NewRequestKey || receipt.ClientCanonicalDigest != row.NewClientCanonicalDigest || receipt.RunStartedModelSteps != row.RunStartedModelSteps || receipt.TaskStartedModelSteps != row.TaskStartedModelSteps {
		return reportSuccessorDenied()
	}
	receipt.Schema, receipt.ReceiptSequence = "team-report-successor-unsent-retry/v1", event.Sequence
	result.ReportCorrectionSuccessor.UnsentRetry = &receipt
	return nil
}

func knownUnsentReportStep(tx *gorm.DB, step model.TeamModelStep, row model.TeamReportCorrectionSuccessor) error {
	if step.RunID != row.RunID || step.TaskID != row.TaskID || step.State != "failed" || step.SentAt != 0 || step.ReservedQuota != 0 || step.ActualQuota != 0 || step.BillingConfirmed == nil || !*step.BillingConfirmed || step.ResponseJSON != "" || step.ResponseDigest != "" || step.StoredResponseDigest != "" {
		return reportSuccessorDenied()
	}
	var grant model.TeamGrant
	var claim model.TeamRoleRelayAttempt
	if tx.Where("id = ? AND run_id = ? AND task_id = ? AND report_correction_successor_id = ? AND report_correction_id = ?", step.GrantID, row.RunID, row.TaskID, row.ID, row.CorrectionID).First(&grant).Error != nil ||
		tx.Where("id = ? AND run_id = ?", step.ID, row.RunID).First(&claim).Error != nil || claim.ClaimID == "" || claim.WireDigest != "" || claim.WireProtocol != "" {
		return reportSuccessorDenied()
	}
	for _, query := range []*gorm.DB{tx.Model(&model.TeamToolOperation{}).Where("run_id = ? AND grant_id = ?", row.RunID, step.GrantID), tx.Model(&model.TeamRoleSubmission{}).Where("run_id = ? AND model_step_id = ?", row.RunID, step.ID)} {
		var n int64
		if err := query.Count(&n).Error; err != nil {
			return err
		}
		if n != 0 {
			return reportSuccessorDenied()
		}
	}
	return nil
}

// Original request provenance stays fixed. Any later counter delta must be
// explained by contiguous, persisted, failed-unsent attempts of this successor.
func reportSuccessorProvenanceBudget(tx *gorm.DB, row *model.TeamReportCorrectionSuccessor, old model.TeamModelStep, budget *teamRoleRequestBudget) error {
	delta := row.RunStartedModelSteps - old.Sequence
	if delta < 0 || delta > 4096 || row.TaskStartedModelSteps != budget.TaskStartedModelSteps+1+delta {
		return reportSuccessorDenied()
	}
	var steps []model.TeamModelStep
	if err := tx.Where("run_id = ? AND sequence > ? AND sequence <= ?", row.RunID, old.Sequence, row.RunStartedModelSteps).Order("sequence").Find(&steps).Error; err != nil {
		return err
	}
	if len(steps) != delta {
		return reportSuccessorDenied()
	}
	for i, step := range steps {
		if step.Sequence != old.Sequence+i+1 {
			return reportSuccessorDenied()
		}
		if err := knownUnsentReportStep(tx, step, *row); err != nil {
			return err
		}
	}
	return nil
}

// Runs under the existing run lock. No failed step or spent budget is reset.
func retryUnsentReportSuccessor(tx *gorm.DB, ctx context.Context, owner TeamOwner, run *model.TeamRun, task model.TeamTask, row *model.TeamReportCorrectionSuccessor, grant *model.TeamGrant, correction model.TeamReportCorrection, bundle TeamRoleBundle, q dto.TeamReportCorrectionSuccessorRequest, token, bodyDigest string, quote model.TeamRoleQuote, deviceDeadline int64) error {
	deny := reportSuccessorDenied()
	if row.ActivatedAt <= 0 || row.ActivationNonce != q.ActivationNonce || row.NewClientCanonicalDigest != q.NewClientCanonicalDigest || run.ReservedQuota != 0 {
		return deny
	}
	if err := requireRoleTransportRecoveryQuiescent(tx, run.ID); err != nil {
		return err
	}
	if row.State == "active" && row.FirstModelStepID == "" && row.NewRequestKey == q.NewRequestKey && grant.State == "active" && grant.TokenHash == TeamBytesDigest([]byte(token)) {
		var previous model.TeamGrant
		event, eventErr := latestReportSuccessorRetryEvent(tx, *row)
		var receipt map[string]any
		// A lost control reply may be recovered after its lease expires. Return
		// the same receipt/capability; execution still rejects expiry and needs
		// the existing no-reservation renewal. Never issue another retry here.
		if run.State != "running" || run.StartedModelSteps != row.RunStartedModelSteps || task.StartedModelSteps != row.TaskStartedModelSteps ||
			tx.Where("id = ? AND run_id = ? AND task_id = ? AND report_correction_successor_id = ? AND state = ?", q.ResumeGrantID, run.ID, task.ID, row.ID, "revoked").First(&previous).Error != nil || previous.TokenHash != TeamBytesDigest([]byte(q.ResumeGrantToken)) ||
			eventErr != nil || common.Unmarshal([]byte(event.Payload), &receipt) != nil ||
			receipt["grant_id"] != grant.ID || receipt["failed_step_id"] != q.FailedStepID || receipt["previous_request_key"] != q.PreviousRequestKey || receipt["new_request_key"] != q.NewRequestKey || receipt["command_body_digest"] != bodyDigest {
			return deny
		}
		return nil
	}
	if run.State != "paused" || row.State != "consumed" || row.FirstModelStepID != q.FailedStepID || row.NewRequestKey != q.PreviousRequestKey || grant.ID != q.ResumeGrantID || grant.State != "active" || grant.TokenHash != TeamBytesDigest([]byte(q.ResumeGrantToken)) || run.StartedModelSteps != row.RunStartedModelSteps+1 || task.StartedModelSteps != row.TaskStartedModelSteps+1 {
		return deny
	}
	var failed model.TeamModelStep
	if tx.Where("id = ? AND run_id = ? AND task_id = ? AND grant_id = ? AND idempotency_key = ?", q.FailedStepID, run.ID, task.ID, grant.ID, q.PreviousRequestKey).First(&failed).Error != nil || failed.Sequence != run.StartedModelSteps {
		return deny
	}
	if err := knownUnsentReportStep(tx, failed, *row); err != nil {
		return err
	}
	used, err := teamBudgetCurrentExists(tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND idempotency_key = ?", run.ID, q.NewRequestKey))
	if err != nil {
		return err
	}
	if used {
		return deny
	}
	previous := *row
	candidate := *row
	candidate.State, candidate.FirstModelStepID, candidate.NewRequestKey = "active", "", q.NewRequestKey
	candidate.RunStartedModelSteps, candidate.TaskStartedModelSteps = run.StartedModelSteps, task.StartedModelSteps
	preview := &TeamRoleRelayAuthorization{Owner: owner, Run: *run, Task: task, Bundle: bundle, ReportCorrection: &correction, ReportSuccessor: &candidate, Metadata: TeamRoleRelayMetadata{RunID: run.ID, TaskID: task.ID, GrantID: grant.ID, ClientInstanceID: run.ClientInstanceID, ModelStepIdempotencyKey: q.NewRequestKey, BundleDigest: bundle.Digest}}
	if _, err = buildTeamRoleRelayRequest(preview, q.NewClientRequest); err != nil {
		return err
	}
	if err = validateReportSuccessorRequest(tx, preview); err != nil {
		return err
	}
	if err = (TeamRunService{DB: tx}).applyRoleRequestBudget(ctx, preview); err != nil {
		return err
	}
	if len(preview.Request) > dto.TeamContextByteBudget {
		return deny
	}
	*row = candidate
	if err = prepareReportSuccessorLease(tx, *run, task, row, grant, token, quote, deviceDeadline); err != nil {
		return err
	}
	row.State, row.ActivationNonce = "active", previous.ActivationNonce
	grant.State, run.State = "active", "running"
	if err = tx.Save(row).Error; err != nil {
		return err
	}
	if err = tx.Save(grant).Error; err != nil {
		return err
	}
	revoked := tx.Model(&model.TeamGrant{}).Where("id = ? AND state = ?", previous.GrantID, "active").Update("state", "revoked")
	if revoked.Error != nil {
		return revoked.Error
	}
	if revoked.RowsAffected != 1 {
		return deny
	}
	if err = tx.Model(&model.TeamRun{}).Where("id = ? AND state = ?", run.ID, "paused").Update("state", "running").Error; err != nil {
		return err
	}
	return persistTeamRunEventTx(tx, run, reportSuccessorUnsentRetried, map[string]any{"successor_id": row.ID, "failed_step_id": failed.ID, "previous_grant_id": previous.GrantID, "previous_request_key": previous.NewRequestKey, "previous_deadline": previous.Deadline, "previous_first_model_step_id": previous.FirstModelStepID, "grant_id": grant.ID, "new_request_key": row.NewRequestKey, "client_canonical_digest": row.NewClientCanonicalDigest, "run_started_model_steps": run.StartedModelSteps, "task_started_model_steps": task.StartedModelSteps, "deadline": row.Deadline, "tools_authorized": false, "command_body_digest": bodyDigest, "device_authorization_deadline_ms": deviceDeadline * 1000})
}
