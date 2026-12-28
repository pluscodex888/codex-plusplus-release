package service

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TeamPlannerPreparedExpiryEvidence is supplied only by a trusted internal
// adapter that verified the immutable closure, complete provider ledger and
// prepared-step snapshot. It is not an HTTP/model input. Missing logs, a client
// assertion or an expired lease alone never establish these positive facts.
type TeamPlannerPreparedExpiryEvidence struct {
	Schema               string `json:"schema"`
	Source               string `json:"source"`
	ClosureDigest        string `json:"closure_digest"`
	LedgerDigest         string `json:"ledger_digest"`
	SnapshotDigest       string `json:"snapshot_digest"`
	AuthorityDigest      string `json:"authority_digest"`
	AttemptDigest        string `json:"attempt_digest"`
	ScopeDigest          string `json:"scope_digest"`
	ClosedAt             int64  `json:"closed_at"`
	OwnerExited          bool   `json:"owner_exited"`
	AuthorityRevoked     bool   `json:"authority_revoked"`
	LedgerClosed         bool   `json:"ledger_closed"`
	NeverReserved        bool   `json:"never_reserved"`
	NeverSent            bool   `json:"never_sent"`
	LedgerRequestsBefore int    `json:"ledger_requests_before"`
	LedgerRequestsAfter  int    `json:"ledger_requests_after"`
}

type TeamPlannerPreparedExpiryAuthorization struct {
	RecoveryID      string                            `json:"recovery_id"`
	ExpectedAttempt model.TeamPlannerAttempt          `json:"expected_attempt"`
	PriorMarker     TeamPlannerUnsentResume           `json:"prior_marker"`
	Evidence        TeamPlannerPreparedExpiryEvidence `json:"evidence"`
}

type teamPlannerPreparedExpiryReceipt struct {
	Schema              string                            `json:"schema"`
	RunID               string                            `json:"run_id"`
	AttemptID           string                            `json:"attempt_id"`
	RecoveryID          string                            `json:"recovery_id"`
	AuthorizationDigest string                            `json:"authorization_digest"`
	State               string                            `json:"state"`
	Evidence            TeamPlannerPreparedExpiryEvidence `json:"evidence"`
}

// Only the state/event observation fields changed by this atomic action are
// excluded. Ownership, workspace, input/config/continuation, counters, limits
// and every other run field remain part of the authorization fingerprint.
func TeamPlannerPreparedExpiryScopeDigest(run model.TeamRun) (string, error) {
	run.State, run.NextAction, run.NextCheckAt, run.EventSequence, run.UpdatedAt = "", "", 0, 0, 0
	raw, err := common.Marshal(run)
	if err != nil {
		return "", err
	}
	return TeamJSONDigest(raw)
}

func teamPlannerPreparedExpiryInvalid() error {
	return teamProtocolError("team_planner_prepared_expiry_invalid", 409, "expired prepared recovery requires unchanged scope and verified never-reserved, never-sent closure")
}

// ResumeExpiredPrepared is a separate internal maintenance authorization. It
// terminates only an expired, positively unsent ordinary root created by the
// previous recovery marker. A new marker makes the next ordinary Prepare use a
// new root/key and its own current deadline policy. This method does not Prepare,
// Claim, Reserve or send; the original attempt, claim and deadlines are immutable.
func (s TeamPlannerService) ResumeExpiredPrepared(ctx context.Context, owner TeamOwner, auth TeamPlannerPreparedExpiryAuthorization) (*TeamPlannerUnsentResume, error) {
	invalid := teamPlannerPreparedExpiryInvalid()
	identity, evidence := auth.ExpectedAttempt, auth.Evidence
	now := s.plannerNow().Unix()
	attemptRaw, err := common.Marshal(identity)
	if err != nil {
		return nil, err
	}
	attemptDigest, err := TeamJSONDigest(attemptRaw)
	if err != nil {
		return nil, err
	}
	if !validTeamIdentifier(auth.RecoveryID) || auth.RecoveryID == auth.PriorMarker.RecoveryID || auth.PriorMarker.AlreadyResumed ||
		evidence.Schema != "team-planner-prepared-expiry-evidence/v1" || evidence.Source != "verified_closed_execution" ||
		!evidence.OwnerExited || !evidence.AuthorityRevoked || !evidence.LedgerClosed || !evidence.NeverReserved || !evidence.NeverSent ||
		evidence.LedgerRequestsBefore < 0 || evidence.LedgerRequestsBefore != evidence.LedgerRequestsAfter ||
		evidence.ClosedAt <= 0 || evidence.ClosedAt > now || evidence.ClosedAt < identity.AttemptStartedAt ||
		evidence.AttemptDigest != attemptDigest {
		return nil, invalid
	}
	for _, digest := range []string{evidence.ClosureDigest, evidence.LedgerDigest, evidence.SnapshotDigest, evidence.AuthorityDigest, evidence.AttemptDigest, evidence.ScopeDigest} {
		if !validPlannerProofDigest(digest) {
			return nil, invalid
		}
	}
	owned, err := (TeamRunService{DB: s.DB}).Read(ctx, owner, identity.RunID)
	if err != nil {
		return nil, err
	}
	if owned.OwnerKey != identity.OwnerKey {
		return nil, invalid
	}
	authRaw, err := common.Marshal(auth)
	if err != nil {
		return nil, err
	}
	authDigest, err := TeamJSONDigest(authRaw)
	if err != nil {
		return nil, err
	}
	var result *TeamPlannerUnsentResume
	err = teamLifecycleTransaction(ctx, s.DB, identity.RunID, func(tx *gorm.DB) error {
		// Same lock order as Finish/Reserve: run, step, attempt. In particular a
		// concurrent Reserve cannot pass after the step is made terminal.
		var run model.TeamRun
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", identity.RunID, identity.OwnerKey).First(&run).Error; err != nil {
			return err
		}
		var step model.TeamModelStep
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", identity.ID, run.ID).First(&step).Error; err != nil {
			return err
		}
		var attempt model.TeamPlannerAttempt
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND owner_key = ?", identity.ID, run.ID, run.OwnerKey).First(&attempt).Error; err != nil {
			return err
		}
		scopeDigest, err := TeamPlannerPreparedExpiryScopeDigest(run)
		if err != nil {
			return err
		}
		if attempt != identity || scopeDigest != evidence.ScopeDigest || run.UserID != owner.UserID || run.AnswerUserID != owner.AnswerUserID ||
			run.ParentRunID != "" || run.WorkstreamKind == "intake" || attempt.ParentAttemptID != "" || attempt.RepairGeneration != 0 ||
			attempt.RunVersion != run.Version || attempt.WorkerEpoch != run.WorkerEpoch || attempt.InputSnapshotID != run.InputSnapshotID ||
			attempt.TurnID != run.LatestTurnID || attempt.ConfigSnapshotID != run.ConfigSnapshotID ||
			attempt.ClaimID == "" || attempt.AttemptStartedAt <= 0 || attempt.AttemptDeadlineAt <= 0 || attempt.ClaimExpiresAt <= 0 ||
			now < attempt.AttemptDeadlineAt || now <= attempt.ClaimExpiresAt || attempt.WireProtocol != "" || attempt.WireDigest != "" ||
			step.TaskID != "" || step.GrantID != "" || step.FlowCheckID != "" || step.Sequence != 0 || step.SentAt != 0 ||
			step.ReservedQuota != 0 || step.ActualQuota != 0 || step.ResponseDigest != "" || step.StoredResponseDigest != "" ||
			len(step.ResponseJSON) != 0 || step.UsageJSON != nil || step.UsageSnapshotJSON != nil ||
			step.IdempotencyKey != "planner:"+teamScopeKey(attempt.IdempotencyKey) || step.CreatedAt != attempt.CreatedAt {
			return invalid
		}
		_, policy, err := loadTeamPlannerDeadline(tx, attempt)
		if err != nil {
			return err
		}
		if policy == nil {
			return invalid
		}
		marker, err := readPlannerUnsentResume(tx, run)
		if err != nil {
			return err
		}
		canceled, err := readPlannerCancellationResume(tx, run)
		if err != nil {
			return err
		}
		priorKind := "planner.unsent_resume_authorized"
		if canceled != nil && (marker == nil || canceled.ReceiptSequence > marker.ReceiptSequence) {
			projected := PlannerCancellationResumeProjection(*canceled)
			marker = &projected
			priorKind = "planner.cancellation_resume_authorized"
		}
		var unsafe int64
		if err := tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND id <> ? AND state IN ?", run.ID, attempt.ID, []string{"reserved", "sent", "unknown"}).Count(&unsafe).Error; err != nil {
			return err
		}
		if unsafe != 0 {
			return invalid
		}
		// A receipt and successor marker are committed in the same transaction.
		// Exact replay may read that pair; no new recovery ID/proof can reuse it.
		var events []model.TeamRunEvent
		if err := tx.Where("run_id = ? AND kind = ?", run.ID, "planner.prepared_expiry_reconciled").Order("sequence desc").Find(&events).Error; err != nil {
			return err
		}
		for _, event := range events {
			var prior teamPlannerPreparedExpiryReceipt
			if common.DecodeJsonStrict([]byte(event.Payload), &prior) != nil {
				return invalid
			}
			if prior.AttemptID != attempt.ID {
				continue
			}
			if prior.Schema != "team-planner-prepared-expiry-receipt/v1" || prior.RunID != run.ID || prior.AuthorizationDigest != authDigest ||
				prior.RecoveryID != auth.RecoveryID || prior.State != "failed" || prior.Evidence != evidence ||
				step.State != "failed" || step.BillingConfirmed == nil || !*step.BillingConfirmed || marker == nil ||
				marker.AttemptID != attempt.ID || marker.ReceiptSequence != event.Sequence || marker.RecoveryID != auth.RecoveryID ||
				run.State != "planning" {
				return invalid
			}
			marker.AlreadyResumed = true
			result = marker
			return nil
		}
		if step.State != "prepared" || step.BillingConfirmed != nil || marker == nil || *marker != auth.PriorMarker ||
			attempt.IdempotencyKey != marker.Key || marker.RecoveryID == auth.RecoveryID {
			return invalid
		}
		if run.State != "planning" {
			if run.State != "paused" || run.NextAction != "assistant_review_planner_deadline" {
				return invalid
			}
			var last model.TeamRunEvent
			if err := tx.Where("run_id = ? AND sequence = ? AND kind = ?", run.ID, run.EventSequence, "planner.deadline_exhausted").First(&last).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return invalid
				}
				return err
			}
			owned, err := teamPlannerOwnsPausedRun(tx, run, attempt)
			if err != nil {
				return err
			}
			if !owned {
				return invalid
			}
		} else {
			var last model.TeamRunEvent
			if err := tx.Where("run_id = ? AND sequence = ? AND kind = ?", run.ID, run.EventSequence, priorKind).First(&last).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return invalid
				}
				return err
			}
			var prior TeamPlannerUnsentResume
			if priorKind == "planner.cancellation_resume_authorized" {
				var original TeamPlannerCancellationResume
				if common.DecodeJsonStrict([]byte(last.Payload), &original) != nil || canceled == nil || original != *canceled {
					return invalid
				}
				prior = PlannerCancellationResumeProjection(original)
			} else if common.DecodeJsonStrict([]byte(last.Payload), &prior) != nil {
				return invalid
			}
			if prior != auth.PriorMarker {
				return invalid
			}
		}
		if _, err := planningTeamContextContinuationTx(tx, run); err != nil {
			return err
		}
		var active int64
		if err := tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND id <> ? AND state IN ?", run.ID, attempt.ID, []string{"prepared", "reserved", "sent", "unknown"}).Count(&active).Error; err != nil {
			return err
		}
		if active != 0 || run.ReservedQuota != 0 || run.StartedModelSteps >= run.MaxModelSteps || run.SettledQuota >= run.MaxCostQuota {
			return invalid
		}
		known := true
		step.State, step.BillingConfirmed, step.UpdatedAt = "failed", &known, now
		if err := tx.Save(&step).Error; err != nil {
			return err
		}
		receipt := teamPlannerPreparedExpiryReceipt{Schema: "team-planner-prepared-expiry-receipt/v1", RunID: run.ID, AttemptID: attempt.ID, RecoveryID: auth.RecoveryID, AuthorizationDigest: authDigest, State: "failed", Evidence: evidence}
		if err := persistTeamRunEventTx(tx, &run, "planner.prepared_expiry_reconciled", receipt); err != nil {
			return err
		}
		sequence := run.EventSequence
		result = &TeamPlannerUnsentResume{RunID: run.ID, AttemptID: attempt.ID, ReceiptSequence: sequence, RecoveryID: auth.RecoveryID, Key: plannerUnsentResumeKey(attempt.ID, sequence), RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, ContinuationID: run.ContextContinuationID, InputSnapshotID: run.InputSnapshotID, TurnID: run.LatestTurnID}
		run.State, run.NextAction, run.NextCheckAt, run.UpdatedAt = "planning", "planner_unsent_resume_ready", 0, now
		if err := tx.Save(&run).Error; err != nil {
			return err
		}
		return persistTeamRunEventTx(tx, &run, "planner.unsent_resume_authorized", result)
	})
	return result, err
}

// PlannerCancellationResumeProjection adapts the predecessor identity only.
// It grants no authority and cannot resume a run without verified closure.
func PlannerCancellationResumeProjection(m TeamPlannerCancellationResume) TeamPlannerUnsentResume {
	return TeamPlannerUnsentResume{RunID: m.RunID, AttemptID: m.AttemptID, ReceiptSequence: m.ReceiptSequence, RecoveryID: m.RecoveryID, Key: m.Key, RunVersion: m.RunVersion, WorkerEpoch: m.WorkerEpoch, InputSnapshotID: m.InputSnapshotID, TurnID: m.TurnID, ContinuationID: m.ContinuationID, AlreadyResumed: m.AlreadyResumed}
}
