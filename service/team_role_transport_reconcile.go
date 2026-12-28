package service

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TeamRoleNotForwardedProof is an internal historical-evidence adapter, not a
// client assertion or an HTTP input. The trusted caller must verify the saved
// request/response, exact executed source, and closed executor/authority chain
// before calling ReconcileVerifiedRoleNotForwarded. Missing logs or a generic
// HTTP error do not establish this boundary. Digests reference retained originals.
type TeamRoleNotForwardedProof struct {
	CorrectionKind            string `json:"correction_kind,omitempty"`
	ReportCorrectionID        string `json:"report_correction_id,omitempty"`
	OriginalReportDigest      string `json:"original_report_digest,omitempty"`
	OriginalReportModelStepID string `json:"original_report_model_step_id,omitempty"`
	Schema                    string `json:"schema"`
	Boundary                  string `json:"boundary"`
	RunID                     string `json:"run_id"`
	TaskID                    string `json:"task_id"`
	StepID                    string `json:"step_id"`
	ClaimID                   string `json:"claim_id"`
	GrantID                   string `json:"grant_id"`
	DispatchID                string `json:"dispatch_id"`
	ClientInstanceID          string `json:"client_instance_id"`
	RoleKey                   string `json:"role_key"`
	RunVersion                int64  `json:"run_version"`
	WorkerEpoch               int64  `json:"worker_epoch"`
	TaskVersion               int64  `json:"task_version"`
	SourceEventSequence       int64  `json:"source_event_sequence"`
	FinishPayloadSHA256       string `json:"finish_payload_sha256"`
	SentPayloadSHA256         string `json:"sent_payload_sha256"`
	RequestDigest             string `json:"request_digest"`
	WireDigest                string `json:"wire_digest"`
	WireProtocol              string `json:"wire_protocol"`
	IdempotencyKey            string `json:"idempotency_key"`
	SentAt                    int64  `json:"sent_at"`
	ObservedAt                int64  `json:"observed_at"`
	StartedModelSteps         int    `json:"started_model_steps"`
	TaskStartedModelSteps     int    `json:"task_started_model_steps"`
	MaxModelSteps             int    `json:"max_model_steps"`
	TaskMaxModelSteps         int    `json:"task_max_model_steps"`
	ReservedQuota             int64  `json:"reserved_quota"`
	SettledQuota              int64  `json:"settled_quota"`
	MaxCostQuota              int64  `json:"max_cost_quota"`
	SendIntentRequestSHA256   string `json:"send_intent_request_sha256"`
	ResponseSHA256            string `json:"response_sha256"`
	ExecutedSourceSHA256      string `json:"executed_source_sha256"`
	TerminalSHA256            string `json:"terminal_sha256"`
	IdentitySnapshotSHA256    string `json:"identity_snapshot_sha256"`
	RejectionCode             string `json:"rejection_code"`
}

type TeamRoleNotForwardedReconciliation struct {
	OriginalRequestKey        string `json:"original_request_key,omitempty"`
	ResponseDigest            string `json:"response_digest,omitempty"`
	CorrectionKind            string `json:"correction_kind,omitempty"`
	ReportCorrectionID        string `json:"report_correction_id,omitempty"`
	OriginalReportDigest      string `json:"original_report_digest,omitempty"`
	OriginalReportModelStepID string `json:"original_report_model_step_id,omitempty"`
	Schema                    string `json:"schema"`
	RunID                     string `json:"run_id"`
	TaskID                    string `json:"task_id"`
	StepID                    string `json:"step_id"`
	ClaimID                   string `json:"claim_id"`
	GrantID                   string `json:"grant_id"`
	RequestDigest             string `json:"request_digest"`
	WireDigest                string `json:"wire_digest"`
	RunVersion                int64  `json:"run_version"`
	WorkerEpoch               int64  `json:"worker_epoch"`
	SourceEventSequence       int64  `json:"source_event_sequence"`
	EvidenceDigest            string `json:"evidence_digest"`
	ReceiptSequence           int64  `json:"receipt_sequence"`
	State                     string `json:"state"`
	ReleasedQuota             int64  `json:"released_quota"`
	ActualQuota               int64  `json:"actual_quota"`
	RunState                  string `json:"run_state"`
	TaskState                 string `json:"task_state"`
	NextAction                string `json:"next_action"`
	AlreadyReconciled         bool   `json:"already_reconciled"`
}

func teamRoleNotForwardedInvalid() error {
	return teamProtocolError("team_role_not_forwarded_evidence_invalid", 409, "role requires exact trusted rejection and closed-executor evidence")
}

// ReconcileVerifiedRoleNotForwarded atomically accounts a proven local rejection.
// It does not resume the run, renew a grant, reset a task/dispatch, erase its send
// intent, or decrement StartedModelSteps. The original claim's execution outcome
// is its same-ID TeamModelStep; TeamRoleRelayAttempt has no separate state column.
// A later authorized continuation must allocate a new model-step idempotency key.
func (s TeamRunService) ReconcileVerifiedRoleNotForwarded(ctx context.Context, owner TeamOwner, raw model.TeamDocument, expectedDigest string) (*TeamRoleNotForwardedReconciliation, error) {
	return s.reconcileVerifiedRoleNotForwarded(ctx, owner, raw, expectedDigest, false, false)
}

// ReconcileVerifiedRoleSignerRejected is an internal adapter for an exact,
// archived signer rejection before any signature/send intent or network call.
// Its caller must verify the executed transport source, closed processes,
// original error and absence of both intents. An HTTP 500 alone is insufficient.
// It preserves counters and old events and grants no permission to retry.
func (s TeamRunService) ReconcileVerifiedRoleSignerRejected(ctx context.Context, owner TeamOwner, raw model.TeamDocument, expectedDigest string) (*TeamRoleNotForwardedReconciliation, error) {
	return s.reconcileVerifiedRoleNotForwarded(ctx, owner, raw, expectedDigest, false, true)
}

// This is a distinct historical boundary: the local provider intent exists,
// but the archived wrapper deterministically rejected the report shape before
// calling its transport. The trusted adapter must verify the actual request,
// response, executed source and closed executor. This function grants no retry.
// The old consumption and unknown events remain; only the proven reservation
// is settled and a dedicated receipt is appended. Ordinary role recovery cannot
// consume this receipt because its event/schema are deliberately distinct.
func (s TeamRunService) ReconcileVerifiedReportCorrectionNotForwarded(ctx context.Context, owner TeamOwner, raw model.TeamDocument, expectedDigest string) (*TeamRoleNotForwardedReconciliation, error) {
	return s.reconcileVerifiedRoleNotForwarded(ctx, owner, raw, expectedDigest, true, false)
}

func (s TeamRunService) reconcileVerifiedRoleNotForwarded(ctx context.Context, owner TeamOwner, raw model.TeamDocument, expectedDigest string, reportCorrection, signerRejected bool) (*TeamRoleNotForwardedReconciliation, error) {
	invalid := teamRoleNotForwardedInvalid()
	proofSchema, boundary, rejection := "team-role-not-forwarded-evidence/v1", "provider-role-proof-before-intent-and-forward/v1", "live_recovery_role_proof_required"
	eventKind, receiptSchema := "role.transport_rejection_reconciled", "team-role-not-forwarded-reconciliation/v1"
	if signerRejected {
		proofSchema, boundary, rejection = "team-role-signer-rejected-evidence/v1", "local-signer-before-signature-send-intent-and-network/v1", "live_signer_durable_consumption_rejected"
	}
	if reportCorrection {
		proofSchema, boundary, rejection = "team-report-correction-not-forwarded-evidence/v1", "provider-report-shape-before-transport/v1", "live_w02_report_request_invalid"
		eventKind, receiptSchema = "task.report_correction_transport_reconciled", "team-report-correction-not-forwarded-reconciliation/v1"
	}
	var p TeamRoleNotForwardedProof
	if len(raw) == 0 || len(raw) > 16384 || !validPlannerProofDigest(expectedDigest) || TeamBytesDigest([]byte(raw)) != expectedDigest ||
		common.ValidateJSONNoDuplicateObjectKeys([]byte(raw)) != nil || common.DecodeJsonStrict([]byte(raw), &p) != nil {
		return nil, invalid
	}
	if reportCorrection && p.CorrectionKind == teamReviewCorrectionKind {
		proofSchema, boundary, rejection = "team-review-correction-not-forwarded-evidence/v1", "provider-review-identity-before-transport/v1", "live_w02_review_request_identity"
		receiptSchema = "team-review-correction-not-forwarded-reconciliation/v1"
	} else if p.CorrectionKind != "" {
		return nil, invalid
	}
	if p.Schema != proofSchema || p.Boundary != boundary ||
		p.RejectionCode != rejection || p.RunID == "" || p.TaskID == "" || p.StepID == "" || p.ClaimID == "" || p.GrantID == "" ||
		p.ClientInstanceID == "" || p.RoleKey == "" || p.IdempotencyKey == "" || p.WireProtocol != "responses" ||
		p.RunVersion <= 0 || p.WorkerEpoch <= 0 || p.TaskVersion <= 0 || p.SourceEventSequence < 2 || p.SentAt <= 0 || p.ObservedAt < p.SentAt || p.ObservedAt > time.Now().Unix()+5 ||
		p.StartedModelSteps <= 0 || p.TaskStartedModelSteps <= 0 || p.StartedModelSteps > p.MaxModelSteps || p.TaskStartedModelSteps > p.TaskMaxModelSteps ||
		p.ReservedQuota <= 0 || p.SettledQuota < 0 || p.MaxCostQuota < p.ReservedQuota || p.SettledQuota > p.MaxCostQuota-p.ReservedQuota {
		return nil, invalid
	}
	if reportCorrection {
		if !validTeamIdentifier(p.ReportCorrectionID) || !validPlannerProofDigest(p.OriginalReportDigest) || !validTeamIdentifier(p.OriginalReportModelStepID) || p.OriginalReportModelStepID == p.StepID {
			return nil, invalid
		}
	} else if p.ReportCorrectionID != "" || p.OriginalReportDigest != "" || p.OriginalReportModelStepID != "" {
		return nil, invalid
	}
	digests := []string{p.FinishPayloadSHA256, p.SentPayloadSHA256, p.RequestDigest, p.WireDigest, p.ResponseSHA256, p.ExecutedSourceSHA256, p.TerminalSHA256, p.IdentitySnapshotSHA256}
	if signerRejected {
		if p.SendIntentRequestSHA256 != "" {
			return nil, invalid
		}
	} else {
		digests = append(digests, p.SendIntentRequestSHA256)
	}
	for _, digest := range digests {
		if !validPlannerProofDigest(digest) {
			return nil, invalid
		}
	}
	var result TeamRoleNotForwardedReconciliation
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var run model.TeamRun
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", p.RunID, teamScopeKey(owner.UserID, owner.AnswerUserID)).First(&run).Error; err != nil {
			return err
		}
		var step model.TeamModelStep
		var claim model.TeamRoleRelayAttempt
		var task model.TeamTask
		var grant model.TeamGrant
		if tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", p.StepID, p.RunID).First(&step).Error != nil ||
			tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", p.StepID, p.RunID).First(&claim).Error != nil ||
			tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", p.TaskID, p.RunID).First(&task).Error != nil ||
			tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND task_id = ?", p.GrantID, p.RunID, p.TaskID).First(&grant).Error != nil {
			return invalid
		}
		if run.ClientInstanceID != p.ClientInstanceID || run.Version != p.RunVersion || run.WorkerEpoch != p.WorkerEpoch ||
			task.PlanVersion != p.RunVersion || task.WorkerEpoch != p.WorkerEpoch || task.Version != p.TaskVersion || task.RoleKey != p.RoleKey ||
			grant.RunVersion != p.RunVersion || grant.WorkerEpoch != p.WorkerEpoch || grant.DispatchID != p.DispatchID ||
			step.TaskID != p.TaskID || step.GrantID != p.GrantID || step.FlowCheckID != "" || step.Sequence != p.StartedModelSteps ||
			step.IdempotencyKey != p.IdempotencyKey || step.RequestDigest != p.RequestDigest || step.SentAt != p.SentAt ||
			step.ActualQuota != 0 || step.BillingConfirmed == nil || !*step.BillingConfirmed || step.ResponseDigest != "" || len(step.ResponseJSON) != 0 || step.StoredResponseDigest != "" ||
			claim.ClaimID != p.ClaimID || claim.WireDigest != p.WireDigest || claim.WireProtocol != p.WireProtocol {
			return invalid
		}
		if reportCorrection {
			var correction model.TeamReportCorrection
			var consumption model.TeamReportCorrectionConsumption
			var original model.TeamModelStep
			if grant.ReportCorrectionID != p.ReportCorrectionID || grant.TransportRecoveryID != "" || grant.FlowCheckID != "" || grant.State != "active" ||
				tx.Where("id = ? AND run_id = ? AND task_id = ? AND owner_key = ?", p.ReportCorrectionID, run.ID, task.ID, run.OwnerKey).First(&correction).Error != nil ||
				correction.OriginalModelStepID != p.OriginalReportModelStepID || correction.ReportDigest != p.OriginalReportDigest ||
				tx.Where("id = ? AND model_step_id = ?", correction.ID, step.ID).First(&consumption).Error != nil ||
				tx.Where("id = ? AND run_id = ? AND task_id = ? AND grant_id = ?", correction.OriginalModelStepID, run.ID, task.ID, correction.OriginalGrantID).First(&original).Error != nil ||
				original.State != "completed" || original.ResponseDigest == "" || len(original.ResponseJSON) == 0 {
				return invalid
			}
			if validateStoredReportCorrectionKind(correction) != nil ||
				p.CorrectionKind == teamReviewCorrectionKind && correction.Kind != teamReviewCorrectionKind ||
				p.CorrectionKind == "" && correction.Kind != "" && correction.Kind != "role_result" {
				return invalid
			}
			if p.CorrectionKind == teamReviewCorrectionKind {
				var accepted int64
				if tx.Model(&model.TeamSemanticAcceptance{}).Where("run_id = ? AND (review_task_id = ? OR submission_id = ?)", run.ID, task.ID, correction.SourceSubmissionID).Count(&accepted).Error != nil || accepted != 0 {
					return invalid
				}
			}
			var count int64
			if teamReportCorrectionSteps(tx, correction.ID).Count(&count).Error != nil || count != 1 {
				return invalid
			}
			if tx.Model(&model.TeamRoleSubmission{}).Where("run_id = ? AND task_id = ?", run.ID, task.ID).Count(&count).Error != nil || count != 0 {
				return invalid
			}
		}
		var events []model.TeamRunEvent
		if err := tx.Where("run_id = ? AND kind = ?", p.RunID, eventKind).Order("sequence").Find(&events).Error; err != nil {
			return err
		}
		for _, event := range events {
			var receipt struct {
				Result TeamRoleNotForwardedReconciliation `json:"result"`
				Proof  model.TeamDocument                 `json:"proof"`
			}
			if common.Unmarshal([]byte(event.Payload), &receipt) != nil {
				return invalid
			}
			if receipt.Result.StepID != p.StepID {
				continue
			}
			if receipt.Result.EvidenceDigest != expectedDigest || receipt.Proof != raw || receipt.Result.ReceiptSequence != event.Sequence || step.State != "failed" || step.ReservedQuota != 0 {
				return invalid
			}
			result = receipt.Result
			result.AlreadyReconciled = true
			return nil
		}
		if run.State != "paused" || task.State != "running" || run.EventSequence != p.SourceEventSequence || step.State != "unknown" ||
			run.ReservedQuota != p.ReservedQuota || step.ReservedQuota != p.ReservedQuota || run.SettledQuota != p.SettledQuota || run.MaxCostQuota != p.MaxCostQuota ||
			run.StartedModelSteps != p.StartedModelSteps || run.MaxModelSteps != p.MaxModelSteps || task.StartedModelSteps != p.TaskStartedModelSteps || task.MaxModelSteps != p.TaskMaxModelSteps {
			return invalid
		}
		for _, expected := range []struct {
			sequence int64
			kind     string
			digest   string
		}{{p.SourceEventSequence - 1, "model_step.sent", p.SentPayloadSHA256}, {p.SourceEventSequence, "model_step.finished", p.FinishPayloadSHA256}} {
			var event model.TeamRunEvent
			if tx.Where("run_id = ? AND sequence = ? AND kind = ?", p.RunID, expected.sequence, expected.kind).First(&event).Error != nil || TeamBytesDigest([]byte(event.Payload)) != expected.digest {
				return invalid
			}
			var fields struct {
				StepID       string `json:"step_id"`
				TaskID       string `json:"task_id"`
				Outcome      string `json:"outcome"`
				ChargedQuota *int64 `json:"charged_quota"`
			}
			if common.Unmarshal([]byte(event.Payload), &fields) != nil || fields.StepID != p.StepID || fields.TaskID != p.TaskID ||
				expected.kind == "model_step.finished" && (fields.Outcome != "unknown" || fields.ChargedQuota == nil || *fields.ChargedQuota != 0) {
				return invalid
			}
		}
		var unresolved int64
		if err := tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND id <> ? AND state IN ?", p.RunID, p.StepID, []string{"prepared", "reserved", "sent", "unknown"}).Count(&unresolved).Error; err != nil {
			return err
		}
		if unresolved != 0 {
			return invalid
		}
		if err := tx.Model(&model.TeamToolOperation{}).Where("run_id = ? AND state IN ?", p.RunID, []string{"admitted", "unknown"}).Count(&unresolved).Error; err != nil {
			return err
		}
		if unresolved != 0 {
			return invalid
		}
		step.State, step.ReservedQuota, step.UpdatedAt = "failed", 0, time.Now().Unix()
		run.ReservedQuota -= p.ReservedQuota
		if err := tx.Save(&step).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("reserved_quota", run.ReservedQuota).Error; err != nil {
			return err
		}
		result = TeamRoleNotForwardedReconciliation{Schema: receiptSchema, ReportCorrectionID: p.ReportCorrectionID, OriginalReportDigest: p.OriginalReportDigest, OriginalReportModelStepID: p.OriginalReportModelStepID, RunID: p.RunID, TaskID: p.TaskID, StepID: p.StepID, ClaimID: p.ClaimID, GrantID: p.GrantID, RequestDigest: p.RequestDigest, WireDigest: p.WireDigest, RunVersion: p.RunVersion, WorkerEpoch: p.WorkerEpoch, SourceEventSequence: p.SourceEventSequence, EvidenceDigest: expectedDigest, ReceiptSequence: p.SourceEventSequence + 1, State: "failed", ReleasedQuota: p.ReservedQuota, ActualQuota: 0, RunState: "paused", TaskState: "running", NextAction: "await_explicit_same_task_continuation"}
		if reportCorrection {
			result.NextAction = "await_explicit_report_only_successor"
			result.CorrectionKind = p.CorrectionKind
		}
		return persistTeamRunEventTx(tx, &run, eventKind, struct {
			Result TeamRoleNotForwardedReconciliation `json:"result"`
			Proof  model.TeamDocument                 `json:"proof"`
		}{result, raw})
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}
