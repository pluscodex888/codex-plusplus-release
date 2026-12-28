package service

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A trusted maintenance adapter supplies a new bounded recovery after a
// consumed local intent has been positively reconciled as never creating an
// upstream request. Neither the old intent nor its budget debit is reset.
type TeamPlannerPreCreateRepairAuthorization struct {
	Recovery                 TeamPlannerRejectedRecoveryAuthorization `json:"recovery"`
	AttemptID                string                                   `json:"attempt_id"`
	AttemptDigest            string                                   `json:"attempt_digest"`
	PriorAuthorizationDigest string                                   `json:"prior_authorization_digest"`
	ExpectedEventSequence    int64                                    `json:"expected_event_sequence"`
	ReceiptSequence          int64                                    `json:"receipt_sequence"`
	ReconciliationSequence   int64                                    `json:"reconciliation_sequence"`
	EvidenceDigest           string                                   `json:"evidence_digest"`
}

type teamPlannerPreCreateRepairReceipt struct {
	Schema              string                                  `json:"schema"`
	AttemptID           string                                  `json:"attempt_id"`
	RequestDigest       string                                  `json:"request_digest"`
	AuthorizationDigest string                                  `json:"authorization_digest"`
	Authorization       TeamPlannerPreCreateRepairAuthorization `json:"authorization"`
}

func readTeamPlannerPreCreateRepair(tx *gorm.DB, runID, previousID string) (*teamPlannerPreCreateRepairReceipt, error) {
	var events []model.TeamRunEvent
	if err := tx.Where("run_id = ? AND kind = ?", runID, "planner.precreate_repair_recovered").Find(&events).Error; err != nil {
		return nil, err
	}
	var found *teamPlannerPreCreateRepairReceipt
	for _, event := range events {
		var receipt teamPlannerPreCreateRepairReceipt
		if common.DecodeJsonStrict([]byte(event.Payload), &receipt) != nil {
			return nil, teamPlannerRejectedRecoveryInvalid()
		}
		if receipt.Authorization.AttemptID != previousID {
			continue
		}
		raw, err := common.Marshal(receipt.Authorization)
		if err != nil {
			return nil, err
		}
		digest, err := TeamJSONDigest(raw)
		if err != nil || found != nil || receipt.Schema != "team-planner-precreate-repair-receipt/v1" || receipt.AuthorizationDigest != digest || receipt.Authorization.Recovery.RunID != runID || event.Sequence != receipt.Authorization.ExpectedEventSequence+1 {
			return nil, teamPlannerRejectedRecoveryInvalid()
		}
		found = &receipt
	}
	return found, nil
}

// Verify the retained terminal records independently of the current Run state;
// reconnects and successor deadline validation must not replay reconciliation.
func verifyTeamPlannerPreCreateTerminal(tx *gorm.DB, old model.TeamPlannerAttempt, step model.TeamModelStep, auth TeamPlannerPreCreateRepairAuthorization) error {
	invalid := teamPlannerRejectedRecoveryInvalid()
	raw, err := common.Marshal(old)
	if err != nil {
		return err
	}
	digest, err := TeamJSONDigest(raw)
	if err != nil || digest != auth.AttemptDigest || old.ID != auth.AttemptID || old.RunID != auth.Recovery.RunID || old.ParentAttemptID != auth.Recovery.ParentAttemptID || old.RepairGeneration != 1 ||
		step.ID != old.ID || step.RunID != old.RunID || step.RequestDigest != old.RequestDigest || step.State != "failed" || step.SentAt <= 0 || step.Sequence <= 0 ||
		step.BillingConfirmed == nil || !*step.BillingConfirmed || step.ReservedQuota != 0 || step.ActualQuota != 0 || step.TaskID != "" || step.GrantID != "" || step.FlowCheckID != "" ||
		step.ResponseDigest != "" || step.StoredResponseDigest != "" || len(step.ResponseJSON) != 0 || step.UsageJSON != nil ||
		auth.ReceiptSequence <= 0 || auth.ReconciliationSequence <= auth.ReceiptSequence || auth.ExpectedEventSequence != auth.ReconciliationSequence {
		return invalid
	}
	// UsageSnapshotJSON captures the price before sending, not provider usage.
	// A reserved pre-create failure retains that snapshot as immutable evidence.
	prior, err := readTeamPlannerRejectedRecovery(tx, old)
	if err != nil {
		return err
	}
	if prior.AuthorizationDigest != auth.PriorAuthorizationDigest || prior.Authorization.RecoveryID == auth.Recovery.RecoveryID {
		return invalid
	}
	var rejection, reconciled model.TeamRunEvent
	if err := tx.Where("run_id = ? AND sequence = ? AND kind = ?", old.RunID, auth.ReceiptSequence, "planner.transport_rejected").First(&rejection).Error; err != nil {
		return err
	}
	if err := tx.Where("run_id = ? AND sequence = ? AND kind = ?", old.RunID, auth.ReconciliationSequence, "planner.unsent_reconciled").First(&reconciled).Error; err != nil {
		return err
	}
	var receipt teamPlannerUnsentReceipt
	var done TeamPlannerUnsentReconciliation
	if common.DecodeJsonStrict([]byte(rejection.Payload), &receipt) != nil || common.DecodeJsonStrict([]byte(reconciled.Payload), &done) != nil ||
		done.RunID != old.RunID || done.AttemptID != old.ID || done.State != "failed" || done.ReleasedQuota < 0 || done.ReceiptSequence != rejection.Sequence || done.AlreadyReconciled ||
		receipt.Schema != "team-planner-unsent-receipt/v1" || receipt.AttemptID != old.ID || receipt.RunID != old.RunID || receipt.OwnerKey != old.OwnerKey || receipt.ClaimID != old.ClaimID ||
		receipt.RequestDigest != old.RequestDigest || receipt.WireDigest != old.WireDigest || receipt.WireProtocol != old.WireProtocol || receipt.RunVersion != old.RunVersion || receipt.WorkerEpoch != old.WorkerEpoch ||
		receipt.SentAt != step.SentAt || !receipt.HistoricalImport || receipt.Evidence.EvidenceDigest != auth.EvidenceDigest || ValidateTeamPlannerBridgePreCreateEvidence(receipt.Evidence, old, step.SentAt) != nil {
		return invalid
	}
	proof, err := decodePlannerBridgePreCreate(receipt.Evidence)
	if err != nil {
		return err
	}
	if auth.Recovery.ClosedAt != proof.ClosedAt || auth.Recovery.ClosureDigest != proof.ClosureDigest || auth.Recovery.LedgerDigest != proof.LedgerDigest {
		return invalid
	}
	return nil
}

func verifyTeamPlannerPreCreateRepairLineage(tx *gorm.DB, repair model.TeamPlannerAttempt, recovery TeamPlannerRejectedRecoveryAuthorization) error {
	previousID := strings.TrimPrefix(repair.IdempotencyKey, "repair-precreate:")
	receipt, err := readTeamPlannerPreCreateRepair(tx, repair.RunID, previousID)
	if err != nil {
		return err
	}
	if receipt == nil || receipt.AttemptID != repair.ID || receipt.RequestDigest != repair.RequestDigest || receipt.Authorization.Recovery != recovery {
		return teamPlannerRejectedRecoveryInvalid()
	}
	var old model.TeamPlannerAttempt
	var step model.TeamModelStep
	if err := tx.Where("id = ? AND run_id = ? AND owner_key = ?", previousID, repair.RunID, repair.OwnerKey).First(&old).Error; err != nil {
		return err
	}
	if err := tx.Where("id = ? AND run_id = ?", previousID, repair.RunID).First(&step).Error; err != nil {
		return err
	}
	if err := verifyTeamPlannerPreCreateTerminal(tx, old, step, receipt.Authorization); err != nil {
		return err
	}
	if old.ParentAttemptID != repair.ParentAttemptID || old.CreatedAt >= repair.CreatedAt {
		return teamPlannerRejectedRecoveryInvalid()
	}
	expected, err := replaceTeamPlannerRepairDeadline(old.RequestJSON, newTeamPlannerDeadline(repair.Model, repair.ReasoningEffort, repair.ID, repair.CreatedAt))
	if err != nil {
		return err
	}
	digest, err := TeamJSONDigest(expected)
	if err != nil || digest != repair.RequestDigest {
		return teamPlannerRejectedRecoveryInvalid()
	}
	return nil
}

// ResumeReconciledPreCreateRepair prepares one successor under a separate
// authorization. It never sends a request, changes old deadlines or erases the
// consumed attempt. Unknown or merely failed network requests are ineligible.
func (s TeamPlannerService) ResumeReconciledPreCreateRepair(ctx context.Context, owner TeamOwner, auth TeamPlannerPreCreateRepairAuthorization) (*model.TeamPlannerAttempt, *model.TeamModelStep, error) {
	invalid := teamPlannerRejectedRecoveryInvalid()
	if !validTeamIdentifier(auth.AttemptID) || !validPlannerProofDigest(auth.AttemptDigest) || !validPlannerProofDigest(auth.PriorAuthorizationDigest) || !validPlannerProofDigest(auth.EvidenceDigest) {
		return nil, nil, invalid
	}
	raw, err := common.Marshal(auth)
	if err != nil {
		return nil, nil, err
	}
	authDigest, err := TeamJSONDigest(raw)
	if err != nil {
		return nil, nil, err
	}
	now := s.plannerNow().Unix()
	var next model.TeamPlannerAttempt
	var nextStep model.TeamModelStep
	err = s.withPlannerAuthorization(ctx, auth.Recovery.RunID, teamScopeKey(owner.UserID, owner.AnswerUserID), func(tx *gorm.DB, run *model.TeamRun) error {
		var old model.TeamPlannerAttempt
		var step model.TeamModelStep
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", auth.AttemptID, run.ID).First(&step).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND owner_key = ?", auth.AttemptID, run.ID, run.OwnerKey).First(&old).Error; err != nil {
			return err
		}
		if run.ParentRunID != "" || run.WorkstreamKind == "intake" || old.RunVersion != run.Version || old.WorkerEpoch != run.WorkerEpoch || old.InputSnapshotID != run.InputSnapshotID || old.ConfigSnapshotID != run.ConfigSnapshotID || old.TurnID != run.LatestTurnID {
			return invalid
		}
		if err := verifyTeamPlannerPreCreateTerminal(tx, old, step, auth); err != nil {
			return err
		}
		existing, err := readTeamPlannerPreCreateRepair(tx, run.ID, old.ID)
		if err != nil {
			return err
		}
		if existing != nil {
			if existing.AuthorizationDigest != authDigest {
				return invalid
			}
			if err := tx.Where("id = ? AND run_id = ? AND owner_key = ?", existing.AttemptID, run.ID, run.OwnerKey).First(&next).Error; err != nil {
				return err
			}
			if err := verifyTeamPlannerPreCreateRepairLineage(tx, next, auth.Recovery); err != nil {
				return err
			}
			return tx.Where("id = ? AND run_id = ?", next.ID, run.ID).First(&nextStep).Error
		}
		if err := plannerUnsentPauseOwned(tx, *run, old.ID); err != nil {
			return err
		}
		if old.ClaimExpiresAt > now || old.AttemptDeadlineAt > now || run.ReservedQuota != 0 || run.StartedModelSteps >= run.MaxModelSteps || run.SettledQuota >= run.MaxCostQuota {
			return invalid
		}
		var parent model.TeamPlannerAttempt
		var parentStep model.TeamModelStep
		var rejection model.TeamRunEvent
		if err := tx.Where("id = ? AND run_id = ? AND owner_key = ?", old.ParentAttemptID, run.ID, run.OwnerKey).First(&parent).Error; err != nil {
			return err
		}
		if err := tx.Where("id = ? AND run_id = ?", parent.ID, run.ID).First(&parentStep).Error; err != nil {
			return err
		}
		if err := tx.Where("run_id = ? AND kind = ?", run.ID, "planner.rejected").Order("sequence desc").First(&rejection).Error; err != nil {
			return err
		}
		_, policy, err := loadTeamPlannerDeadline(tx, parent)
		if err != nil {
			return err
		}
		if err := validateTeamPlannerRejectedRecovery(*run, parent, parentStep, rejection, policy, auth.Recovery, now, auth.ExpectedEventSequence); err != nil {
			return err
		}
		var active int64
		if err := tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND state IN ?", run.ID, []string{"prepared", "reserved", "sent", "unknown"}).Count(&active).Error; err != nil {
			return err
		}
		if active != 0 {
			return invalid
		}
		var binding model.TeamWorkspaceBinding
		if err := tx.Where("id = ? AND owner_key = ?", run.BindingID, run.OwnerKey).First(&binding).Error; err != nil {
			return err
		}
		if binding.LatestReceiptID != old.InputSnapshotID || binding.SessionID != run.SessionID || binding.ClientInstanceID != run.ClientInstanceID || binding.WorkspaceID != run.WorkspaceID || binding.WorkspaceEpoch != run.WorkspaceEpoch {
			return invalid
		}
		var frozen struct {
			Input []struct {
				Content string `json:"content"`
			} `json:"input"`
		}
		var view map[string]json.RawMessage
		if common.Unmarshal([]byte(old.RequestJSON), &frozen) != nil || len(frozen.Input) != 1 || common.Unmarshal([]byte(frozen.Input[0].Content), &view) != nil {
			return invalid
		}
		if err := validateTeamPlannerRepairHistoryTx(tx, *run, view); err != nil {
			return err
		}
		var turn model.TeamRunTurn
		if err := tx.Where("id = ? AND run_id = ? AND owner_key = ?", old.TurnID, run.ID, run.OwnerKey).First(&turn).Error; err != nil {
			return err
		}
		if _, continuation := view["context_continuation"]; continuation {
			if turn.RunVersion < 1 || turn.RunVersion > old.RunVersion || !equalTeamVerificationJSON(view["current_input"], []byte(turn.InputJSON)) {
				return invalid
			}
		} else if turn.InputSnapshotID != old.InputSnapshotID || turn.RunVersion != old.RunVersion {
			return invalid
		}
		next = old
		next.ID, next.IdempotencyKey, next.CreatedAt = common.GetUUID(), "repair-precreate:"+old.ID, now
		next.ClaimID, next.ClaimExpiresAt, next.AttemptStartedAt, next.AttemptDeadlineAt = "", 0, 0, 0
		next.WireProtocol, next.WireDigest = "", ""
		request, err := replaceTeamPlannerRepairDeadline(old.RequestJSON, newTeamPlannerDeadline(old.Model, old.ReasoningEffort, next.ID, now))
		if err != nil {
			return err
		}
		next.RequestJSON = model.TeamDocument(request)
		next.RequestDigest, err = TeamJSONDigest(request)
		if err != nil {
			return err
		}
		nextStep = model.TeamModelStep{ID: next.ID, RunID: run.ID, IdempotencyKey: "planner:" + teamScopeKey(next.IdempotencyKey), RequestDigest: next.RequestDigest, RequestJSON: next.RequestJSON, State: "prepared", CreatedAt: now, UpdatedAt: now}
		if err := tx.Create(&next).Error; err != nil {
			return err
		}
		if err := tx.Create(&nextStep).Error; err != nil {
			return err
		}
		receipt := teamPlannerPreCreateRepairReceipt{Schema: "team-planner-precreate-repair-receipt/v1", AttemptID: next.ID, RequestDigest: next.RequestDigest, AuthorizationDigest: authDigest, Authorization: auth}
		if err := persistTeamRunEventTx(tx, run, "planner.precreate_repair_recovered", receipt); err != nil {
			return err
		}
		if err := persistTeamPlannerRejectedRecovery(tx, run, next, auth.Recovery); err != nil {
			return err
		}
		run.State, run.NextAction, run.NextCheckAt, run.UpdatedAt = "planning", "planner_repair_prepared", 0, now
		if err := tx.Save(run).Error; err != nil {
			return err
		}
		return appendTeamRunEvent(tx, run, "planner.repair_prepared", map[string]any{"attempt_id": next.ID, "parent_attempt_id": parent.ID, "generation": 1, "response_digest": parentStep.ResponseDigest, "rejection_sequence": rejection.Sequence})
	})
	if err != nil {
		return nil, nil, err
	}
	return &next, &nextStep, nil
}
