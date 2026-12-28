package service

import (
	"context"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Only a trusted recovery adapter may construct this after checking the closed
// execution and its provider ledger. It is not a model/client request DTO.
// Ordinary retry/polling continues to use the parent's original deadline.
type TeamPlannerRejectedRecoveryAuthorization struct {
	Schema            string `json:"schema"`
	RecoveryID        string `json:"recovery_id"`
	RunID             string `json:"run_id"`
	ParentAttemptID   string `json:"parent_attempt_id"`
	RequestDigest     string `json:"request_digest"`
	ResponseDigest    string `json:"response_digest"`
	ScopeDigest       string `json:"scope_digest"`
	RejectionSequence int64  `json:"rejection_sequence"`
	ClosureDigest     string `json:"closure_digest"`
	LedgerDigest      string `json:"ledger_digest"`
	AuthorityDigest   string `json:"authority_digest"`
	SnapshotDigest    string `json:"snapshot_digest"`
	ClosedAt          int64  `json:"closed_at"`
	IssuedAt          int64  `json:"issued_at"`
	ExpiresAt         int64  `json:"expires_at"`
	OwnerExited       bool   `json:"owner_exited"`
	AuthorityRevoked  bool   `json:"authority_revoked"`
	LedgerClosed      bool   `json:"ledger_closed"`
}

type teamPlannerRejectedRecoveryReceipt struct {
	Schema              string                                   `json:"schema"`
	AttemptID           string                                   `json:"attempt_id"`
	RequestDigest       string                                   `json:"request_digest"`
	CreatedAt           int64                                    `json:"created_at"`
	AuthorizationDigest string                                   `json:"authorization_digest"`
	Authorization       TeamPlannerRejectedRecoveryAuthorization `json:"authorization"`
}

func teamPlannerRejectedRecoveryInvalid() error {
	return teamProtocolError("team_planner_recovery_invalid", 409, "expired planner correction requires unchanged scope and verified completed execution closure")
}

// ResumeExpiredRejectedPlanner creates the same single child as PrepareRepair,
// under a separate, auditable bounded authorization. It never sends, refunds,
// increments the budget, resets the parent, or replays an unknown operation.
func (s TeamPlannerService) ResumeExpiredRejectedPlanner(ctx context.Context, owner TeamOwner, auth TeamPlannerRejectedRecoveryAuthorization) (*model.TeamPlannerAttempt, *model.TeamModelStep, error) {
	var parent model.TeamPlannerAttempt
	if err := s.DB.WithContext(ctx).Where("id = ? AND run_id = ? AND owner_key = ?", auth.ParentAttemptID, auth.RunID, teamScopeKey(owner.UserID, owner.AnswerUserID)).First(&parent).Error; err != nil {
		return nil, nil, err
	}
	return s.prepareRepair(ctx, owner, parent, &auth)
}

func validateTeamPlannerRejectedRecovery(run model.TeamRun, parent model.TeamPlannerAttempt, step model.TeamModelStep, rejection model.TeamRunEvent, policy *teamPlannerDeadlinePolicy, auth TeamPlannerRejectedRecoveryAuthorization, now, expectedSequence int64) error {
	invalid := teamPlannerRejectedRecoveryInvalid()
	scope, err := TeamPlannerPreparedExpiryScopeDigest(run)
	if err != nil {
		return err
	}
	if auth.Schema != "team-planner-rejected-recovery/v1" || !validTeamIdentifier(auth.RecoveryID) ||
		auth.RunID != run.ID || auth.ParentAttemptID != parent.ID || auth.ScopeDigest != scope ||
		auth.RequestDigest != parent.RequestDigest || auth.ResponseDigest != step.ResponseDigest ||
		auth.RejectionSequence != rejection.Sequence || run.EventSequence != expectedSequence || rejection.Kind != "planner.rejected" ||
		policy == nil || now < policy.HardDeadlineAt || parent.ParentAttemptID != "" || parent.RepairGeneration != 0 ||
		!auth.OwnerExited || !auth.AuthorityRevoked || !auth.LedgerClosed || auth.ClosedAt < step.UpdatedAt || auth.ClosedAt > now ||
		auth.ClosedAt <= 0 || auth.IssuedAt < auth.ClosedAt || auth.IssuedAt > now || auth.ExpiresAt <= now || auth.ExpiresAt-auth.IssuedAt > 3600 ||
		step.State != "completed" || step.BillingConfirmed == nil || !*step.BillingConfirmed || !TeamPlannerResponseComplete([]byte(step.ResponseJSON)) {
		return invalid
	}
	for _, digest := range []string{auth.RequestDigest, auth.ResponseDigest, auth.ScopeDigest, auth.ClosureDigest, auth.LedgerDigest, auth.AuthorityDigest, auth.SnapshotDigest} {
		if !validPlannerProofDigest(digest) {
			return invalid
		}
	}
	return nil
}

func persistTeamPlannerRejectedRecovery(tx *gorm.DB, run *model.TeamRun, repair model.TeamPlannerAttempt, auth TeamPlannerRejectedRecoveryAuthorization) error {
	raw, err := common.Marshal(auth)
	if err != nil {
		return err
	}
	digest, err := TeamJSONDigest(raw)
	if err != nil {
		return err
	}
	receipt := teamPlannerRejectedRecoveryReceipt{Schema: "team-planner-rejected-recovery-receipt/v1", AttemptID: repair.ID, RequestDigest: repair.RequestDigest, CreatedAt: repair.CreatedAt, AuthorizationDigest: digest, Authorization: auth}
	return persistTeamRunEventTx(tx, run, "planner.rejected_recovery_authorized", receipt)
}

func readTeamPlannerRejectedRecovery(tx *gorm.DB, repair model.TeamPlannerAttempt) (*teamPlannerRejectedRecoveryReceipt, error) {
	var events []model.TeamRunEvent
	if err := tx.Where("run_id = ? AND kind = ?", repair.RunID, "planner.rejected_recovery_authorized").Find(&events).Error; err != nil {
		return nil, err
	}
	var found *teamPlannerRejectedRecoveryReceipt
	for _, event := range events {
		var receipt teamPlannerRejectedRecoveryReceipt
		if common.DecodeJsonStrict([]byte(event.Payload), &receipt) != nil {
			return nil, teamPlannerRejectedRecoveryInvalid()
		}
		if receipt.AttemptID != repair.ID {
			continue
		}
		raw, err := common.Marshal(receipt.Authorization)
		if err != nil {
			return nil, err
		}
		digest, err := TeamJSONDigest(raw)
		if err != nil || found != nil || receipt.Schema != "team-planner-rejected-recovery-receipt/v1" || receipt.AuthorizationDigest != digest || receipt.RequestDigest != repair.RequestDigest || receipt.CreatedAt != repair.CreatedAt || receipt.Authorization.RunID != repair.RunID || receipt.Authorization.ParentAttemptID != repair.ParentAttemptID || receipt.CreatedAt < receipt.Authorization.IssuedAt || receipt.CreatedAt >= receipt.Authorization.ExpiresAt {
			return nil, teamPlannerRejectedRecoveryInvalid()
		}
		found = &receipt
	}
	if found == nil {
		return nil, teamPlannerRejectedRecoveryInvalid()
	}
	return found, nil
}

func verifyTeamPlannerRecoveryReplay(tx *gorm.DB, repair model.TeamPlannerAttempt, auth TeamPlannerRejectedRecoveryAuthorization) error {
	receipt, err := readTeamPlannerRejectedRecovery(tx, repair)
	if err != nil {
		return err
	}
	if receipt.Authorization != auth {
		return teamPlannerRejectedRecoveryInvalid()
	}
	return nil
}

func verifyTeamPlannerRecoveredDeadline(tx *gorm.DB, repair model.TeamPlannerAttempt, policy teamPlannerDeadlinePolicy) error {
	invalid := teamPlannerRejectedRecoveryInvalid()
	if repair.ParentAttemptID == "" || repair.ParentAttemptID == repair.ID || repair.RepairGeneration != 1 {
		return invalid
	}
	receipt, err := readTeamPlannerRejectedRecovery(tx, repair)
	if err != nil {
		return err
	}
	var parent model.TeamPlannerAttempt
	if err := tx.Where("id = ? AND run_id = ? AND owner_key = ?", repair.ParentAttemptID, repair.RunID, repair.OwnerKey).First(&parent).Error; err != nil {
		return err
	}
	if parent.ParentAttemptID != "" || parent.RepairGeneration != 0 || parent.RunVersion != repair.RunVersion || parent.WorkerEpoch != repair.WorkerEpoch || parent.InputSnapshotID != repair.InputSnapshotID || parent.ConfigSnapshotID != repair.ConfigSnapshotID || parent.TurnID != repair.TurnID || parent.Model != repair.Model || parent.ReasoningEffort != repair.ReasoningEffort {
		return invalid
	}
	_, original, err := loadTeamPlannerDeadline(tx, parent)
	if err != nil || original == nil || repair.CreatedAt < original.HardDeadlineAt || parent.RequestDigest != receipt.Authorization.RequestDigest {
		return invalid
	}
	var step model.TeamModelStep
	if err := tx.Where("id = ? AND run_id = ?", parent.ID, parent.RunID).First(&step).Error; err != nil {
		return err
	}
	digest, err := TeamJSONDigest([]byte(step.ResponseJSON))
	if err != nil || step.State != "completed" || step.BillingConfirmed == nil || !*step.BillingConfirmed || !TeamPlannerResponseComplete([]byte(step.ResponseJSON)) || digest != step.ResponseDigest || digest != receipt.Authorization.ResponseDigest || policy != newTeamPlannerDeadline(parent.Model, parent.ReasoningEffort, repair.ID, repair.CreatedAt) {
		return invalid
	}
	return verifyTeamPlannerUnsentRepairLineage(tx, repair, receipt.Authorization)
}
