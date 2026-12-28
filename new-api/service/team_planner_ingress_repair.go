package service

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const TeamPlannerIngressRepairAuthorizationSchema = "team-planner-ingress-repair-authorization/v1"
const teamPlannerIngressRepairPrefix = "repair-ingress-rejection:"

// This is a NEW maintenance authorization, separate from the rejected request,
// original live authority, ingress reconciliation and ordinary model input.
// A trusted adapter verifies the fix commit/evidence in their owning private
// archive before obtaining a scoped signature; product code never guesses Git
// state or equates the historical broken receiver with the new fix source.
type TeamPlannerIngressRepairAuthorization struct {
	Schema                   string                                   `json:"schema"`
	OwnerKey                 string                                   `json:"owner_key"`
	AttemptID                string                                   `json:"attempt_id"`
	Recovery                 TeamPlannerRejectedRecoveryAuthorization `json:"recovery"`
	FixSourceCommit          string                                   `json:"fix_source_commit"`
	FixEvidenceDigest        string                                   `json:"fix_evidence_digest"`
	PriorAuthorizationDigest string                                   `json:"prior_authorization_digest"`
	ProofDigest              string                                   `json:"proof_digest"`
	ClaimsDigest             string                                   `json:"claims_digest"`
	ObservedPayloadDigest    string                                   `json:"observed_payload_digest"`
	ReconciledPayloadDigest  string                                   `json:"reconciled_payload_digest"`
}

type TeamPlannerIngressRepairPermit struct {
	authorization            TeamPlannerIngressRepairAuthorization
	authority                TeamPlannerIngressRejectionAuthority
	keyID, signature, digest string
	verified                 bool
}

func validPlannerIngressRepairAuthorization(a TeamPlannerIngressRepairAuthorization) bool {
	commit, err := hex.DecodeString(a.FixSourceCommit)
	if err != nil || len(commit) != 20 || len(a.FixSourceCommit) != 40 || a.Schema != TeamPlannerIngressRepairAuthorizationSchema || a.OwnerKey == "" || !validTeamIdentifier(a.AttemptID) {
		return false
	}
	for _, d := range []string{a.FixEvidenceDigest, a.PriorAuthorizationDigest, a.ProofDigest, a.ClaimsDigest, a.ObservedPayloadDigest, a.ReconciledPayloadDigest} {
		if !validPlannerProofDigest(d) {
			return false
		}
	}
	return true
}

// VerifyIngressRepairAuthorization shares only the explicit resolver contract,
// not the ingress signature domain or its permission. The registry pins this
// complete NEW authorization digest, including source fix and proof identity.
func (s TeamPlannerService) VerifyIngressRepairAuthorization(ctx context.Context, resolver TeamPlannerIngressRejectionKeyResolver, keyID string, auth TeamPlannerIngressRepairAuthorization, signature []byte) (*TeamPlannerIngressRepairPermit, error) {
	if resolver == nil || !validTeamIdentifier(keyID) || !validPlannerIngressRepairAuthorization(auth) {
		return nil, teamPlannerRejectedRecoveryInvalid()
	}
	a, err := resolver.ResolveIngressRejectionKey(ctx, keyID)
	if err != nil {
		return nil, err
	}
	b, err := common.Marshal(auth)
	if err != nil {
		return nil, err
	}
	digest := TeamBytesDigest(b)
	now := s.plannerNow().Unix()
	if len(a.PublicKey) != ed25519.PublicKeySize || a.OwnerKey != auth.OwnerKey || a.RunID != auth.Recovery.RunID || a.AttemptID != auth.AttemptID || a.AllowedProofDigest != auth.ProofDigest || a.AllowedClaimsDigest != digest ||
		a.NotBefore <= 0 || a.NotBefore > now || a.ExpiresAt <= now || auth.Recovery.IssuedAt < a.NotBefore || auth.Recovery.IssuedAt > now || auth.Recovery.ExpiresAt <= now || auth.Recovery.ExpiresAt > a.ExpiresAt ||
		!ed25519.Verify(a.PublicKey, append([]byte(TeamPlannerIngressRepairAuthorizationSchema+"\x00"), b...), signature) {
		return nil, teamPlannerRejectedRecoveryInvalid()
	}
	a.PublicKey = append(ed25519.PublicKey(nil), a.PublicKey...)
	return &TeamPlannerIngressRepairPermit{authorization: auth, authority: a, keyID: keyID, signature: base64.StdEncoding.EncodeToString(signature), digest: digest, verified: true}, nil
}

type teamPlannerIngressRepairBirth struct {
	Schema              string                                `json:"schema"`
	AttemptID           string                                `json:"attempt_id"`
	PreviousAttemptID   string                                `json:"previous_attempt_id"`
	RequestDigest       string                                `json:"request_digest"`
	CreatedAt           int64                                 `json:"created_at"`
	AuthorizationDigest string                                `json:"authorization_digest"`
	Authorization       TeamPlannerIngressRepairAuthorization `json:"authorization"`
	KeyID               string                                `json:"key_id"`
	Signature           string                                `json:"signature"`
	HistoricalAuthority TeamPlannerIngressRejectionAuthority  `json:"historical_authority"`
	Proof               TeamPlannerValidatedIngressRejection  `json:"proof"`
}

// Birth is a server-emitted durable trust checkpoint: initial creation requires
// two opaque verified capabilities. On restart its exact historical signatures
// and source-payload hashes are checked without renewing either authority. A
// caller-supplied JSON birth is never an authorization input to this API.
func readTeamPlannerIngressRepair(tx *gorm.DB, runID, previousID string) (*teamPlannerIngressRepairBirth, error) {
	var events []model.TeamRunEvent
	if err := tx.Where("run_id = ? AND kind = ?", runID, "planner.ingress_repair_recovered").Find(&events).Error; err != nil {
		return nil, err
	}
	var found *teamPlannerIngressRepairBirth
	for _, event := range events {
		var b teamPlannerIngressRepairBirth
		if common.ValidateJSONNoDuplicateObjectKeys([]byte(event.Payload)) != nil || common.DecodeJsonStrict([]byte(event.Payload), &b) != nil {
			return nil, teamPlannerRejectedRecoveryInvalid()
		}
		if b.PreviousAttemptID != previousID {
			continue
		}
		a := b.Authorization
		raw, err := common.Marshal(a)
		if err != nil {
			return nil, err
		}
		sig, err := base64.StdEncoding.DecodeString(b.Signature)
		k := b.HistoricalAuthority
		if err != nil || found != nil || b.Schema != "team-planner-ingress-repair-birth/v1" || !validPlannerIngressRepairAuthorization(a) || b.CreatedAt <= 0 ||
			b.AuthorizationDigest != TeamBytesDigest(raw) || a.AttemptID != previousID || a.Recovery.RunID != runID || b.Proof.Claims.RunID != runID || b.Proof.Claims.AttemptID != previousID ||
			event.Sequence != b.Proof.ReconciledSequence+1 || b.CreatedAt < a.Recovery.IssuedAt || b.CreatedAt >= a.Recovery.ExpiresAt || len(k.PublicKey) != ed25519.PublicKeySize ||
			k.OwnerKey != a.OwnerKey || k.RunID != runID || k.AttemptID != previousID || k.AllowedProofDigest != a.ProofDigest || k.AllowedClaimsDigest != b.AuthorizationDigest ||
			k.NotBefore <= 0 || b.CreatedAt < k.NotBefore || b.CreatedAt >= k.ExpiresAt || a.Recovery.ExpiresAt > k.ExpiresAt ||
			!ed25519.Verify(k.PublicKey, append([]byte(TeamPlannerIngressRepairAuthorizationSchema+"\x00"), raw...), sig) {
			return nil, teamPlannerRejectedRecoveryInvalid()
		}
		found = &b
	}
	return found, nil
}

type teamPlannerPinnedHistoricalIngressKey struct {
	keyID     string
	authority TeamPlannerIngressRejectionAuthority
}

func (k teamPlannerPinnedHistoricalIngressKey) ResolveIngressRejectionKey(_ context.Context, id string) (TeamPlannerIngressRejectionAuthority, error) {
	if id != k.keyID {
		return TeamPlannerIngressRejectionAuthority{}, teamPlannerRejectedRecoveryInvalid()
	}
	return k.authority, nil
}

// The expected hashes came from an opaque read proof (first transition) or a
// server-committed birth (restart). Only AFTER matching those exact bytes may
// its archived historical authorization be used as the pinned read resolver.
func verifyTeamPlannerIngressRepairProof(tx *gorm.DB, owner TeamOwner, expected TeamPlannerValidatedIngressRejection) (*TeamPlannerValidatedIngressRejection, error) {
	var event model.TeamRunEvent
	if err := tx.Where("run_id = ? AND sequence = ? AND kind = ?", expected.Claims.RunID, expected.ObservedSequence, "planner.ingress_rejection_observed").First(&event).Error; err != nil {
		return nil, err
	}
	if TeamBytesDigest([]byte(event.Payload)) != expected.ObservedPayloadDigest {
		return nil, teamPlannerRejectedRecoveryInvalid()
	}
	var observed teamPlannerIngressObserved
	if common.DecodeJsonStrict([]byte(event.Payload), &observed) != nil {
		return nil, teamPlannerRejectedRecoveryInvalid()
	}
	p, err := (TeamPlannerService{DB: tx}).ReadReconciledIngressRejection(tx.Statement.Context, owner, expected.Claims.RunID, expected.Claims.AttemptID, expected.ObservedSequence, teamPlannerPinnedHistoricalIngressKey{keyID: observed.KeyID, authority: observed.HistoricalAuthority})
	if err != nil {
		return nil, err
	}
	a, err := common.Marshal(expected)
	if err != nil {
		return nil, err
	}
	b, err := common.Marshal(p)
	if err != nil {
		return nil, err
	}
	if !p.Validated() || string(a) != string(b) {
		return nil, teamPlannerRejectedRecoveryInvalid()
	}
	return p, nil
}

func verifyTeamPlannerIngressRepairBinding(tx *gorm.DB, old model.TeamPlannerAttempt, step model.TeamModelStep, p TeamPlannerValidatedIngressRejection, a TeamPlannerIngressRepairAuthorization) error {
	invalid := teamPlannerRejectedRecoveryInvalid()
	c := p.Claims
	if old.ID != a.AttemptID || old.ID != c.AttemptID || old.RunID != a.Recovery.RunID || old.ParentAttemptID != a.Recovery.ParentAttemptID || old.RepairGeneration != 1 ||
		step.ID != old.ID || step.State != "failed" || step.ReservedQuota != 0 || step.ActualQuota != 0 || step.BillingConfirmed == nil || !*step.BillingConfirmed ||
		step.TaskID != "" || step.GrantID != "" || step.FlowCheckID != "" || step.StoredResponseDigest != "" || step.UsageJSON != nil ||
		a.OwnerKey != old.OwnerKey || a.ProofDigest != c.ProofDigest || a.ClaimsDigest != p.ClaimsDigest || a.ObservedPayloadDigest != p.ObservedPayloadDigest || a.ReconciledPayloadDigest != p.ReconciledPayloadDigest ||
		a.Recovery.ClosedAt != c.ClosedAt || a.Recovery.ClosureDigest != c.ClosureDigest || a.Recovery.LedgerDigest != c.BridgeLedgerDigest {
		return invalid
	}
	prior, err := readTeamPlannerRejectedRecovery(tx, old)
	if err != nil {
		return err
	}
	if prior.AuthorizationDigest != a.PriorAuthorizationDigest || prior.Authorization.RecoveryID == a.Recovery.RecoveryID {
		return invalid
	}
	return nil
}

func verifyTeamPlannerIngressRepairLineage(tx *gorm.DB, repair model.TeamPlannerAttempt, recovery TeamPlannerRejectedRecoveryAuthorization) error {
	previousID := strings.TrimPrefix(repair.IdempotencyKey, teamPlannerIngressRepairPrefix)
	b, err := readTeamPlannerIngressRepair(tx, repair.RunID, previousID)
	if err != nil {
		return err
	}
	if b == nil || b.AttemptID != repair.ID || b.RequestDigest != repair.RequestDigest || b.CreatedAt != repair.CreatedAt || b.Authorization.Recovery != recovery {
		return teamPlannerRejectedRecoveryInvalid()
	}
	var old model.TeamPlannerAttempt
	var step model.TeamModelStep
	var run model.TeamRun
	if err := tx.Where("id = ? AND owner_key = ?", repair.RunID, repair.OwnerKey).First(&run).Error; err != nil {
		return err
	}
	if err := tx.Where("id = ? AND run_id = ? AND owner_key = ?", previousID, repair.RunID, repair.OwnerKey).First(&old).Error; err != nil {
		return err
	}
	if err := tx.Where("id = ? AND run_id = ?", previousID, repair.RunID).First(&step).Error; err != nil {
		return err
	}
	if _, err := verifyTeamPlannerIngressRepairProof(tx, TeamOwner{UserID: run.UserID, AnswerUserID: run.AnswerUserID}, b.Proof); err != nil {
		return err
	}
	if err := verifyTeamPlannerIngressRepairBinding(tx, old, step, b.Proof, b.Authorization); err != nil {
		return err
	}
	if old.ParentAttemptID != repair.ParentAttemptID || old.CreatedAt >= repair.CreatedAt || old.RunVersion != repair.RunVersion || old.WorkerEpoch != repair.WorkerEpoch || old.InputSnapshotID != repair.InputSnapshotID || old.ConfigSnapshotID != repair.ConfigSnapshotID || old.TurnID != repair.TurnID || old.Model != repair.Model || old.ReasoningEffort != repair.ReasoningEffort || repair.RepairGeneration != 1 {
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

func followTeamPlannerIngressRepair(tx *gorm.DB, old model.TeamPlannerAttempt) (model.TeamPlannerAttempt, bool, error) {
	b, err := readTeamPlannerIngressRepair(tx, old.RunID, old.ID)
	if err != nil || b == nil {
		return old, false, err
	}
	unsent, err := readTeamPlannerUnsentRepair(tx, old.RunID, old.ID)
	if err != nil {
		return old, false, err
	}
	precreate, err := readTeamPlannerPreCreateRepair(tx, old.RunID, old.ID)
	if err != nil {
		return old, false, err
	}
	if unsent != nil || precreate != nil {
		return old, false, teamPlannerRejectedRecoveryInvalid()
	}
	var next model.TeamPlannerAttempt
	if err := tx.Where("id = ? AND run_id = ? AND owner_key = ?", b.AttemptID, old.RunID, old.OwnerKey).First(&next).Error; err != nil {
		return old, false, err
	}
	if err := verifyTeamPlannerIngressRepairLineage(tx, next, b.Authorization.Recovery); err != nil {
		return old, false, err
	}
	return next, true, nil
}

// ResumeReconciledIngressRepair only prepares one new paid correction. It does
// not claim/reserve/send it. The original sent attempt, parent, budget counters,
// local send/intent/tool records and production wallet/token remain immutable.
func (s TeamPlannerService) ResumeReconciledIngressRepair(ctx context.Context, owner TeamOwner, proof *TeamPlannerValidatedIngressRejection, permit *TeamPlannerIngressRepairPermit) (*model.TeamPlannerAttempt, *model.TeamModelStep, error) {
	invalid := teamPlannerRejectedRecoveryInvalid()
	if !proof.Validated() || permit == nil || !permit.verified {
		return nil, nil, invalid
	}
	a := permit.authorization
	raw, err := common.Marshal(a)
	if err != nil || TeamBytesDigest(raw) != permit.digest {
		return nil, nil, invalid
	}
	now := s.plannerNow().Unix()
	var next model.TeamPlannerAttempt
	var nextStep model.TeamModelStep
	err = s.withPlannerAuthorization(ctx, a.Recovery.RunID, teamScopeKey(owner.UserID, owner.AnswerUserID), func(tx *gorm.DB, run *model.TeamRun) error {
		var old model.TeamPlannerAttempt
		var step model.TeamModelStep
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", a.AttemptID, run.ID).First(&step).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND owner_key = ?", a.AttemptID, run.ID, run.OwnerKey).First(&old).Error; err != nil {
			return err
		}
		if run.ParentRunID != "" || run.WorkstreamKind == "intake" || run.State != "paused" && run.State != "planning" || old.RunVersion != run.Version || old.WorkerEpoch != run.WorkerEpoch || old.InputSnapshotID != run.InputSnapshotID || old.ConfigSnapshotID != run.ConfigSnapshotID || old.TurnID != run.LatestTurnID {
			return invalid
		}
		if _, err := verifyTeamPlannerIngressRepairProof(tx, owner, *proof); err != nil {
			return err
		}
		if err := verifyTeamPlannerIngressRepairBinding(tx, old, step, *proof, a); err != nil {
			return err
		}
		birth, err := readTeamPlannerIngressRepair(tx, run.ID, old.ID)
		if err != nil {
			return err
		}
		if birth != nil {
			if birth.AuthorizationDigest != permit.digest || birth.KeyID != permit.keyID || birth.Signature != permit.signature {
				return invalid
			}
			if err := tx.Where("id = ? AND run_id = ? AND owner_key = ?", birth.AttemptID, run.ID, run.OwnerKey).First(&next).Error; err != nil {
				return err
			}
			if err := verifyTeamPlannerIngressRepairLineage(tx, next, a.Recovery); err != nil {
				return err
			}
			return tx.Where("id = ? AND run_id = ?", next.ID, run.ID).First(&nextStep).Error
		}
		if run.State != "paused" || run.EventSequence != proof.ReconciledSequence || old.ClaimExpiresAt > now || old.AttemptDeadlineAt > now || now <= old.CreatedAt ||
			now < a.Recovery.IssuedAt || now >= a.Recovery.ExpiresAt || now < permit.authority.NotBefore || now >= permit.authority.ExpiresAt ||
			run.ReservedQuota != 0 || run.StartedModelSteps >= run.MaxModelSteps || run.MaxAdditionalRequests > 0 && run.StartedModelSteps >= run.MaxAdditionalRequests || run.SettledQuota >= run.MaxCostQuota {
			return invalid
		}
		if _, oldPolicy, err := loadTeamPlannerDeadline(tx, old); err != nil {
			return err
		} else if oldPolicy == nil {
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
		if err := validateTeamPlannerRejectedRecovery(*run, parent, parentStep, rejection, policy, a.Recovery, now, proof.ReconciledSequence); err != nil {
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
		next.ID, next.IdempotencyKey, next.CreatedAt = common.GetUUID(), teamPlannerIngressRepairPrefix+old.ID, now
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
		b := teamPlannerIngressRepairBirth{Schema: "team-planner-ingress-repair-birth/v1", AttemptID: next.ID, PreviousAttemptID: old.ID, RequestDigest: next.RequestDigest, CreatedAt: now, AuthorizationDigest: permit.digest, Authorization: a, KeyID: permit.keyID, Signature: permit.signature, HistoricalAuthority: permit.authority, Proof: *proof}
		// Event.CreatedAt uses the real event clock. CreatedAt is separately
		// the planner's frozen clock for deterministic deadline/restart checks.
		if err := persistTeamRunEventTx(tx, run, "planner.ingress_repair_recovered", b); err != nil {
			return err
		}
		if err := persistTeamPlannerRejectedRecovery(tx, run, next, a.Recovery); err != nil {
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
