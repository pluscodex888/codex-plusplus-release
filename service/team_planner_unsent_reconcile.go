package service

import (
	"context"
	"encoding/hex"
	"errors"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TeamPlannerUnsentEvidence is an internal server-transport evidence adapter,
// not an HTTP/model input. The caller must verify the complete immutable source
// chain: the exact rejection occurred before send-intent claim/next.RoundTrip,
// or the separate bridge-precreate proof confirms that a consumed local intent
// never became an external model request. Each boundary retains its own schema.
// A missing provider log, client boolean, refund or HTTP error is insufficient.
// Historical imports explicitly retain that provenance instead of pretending
// a transport receipt existed when the original request failed.
type TeamPlannerUnsentEvidence struct {
	Source         string             `json:"source"`
	EvidenceDigest string             `json:"evidence_digest"`
	BoundaryDigest string             `json:"boundary_digest"`
	RejectionCode  string             `json:"rejection_code"`
	ObservedAt     int64              `json:"observed_at"`
	Provenance     model.TeamDocument `json:"provenance"`
}

type teamPlannerUnsentReceipt struct {
	Schema           string                    `json:"schema"`
	AttemptID        string                    `json:"attempt_id"`
	RunID            string                    `json:"run_id"`
	OwnerKey         string                    `json:"owner_key"`
	ClaimID          string                    `json:"claim_id"`
	RequestDigest    string                    `json:"request_digest"`
	WireDigest       string                    `json:"wire_digest"`
	WireProtocol     string                    `json:"wire_protocol"`
	RunVersion       int64                     `json:"run_version"`
	WorkerEpoch      int64                     `json:"worker_epoch"`
	SentAt           int64                     `json:"sent_at"`
	HistoricalImport bool                      `json:"historical_import"`
	Evidence         TeamPlannerUnsentEvidence `json:"evidence"`
}

type TeamPlannerUnsentReconciliation struct {
	RunID             string `json:"run_id"`
	AttemptID         string `json:"attempt_id"`
	State             string `json:"state"`
	ReleasedQuota     int64  `json:"released_quota"`
	ReceiptSequence   int64  `json:"receipt_sequence"`
	AlreadyReconciled bool   `json:"already_reconciled"`
}

func teamPlannerUnsentInvalid() error {
	return teamProtocolError("team_planner_unsent_evidence_invalid", 409, "planner requires verified server pre-send evidence")
}

func validPlannerProofDigest(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(value) == 64 && len(decoded) == 32
}

func validatePlannerUnsentEvidence(e TeamPlannerUnsentEvidence) error {
	if e.Source != "trusted_transport" && e.Source != "verified_historical_transport" && e.Source != TeamPlannerBridgePreCreateSource ||
		!validPlannerProofDigest(e.EvidenceDigest) || !validPlannerProofDigest(e.BoundaryDigest) ||
		!validTeamIdentifier(e.RejectionCode) || e.ObservedAt <= 0 || e.ObservedAt > time.Now().Unix()+5 ||
		len(e.Provenance) == 0 || len(e.Provenance) > 16384 || TeamBytesDigest([]byte(e.Provenance)) != e.EvidenceDigest ||
		common.ValidateJSONNoDuplicateObjectKeys([]byte(e.Provenance)) != nil {
		return teamPlannerUnsentInvalid()
	}
	if e.Source == TeamPlannerBridgePreCreateSource {
		_, err := decodePlannerBridgePreCreate(e)
		return err
	}
	var source struct {
		Schema string `json:"schema"`
	}
	if common.Unmarshal([]byte(e.Provenance), &source) != nil || source.Schema != "team-planner-presend-evidence/v1" {
		return teamPlannerUnsentInvalid()
	}
	return nil
}

// The lock order matches planner Finish: lifecycle/run, step, attempt. No
// authorization renewal, claim renewal, model send or Run transition occurs.
func lockPlannerUnsent(tx *gorm.DB, identity model.TeamPlannerAttempt) (*model.TeamRun, *model.TeamModelStep, *model.TeamPlannerAttempt, error) {
	var run model.TeamRun
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", identity.RunID, identity.OwnerKey).First(&run).Error; err != nil {
		return nil, nil, nil, err
	}
	var step model.TeamModelStep
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", identity.ID, run.ID).First(&step).Error; err != nil {
		return nil, nil, nil, err
	}
	var attempt model.TeamPlannerAttempt
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND owner_key = ?", identity.ID, run.ID, run.OwnerKey).First(&attempt).Error; err != nil {
		return nil, nil, nil, err
	}
	if identity.ID == "" || identity.ClaimID == "" || identity.ClaimID != attempt.ClaimID ||
		identity.RequestDigest != attempt.RequestDigest || identity.WireDigest != attempt.WireDigest || identity.WireProtocol != attempt.WireProtocol ||
		identity.RunVersion != attempt.RunVersion || identity.WorkerEpoch != attempt.WorkerEpoch ||
		attempt.RunVersion != run.Version || attempt.WorkerEpoch != run.WorkerEpoch || step.RequestDigest != attempt.RequestDigest ||
		!validPlannerProofDigest(attempt.RequestDigest) || !validPlannerProofDigest(attempt.WireDigest) || attempt.WireProtocol == "" ||
		step.TaskID != "" || step.GrantID != "" || step.SentAt <= 0 || step.ActualQuota != 0 || step.ResponseDigest != "" || len(step.ResponseJSON) != 0 {
		return nil, nil, nil, teamPlannerUnsentInvalid()
	}
	return &run, &step, &attempt, nil
}

// ImportVerifiedPreSendRejection is for a trusted server adapter only. Do not
// expose it as a controller action or accept its evidence from model output.
// Future transport adapters persist here on their actual reject-before-send
// branch. Historical adapters must first verify their frozen source and full
// positive failure receipt; this method does not infer absence of a send.
func (s TeamPlannerService) ImportVerifiedPreSendRejection(ctx context.Context, identity model.TeamPlannerAttempt, evidence TeamPlannerUnsentEvidence) (int64, error) {
	if err := validatePlannerUnsentEvidence(evidence); err != nil {
		return 0, err
	}
	var sequence int64
	err := teamLifecycleTransaction(ctx, s.DB, identity.RunID, func(tx *gorm.DB) error {
		run, step, attempt, err := lockPlannerUnsent(tx, identity)
		if err != nil {
			return err
		}
		if evidence.ObservedAt < step.SentAt || plannerUnsentBoundaryIdentity(evidence, *attempt, step.SentAt) != nil {
			return teamPlannerUnsentInvalid()
		}
		receipt := teamPlannerUnsentReceipt{Schema: "team-planner-unsent-receipt/v1", AttemptID: attempt.ID, RunID: run.ID, OwnerKey: run.OwnerKey, ClaimID: attempt.ClaimID, RequestDigest: attempt.RequestDigest, WireDigest: attempt.WireDigest, WireProtocol: attempt.WireProtocol, RunVersion: attempt.RunVersion, WorkerEpoch: attempt.WorkerEpoch, SentAt: step.SentAt, HistoricalImport: plannerUnsentHistorical(evidence.Source), Evidence: evidence}
		var events []model.TeamRunEvent
		if err := tx.Where("run_id = ? AND kind = ?", run.ID, "planner.transport_rejected").Order("sequence desc").Find(&events).Error; err != nil {
			return err
		}
		for _, event := range events {
			var prior teamPlannerUnsentReceipt
			if common.Unmarshal([]byte(event.Payload), &prior) != nil {
				return teamPlannerUnsentInvalid()
			}
			if prior.AttemptID != attempt.ID {
				continue
			}
			a, _ := common.Marshal(prior)
			b, _ := common.Marshal(receipt)
			if string(a) != string(b) {
				return teamPlannerUnsentInvalid()
			}
			sequence = event.Sequence
			return nil
		}
		if step.State != "sent" && step.State != "unknown" {
			return teamPlannerUnsentInvalid()
		}
		if err := persistTeamRunEventTx(tx, run, "planner.transport_rejected", receipt); err != nil {
			return err
		}
		sequence = run.EventSequence
		return nil
	})
	return sequence, err
}

// ReconcileUnsent only accounts the original unknown step. It never resumes a
// paused/cancelled Run, rolls back StartedModelSteps, erases SentAt/old events,
// retries an upstream request, or changes the user's ordinary wallet ledger.
func (s TeamPlannerService) ReconcileUnsent(ctx context.Context, attemptID string, receiptSequence int64) (*TeamPlannerUnsentReconciliation, error) {
	if attemptID == "" || receiptSequence <= 0 {
		return nil, teamPlannerUnsentInvalid()
	}
	var identity model.TeamPlannerAttempt
	if err := s.DB.WithContext(ctx).Where("id = ?", attemptID).First(&identity).Error; err != nil {
		return nil, err
	}
	var result *TeamPlannerUnsentReconciliation
	err := teamLifecycleTransaction(ctx, s.DB, identity.RunID, func(tx *gorm.DB) error {
		run, step, attempt, err := lockPlannerUnsent(tx, identity)
		if err != nil {
			return err
		}
		var event model.TeamRunEvent
		if err := tx.Where("run_id = ? AND sequence = ? AND kind = ?", run.ID, receiptSequence, "planner.transport_rejected").First(&event).Error; err != nil {
			return err
		}
		var receipt teamPlannerUnsentReceipt
		if common.Unmarshal([]byte(event.Payload), &receipt) != nil || validatePlannerUnsentEvidence(receipt.Evidence) != nil || receipt.Schema != "team-planner-unsent-receipt/v1" ||
			receipt.AttemptID != attempt.ID || receipt.RunID != run.ID || receipt.OwnerKey != run.OwnerKey || receipt.ClaimID != attempt.ClaimID ||
			receipt.RequestDigest != attempt.RequestDigest || receipt.WireDigest != attempt.WireDigest || receipt.WireProtocol != attempt.WireProtocol ||
			receipt.RunVersion != run.Version || receipt.WorkerEpoch != run.WorkerEpoch || receipt.SentAt != step.SentAt || receipt.HistoricalImport != plannerUnsentHistorical(receipt.Evidence.Source) || plannerUnsentBoundaryIdentity(receipt.Evidence, *attempt, step.SentAt) != nil {
			return teamPlannerUnsentInvalid()
		}
		var done []model.TeamRunEvent
		if err := tx.Where("run_id = ? AND kind = ?", run.ID, "planner.unsent_reconciled").Order("sequence desc").Find(&done).Error; err != nil {
			return err
		}
		for _, e := range done {
			var prior TeamPlannerUnsentReconciliation
			if common.Unmarshal([]byte(e.Payload), &prior) != nil {
				return teamPlannerUnsentInvalid()
			}
			if prior.AttemptID != attempt.ID {
				continue
			}
			if prior.ReceiptSequence != receiptSequence || step.State != "failed" || step.ReservedQuota != 0 || step.BillingConfirmed == nil || !*step.BillingConfirmed {
				return teamPlannerUnsentInvalid()
			}
			prior.AlreadyReconciled = true
			result = &prior
			return nil
		}
		if err := plannerUnsentPauseOwned(tx, *run, attempt.ID); err != nil {
			return err
		}
		if step.State != "unknown" || step.ReservedQuota < 0 || run.ReservedQuota < step.ReservedQuota {
			return teamPlannerUnsentInvalid()
		}
		released := step.ReservedQuota
		known := true
		step.State = "failed"
		step.BillingConfirmed = &known
		step.ReservedQuota = 0
		step.UpdatedAt = time.Now().Unix()
		run.ReservedQuota -= released
		if err := tx.Save(step).Error; err != nil {
			return err
		}
		if err := tx.Save(run).Error; err != nil {
			return err
		}
		result = &TeamPlannerUnsentReconciliation{RunID: run.ID, AttemptID: attempt.ID, State: "failed", ReleasedQuota: released, ReceiptSequence: receiptSequence}
		return persistTeamRunEventTx(tx, run, "planner.unsent_reconciled", result)
	})
	return result, err
}

func plannerUnsentPauseOwned(tx *gorm.DB, run model.TeamRun, attemptID string) error {
	var finished model.TeamRunEvent
	if err := tx.Where("run_id = ? AND kind = ?", run.ID, "planner.finished").Order("sequence desc").First(&finished).Error; err != nil {
		return err
	}
	var terminal struct {
		AttemptID   string `json:"attempt_id"`
		State       string `json:"state"`
		ActualQuota int64  `json:"actual_quota"`
		PauseOwned  bool   `json:"pause_owned_by_planner"`
	}
	if run.State != "paused" || common.Unmarshal([]byte(finished.Payload), &terminal) != nil || terminal.AttemptID != attemptID || terminal.State != "unknown" || terminal.ActualQuota != 0 || !terminal.PauseOwned {
		return teamPlannerUnsentInvalid()
	}
	var later []model.TeamRunEvent
	if err := tx.Where("run_id = ? AND sequence > ?", run.ID, finished.Sequence).Order("sequence asc").Find(&later).Error; err != nil {
		return err
	}
	for _, event := range later {
		var body struct {
			AttemptID string `json:"attempt_id"`
		}
		if (event.Kind != "planner.transport_rejected" && event.Kind != "planner.unsent_reconciled") || common.Unmarshal([]byte(event.Payload), &body) != nil || body.AttemptID != attemptID {
			return teamPlannerUnsentInvalid()
		}
	}
	return nil
}

type TeamPlannerUnsentResume struct {
	RunID           string `json:"run_id"`
	AttemptID       string `json:"attempt_id"`
	ReceiptSequence int64  `json:"receipt_sequence"`
	RecoveryID      string `json:"recovery_id"`
	Key             string `json:"key"`
	RunVersion      int64  `json:"run_version"`
	WorkerEpoch     int64  `json:"worker_epoch"`
	ContinuationID  string `json:"continuation_id"`
	InputSnapshotID string `json:"input_snapshot_id"`
	TurnID          string `json:"turn_id"`
	AlreadyResumed  bool   `json:"already_resumed"`
}

func plannerUnsentResumeKey(attemptID string, sequence int64) string {
	return "resume:" + attemptID + ":" + strconv.FormatInt(sequence, 10)
}

func readPlannerUnsentResume(tx *gorm.DB, run model.TeamRun) (*TeamPlannerUnsentResume, error) {
	var event model.TeamRunEvent
	err := tx.Where("run_id = ? AND kind = ?", run.ID, "planner.unsent_resume_authorized").Order("sequence desc").First(&event).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var marker TeamPlannerUnsentResume
	if common.Unmarshal([]byte(event.Payload), &marker) != nil || marker.RunID != run.ID || marker.AttemptID == "" || marker.ReceiptSequence <= 0 || marker.Key != plannerUnsentResumeKey(marker.AttemptID, marker.ReceiptSequence) || !validTeamIdentifier(marker.RecoveryID) {
		return nil, teamPlannerUnsentInvalid()
	}
	// A later legitimate turn/version uses its ordinary key. A marker cannot
	// silently become authority for a different epoch or context continuation.
	if marker.RunVersion != run.Version || marker.WorkerEpoch != run.WorkerEpoch {
		return nil, nil
	}
	if marker.InputSnapshotID != run.InputSnapshotID || marker.TurnID != run.LatestTurnID || marker.ContinuationID != run.ContextContinuationID {
		return nil, teamPlannerUnsentInvalid()
	}
	return &marker, nil
}

// ResumeReconciledPlanner is a separate explicit server maintenance action.
// Reconciliation alone never calls it. The new key creates a NEW ordinary root
// attempt through Prepare, including that root's current 180/360-second policy;
// no old claim, request, deadline, parent repair or accounting row is rewritten.
func (s TeamPlannerService) ResumeReconciledPlanner(ctx context.Context, owner TeamOwner, runID, attemptID string, receiptSequence int64, recoveryID string) (*TeamPlannerUnsentResume, error) {
	if !validTeamIdentifier(recoveryID) {
		return nil, teamPlannerUnsentInvalid()
	}
	owned, err := (TeamRunService{DB: s.DB}).Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	var identity model.TeamPlannerAttempt
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ? AND owner_key = ?", attemptID, runID, owned.OwnerKey).First(&identity).Error; err != nil {
		return nil, err
	}
	var result *TeamPlannerUnsentResume
	err = teamLifecycleTransaction(ctx, s.DB, runID, func(tx *gorm.DB) error {
		run, step, attempt, err := lockPlannerUnsent(tx, identity)
		if err != nil {
			return err
		}
		if step.State != "failed" || step.ReservedQuota != 0 || step.BillingConfirmed == nil || !*step.BillingConfirmed {
			return teamPlannerUnsentInvalid()
		}
		var reconciled []model.TeamRunEvent
		if err := tx.Where("run_id = ? AND kind = ?", run.ID, "planner.unsent_reconciled").Order("sequence desc").Find(&reconciled).Error; err != nil {
			return err
		}
		matched := false
		for _, event := range reconciled {
			var r TeamPlannerUnsentReconciliation
			if common.Unmarshal([]byte(event.Payload), &r) != nil {
				return teamPlannerUnsentInvalid()
			}
			if r.AttemptID == attemptID {
				matched = r.RunID == runID && r.ReceiptSequence == receiptSequence && r.State == "failed"
				break
			}
		}
		if !matched {
			return teamPlannerUnsentInvalid()
		}
		marker, err := readPlannerUnsentResume(tx, *run)
		if err != nil {
			return err
		}
		if marker != nil {
			if marker.AttemptID == attemptID {
				if marker.ReceiptSequence != receiptSequence || marker.RecoveryID != recoveryID || (run.State != "planning" && run.State != "awaiting_client_commit" && run.State != "running") {
					return teamPlannerUnsentInvalid()
				}
				marker.AlreadyResumed = true
				result = marker
				return nil
			}
			// Only the ordinary root created by this exact prior authorization
			// may append a new recovery marker. The old event, attempt, timing
			// and consumed step remain immutable. All pause/context/budget
			// fences below still apply to the newly reconciled failed step.
			if attempt.IdempotencyKey != marker.Key || attempt.ParentAttemptID != "" || attempt.RepairGeneration != 0 || receiptSequence <= marker.ReceiptSequence || recoveryID == marker.RecoveryID {
				return teamPlannerUnsentInvalid()
			}
		}
		if err := plannerUnsentPauseOwned(tx, *run, attemptID); err != nil {
			return err
		}
		if run.InputSnapshotID != attempt.InputSnapshotID || run.LatestTurnID != attempt.TurnID {
			return teamPlannerUnsentInvalid()
		}
		if _, err := planningTeamContextContinuationTx(tx, *run); err != nil {
			return err
		}
		var active int64
		if err := tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND state IN ?", run.ID, []string{"prepared", "reserved", "sent", "unknown"}).Count(&active).Error; err != nil {
			return err
		}
		if active != 0 || run.StartedModelSteps >= run.MaxModelSteps || run.SettledQuota+run.ReservedQuota >= run.MaxCostQuota {
			return teamPlannerUnsentInvalid()
		}
		result = &TeamPlannerUnsentResume{RunID: runID, AttemptID: attemptID, ReceiptSequence: receiptSequence, RecoveryID: recoveryID, Key: plannerUnsentResumeKey(attemptID, receiptSequence), RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, ContinuationID: run.ContextContinuationID, InputSnapshotID: run.InputSnapshotID, TurnID: run.LatestTurnID}
		run.State = "planning"
		run.NextAction = "planner_unsent_resume_ready"
		run.NextCheckAt = 0
		run.UpdatedAt = time.Now().Unix()
		if err := tx.Save(run).Error; err != nil {
			return err
		}
		return persistTeamRunEventTx(tx, run, "planner.unsent_resume_authorized", result)
	})
	return result, err
}

// PlannerControlKey only selects a server-persisted resume marker for this
// exact current version. Ordinary requests without one keep their existing key.
func (s TeamPlannerService) PlannerControlKey(ctx context.Context, owner TeamOwner, runID, ordinaryKey string) (string, error) {
	run, err := (TeamRunService{DB: s.DB}).Read(ctx, owner, runID)
	if err != nil {
		return "", err
	}
	if key, err := readPlannerBudgetDecisionControlKey(s.DB.WithContext(ctx), *run); err != nil || key != "" {
		return key, err
	}
	marker, err := readPlannerUnsentResume(s.DB.WithContext(ctx), *run)
	if err != nil {
		return "", err
	}
	canceled, err := readPlannerCancellationResume(s.DB.WithContext(ctx), *run)
	if err != nil {
		return "", err
	}
	if canceled != nil && (marker == nil || canceled.ReceiptSequence > marker.ReceiptSequence) {
		if canceled.ExpiresAt <= time.Now().Unix() || canceled.IssuedAt > time.Now().Unix() {
			return "", plannerCancellationResumeInvalid()
		}
		return canceled.Key, nil
	}
	if marker == nil {
		return ordinaryKey, nil
	}
	return marker.Key, nil
}
