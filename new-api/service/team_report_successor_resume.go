package service

import (
	"time"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// The caller holds the original run lock. Rotation and Reserve compete under
// that same lock, so a late request cannot use the revoked lease after rotation.
// No model step, request identity, activation or cumulative budget is reset.
func resumeUnreservedReportSuccessor(tx *gorm.DB, run *model.TeamRun, task model.TeamTask, row *model.TeamReportCorrectionSuccessor, grant *model.TeamGrant, q dto.TeamReportCorrectionSuccessorRequest, token, bodyDigest string, quote model.TeamRoleQuote, deviceDeadline int64) error {
	deny := reportSuccessorDenied()
	if run.State != "running" || row.State != "active" || grant.State != "active" || row.FirstModelStepID != "" || row.ActivatedAt <= 0 || row.ActivationNonce != q.ActivationNonce || row.NewClientCanonicalDigest != q.NewClientCanonicalDigest || run.StartedModelSteps != row.RunStartedModelSteps || task.StartedModelSteps != row.TaskStartedModelSteps || run.ReservedQuota != 0 {
		return deny
	}
	if err := requireRoleTransportRecoveryQuiescent(tx, run.ID); err != nil {
		return err
	}
	used, err := teamBudgetCurrentExists(tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND (idempotency_key = ? OR grant_id = ?)", run.ID, row.NewRequestKey, grant.ID))
	if err != nil {
		return err
	}
	if used {
		return deny
	}
	if grant.TokenHash == TeamBytesDigest([]byte(token)) {
		// Lost renewal response: observing the same new token is idempotent.
		// A caller must still prove the revoked predecessor, not just name it.
		var previous model.TeamGrant
		if row.Deadline <= time.Now().Unix() || tx.Where("id = ? AND run_id = ? AND task_id = ? AND report_correction_successor_id = ? AND state = ?", q.ResumeGrantID, run.ID, task.ID, row.ID, "revoked").First(&previous).Error != nil || previous.ReportCorrectionID != row.CorrectionID || previous.TokenHash != TeamBytesDigest([]byte(q.ResumeGrantToken)) || previous.RunVersion != run.Version || previous.WorkerEpoch != run.WorkerEpoch {
			return deny
		}
		return nil
	}
	if grant.ID != q.ResumeGrantID || grant.TokenHash != TeamBytesDigest([]byte(q.ResumeGrantToken)) {
		return deny
	}
	previous := *row
	// A new quote/lease is validated using the existing budget and expert claim.
	// This helper's temporary prepared state remains inside this transaction.
	if err = prepareReportSuccessorLease(tx, *run, task, row, grant, token, quote, deviceDeadline); err != nil {
		return err
	}
	// Keep the original activation/request identity, but retain the new lease
	// start produced above. Combining yesterday's start with today's deadline
	// violates the consumer's bounded (at most ten minute) lease contract.
	row.State, row.ActivationNonce = "active", previous.ActivationNonce
	grant.State = "active"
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
	return persistTeamRunEventTx(tx, run, "task.report_successor_unreserved_resumed", map[string]any{
		"successor_id": row.ID, "previous_grant_id": previous.GrantID, "previous_deadline": previous.Deadline,
		"previous_quote_id": previous.QuoteID, "grant_id": row.GrantID, "deadline": row.Deadline,
		"previous_lease_created_at": previous.LeaseCreatedAt,
		"new_request_key":           row.NewRequestKey, "client_canonical_digest": row.NewClientCanonicalDigest,
		"activated_at": row.ActivatedAt, "lease_created_at": row.LeaseCreatedAt, "tools_authorized": false,
		"command_body_digest": bodyDigest, "device_authorization_deadline_ms": deviceDeadline * 1000,
	})
}
