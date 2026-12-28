package service

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Internal recovery proof, never accepted as a client/model assertion. The
// adapter must establish positive non-send/non-reservation from the closed
// execution and complete ledger before constructing this authorization.
type TeamPlannerUnsentRepairAuthorization struct {
	Recovery                 TeamPlannerRejectedRecoveryAuthorization `json:"recovery"`
	AttemptID                string                                   `json:"attempt_id"`
	PriorAuthorizationDigest string                                   `json:"prior_authorization_digest"`
	ExpectedEventSequence    int64                                    `json:"expected_event_sequence"`
	Evidence                 TeamPlannerPreparedExpiryEvidence        `json:"evidence"`
}

type teamPlannerUnsentRepairReceipt struct {
	Schema              string                               `json:"schema"`
	AttemptID           string                               `json:"attempt_id"`
	RequestDigest       string                               `json:"request_digest"`
	AuthorizationDigest string                               `json:"authorization_digest"`
	Authorization       TeamPlannerUnsentRepairAuthorization `json:"authorization"`
}

func readTeamPlannerUnsentRepair(tx *gorm.DB, runID, previousID string) (*teamPlannerUnsentRepairReceipt, error) {
	var events []model.TeamRunEvent
	if err := tx.Where("run_id = ? AND kind = ?", runID, "planner.unsent_repair_recovered").Find(&events).Error; err != nil {
		return nil, err
	}
	var found *teamPlannerUnsentRepairReceipt
	for _, event := range events {
		var receipt teamPlannerUnsentRepairReceipt
		if common.DecodeJsonStrict([]byte(event.Payload), &receipt) != nil {
			return nil, teamPlannerPreparedExpiryInvalid()
		}
		if receipt.Authorization.AttemptID != previousID {
			continue
		}
		raw, err := common.Marshal(receipt.Authorization)
		if err != nil {
			return nil, err
		}
		digest, err := TeamJSONDigest(raw)
		if err != nil || found != nil || receipt.Schema != "team-planner-unsent-repair-receipt/v1" || receipt.AuthorizationDigest != digest || receipt.Authorization.Recovery.RunID != runID || event.Sequence != receipt.Authorization.ExpectedEventSequence+1 {
			return nil, teamPlannerPreparedExpiryInvalid()
		}
		found = &receipt
	}
	return found, nil
}

// A reconnect follows the committed lineage, not CreatedAt ordering or a
// random First() among siblings. Every old unsent child remains queryable.
func followTeamPlannerUnsentRepair(tx *gorm.DB, attempt model.TeamPlannerAttempt) (model.TeamPlannerAttempt, error) {
	seen := map[string]bool{}
	for {
		if seen[attempt.ID] {
			return attempt, teamPlannerPreparedExpiryInvalid()
		}
		seen[attempt.ID] = true
		if next, found, err := followTeamPlannerIngressRepair(tx, attempt); err != nil {
			return attempt, err
		} else if found {
			attempt = next
			continue
		}
		receipt, err := readTeamPlannerUnsentRepair(tx, attempt.RunID, attempt.ID)
		if err != nil {
			return attempt, err
		}
		precreate, err := readTeamPlannerPreCreateRepair(tx, attempt.RunID, attempt.ID)
		if err != nil {
			return attempt, err
		}
		if receipt != nil && precreate != nil {
			return attempt, teamPlannerRejectedRecoveryInvalid()
		}
		if receipt == nil && precreate == nil {
			return attempt, nil
		}
		var nextID string
		var recovery TeamPlannerRejectedRecoveryAuthorization
		if precreate != nil {
			nextID, recovery = precreate.AttemptID, precreate.Authorization.Recovery
		} else {
			nextID, recovery = receipt.AttemptID, receipt.Authorization.Recovery
		}
		var next model.TeamPlannerAttempt
		if err := tx.Where("id = ? AND run_id = ? AND owner_key = ?", nextID, attempt.RunID, attempt.OwnerKey).First(&next).Error; err != nil {
			return attempt, err
		}
		if err := verifyTeamPlannerUnsentRepairLineage(tx, next, recovery); err != nil {
			return attempt, err
		}
		attempt = next
	}
}

func verifyTeamPlannerUnsentRepairLineage(tx *gorm.DB, repair model.TeamPlannerAttempt, recovery TeamPlannerRejectedRecoveryAuthorization) error {
	if strings.HasPrefix(repair.IdempotencyKey, teamPlannerIngressRepairPrefix) {
		return verifyTeamPlannerIngressRepairLineage(tx, repair, recovery)
	}
	if strings.HasPrefix(repair.IdempotencyKey, "repair-precreate:") {
		return verifyTeamPlannerPreCreateRepairLineage(tx, repair, recovery)
	}
	if !strings.HasPrefix(repair.IdempotencyKey, "repair-resume:") {
		if repair.IdempotencyKey != "repair:"+repair.ParentAttemptID {
			return teamPlannerPreparedExpiryInvalid()
		}
		return nil
	}
	previousID := strings.TrimPrefix(repair.IdempotencyKey, "repair-resume:")
	receipt, err := readTeamPlannerUnsentRepair(tx, repair.RunID, previousID)
	if err != nil {
		return err
	}
	if receipt == nil || receipt.AttemptID != repair.ID || receipt.RequestDigest != repair.RequestDigest || receipt.Authorization.Recovery != recovery {
		return teamPlannerPreparedExpiryInvalid()
	}
	var previous model.TeamPlannerAttempt
	var step model.TeamModelStep
	if err := tx.Where("id = ? AND run_id = ? AND owner_key = ?", previousID, repair.RunID, repair.OwnerKey).First(&previous).Error; err != nil {
		return err
	}
	if err := tx.Where("id = ? AND run_id = ?", previousID, repair.RunID).First(&step).Error; err != nil {
		return err
	}
	raw, err := common.Marshal(previous)
	if err != nil {
		return err
	}
	digest, err := TeamJSONDigest(raw)
	if err != nil || digest != receipt.Authorization.Evidence.AttemptDigest || previous.ParentAttemptID != repair.ParentAttemptID || previous.RepairGeneration != 1 || previous.CreatedAt >= repair.CreatedAt || step.State != "failed" || step.BillingConfirmed == nil || !*step.BillingConfirmed || step.ReservedQuota != 0 || step.ActualQuota != 0 || step.SentAt != 0 || step.Sequence != 0 || step.ResponseDigest != "" || len(step.ResponseJSON) != 0 {
		return teamPlannerPreparedExpiryInvalid()
	}
	prior, err := readTeamPlannerRejectedRecovery(tx, previous)
	if err != nil {
		return err
	}
	if prior.AuthorizationDigest != receipt.Authorization.PriorAuthorizationDigest {
		return teamPlannerPreparedExpiryInvalid()
	}
	_, policy, err := loadTeamPlannerDeadline(tx, previous)
	if err != nil {
		return err
	}
	if policy == nil || repair.CreatedAt < policy.HardDeadlineAt {
		return teamPlannerPreparedExpiryInvalid()
	}
	expected, err := replaceTeamPlannerRepairDeadline(previous.RequestJSON, newTeamPlannerDeadline(repair.Model, repair.ReasoningEffort, repair.ID, repair.CreatedAt))
	if err != nil {
		return err
	}
	expectedDigest, err := TeamJSONDigest(expected)
	if err != nil || expectedDigest != repair.RequestDigest {
		return teamPlannerPreparedExpiryInvalid()
	}
	return nil
}

func replaceTeamPlannerRepairDeadline(raw model.TeamDocument, policy teamPlannerDeadlinePolicy) ([]byte, error) {
	var request map[string]json.RawMessage
	var input []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	var view map[string]json.RawMessage
	if common.Unmarshal([]byte(raw), &request) != nil || common.DecodeJsonStrict(request["input"], &input) != nil || len(input) != 1 || input[0].Role != "user" || common.Unmarshal([]byte(input[0].Content), &view) != nil || view["planner_repair"] == nil || view["planner_deadline"] == nil {
		return nil, teamPlannerPreparedExpiryInvalid()
	}
	var err error
	view["planner_deadline"], err = common.Marshal(policy)
	if err != nil {
		return nil, err
	}
	content, err := common.Marshal(view)
	if err != nil {
		return nil, err
	}
	input[0].Content = string(content)
	request["input"], err = common.Marshal(input)
	if err != nil {
		return nil, err
	}
	result, err := common.Marshal(request)
	if err == nil && len(result) > dto.TeamContextByteBudget {
		return nil, teamProtocolError("team_planner_input_too_large", 413, "planner correction exceeds the byte budget")
	}
	return result, err
}

// ResumeExpiredUnsentRepair replaces only a positively unsent, expired repair.
// It preserves the immutable original request/lease/deadline, emits a closure,
// and atomically prepares one successor. No send, refund or budget increment.
func (s TeamPlannerService) ResumeExpiredUnsentRepair(ctx context.Context, owner TeamOwner, auth TeamPlannerUnsentRepairAuthorization) (*model.TeamPlannerAttempt, *model.TeamModelStep, error) {
	invalid := teamPlannerPreparedExpiryInvalid()
	now := s.plannerNow().Unix()
	e := auth.Evidence
	if !validTeamIdentifier(auth.AttemptID) || !validPlannerProofDigest(auth.PriorAuthorizationDigest) || e.Schema != "team-planner-prepared-expiry-evidence/v1" || e.Source != "verified_closed_execution" || !e.OwnerExited || !e.AuthorityRevoked || !e.LedgerClosed || !e.NeverReserved || !e.NeverSent || e.LedgerRequestsBefore < 0 || e.LedgerRequestsBefore != e.LedgerRequestsAfter || e.ClosedAt <= 0 || e.ClosedAt > now || e.ClosedAt != auth.Recovery.ClosedAt || e.ScopeDigest != auth.Recovery.ScopeDigest || e.ClosureDigest != auth.Recovery.ClosureDigest || e.LedgerDigest != auth.Recovery.LedgerDigest || e.AuthorityDigest != auth.Recovery.AuthorityDigest || e.SnapshotDigest != auth.Recovery.SnapshotDigest {
		return nil, nil, invalid
	}
	for _, digest := range []string{e.AttemptDigest, e.ScopeDigest, e.ClosureDigest, e.LedgerDigest, e.AuthorityDigest, e.SnapshotDigest} {
		if !validPlannerProofDigest(digest) {
			return nil, nil, invalid
		}
	}
	encoded, err := common.Marshal(auth)
	if err != nil {
		return nil, nil, err
	}
	authDigest, err := TeamJSONDigest(encoded)
	if err != nil {
		return nil, nil, err
	}
	var successor model.TeamPlannerAttempt
	var successorStep model.TeamModelStep
	err = s.withPlannerAuthorization(ctx, auth.Recovery.RunID, teamScopeKey(owner.UserID, owner.AnswerUserID), func(tx *gorm.DB, run *model.TeamRun) error {
		var old model.TeamPlannerAttempt
		var step model.TeamModelStep
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", auth.AttemptID, run.ID).First(&step).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND owner_key = ?", auth.AttemptID, run.ID, run.OwnerKey).First(&old).Error; err != nil {
			return err
		}
		raw, err := common.Marshal(old)
		if err != nil {
			return err
		}
		digest, err := TeamJSONDigest(raw)
		if err != nil {
			return err
		}
		scope, err := TeamPlannerPreparedExpiryScopeDigest(*run)
		if err != nil {
			return err
		}
		if digest != e.AttemptDigest || scope != e.ScopeDigest || run.ParentRunID != "" || run.WorkstreamKind == "intake" || old.ParentAttemptID != auth.Recovery.ParentAttemptID || old.RepairGeneration != 1 || old.RunVersion != run.Version || old.WorkerEpoch != run.WorkerEpoch || old.InputSnapshotID != run.InputSnapshotID || old.ConfigSnapshotID != run.ConfigSnapshotID || old.TurnID != run.LatestTurnID || run.State != "planning" && !(run.State == "paused" && run.NextAction == "assistant_review_planner_deadline") {
			return invalid
		}
		prior, err := readTeamPlannerRejectedRecovery(tx, old)
		if err != nil {
			return err
		}
		if prior.AuthorizationDigest != auth.PriorAuthorizationDigest || prior.Authorization.RecoveryID == auth.Recovery.RecoveryID {
			return invalid
		}
		existing, err := readTeamPlannerUnsentRepair(tx, run.ID, old.ID)
		if err != nil {
			return err
		}
		if existing != nil {
			if existing.AuthorizationDigest != authDigest {
				return invalid
			}
			if err := tx.Where("id = ? AND run_id = ? AND owner_key = ?", existing.AttemptID, run.ID, run.OwnerKey).First(&successor).Error; err != nil {
				return err
			}
			if err := verifyTeamPlannerUnsentRepairLineage(tx, successor, auth.Recovery); err != nil {
				return err
			}
			return tx.Where("id = ? AND run_id = ?", successor.ID, run.ID).First(&successorStep).Error
		}
		_, oldPolicy, err := loadTeamPlannerDeadline(tx, old)
		if err != nil {
			return err
		}
		if oldPolicy == nil || now < oldPolicy.HardDeadlineAt || old.ClaimExpiresAt > now || old.AttemptDeadlineAt > now || old.WireProtocol != "" || old.WireDigest != "" || step.State != "prepared" || step.BillingConfirmed != nil || step.TaskID != "" || step.GrantID != "" || step.FlowCheckID != "" || step.Sequence != 0 || step.SentAt != 0 || step.ReservedQuota != 0 || step.ActualQuota != 0 || step.ResponseDigest != "" || step.StoredResponseDigest != "" || len(step.ResponseJSON) != 0 || step.UsageJSON != nil || step.UsageSnapshotJSON != nil || step.CreatedAt != old.CreatedAt || step.IdempotencyKey != "planner:"+teamScopeKey(old.IdempotencyKey) || e.ClosedAt < step.UpdatedAt || e.ClosedAt < old.CreatedAt || run.ReservedQuota != 0 || run.StartedModelSteps >= run.MaxModelSteps || run.SettledQuota >= run.MaxCostQuota {
			return invalid
		}
		var parent model.TeamPlannerAttempt
		var parentStep model.TeamModelStep
		var rejection, latest model.TeamRunEvent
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
		if err := tx.Where("run_id = ? AND sequence = ?", run.ID, run.EventSequence).First(&latest).Error; err != nil {
			return err
		}
		var payload struct {
			AttemptID string `json:"attempt_id"`
		}
		if common.Unmarshal([]byte(latest.Payload), &payload) != nil || payload.AttemptID != old.ID || (run.State == "planning" && (run.NextAction != "planner_repair_prepared" || latest.Kind != "planner.repair_prepared")) || (run.State == "paused" && latest.Kind != "planner.deadline_exhausted") {
			return invalid
		}
		var active int64
		if err := tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND id <> ? AND state IN ?", run.ID, old.ID, []string{"prepared", "reserved", "sent", "unknown"}).Count(&active).Error; err != nil {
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
		// Retire the proven unsent step inside this transaction before checking
		// operation quiescence. Any later validation failure rolls this back.
		known := true
		step.State, step.BillingConfirmed, step.UpdatedAt = "failed", &known, now
		if err := tx.Save(&step).Error; err != nil {
			return err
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
		successor = old
		successor.ID, successor.IdempotencyKey, successor.CreatedAt = common.GetUUID(), "repair-resume:"+old.ID, now
		successor.ClaimID, successor.ClaimExpiresAt, successor.AttemptStartedAt, successor.AttemptDeadlineAt = "", 0, 0, 0
		request, err := replaceTeamPlannerRepairDeadline(old.RequestJSON, newTeamPlannerDeadline(old.Model, old.ReasoningEffort, successor.ID, now))
		if err != nil {
			return err
		}
		successor.RequestJSON = model.TeamDocument(request)
		successor.RequestDigest, err = TeamJSONDigest(request)
		if err != nil {
			return err
		}
		successorStep = model.TeamModelStep{ID: successor.ID, RunID: run.ID, IdempotencyKey: "planner:" + teamScopeKey(successor.IdempotencyKey), RequestDigest: successor.RequestDigest, RequestJSON: successor.RequestJSON, State: "prepared", CreatedAt: now, UpdatedAt: now}
		if err := tx.Create(&successor).Error; err != nil {
			return err
		}
		if err := tx.Create(&successorStep).Error; err != nil {
			return err
		}
		receipt := teamPlannerUnsentRepairReceipt{Schema: "team-planner-unsent-repair-receipt/v1", AttemptID: successor.ID, RequestDigest: successor.RequestDigest, AuthorizationDigest: authDigest, Authorization: auth}
		if err := persistTeamRunEventTx(tx, run, "planner.unsent_repair_recovered", receipt); err != nil {
			return err
		}
		if err := persistTeamPlannerRejectedRecovery(tx, run, successor, auth.Recovery); err != nil {
			return err
		}
		run.State, run.NextAction, run.NextCheckAt, run.UpdatedAt = "planning", "planner_repair_prepared", 0, now
		if err := tx.Save(run).Error; err != nil {
			return err
		}
		return appendTeamRunEvent(tx, run, "planner.repair_prepared", map[string]any{"attempt_id": successor.ID, "parent_attempt_id": parent.ID, "generation": 1, "response_digest": parentStep.ResponseDigest, "rejection_sequence": rejection.Sequence})
	})
	if err != nil {
		return nil, nil, err
	}
	return &successor, &successorStep, nil
}
