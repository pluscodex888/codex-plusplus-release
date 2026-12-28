package service

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const TeamPlannerIngressRejectionSchema = "team-planner-sent-ingress-rejection/v1"
const teamPlannerIngressSignatureDomain = TeamPlannerIngressRejectionSchema + "\x00"

// These are positive, independently archived observations of an ALREADY SENT
// bridge request, not an unsent assertion. The trusted maintenance adapter must
// check the frozen receiver source/branch and all archive bytes before signing.
// A time-window match, missing provider log, refund or client error is not proof.
type TeamPlannerIngressReceiverProof struct {
	// JCS digest, original file bytes, proof-empty signing template and final
	// bridge wire are distinct identities. The independently reviewed adapter
	// deterministically verifies their mapping before signing ProofBindingDigest.
	CanonicalPlannerWireDigest string `json:"canonical_planner_wire_digest"`
	PlannerRequestFileSHA      string `json:"planner_request_file_sha"`
	ProofTemplateBodySHA       string `json:"proof_template_body_sha"`
	ProofStepID                string `json:"proof_step_id"`
	ProofRunID                 string `json:"proof_run_id"`
	ProofBindingDigest         string `json:"proof_binding_digest"`
	BridgeRequestID            string `json:"bridge_request_id"`
	BridgeWireSHA              string `json:"bridge_wire_sha"`
	NewAPIIngressSHA           string `json:"newapi_ingress_sha"`
	NewAPIRequestID            string `json:"newapi_request_id"`
	NewAPIUpstreamSHA          string `json:"newapi_upstream_sha"`
	CPAIngressSHA              string `json:"cpa_ingress_sha"`
	CPADownstreamSHA           string `json:"cpa_downstream_sha"`
	NewAPIResponseSHA          string `json:"newapi_response_sha"`
	BridgeResponseSHA          string `json:"bridge_response_sha"`
	BridgeHTTPStatus           int    `json:"bridge_http_status"`
	ArchiveDigest              string `json:"archive_digest"`
	RuntimeDigest              string `json:"runtime_digest"`
	ReceiverSource             string `json:"receiver_source"`
	ReceiverBinarySHA          string `json:"receiver_binary_sha"`
	Branch                     string `json:"branch"`
	Code                       string `json:"code"`
	HTTPStatus                 int    `json:"http_status"`
	ProviderNotExecuted        bool   `json:"provider_not_executed"`
}

// Wallet and token outcomes are separate from local TeamPlanner accounting.
// This first receipt deliberately represents the R73 boundary only: wallet
// refund independently proven, token adjustment still unproven. It grants no
// financial mutation and must never be presented as all-finances-closed.
type TeamPlannerIngressBillingProof struct {
	LocalOutcome        string `json:"local_outcome"`
	LocalActualQuota    int64  `json:"local_actual_quota"`
	WalletRequestID     string `json:"wallet_request_id"`
	WalletDebitedQuota  int64  `json:"wallet_debited_quota"`
	WalletRefundedQuota int64  `json:"wallet_refunded_quota"`
	WalletReceiptDigest string `json:"wallet_receipt_digest"`
	TokenAdjustment     string `json:"token_adjustment"`
}

type TeamPlannerIngressRejectionClaims struct {
	Schema                     string                          `json:"schema"`
	ProofDigest                string                          `json:"proof_digest"`
	RunID                      string                          `json:"run_id"`
	AttemptID                  string                          `json:"attempt_id"`
	OwnerKey                   string                          `json:"owner_key"`
	ClaimID                    string                          `json:"claim_id"`
	RunVersion                 int64                           `json:"run_version"`
	WorkerEpoch                int64                           `json:"worker_epoch"`
	RequestDigest              string                          `json:"request_digest"`
	WireDigest                 string                          `json:"wire_digest"`
	WireProtocol               string                          `json:"wire_protocol"`
	AttemptSnapshotDigest      string                          `json:"attempt_snapshot_digest"`
	StepSnapshotDigest         string                          `json:"step_snapshot_digest"`
	StepBeforeBillingConfirmed *bool                           `json:"step_before_billing_confirmed"`
	StepBeforeUpdatedAt        int64                           `json:"step_before_updated_at"`
	FinishedSequence           int64                           `json:"finished_sequence"`
	FinishedPayloadDigest      string                          `json:"finished_payload_digest"`
	StartedModelSteps          int                             `json:"started_model_steps"`
	RunReservedQuota           int64                           `json:"run_reserved_quota"`
	StepReservedQuota          int64                           `json:"step_reserved_quota"`
	SettledQuota               int64                           `json:"settled_quota"`
	SentAt                     int64                           `json:"sent_at"`
	ObservedAt                 int64                           `json:"observed_at"`
	ClosedAt                   int64                           `json:"closed_at"`
	OwnerExited                bool                            `json:"owner_exited"`
	LiveAuthorityRevoked       bool                            `json:"live_authority_revoked"`
	ClosureDigest              string                          `json:"closure_digest"`
	BridgeLedgerDigest         string                          `json:"bridge_ledger_digest"`
	LocalIntentDigest          string                          `json:"local_intent_digest"`
	ConsumedIntents            int                             `json:"consumed_intents"`
	BridgeSent                 bool                            `json:"bridge_sent"`
	Receiver                   TeamPlannerIngressReceiverProof `json:"receiver"`
	Billing                    TeamPlannerIngressBillingProof  `json:"billing"`
}

// Authority comes ONLY from an explicitly injected trusted registry, never
// from claims or a request-supplied public key. No global/env/HTTP authority is
// installed here. A maintenance caller supplies a new narrowly scoped key;
// the revoked original live authority cannot authorize this reconciliation.
type TeamPlannerIngressRejectionAuthority struct {
	PublicKey                               ed25519.PublicKey
	OwnerKey, RunID, AttemptID              string
	AllowedProofDigest, AllowedClaimsDigest string
	NotBefore, ExpiresAt                    int64
}

type TeamPlannerIngressRejectionKeyResolver interface {
	ResolveIngressRejectionKey(context.Context, string) (TeamPlannerIngressRejectionAuthority, error)
}

// Private fields make this an opaque in-process capability. JSON/model output
// and an unsigned claims struct cannot construct a usable receipt.
type TeamPlannerIngressRejectionReceipt struct {
	claims                                    TeamPlannerIngressRejectionClaims
	keyID, claimsDigest, keyDigest, signature string
	validUntil                                int64
	verified                                  bool
	authority                                 TeamPlannerIngressRejectionAuthority
}

func plannerIngressRejectionInvalid() error {
	return teamProtocolError("team_planner_ingress_rejection_invalid", 409, "planner requires scoped signed sent-ingress rejection evidence")
}

func validatePlannerIngressClaims(c TeamPlannerIngressRejectionClaims, now int64) error {
	r, b := c.Receiver, c.Billing
	if c.Schema != TeamPlannerIngressRejectionSchema || !validTeamIdentifier(c.RunID) || !validTeamIdentifier(c.AttemptID) ||
		c.OwnerKey == "" || c.ClaimID == "" || c.RunVersion <= 0 || c.WorkerEpoch <= 0 || c.WireProtocol != "responses" ||
		c.FinishedSequence <= 0 || c.StepBeforeUpdatedAt <= 0 || c.StepBeforeBillingConfirmed == nil || !*c.StepBeforeBillingConfirmed || c.StartedModelSteps <= 0 || c.StepReservedQuota <= 0 || c.RunReservedQuota < c.StepReservedQuota || c.SettledQuota < 0 ||
		c.SentAt <= 0 || c.ClosedAt < c.SentAt || c.ObservedAt < c.ClosedAt || c.ObservedAt > now+5 ||
		!c.BridgeSent || !c.OwnerExited || !c.LiveAuthorityRevoked || c.ConsumedIntents <= 0 ||
		!validTeamIdentifier(r.BridgeRequestID) || !validTeamIdentifier(r.NewAPIRequestID) || len(r.ReceiverSource) != 40 ||
		r.CanonicalPlannerWireDigest != c.WireDigest || r.ProofStepID != c.AttemptID || r.ProofRunID != c.RunID ||
		r.BridgeWireSHA != r.NewAPIIngressSHA || r.NewAPIUpstreamSHA != r.CPAIngressSHA || r.CPADownstreamSHA != r.NewAPIResponseSHA ||
		r.Branch != "poolExecution/typed-billing-context-required" || r.Code != "pool_billing_context_required" || r.HTTPStatus != 409 || r.BridgeHTTPStatus < 100 || r.BridgeHTTPStatus > 599 || !r.ProviderNotExecuted ||
		b.LocalOutcome != "known_zero_provider_execution" || b.LocalActualQuota != 0 || b.WalletRequestID != r.NewAPIRequestID ||
		b.WalletDebitedQuota < 0 || b.WalletRefundedQuota != b.WalletDebitedQuota || b.TokenAdjustment != "unproven" {
		return plannerIngressRejectionInvalid()
	}
	for _, digest := range []string{c.ProofDigest, c.RequestDigest, c.WireDigest, c.AttemptSnapshotDigest, c.StepSnapshotDigest, c.FinishedPayloadDigest, c.ClosureDigest, c.BridgeLedgerDigest, c.LocalIntentDigest,
		r.CanonicalPlannerWireDigest, r.PlannerRequestFileSHA, r.ProofTemplateBodySHA, r.ProofBindingDigest, r.BridgeWireSHA, r.NewAPIIngressSHA, r.NewAPIUpstreamSHA, r.CPAIngressSHA, r.CPADownstreamSHA, r.NewAPIResponseSHA, r.BridgeResponseSHA, r.ArchiveDigest, r.RuntimeDigest, r.ReceiverBinarySHA, b.WalletReceiptDigest} {
		if !validPlannerProofDigest(digest) {
			return plannerIngressRejectionInvalid()
		}
	}
	// Validate the source commit as hex without treating a dirty worktree HEAD
	// or the presence/absence of archive rows as a receiver source proof.
	if !validPlannerProofDigest(r.ReceiverSource + "000000000000000000000000") {
		return plannerIngressRejectionInvalid()
	}
	return nil
}

// VerifyTeamPlannerIngressRejection verifies the typed canonical claims and
// domain-separated Ed25519 signature against an independently trusted registry.
// The registry pins BOTH the evidence proof and full claims digest; a holder of
// the signing key cannot expand this one-attempt maintenance authorization.
func VerifyTeamPlannerIngressRejection(ctx context.Context, resolver TeamPlannerIngressRejectionKeyResolver, keyID string, claims TeamPlannerIngressRejectionClaims, signature []byte) (*TeamPlannerIngressRejectionReceipt, error) {
	now := time.Now().Unix()
	if resolver == nil || !validTeamIdentifier(keyID) || validatePlannerIngressClaims(claims, now) != nil {
		return nil, plannerIngressRejectionInvalid()
	}
	a, err := resolver.ResolveIngressRejectionKey(ctx, keyID)
	if err != nil {
		return nil, err
	}
	encoded, err := common.Marshal(claims)
	if err != nil {
		return nil, err
	}
	digest := TeamBytesDigest(encoded)
	if len(a.PublicKey) != ed25519.PublicKeySize || a.OwnerKey != claims.OwnerKey || a.RunID != claims.RunID || a.AttemptID != claims.AttemptID ||
		a.AllowedProofDigest != claims.ProofDigest || a.AllowedClaimsDigest != digest || a.NotBefore <= 0 || a.NotBefore > now || a.ExpiresAt <= now ||
		!ed25519.Verify(a.PublicKey, append([]byte(teamPlannerIngressSignatureDomain), encoded...), signature) {
		return nil, plannerIngressRejectionInvalid()
	}
	// Copy the registry-owned slice before persisting the historical authority.
	a.PublicKey = append(ed25519.PublicKey(nil), a.PublicKey...)
	return &TeamPlannerIngressRejectionReceipt{claims: claims, keyID: keyID, claimsDigest: digest, keyDigest: TeamBytesDigest(a.PublicKey), signature: base64.StdEncoding.EncodeToString(signature), validUntil: a.ExpiresAt, verified: true, authority: a}, nil
}

type teamPlannerIngressObserved struct {
	AttemptID           string                               `json:"attempt_id"`
	KeyID               string                               `json:"key_id"`
	KeyDigest           string                               `json:"key_digest"`
	ClaimsDigest        string                               `json:"claims_digest"`
	Signature           string                               `json:"signature"`
	Claims              TeamPlannerIngressRejectionClaims    `json:"claims"`
	HistoricalAuthority TeamPlannerIngressRejectionAuthority `json:"historical_authority"`
}

type TeamPlannerIngressReconciliation struct {
	RunID             string                         `json:"run_id"`
	AttemptID         string                         `json:"attempt_id"`
	ProofDigest       string                         `json:"proof_digest"`
	ClaimsDigest      string                         `json:"claims_digest"`
	State             string                         `json:"state"`
	ReleasedQuota     int64                          `json:"released_quota"`
	ReceiptSequence   int64                          `json:"receipt_sequence"`
	Billing           TeamPlannerIngressBillingProof `json:"billing"`
	AlreadyReconciled bool                           `json:"already_reconciled"`
}

// ReconcileIngressRejection closes ONLY the original unknown local planner
// step. SentAt, attempt/claim/deadline, started/settled counters, bridge intents,
// tools, old failure events and paused Run remain. There is no resume, successor,
// provider send, wallet/token mutation or unsent event in this code path.
func (s TeamPlannerService) ReconcileIngressRejection(ctx context.Context, receipt *TeamPlannerIngressRejectionReceipt) (*TeamPlannerIngressReconciliation, error) {
	// An expired capability may only read back its exact already-committed
	// result. The first-write branch below still requires current authority.
	if receipt == nil || !receipt.verified || validatePlannerIngressClaims(receipt.claims, time.Now().Unix()) != nil {
		return nil, plannerIngressRejectionInvalid()
	}
	c := receipt.claims
	encoded, err := common.Marshal(c)
	if err != nil || TeamBytesDigest(encoded) != receipt.claimsDigest {
		return nil, plannerIngressRejectionInvalid()
	}
	var result *TeamPlannerIngressReconciliation
	err = teamLifecycleTransaction(ctx, s.DB, c.RunID, func(tx *gorm.DB) error {
		identity := model.TeamPlannerAttempt{ID: c.AttemptID, RunID: c.RunID, OwnerKey: c.OwnerKey, ClaimID: c.ClaimID, RequestDigest: c.RequestDigest, WireDigest: c.WireDigest, WireProtocol: c.WireProtocol, RunVersion: c.RunVersion, WorkerEpoch: c.WorkerEpoch}
		run, step, attempt, err := lockPlannerUnsent(tx, identity)
		if err != nil {
			return err
		}
		if run.State != "paused" || step.SentAt != c.SentAt || run.StartedModelSteps != c.StartedModelSteps || run.SettledQuota != c.SettledQuota {
			return plannerIngressRejectionInvalid()
		}
		attemptJSON, err := common.Marshal(attempt)
		if err != nil || TeamBytesDigest(attemptJSON) != c.AttemptSnapshotDigest {
			return plannerIngressRejectionInvalid()
		}
		var finished model.TeamRunEvent
		if err := tx.Where("run_id = ? AND sequence = ? AND kind = ?", run.ID, c.FinishedSequence, "planner.finished").First(&finished).Error; err != nil {
			return err
		}
		var terminal struct {
			AttemptID   string `json:"attempt_id"`
			State       string `json:"state"`
			ActualQuota int64  `json:"actual_quota"`
			PauseOwned  bool   `json:"pause_owned_by_planner"`
		}
		if TeamBytesDigest([]byte(finished.Payload)) != c.FinishedPayloadDigest || common.Unmarshal([]byte(finished.Payload), &terminal) != nil || terminal.AttemptID != c.AttemptID || terminal.State != "unknown" || terminal.ActualQuota != 0 || !terminal.PauseOwned {
			return plannerIngressRejectionInvalid()
		}
		observed := teamPlannerIngressObserved{AttemptID: c.AttemptID, KeyID: receipt.keyID, KeyDigest: receipt.keyDigest, ClaimsDigest: receipt.claimsDigest, Signature: receipt.signature, Claims: c, HistoricalAuthority: receipt.authority}
		observedJSON, err := common.Marshal(observed)
		if err != nil {
			return err
		}
		var later []model.TeamRunEvent
		if err := tx.Where("run_id = ? AND sequence > ?", run.ID, c.FinishedSequence).Order("sequence asc").Find(&later).Error; err != nil {
			return err
		}
		if len(later) != 0 {
			// Any user control or unrelated event wins, including a cancellation
			// followed by a later pause. Only our exact atomic pair is replayable.
			if len(later) != 2 || later[0].Sequence != c.FinishedSequence+1 || later[1].Sequence != c.FinishedSequence+2 || run.EventSequence != later[1].Sequence ||
				later[0].Kind != "planner.ingress_rejection_observed" || string(later[0].Payload) != string(observedJSON) || later[1].Kind != "planner.ingress_rejection_reconciled" {
				return plannerIngressRejectionInvalid()
			}
			var prior TeamPlannerIngressReconciliation
			if common.DecodeJsonStrict([]byte(later[1].Payload), &prior) != nil || prior.RunID != c.RunID || prior.AttemptID != c.AttemptID || prior.ProofDigest != c.ProofDigest || prior.ClaimsDigest != receipt.claimsDigest ||
				prior.ReceiptSequence != later[0].Sequence || prior.State != "failed" || prior.ReleasedQuota != c.StepReservedQuota || prior.Billing != c.Billing || prior.AlreadyReconciled ||
				step.State != "failed" || step.ReservedQuota != 0 || step.BillingConfirmed == nil || !*step.BillingConfirmed || run.ReservedQuota != c.RunReservedQuota-c.StepReservedQuota {
				return plannerIngressRejectionInvalid()
			}
			originalStep := *step
			originalStep.State, originalStep.ReservedQuota, originalStep.BillingConfirmed, originalStep.UpdatedAt = "unknown", c.StepReservedQuota, c.StepBeforeBillingConfirmed, c.StepBeforeUpdatedAt
			originalStepJSON, err := common.Marshal(originalStep)
			if err != nil || TeamBytesDigest(originalStepJSON) != c.StepSnapshotDigest {
				return plannerIngressRejectionInvalid()
			}
			prior.AlreadyReconciled = true
			result = &prior
			return nil
		}
		stepJSON, err := common.Marshal(step)
		if err != nil || TeamBytesDigest(stepJSON) != c.StepSnapshotDigest || run.EventSequence != c.FinishedSequence || step.State != "unknown" ||
			run.ReservedQuota != c.RunReservedQuota || step.ReservedQuota != c.StepReservedQuota {
			return plannerIngressRejectionInvalid()
		}
		beforeStep := *step
		beforeStep.BillingConfirmed, beforeStep.UpdatedAt = c.StepBeforeBillingConfirmed, c.StepBeforeUpdatedAt
		beforeJSON, err := common.Marshal(beforeStep)
		if err != nil || TeamBytesDigest(beforeJSON) != c.StepSnapshotDigest || receipt.validUntil <= time.Now().Unix() {
			return plannerIngressRejectionInvalid()
		}
		if err := persistTeamRunEventTx(tx, run, "planner.ingress_rejection_observed", observed); err != nil {
			return err
		}
		result = &TeamPlannerIngressReconciliation{RunID: c.RunID, AttemptID: c.AttemptID, ProofDigest: c.ProofDigest, ClaimsDigest: receipt.claimsDigest, State: "failed", ReleasedQuota: c.StepReservedQuota, ReceiptSequence: run.EventSequence, Billing: c.Billing}
		known := true
		step.State, step.ReservedQuota, step.BillingConfirmed, step.UpdatedAt = "failed", 0, &known, time.Now().Unix()
		run.ReservedQuota -= c.StepReservedQuota
		if err := tx.Save(step).Error; err != nil {
			return err
		}
		if err := tx.Save(run).Error; err != nil {
			return err
		}
		return persistTeamRunEventTx(tx, run, "planner.ingress_rejection_reconciled", result)
	})
	return result, err
}

// A validated historical fact, not a capability to resume or spend. Current
// authorization expiry/cancellation does not erase a correctly imported past
// receipt. The independent resolver must retain the historical scoped public
// authorization; the snapshot stored in an event is never its own trust root.
type TeamPlannerValidatedIngressRejection struct {
	Claims                  TeamPlannerIngressRejectionClaims `json:"claims"`
	Reconciliation          TeamPlannerIngressReconciliation  `json:"reconciliation"`
	KeyID                   string                            `json:"key_id"`
	ClaimsDigest            string                            `json:"claims_digest"`
	ObservedSequence        int64                             `json:"observed_sequence"`
	ReconciledSequence      int64                             `json:"reconciled_sequence"`
	ObservedPayloadDigest   string                            `json:"observed_payload_digest"`
	ReconciledPayloadDigest string                            `json:"reconciled_payload_digest"`
	validated               bool
	validationDigest        string
}

// Validated is false for a caller-created/deserialized proof or any mutation
// of its exported projection. Only the read verifier can seal this result.
func (p *TeamPlannerValidatedIngressRejection) Validated() bool {
	if p == nil || !p.validated {
		return false
	}
	b, err := common.Marshal(p)
	return err == nil && TeamBytesDigest(b) == p.validationDigest
}

// ReadReconciledIngressRejection performs only reads in one DB transaction. It
// re-verifies the signature, registry-pinned historical authority, exact pair
// of persisted receipts, original pause event, immutable attempt and released
// step. A later Run epoch/state/budget is not mistaken for the historical one.
// Resolvers used here return archived authorizations even after their expiry;
// validity is checked at observed.CreatedAt, not renewed at the current time.
func (s TeamPlannerService) ReadReconciledIngressRejection(ctx context.Context, owner TeamOwner, runID, attemptID string, receiptSequence int64, historicalKeys TeamPlannerIngressRejectionKeyResolver) (*TeamPlannerValidatedIngressRejection, error) {
	if historicalKeys == nil || runID == "" || attemptID == "" || receiptSequence <= 1 {
		return nil, plannerIngressRejectionInvalid()
	}
	readNow := time.Now().Unix()
	if s.now != nil {
		readNow = s.now().Unix()
	}
	var result *TeamPlannerValidatedIngressRejection
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var run model.TeamRun
		if err := tx.Where("id = ? AND owner_key = ?", runID, teamScopeKey(owner.UserID, owner.AnswerUserID)).First(&run).Error; err != nil {
			return err
		}
		var observedEvent, reconciledEvent, finished model.TeamRunEvent
		if err := tx.Where("run_id = ? AND sequence = ? AND kind = ?", runID, receiptSequence, "planner.ingress_rejection_observed").First(&observedEvent).Error; err != nil {
			return err
		}
		if err := tx.Where("run_id = ? AND sequence = ? AND kind = ?", runID, receiptSequence+1, "planner.ingress_rejection_reconciled").First(&reconciledEvent).Error; err != nil {
			return err
		}
		var observed teamPlannerIngressObserved
		if common.ValidateJSONNoDuplicateObjectKeys([]byte(observedEvent.Payload)) != nil || common.DecodeJsonStrict([]byte(observedEvent.Payload), &observed) != nil {
			return plannerIngressRejectionInvalid()
		}
		c := observed.Claims
		if validatePlannerIngressClaims(c, readNow) != nil || c.ObservedAt > observedEvent.CreatedAt+5 || c.RunID != runID || c.AttemptID != attemptID || c.OwnerKey != run.OwnerKey || observed.AttemptID != attemptID ||
			c.FinishedSequence+1 != receiptSequence || run.EventSequence < receiptSequence+1 || reconciledEvent.CreatedAt < observedEvent.CreatedAt {
			return plannerIngressRejectionInvalid()
		}
		a, err := historicalKeys.ResolveIngressRejectionKey(ctx, observed.KeyID)
		if err != nil {
			return err
		}
		authorityJSON, err := common.Marshal(a)
		if err != nil {
			return err
		}
		storedAuthorityJSON, err := common.Marshal(observed.HistoricalAuthority)
		if err != nil {
			return err
		}
		claimsJSON, err := common.Marshal(c)
		if err != nil {
			return err
		}
		signature, err := base64.StdEncoding.DecodeString(observed.Signature)
		if err != nil || len(a.PublicKey) != ed25519.PublicKeySize || string(authorityJSON) != string(storedAuthorityJSON) || a.OwnerKey != c.OwnerKey || a.RunID != runID || a.AttemptID != attemptID ||
			a.AllowedProofDigest != c.ProofDigest || a.AllowedClaimsDigest != TeamBytesDigest(claimsJSON) || observed.ClaimsDigest != a.AllowedClaimsDigest || observed.KeyDigest != TeamBytesDigest(a.PublicKey) ||
			a.NotBefore <= 0 || a.NotBefore > observedEvent.CreatedAt || a.ExpiresAt <= observedEvent.CreatedAt ||
			!ed25519.Verify(a.PublicKey, append([]byte(teamPlannerIngressSignatureDomain), claimsJSON...), signature) {
			return plannerIngressRejectionInvalid()
		}
		var prior TeamPlannerIngressReconciliation
		if common.ValidateJSONNoDuplicateObjectKeys([]byte(reconciledEvent.Payload)) != nil || common.DecodeJsonStrict([]byte(reconciledEvent.Payload), &prior) != nil || prior.RunID != runID || prior.AttemptID != attemptID ||
			prior.ProofDigest != c.ProofDigest || prior.ClaimsDigest != observed.ClaimsDigest || prior.State != "failed" || prior.ReleasedQuota != c.StepReservedQuota || prior.ReceiptSequence != receiptSequence || prior.Billing != c.Billing || prior.AlreadyReconciled {
			return plannerIngressRejectionInvalid()
		}
		if err := tx.Where("run_id = ? AND sequence = ? AND kind = ?", runID, c.FinishedSequence, "planner.finished").First(&finished).Error; err != nil {
			return err
		}
		var terminal struct {
			AttemptID   string `json:"attempt_id"`
			State       string `json:"state"`
			ActualQuota int64  `json:"actual_quota"`
			PauseOwned  bool   `json:"pause_owned_by_planner"`
		}
		if TeamBytesDigest([]byte(finished.Payload)) != c.FinishedPayloadDigest || common.Unmarshal([]byte(finished.Payload), &terminal) != nil || terminal.AttemptID != attemptID || terminal.State != "unknown" || terminal.ActualQuota != 0 || !terminal.PauseOwned || observedEvent.CreatedAt < finished.CreatedAt {
			return plannerIngressRejectionInvalid()
		}
		var attempt model.TeamPlannerAttempt
		var step model.TeamModelStep
		if err := tx.Where("id = ? AND run_id = ? AND owner_key = ?", attemptID, runID, run.OwnerKey).First(&attempt).Error; err != nil {
			return err
		}
		if err := tx.Where("id = ? AND run_id = ?", attemptID, runID).First(&step).Error; err != nil {
			return err
		}
		attemptJSON, err := common.Marshal(attempt)
		if err != nil || TeamBytesDigest(attemptJSON) != c.AttemptSnapshotDigest || attempt.ClaimID != c.ClaimID || attempt.RunVersion != c.RunVersion || attempt.WorkerEpoch != c.WorkerEpoch || attempt.RequestDigest != c.RequestDigest || attempt.WireDigest != c.WireDigest || attempt.WireProtocol != c.WireProtocol ||
			step.TaskID != "" || step.GrantID != "" || step.State != "failed" || step.ReservedQuota != 0 || step.ActualQuota != 0 || step.SentAt != c.SentAt || step.BillingConfirmed == nil || !*step.BillingConfirmed || step.ResponseDigest != "" || len(step.ResponseJSON) != 0 {
			return plannerIngressRejectionInvalid()
		}
		step.State, step.ReservedQuota, step.BillingConfirmed, step.UpdatedAt = "unknown", c.StepReservedQuota, c.StepBeforeBillingConfirmed, c.StepBeforeUpdatedAt
		stepBeforeJSON, err := common.Marshal(step)
		if err != nil || TeamBytesDigest(stepBeforeJSON) != c.StepSnapshotDigest {
			return plannerIngressRejectionInvalid()
		}
		result = &TeamPlannerValidatedIngressRejection{Claims: c, Reconciliation: prior, KeyID: observed.KeyID, ClaimsDigest: observed.ClaimsDigest, ObservedSequence: observedEvent.Sequence, ReconciledSequence: reconciledEvent.Sequence, ObservedPayloadDigest: TeamBytesDigest([]byte(observedEvent.Payload)), ReconciledPayloadDigest: TeamBytesDigest([]byte(reconciledEvent.Payload))}
		projection, err := common.Marshal(result)
		if err != nil {
			return err
		}
		result.validated, result.validationDigest = true, TeamBytesDigest(projection)
		return nil
	})
	return result, err
}
