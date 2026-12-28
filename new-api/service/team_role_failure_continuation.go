package service

import (
	"context"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// ReadVerifiedRoleFailureReceipt exposes only the normalized checkpoint needed
// by a trusted client adapter. It does not accept client-provided accounting and
// never creates an execution grant or modifies the saved reconciliation proof.
func (s TeamRunService) ReadVerifiedRoleFailureReceipt(ctx context.Context, owner TeamOwner, runID, stepID string, sequence int64) (map[string]any, error) {
	var result map[string]any
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		run, err := lockTeamExecutionRun(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), runID)
		if err != nil {
			return err
		}
		var step model.TeamModelStep
		var task model.TeamTask
		var grant model.TeamGrant
		var event model.TeamRunEvent
		var saved verifiedRoleFailureEvent
		if run.State != "paused" || run.EventSequence != sequence ||
			tx.Where("run_id = ? AND id = ?", runID, stepID).First(&step).Error != nil || step.State != "failed" || step.ReservedQuota != 0 || step.ActualQuota != 0 ||
			tx.Where("id = ? AND run_id = ?", step.TaskID, runID).First(&task).Error != nil || task.State != "running" ||
			tx.Where("id = ? AND run_id = ? AND task_id = ?", step.GrantID, runID, task.ID).First(&grant).Error != nil || grant.RunVersion != run.Version || grant.WorkerEpoch != run.WorkerEpoch ||
			tx.Where("run_id = ? AND sequence = ? AND kind = ?", runID, sequence, "role.failure_reconciled").First(&event).Error != nil || common.DecodeJsonStrict([]byte(event.Payload), &saved) != nil ||
			saved.Proof.RequestDigest != step.RequestDigest || saved.Proof.StepID != step.ID {
			return roleTransportRecoveryDenied()
		}
		a := TeamRoleTransportRecoveryAuthorization{OriginalStepID: stepID, ReceiptSequence: sequence, EvidenceDigest: saved.Result.EvidenceDigest}
		if _, err = verifiedRoleFailureContinuationReceipt(event, *run, task, a); err != nil {
			return err
		}
		p := saved.Proof
		result = map[string]any{"schema": "team-role-verified-failure-reconciliation/v1", "state": "failed", "run_state": "paused", "task_state": "running", "next_action": "await_explicit_same_task_continuation",
			"run_id": runID, "task_id": task.ID, "step_id": stepID, "claim_id": p.ClaimID, "grant_id": grant.ID, "run_version": run.Version, "worker_epoch": run.WorkerEpoch, "task_revision": task.Version,
			"source_event_sequence": p.SourceEventSequence, "receipt_sequence": sequence, "evidence_digest": saved.Result.EvidenceDigest, "released_quota": saved.Result.ReleasedQuota, "actual_quota": p.ActualQuota,
			"request_digest": p.RequestDigest, "wire_digest": p.WireDigest, "original_request_key": step.IdempotencyKey, "response_digest": p.ResponseSHA256, "http_status": p.HTTPStatus, "external_request_id": p.ExternalRequestID, "billing_state": p.BillingState, "usage_pending": p.UsagePending}
		return nil
	})
	return result, err
}

func stripVerifiedFailurePreviousLease(tx *gorm.DB, step model.TeamModelStep, instructions string) (string, error) {
	var grant model.TeamGrant
	if tx.Where("id = ? AND run_id = ? AND task_id = ?", step.GrantID, step.RunID, step.TaskID).First(&grant).Error != nil {
		return "", roleTransportRecoveryDenied()
	}
	if grant.TransportRecoveryID == "" {
		return instructions, nil
	}
	var prior model.TeamRoleTransportRecovery
	if tx.Where("id = ? AND run_id = ? AND task_id = ?", grant.TransportRecoveryID, step.RunID, step.TaskID).First(&prior).Error != nil {
		return "", roleTransportRecoveryDenied()
	}
	if err := resolveRoleTransportRecoveryLeaseTx(tx, &prior, grant.ID, false); err != nil {
		return "", err
	}
	suffix, err := roleTransportRecoveryInstructionSuffix(prior)
	if err != nil || !strings.HasSuffix(instructions, suffix) {
		return "", roleTransportRecoveryDenied()
	}
	return strings.TrimSuffix(instructions, suffix), nil
}

type verifiedRoleFailureEvent struct {
	Result TeamRoleFailureReconciliation
	Proof  TeamVerifiedRoleFailure
}

// Normalize only the fields consumed by the shared continuation transaction.
// The stored event remains the sent-and-refunded event, never a not-sent proof.
func verifiedRoleFailureContinuationReceipt(event model.TeamRunEvent, run model.TeamRun, task model.TeamTask, a TeamRoleTransportRecoveryAuthorization) (*TeamRoleNotForwardedReconciliation, error) {
	var saved verifiedRoleFailureEvent
	if common.DecodeJsonStrict([]byte(event.Payload), &saved) != nil {
		return nil, roleTransportRecoveryDenied()
	}
	p, result := saved.Proof, saved.Result
	raw, err := common.Marshal(p)
	if err != nil || event.Kind != "role.failure_reconciled" || event.RunID != run.ID || event.Sequence != a.ReceiptSequence ||
		!verifiedRoleFailureBilling(p) || p.RunID != run.ID || p.StepID != a.OriginalStepID || p.SourceEventSequence+1 != event.Sequence ||
		p.HTTPStatus < 400 || p.HTTPStatus >= 500 ||
		!teamSHA256Digest(p.ResponseSHA256) || !teamSHA256Digest(p.ClosedExecutionSHA256) ||
		result.StepID != p.StepID || result.State != "failed" || result.ReceiptSequence != event.Sequence || result.EvidenceDigest != a.EvidenceDigest || TeamBytesDigest(raw) != a.EvidenceDigest {
		return nil, roleTransportRecoveryDenied()
	}
	return &TeamRoleNotForwardedReconciliation{RunID: run.ID, TaskID: task.ID, StepID: p.StepID, ClaimID: p.ClaimID, WireDigest: p.WireDigest, EvidenceDigest: result.EvidenceDigest, ReceiptSequence: event.Sequence, State: "failed"}, nil
}

func validateVerifiedFailureSourceTx(tx *gorm.DB, event model.TeamRunEvent, run model.TeamRun, task model.TeamTask, step model.TeamModelStep, grant model.TeamGrant) error {
	var saved verifiedRoleFailureEvent
	if common.DecodeJsonStrict([]byte(event.Payload), &saved) != nil || saved.Proof.RequestDigest != step.RequestDigest ||
		step.SentAt <= 0 || step.StoredResponseDigest != "" || grant.ExpiresAt > time.Now().Unix() {
		return roleTransportRecoveryDenied()
	}
	if grant.TransportRecoveryID == "" {
		return nil
	}
	// A failure in a previous recovery is a new terminal attempt, not a renewal
	// of its consumed request. Resolve its actual lease without rewriting history.
	var prior model.TeamRoleTransportRecovery
	if tx.Where("id = ? AND run_id = ? AND task_id = ? AND owner_key = ?", grant.TransportRecoveryID, run.ID, task.ID, run.OwnerKey).First(&prior).Error != nil ||
		prior.FirstModelStepID != step.ID || prior.NewRequestKey != step.IdempotencyKey || prior.RunVersion != run.Version || prior.WorkerEpoch != run.WorkerEpoch {
		return roleTransportRecoveryDenied()
	}
	if err := resolveRoleTransportRecoveryLeaseTx(tx, &prior, grant.ID, true); err != nil {
		return err
	}
	if prior.State != "active" || prior.Deadline != grant.ExpiresAt || prior.Deadline > time.Now().Unix() || prior.CompletedResponseJSON != "" || prior.DeliveredRejectionJSON != "" {
		return roleTransportRecoveryDenied()
	}
	return nil
}
