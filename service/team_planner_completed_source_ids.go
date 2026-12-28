package service

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const TeamPlannerCompletedSourceIDsAuthorizationSchema = "team-planner-completed-source-ids-authorization/v1"
const teamPlannerCompletedSourceIDsAuthorizationEvent = "planner.completed_source_ids_authorized"
const teamPlannerCompletedSourceIDsEvent = "planner.completed_source_ids_recovered"

// These closure facts are issued by the trusted maintenance adapter after it
// verifies the old execution and complete send ledger. A model/client assertion
// is not evidence, and this signed closure never claims that a sent step was unsent.
type TeamPlannerCompletedSourceIDsClosure struct {
	ClosureDigest    string `json:"closure_digest"`
	LedgerDigest     string `json:"ledger_digest"`
	SnapshotDigest   string `json:"snapshot_digest"`
	AuthorityDigest  string `json:"authority_digest"`
	ClosedAt         int64  `json:"closed_at"`
	OwnerExited      bool   `json:"owner_exited"`
	AuthorityRevoked bool   `json:"authority_revoked"`
	LedgerClosed     bool   `json:"ledger_closed"`
	ConsumedIntents  int    `json:"consumed_intents"`
}

// One bounded, zero-model operation over an already billed, completed repair.
// RejectionSHA256 is the SHA256 of the exact stored rejection Payload bytes;
// its run, sequence, kind and attempt are checked independently.
type TeamPlannerCompletedSourceIDsAuthorization struct {
	Schema            string                               `json:"schema"`
	RecoveryID        string                               `json:"recovery_id"`
	OwnerKey          string                               `json:"owner_key"`
	RunID             string                               `json:"run_id"`
	AttemptID         string                               `json:"attempt_id"`
	RequestDigest     string                               `json:"request_digest"`
	ResponseDigest    string                               `json:"response_digest"`
	AttemptDigest     string                               `json:"attempt_digest"`
	StepDigest        string                               `json:"step_digest"`
	RejectionSequence int64                                `json:"rejection_sequence"`
	RejectionSHA256   string                               `json:"rejection_sha256"`
	ScopeDigest       string                               `json:"scope_digest"`
	ProjectionSchema  string                               `json:"projection_schema"`
	Closure           TeamPlannerCompletedSourceIDsClosure `json:"closure"`
	IssuedAt          int64                                `json:"issued_at"`
	ExpiresAt         int64                                `json:"expires_at"`
}

type TeamPlannerCompletedSourceIDsPermit struct {
	authorization TeamPlannerCompletedSourceIDsAuthorization
	authority     TeamPlannerIngressRejectionAuthority
	keyID         string
	signature     string
	digest        string
	resolver      TeamPlannerIngressRejectionKeyResolver
}

type TeamPlannerCompletedSourceIDsReceipt struct {
	Schema               string                                     `json:"schema"`
	Authorization        TeamPlannerCompletedSourceIDsAuthorization `json:"authorization"`
	AuthorizationDigest  string                                     `json:"authorization_digest"`
	KeyID                string                                     `json:"key_id"`
	Signature            string                                     `json:"signature"`
	HistoricalAuthority  TeamPlannerIngressRejectionAuthority       `json:"historical_authority"`
	AppliedAt            int64                                      `json:"applied_at"`
	EventSequence        int64                                      `json:"event_sequence"`
	BaseReceiptID        string                                     `json:"base_receipt_id"`
	RawPlanDigest        string                                     `json:"raw_plan_digest"`
	NormalizedPlanDigest string                                     `json:"normalized_plan_digest"`
}

type TeamPlannerCompletedSourceIDsRecovery struct {
	Receipt          *TeamPlannerCompletedSourceIDsReceipt          `json:"receipt"`
	CandidateReceipt *TeamPlannerCompletedSourceIDsCandidateReceipt `json:"candidate_receipt"`
	Candidate        *model.TeamHandoffCandidate                    `json:"candidate"`
}

// The authorization signature permits one deterministic projection. These
// later server-generated candidate IDs are bound by the authenticated atomic
// event history, not falsely represented as part of that earlier signature.
type TeamPlannerCompletedSourceIDsCandidateReceipt struct {
	Schema                     string `json:"schema"`
	RunID                      string `json:"run_id"`
	AttemptID                  string `json:"attempt_id"`
	AuthorizationDigest        string `json:"authorization_digest"`
	AuthorizationEventSequence int64  `json:"authorization_event_sequence"`
	AuthorizationReceiptDigest string `json:"authorization_receipt_digest"`
	CandidateID                string `json:"candidate_id"`
	CommitID                   string `json:"commit_id"`
	RunVersion                 int64  `json:"run_version"`
	WorkerEpoch                int64  `json:"worker_epoch"`
	BaseReceiptID              string `json:"base_receipt_id"`
	FileDigest                 string `json:"file_digest"`
	PayloadDigest              string `json:"payload_digest"`
	NormalizedPlanDigest       string `json:"normalized_plan_digest"`
	NormalizationAuditDigest   string `json:"normalization_audit_digest"`
	EventSequence              int64  `json:"event_sequence"`
}

func teamPlannerCompletedSourceIDsInvalid() error {
	return teamProtocolError("team_planner_completed_source_ids_invalid", 409, "completed source-ID recovery requires the exact stopped, billed response and a current bounded authorization")
}

func validCompletedSourceIDsAuthorization(a TeamPlannerCompletedSourceIDsAuthorization) bool {
	c := a.Closure
	if a.Schema != TeamPlannerCompletedSourceIDsAuthorizationSchema || a.ProjectionSchema != teamPlannerSourceAcceptanceIDsSchema ||
		!validTeamIdentifier(a.RecoveryID) || !validTeamIdentifier(a.OwnerKey) || !validTeamIdentifier(a.RunID) || !validTeamIdentifier(a.AttemptID) || a.RejectionSequence < 1 ||
		a.IssuedAt < 1 || a.ExpiresAt <= a.IssuedAt || a.ExpiresAt-a.IssuedAt > 600 || c.ClosedAt < 1 || c.ClosedAt > a.IssuedAt ||
		!c.OwnerExited || !c.AuthorityRevoked || !c.LedgerClosed || c.ConsumedIntents < 1 {
		return false
	}
	for _, digest := range []string{a.RequestDigest, a.ResponseDigest, a.AttemptDigest, a.StepDigest, a.RejectionSHA256, a.ScopeDigest, c.ClosureDigest, c.LedgerDigest, c.SnapshotDigest, c.AuthorityDigest} {
		if !validPlannerProofDigest(digest) {
			return false
		}
	}
	return true
}

func (s TeamPlannerService) VerifyCompletedSourceIDsAuthorization(ctx context.Context, resolver TeamPlannerIngressRejectionKeyResolver, keyID string, a TeamPlannerCompletedSourceIDsAuthorization, signature []byte) (*TeamPlannerCompletedSourceIDsPermit, error) {
	if resolver == nil || !validTeamIdentifier(keyID) || !validCompletedSourceIDsAuthorization(a) {
		return nil, teamPlannerCompletedSourceIDsInvalid()
	}
	k, err := resolver.ResolveIngressRejectionKey(ctx, keyID)
	if err != nil {
		return nil, err
	}
	raw, err := common.Marshal(a)
	if err != nil {
		return nil, err
	}
	digest, now := TeamBytesDigest(raw), s.plannerNow().Unix()
	if len(k.PublicKey) != ed25519.PublicKeySize || k.OwnerKey != a.OwnerKey || k.RunID != a.RunID || k.AttemptID != a.AttemptID ||
		k.AllowedProofDigest != a.Closure.ClosureDigest || k.AllowedClaimsDigest != digest || k.NotBefore < 1 || a.IssuedAt < k.NotBefore ||
		a.IssuedAt > now || a.ExpiresAt <= now || a.ExpiresAt > k.ExpiresAt ||
		!ed25519.Verify(k.PublicKey, append([]byte(TeamPlannerCompletedSourceIDsAuthorizationSchema+"\x00"), raw...), signature) {
		return nil, teamPlannerCompletedSourceIDsInvalid()
	}
	k.PublicKey = append(ed25519.PublicKey(nil), k.PublicKey...)
	return &TeamPlannerCompletedSourceIDsPermit{authorization: a, authority: k, keyID: keyID, signature: base64.StdEncoding.EncodeToString(signature), digest: digest, resolver: resolver}, nil
}

// This common identity gate is read-only. In particular, completed steps retain
// their historical ReservedQuota value; run.ReservedQuota and BillingConfirmed
// prove settlement, and no reservation or charge is rewritten here.
func validateTeamPlannerCompletedSourceIDsBinding(tx *gorm.DB, run *model.TeamRun, a TeamPlannerCompletedSourceIDsAuthorization) (*model.TeamPlannerAttempt, *model.TeamModelStep, error) {
	invalid := teamPlannerCompletedSourceIDsInvalid()
	var attempt model.TeamPlannerAttempt
	var step model.TeamModelStep
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND owner_key = ?", a.AttemptID, run.ID, run.OwnerKey).First(&attempt).Error; err != nil {
		return nil, nil, err
	}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", a.AttemptID, run.ID).First(&step).Error; err != nil {
		return nil, nil, err
	}
	if run.ID != a.RunID || run.OwnerKey != a.OwnerKey || run.ParentRunID != "" || run.WorkstreamKind == "intake" || attempt.ParentAttemptID == "" || attempt.RepairGeneration != 1 ||
		attempt.RunVersion != run.Version || attempt.WorkerEpoch != run.WorkerEpoch || attempt.InputSnapshotID != run.InputSnapshotID || attempt.ConfigSnapshotID != run.ConfigSnapshotID || attempt.TurnID != run.LatestTurnID ||
		attempt.ClaimID == "" || attempt.AttemptStartedAt < 1 || attempt.AttemptDeadlineAt <= attempt.AttemptStartedAt || attempt.WireProtocol == "" || attempt.WireDigest == "" ||
		step.State != "completed" || step.Sequence < 1 || step.SentAt < attempt.AttemptStartedAt || step.SentAt > attempt.AttemptDeadlineAt || step.UpdatedAt < step.SentAt ||
		step.BillingConfirmed == nil || !*step.BillingConfirmed || step.ActualQuota < 0 || step.ReservedQuota < 0 || step.TaskID != "" || step.GrantID != "" || step.FlowCheckID != "" ||
		step.RequestJSON != attempt.RequestJSON || step.RequestDigest != attempt.RequestDigest || step.IdempotencyKey != "planner:"+teamScopeKey(attempt.IdempotencyKey) ||
		run.ReservedQuota != 0 || run.SettledQuota < step.ActualQuota || a.Closure.ClosedAt < step.UpdatedAt || a.Closure.ConsumedIntents > run.StartedModelSteps || !TeamPlannerResponseComplete([]byte(step.ResponseJSON)) {
		return nil, nil, invalid
	}
	requestDigest, requestErr := TeamJSONDigest([]byte(attempt.RequestJSON))
	responseDigest, responseErr := TeamJSONDigest([]byte(step.ResponseJSON))
	attemptRaw, attemptErr := common.Marshal(attempt)
	stepRaw, stepErr := common.Marshal(step)
	scope, scopeErr := TeamPlannerPreparedExpiryScopeDigest(*run)
	if requestErr != nil || responseErr != nil || attemptErr != nil || stepErr != nil || scopeErr != nil || requestDigest != a.RequestDigest || requestDigest != attempt.RequestDigest || responseDigest != a.ResponseDigest || responseDigest != step.ResponseDigest || scope != a.ScopeDigest {
		return nil, nil, invalid
	}
	attemptDigest, attemptErr := TeamJSONDigest(attemptRaw)
	stepDigest, stepErr := TeamJSONDigest(stepRaw)
	if attemptErr != nil || stepErr != nil || attemptDigest != a.AttemptDigest || stepDigest != a.StepDigest {
		return nil, nil, invalid
	}
	policy, err := teamPlannerFrozenSourceAcceptanceIDs([]byte(attempt.RequestJSON))
	if err != nil || policy {
		return nil, nil, invalid
	}
	var rejection model.TeamRunEvent
	if err = tx.Where("run_id = ? AND sequence = ? AND kind = ?", run.ID, a.RejectionSequence, "planner.rejected").First(&rejection).Error; err != nil {
		return nil, nil, err
	}
	var rejected struct {
		AttemptID  string `json:"attempt_id"`
		Code       string `json:"code"`
		NextAction string `json:"next_action"`
	}
	if common.ValidateJSONNoDuplicateObjectKeys([]byte(rejection.Payload)) != nil || common.Unmarshal([]byte(rejection.Payload), &rejected) != nil || TeamBytesDigest([]byte(rejection.Payload)) != a.RejectionSHA256 ||
		rejected.AttemptID != attempt.ID || rejected.Code != "team_source_acceptance_invalid" || rejected.NextAction != "review_planner_result" {
		return nil, nil, invalid
	}
	var binding model.TeamWorkspaceBinding
	if err = tx.Where("id = ? AND owner_key = ?", run.BindingID, run.OwnerKey).First(&binding).Error; err != nil {
		return nil, nil, err
	}
	if binding.LatestReceiptID != attempt.InputSnapshotID || binding.SessionID != run.SessionID || binding.ClientInstanceID != run.ClientInstanceID || binding.WorkspaceID != run.WorkspaceID || binding.WorkspaceEpoch != run.WorkspaceEpoch {
		return nil, nil, invalid
	}
	steps, pending, err := readTeamOperationQuiescenceTx(tx, run.ID)
	if err != nil {
		return nil, nil, err
	}
	if pending || len(steps) != 0 {
		return nil, nil, invalid
	}
	if err = validateTeamWorkstreamBudget(tx, *run, 0); err != nil {
		return nil, nil, err
	}
	return &attempt, &step, nil
}

func readTeamPlannerCompletedSourceIDsReceipt(tx *gorm.DB, runID string) (*TeamPlannerCompletedSourceIDsReceipt, error) {
	var events []model.TeamRunEvent
	if err := tx.Where("run_id = ? AND kind = ?", runID, teamPlannerCompletedSourceIDsAuthorizationEvent).Order("sequence").Limit(2).Find(&events).Error; err != nil {
		return nil, err
	}
	if len(events) == 0 {
		return nil, nil
	}
	invalid := teamPlannerCompletedSourceIDsInvalid()
	if len(events) != 1 {
		return nil, invalid
	}
	var receipt TeamPlannerCompletedSourceIDsReceipt
	if common.DecodeJsonStrict([]byte(events[0].Payload), &receipt) != nil {
		return nil, invalid
	}
	a, k := receipt.Authorization, receipt.HistoricalAuthority
	raw, err := common.Marshal(a)
	signature, signatureErr := base64.StdEncoding.DecodeString(receipt.Signature)
	if err != nil || signatureErr != nil || base64.StdEncoding.EncodeToString(signature) != receipt.Signature || !validCompletedSourceIDsAuthorization(a) ||
		receipt.Schema != "team-planner-completed-source-ids-receipt/v1" || a.RunID != runID || receipt.EventSequence != events[0].Sequence || receipt.EventSequence != a.RejectionSequence+1 ||
		receipt.AppliedAt < a.IssuedAt || receipt.AppliedAt >= a.ExpiresAt || receipt.AuthorizationDigest != TeamBytesDigest(raw) || !validTeamIdentifier(receipt.KeyID) || !validTeamIdentifier(receipt.BaseReceiptID) ||
		!validPlannerProofDigest(receipt.RawPlanDigest) || !validPlannerProofDigest(receipt.NormalizedPlanDigest) ||
		len(k.PublicKey) != ed25519.PublicKeySize || k.OwnerKey != a.OwnerKey || k.RunID != a.RunID || k.AttemptID != a.AttemptID ||
		k.AllowedProofDigest != a.Closure.ClosureDigest || k.AllowedClaimsDigest != receipt.AuthorizationDigest || k.NotBefore < 1 || a.IssuedAt < k.NotBefore || a.ExpiresAt > k.ExpiresAt ||
		!ed25519.Verify(k.PublicKey, append([]byte(TeamPlannerCompletedSourceIDsAuthorizationSchema+"\x00"), raw...), signature) {
		return nil, invalid
	}
	return &receipt, nil
}

// Called by the existing normalization audit gate, including when a caller
// supplies an extraneous recovery digest on a normal new-policy candidate.
func validateTeamPlannerCompletedSourceIDsAuditTx(tx *gorm.DB, run *model.TeamRun, candidate model.TeamHandoffCandidate, audit *teamPlannerInputEdgeAudit) error {
	invalid := teamPlannerCompletedSourceIDsInvalid()
	if audit == nil || audit.Schema != teamPlannerSourceIDsNormalizationSchema || audit.SourceAcceptanceIDs == nil || !validPlannerProofDigest(audit.CompletedSourceIDsRecoveryDigest) {
		return invalid
	}
	receipt, err := readTeamPlannerCompletedSourceIDsReceipt(tx, run.ID)
	if err != nil {
		return err
	}
	if receipt == nil || receipt.AuthorizationDigest != audit.CompletedSourceIDsRecoveryDigest || receipt.Authorization.AttemptID != audit.AttemptID ||
		receipt.Authorization.RequestDigest != audit.RequestDigest || receipt.Authorization.ResponseDigest != audit.ResponseDigest || receipt.RawPlanDigest != audit.RawPlanDigest ||
		receipt.NormalizedPlanDigest != audit.NormalizedPlanDigest || receipt.BaseReceiptID != run.InputSnapshotID || receipt.BaseReceiptID != candidate.BaseReceiptID ||
		run.EventSequence != receipt.EventSequence || candidate.RunID != run.ID || candidate.RunVersion != run.Version || candidate.State != "proposed" || candidate.Kind != "plan" {
		return invalid
	}
	_, _, err = validateTeamPlannerCompletedSourceIDsBinding(tx, run, receipt.Authorization)
	return err
}

// ReadCompletedSourceIDsCandidate verifies an already persisted projection.
// It grants no new execution, creates no events and never reactivates the old
// recovery key. Current device/run authority separately guards the normal ACK.
func (s TeamPlannerService) ReadCompletedSourceIDsCandidate(ctx context.Context, owner TeamOwner, runID string) (*TeamPlannerCompletedSourceIDsRecovery, error) {
	var result *TeamPlannerCompletedSourceIDsRecovery
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var run model.TeamRun
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", runID, teamScopeKey(owner.UserID, owner.AnswerUserID)).First(&run).Error; err != nil {
			return err
		}
		receipt, err := readTeamPlannerCompletedSourceIDsReceipt(tx, run.ID)
		if err != nil {
			return err
		}
		if receipt == nil {
			return teamPlannerCompletedSourceIDsInvalid()
		}
		attempt, _, err := validateTeamPlannerCompletedSourceIDsBinding(tx, &run, receipt.Authorization)
		if err != nil {
			return err
		}
		result, err = readTeamPlannerCompletedSourceIDsCandidateTx(tx, &run, attempt, receipt)
		return err
	})
	return result, err
}

func readTeamPlannerCompletedSourceIDsCandidateTx(tx *gorm.DB, run *model.TeamRun, attempt *model.TeamPlannerAttempt, existing *TeamPlannerCompletedSourceIDsReceipt) (*TeamPlannerCompletedSourceIDsRecovery, error) {
	invalid := teamPlannerCompletedSourceIDsInvalid()
	if run.State != "awaiting_client_commit" || run.EventSequence != existing.EventSequence+3 {
		return nil, invalid
	}
	var normalized, proposed model.TeamRunEvent
	if err := tx.Where("run_id = ? AND sequence = ? AND kind = ?", run.ID, existing.EventSequence+1, "planner.plan_normalized").First(&normalized).Error; err != nil {
		return nil, err
	}
	if err := tx.Where("run_id = ? AND sequence = ? AND kind = ?", run.ID, existing.EventSequence+2, "handoff.proposed").First(&proposed).Error; err != nil {
		return nil, err
	}
	var trace struct {
		CandidateID   string                    `json:"candidate_id"`
		Normalization teamPlannerInputEdgeAudit `json:"normalization"`
	}
	var handoff struct {
		CandidateID string `json:"candidate_id"`
		Kind        string `json:"kind"`
	}
	if common.DecodeJsonStrict([]byte(normalized.Payload), &trace) != nil || common.DecodeJsonStrict([]byte(proposed.Payload), &handoff) != nil || trace.CandidateID != handoff.CandidateID || handoff.Kind != "plan" ||
		trace.Normalization.CompletedSourceIDsRecoveryDigest != existing.AuthorizationDigest || trace.Normalization.NormalizedPlanDigest != existing.NormalizedPlanDigest {
		return nil, invalid
	}
	var candidate model.TeamHandoffCandidate
	if err := tx.Where("id = ? AND run_id = ? AND state = ?", trace.CandidateID, run.ID, "proposed").First(&candidate).Error; err != nil {
		return nil, err
	}
	planDigest, err := TeamJSONDigest([]byte(candidate.PlanJSON))
	if err != nil || planDigest != existing.NormalizedPlanDigest || candidate.Kind != "plan" || candidate.BaseReceiptID != existing.BaseReceiptID || candidate.RunVersion != attempt.RunVersion {
		return nil, invalid
	}
	payloadDigest, err := TeamHandoffDigest([]byte(candidate.Content))
	if err != nil || TeamBytesDigest([]byte(candidate.Content)) != candidate.FileDigest || payloadDigest != candidate.PayloadDigest {
		return nil, invalid
	}
	var finalEvent model.TeamRunEvent
	if err = tx.Where("run_id = ? AND sequence = ? AND kind = ?", run.ID, existing.EventSequence+3, teamPlannerCompletedSourceIDsEvent).First(&finalEvent).Error; err != nil {
		return nil, err
	}
	var finalReceipt TeamPlannerCompletedSourceIDsCandidateReceipt
	auditRaw, auditErr := common.Marshal(trace.Normalization)
	authorizationRaw, authorizationErr := common.Marshal(existing)
	auditDigest, digestErr := TeamJSONDigest(auditRaw)
	if auditErr != nil || authorizationErr != nil || digestErr != nil || common.DecodeJsonStrict([]byte(finalEvent.Payload), &finalReceipt) != nil ||
		finalReceipt.Schema != "team-planner-completed-source-ids-candidate/v1" || finalReceipt.RunID != run.ID || finalReceipt.AttemptID != attempt.ID ||
		finalReceipt.AuthorizationDigest != existing.AuthorizationDigest || finalReceipt.AuthorizationEventSequence != existing.EventSequence || finalReceipt.AuthorizationReceiptDigest != TeamBytesDigest(authorizationRaw) ||
		finalReceipt.CandidateID != candidate.ID || finalReceipt.CommitID != candidate.CommitID || finalReceipt.RunVersion != candidate.RunVersion || finalReceipt.WorkerEpoch != run.WorkerEpoch ||
		finalReceipt.BaseReceiptID != candidate.BaseReceiptID || finalReceipt.FileDigest != candidate.FileDigest || finalReceipt.PayloadDigest != candidate.PayloadDigest ||
		finalReceipt.NormalizedPlanDigest != planDigest || finalReceipt.NormalizationAuditDigest != auditDigest || finalReceipt.EventSequence != run.EventSequence {
		return nil, invalid
	}
	return &TeamPlannerCompletedSourceIDsRecovery{Receipt: existing, CandidateReceipt: &finalReceipt, Candidate: &candidate}, nil
}

// RecoverCompletedSourceIDs does not Prepare, Claim, Reserve, BeginSend or
// change timing. A current one-use permission can project the original result
// into one normal HANDOFF candidate; the original client still must ACK it.
func (s TeamPlannerService) RecoverCompletedSourceIDs(ctx context.Context, owner TeamOwner, permit *TeamPlannerCompletedSourceIDsPermit) (*TeamPlannerCompletedSourceIDsRecovery, error) {
	invalid := teamPlannerCompletedSourceIDsInvalid()
	if permit == nil || permit.resolver == nil || permit.authorization.OwnerKey != teamScopeKey(owner.UserID, owner.AnswerUserID) {
		return nil, invalid
	}
	signature, err := base64.StdEncoding.DecodeString(permit.signature)
	if err != nil {
		return nil, invalid
	}
	a := permit.authorization
	var result *TeamPlannerCompletedSourceIDsRecovery
	err = s.withPlannerAuthorization(ctx, a.RunID, a.OwnerKey, func(tx *gorm.DB, run *model.TeamRun) error {
		// Re-resolve after taking the run lock, not merely when issuing a permit.
		current, err := s.VerifyCompletedSourceIDsAuthorization(ctx, permit.resolver, permit.keyID, a, signature)
		if err != nil {
			return err
		}
		if current.digest != permit.digest || !bytes.Equal(current.authority.PublicKey, permit.authority.PublicKey) {
			return invalid
		}
		if run.State != "paused" && run.State != "awaiting_client_commit" {
			return invalid
		}
		attempt, step, err := validateTeamPlannerCompletedSourceIDsBinding(tx, run, a)
		if err != nil {
			return err
		}
		existing, err := readTeamPlannerCompletedSourceIDsReceipt(tx, run.ID)
		if err != nil {
			return err
		}
		if existing != nil {
			if run.State != "awaiting_client_commit" || existing.AuthorizationDigest != permit.digest || existing.KeyID != permit.keyID || existing.Signature != permit.signature || run.EventSequence != existing.EventSequence+3 {
				return invalid
			}
			result, err = readTeamPlannerCompletedSourceIDsCandidateTx(tx, run, attempt, existing)
			return err
		}
		if run.State != "paused" || run.NextAction != "review_planner_result" || run.EventSequence != a.RejectionSequence {
			return invalid
		}
		_, deadline, err := loadTeamPlannerDeadline(tx, *attempt)
		if err != nil {
			return err
		}
		now := s.plannerNow().Unix()
		if deadline == nil || now < deadline.HardDeadlineAt {
			return invalid
		}
		var pending int64
		if err = tx.Model(&model.TeamHandoffCandidate{}).Where("run_id = ? AND state IN ?", run.ID, []string{"pending", "proposed"}).Count(&pending).Error; err != nil {
			return err
		}
		if pending != 0 {
			return invalid
		}
		plan, ids, err := teamPlannerNormalizeSourceAcceptanceIDs([]byte(step.ResponseJSON))
		if err != nil {
			return err
		}
		if ids == nil {
			return invalid
		}
		designVersion, err := teamPlannerFrozenDesignAdmissionVersion([]byte(attempt.RequestJSON))
		if err != nil || designVersion != teamPlannerDesignAdmissionSchema {
			return invalid
		}
		edgePolicy, err := teamPlannerFrozenInputEdgePolicy([]byte(attempt.RequestJSON))
		if err != nil || !edgePolicy || len(teamPlannerContextRefDiagnostics(*plan, attempt.InputSnapshotID)) != 0 {
			return invalid
		}
		frozenBudget, err := teamPlannerFrozenReviewBudget([]byte(attempt.RequestJSON))
		if err != nil {
			return err
		}
		// This transition is not visible unless all normal candidate admission,
		// the signed recovery event and the final audit commit together.
		run.State, run.NextAction, run.NextCheckAt, run.UpdatedAt = "planning", "review_completed_planner_source_ids", 0, now
		if err = tx.Save(run).Error; err != nil {
			return err
		}
		runs := TeamRunService{DB: tx}
		if err = runs.validatePlanClosure(ctx, owner, run.ID, *plan, true, true); err != nil {
			return err
		}
		var budget *teamPlannerReviewBudgetAudit
		if frozenBudget != nil {
			plan, budget, err = teamPlannerNormalizeReviewBudgetTx(tx, run, *plan, *frozenBudget)
			if err != nil {
				return err
			}
		}
		var snapshot model.TeamExecutionSnapshot
		if err = tx.Where("id = ? AND team_id = ? AND user_id = ?", run.ConfigSnapshotID, run.TeamID, owner.UserID).First(&snapshot).Error; err != nil {
			return err
		}
		var config model.TeamExecutionConfig
		if snapshot.Digest != run.ConfigSnapshotDigest || TeamBytesDigest([]byte(snapshot.ConfigJSON)) != snapshot.Digest || common.DecodeJsonStrict([]byte(snapshot.ConfigJSON), &config) != nil {
			return model.ErrTeamSnapshotInvalid
		}
		if len(teamPlannerRoleInputDiagnostics(*plan, config)) != 0 {
			return invalid
		}
		plan, edges, err := teamPlannerNormalizeInputEdges(*plan)
		if err != nil {
			return err
		}
		if err = runs.validatePlanClosure(ctx, owner, run.ID, *plan, true, true); err != nil {
			return err
		}
		if edges == nil {
			edges = &teamPlannerInputEdgeAudit{AddedEdges: []teamPlannerAddedInputEdge{}}
		}
		body, err := common.Marshal(plan)
		if err != nil {
			return err
		}
		planDigest, err := TeamJSONDigest(body)
		if err != nil {
			return err
		}
		edges.Schema, edges.AttemptID, edges.RequestDigest, edges.ResponseDigest = teamPlannerSourceIDsNormalizationSchema, attempt.ID, attempt.RequestDigest, step.ResponseDigest
		edges.RawPlanDigest, edges.NormalizedPlanDigest, edges.ReviewBudget, edges.SourceAcceptanceIDs, edges.CompletedSourceIDsRecoveryDigest = ids.RawPlanDigest, planDigest, budget, ids, permit.digest
		// A slow validation may outlive or lose the permit. Recheck immediately
		// before emitting the durable authorization event and candidate.
		if _, err = s.VerifyCompletedSourceIDsAuthorization(ctx, permit.resolver, permit.keyID, a, signature); err != nil {
			return err
		}
		receipt := &TeamPlannerCompletedSourceIDsReceipt{Schema: "team-planner-completed-source-ids-receipt/v1", Authorization: a, AuthorizationDigest: permit.digest, KeyID: permit.keyID, Signature: permit.signature, HistoricalAuthority: current.authority, AppliedAt: s.plannerNow().Unix(), EventSequence: run.EventSequence + 1, BaseReceiptID: run.InputSnapshotID, RawPlanDigest: ids.RawPlanDigest, NormalizedPlanDigest: planDigest}
		if err = persistTeamRunEventTx(tx, run, teamPlannerCompletedSourceIDsAuthorizationEvent, receipt); err != nil {
			return err
		}
		candidate, err := runs.proposePlanWithSourceCompatibility(ctx, owner, run.ID, run.Version, *plan, edges, false)
		if err != nil {
			return err
		}
		var currentRun model.TeamRun
		if err = tx.Where("id = ? AND owner_key = ?", run.ID, run.OwnerKey).First(&currentRun).Error; err != nil {
			return err
		}
		if currentRun.State != "awaiting_client_commit" || currentRun.EventSequence != receipt.EventSequence+2 {
			return invalid
		}
		auditRaw, err := common.Marshal(edges)
		if err != nil {
			return err
		}
		auditDigest, err := TeamJSONDigest(auditRaw)
		if err != nil {
			return err
		}
		authorizationRaw, err := common.Marshal(receipt)
		if err != nil {
			return err
		}
		finalReceipt := &TeamPlannerCompletedSourceIDsCandidateReceipt{Schema: "team-planner-completed-source-ids-candidate/v1", RunID: run.ID, AttemptID: attempt.ID,
			AuthorizationDigest: permit.digest, AuthorizationEventSequence: receipt.EventSequence, AuthorizationReceiptDigest: TeamBytesDigest(authorizationRaw),
			CandidateID: candidate.ID, CommitID: candidate.CommitID, RunVersion: candidate.RunVersion, WorkerEpoch: currentRun.WorkerEpoch, BaseReceiptID: candidate.BaseReceiptID,
			FileDigest: candidate.FileDigest, PayloadDigest: candidate.PayloadDigest, NormalizedPlanDigest: planDigest, NormalizationAuditDigest: auditDigest, EventSequence: currentRun.EventSequence + 1}
		if err = persistTeamRunEventTx(tx, &currentRun, teamPlannerCompletedSourceIDsEvent, finalReceipt); err != nil {
			return err
		}
		result = &TeamPlannerCompletedSourceIDsRecovery{Receipt: receipt, CandidateReceipt: finalReceipt, Candidate: candidate}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, errors.New("completed source-ID recovery produced no candidate")
	}
	return result, nil
}
