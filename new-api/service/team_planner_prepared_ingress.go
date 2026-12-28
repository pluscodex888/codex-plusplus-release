package service

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const TeamPlannerPreparedIngressAuthorizationSchema = "team-planner-prepared-ingress-authorization/v1"
const teamPlannerPreparedIngressEvent = "planner.prepared_ingress_reauthorized"

// A trusted maintenance adapter first proves the old execution closed, its
// authority was revoked and its complete send ledger did not grow. This signed
// command grants one new bounded window for the SAME never-claimed child. It is
// not an ordinary client/model DTO and cannot create another repair or budget.
type TeamPlannerPreparedIngressAuthorization struct {
	Schema                   string                            `json:"schema"`
	RecoveryID               string                            `json:"recovery_id"`
	OwnerKey                 string                            `json:"owner_key"`
	RunID                    string                            `json:"run_id"`
	AttemptID                string                            `json:"attempt_id"`
	RequestDigest            string                            `json:"request_digest"`
	StepDigest               string                            `json:"step_digest"`
	BirthAuthorizationDigest string                            `json:"birth_authorization_digest"`
	ExpectedEventSequence    int64                             `json:"expected_event_sequence"`
	IssuedAt                 int64                             `json:"issued_at"`
	ExpiresAt                int64                             `json:"expires_at"`
	Evidence                 TeamPlannerPreparedExpiryEvidence `json:"evidence"`
}

type TeamPlannerPreparedIngressPermit struct {
	authorization TeamPlannerPreparedIngressAuthorization
	authority     TeamPlannerIngressRejectionAuthority
	keyID         string
	signature     string
	digest        string
	resolver      TeamPlannerIngressRejectionKeyResolver
}

// Validated() identifies a server-read historical proof, not a still-live key.
// Adapters must separately bind the current command authority to KeyID/digest.
type TeamPlannerPreparedIngressWindow struct {
	Schema              string                                  `json:"schema"`
	Authorization       TeamPlannerPreparedIngressAuthorization `json:"authorization"`
	AuthorizationDigest string                                  `json:"authorization_digest"`
	KeyID               string                                  `json:"key_id"`
	Signature           string                                  `json:"signature"`
	HistoricalAuthority TeamPlannerIngressRejectionAuthority    `json:"historical_authority"`
	AppliedAt           int64                                   `json:"applied_at"`
	EventSequence       int64                                   `json:"event_sequence"`
	validated           bool
}

func (w *TeamPlannerPreparedIngressWindow) Validated() bool { return w != nil && w.validated }

func validPreparedIngressAuthorization(a TeamPlannerPreparedIngressAuthorization) bool {
	e := a.Evidence
	if a.Schema != TeamPlannerPreparedIngressAuthorizationSchema || !validTeamIdentifier(a.RecoveryID) || a.OwnerKey == "" || !validTeamIdentifier(a.RunID) || !validTeamIdentifier(a.AttemptID) || a.ExpectedEventSequence <= 0 ||
		a.IssuedAt <= 0 || a.ExpiresAt <= a.IssuedAt || a.ExpiresAt-a.IssuedAt > 600 ||
		e.Schema != "team-planner-prepared-expiry-evidence/v1" || e.Source != "verified_closed_execution" || !e.OwnerExited || !e.AuthorityRevoked || !e.LedgerClosed || !e.NeverReserved || !e.NeverSent ||
		e.ClosedAt <= 0 || e.ClosedAt > a.IssuedAt || e.LedgerRequestsBefore < 0 || e.LedgerRequestsBefore != e.LedgerRequestsAfter {
		return false
	}
	for _, d := range []string{a.RequestDigest, a.StepDigest, a.BirthAuthorizationDigest, e.ClosureDigest, e.LedgerDigest, e.SnapshotDigest, e.AuthorityDigest, e.AttemptDigest, e.ScopeDigest} {
		if !validPlannerProofDigest(d) {
			return false
		}
	}
	return true
}

func (s TeamPlannerService) VerifyPreparedIngressAuthorization(ctx context.Context, resolver TeamPlannerIngressRejectionKeyResolver, keyID string, auth TeamPlannerPreparedIngressAuthorization, signature []byte) (*TeamPlannerPreparedIngressPermit, error) {
	if resolver == nil || !validTeamIdentifier(keyID) || !validPreparedIngressAuthorization(auth) {
		return nil, teamPlannerRejectedRecoveryInvalid()
	}
	k, err := resolver.ResolveIngressRejectionKey(ctx, keyID)
	if err != nil {
		return nil, err
	}
	raw, err := common.Marshal(auth)
	if err != nil {
		return nil, err
	}
	digest, now := TeamBytesDigest(raw), s.plannerNow().Unix()
	if len(k.PublicKey) != ed25519.PublicKeySize || k.OwnerKey != auth.OwnerKey || k.RunID != auth.RunID || k.AttemptID != auth.AttemptID || k.AllowedProofDigest != auth.Evidence.ClosureDigest || k.AllowedClaimsDigest != digest ||
		k.NotBefore <= 0 || auth.IssuedAt < k.NotBefore || auth.IssuedAt > now || auth.ExpiresAt <= now || auth.ExpiresAt > k.ExpiresAt ||
		!ed25519.Verify(k.PublicKey, append([]byte(TeamPlannerPreparedIngressAuthorizationSchema+"\x00"), raw...), signature) {
		return nil, teamPlannerRejectedRecoveryInvalid()
	}
	k.PublicKey = append(ed25519.PublicKey(nil), k.PublicKey...)
	return &TeamPlannerPreparedIngressPermit{authorization: auth, authority: k, keyID: keyID, signature: base64.StdEncoding.EncodeToString(signature), digest: digest, resolver: resolver}, nil
}

// Called only after the original frozen request/birth/deadline lineage passes.
// Historical proof remains readable after claim/send; mutable execution fields
// are projected back to the positively verified empty pre-claim snapshot.
func readPreparedIngressWindow(tx *gorm.DB, attempt model.TeamPlannerAttempt, policy teamPlannerDeadlinePolicy) (*TeamPlannerPreparedIngressWindow, error) {
	if !strings.HasPrefix(attempt.IdempotencyKey, teamPlannerIngressRepairPrefix) {
		return nil, nil
	}
	var events []model.TeamRunEvent
	if err := tx.Where("run_id = ? AND kind = ?", attempt.RunID, teamPlannerPreparedIngressEvent).Find(&events).Error; err != nil {
		return nil, err
	}
	var found *TeamPlannerPreparedIngressWindow
	for _, event := range events {
		var w TeamPlannerPreparedIngressWindow
		if common.ValidateJSONNoDuplicateObjectKeys([]byte(event.Payload)) != nil || common.DecodeJsonStrict([]byte(event.Payload), &w) != nil {
			return nil, teamPlannerRejectedRecoveryInvalid()
		}
		a := w.Authorization
		if a.AttemptID != attempt.ID {
			continue
		}
		raw, err := common.Marshal(a)
		if err != nil {
			return nil, err
		}
		sig, err := base64.StdEncoding.DecodeString(w.Signature)
		k := w.HistoricalAuthority
		if err != nil || found != nil || w.Schema != "team-planner-prepared-ingress-window/v1" || !validPreparedIngressAuthorization(a) || a.RunID != attempt.RunID || a.OwnerKey != attempt.OwnerKey || a.RequestDigest != attempt.RequestDigest ||
			a.ExpiresAt-a.IssuedAt != policy.rootWindowSeconds() || w.AppliedAt < a.IssuedAt || w.AppliedAt >= a.ExpiresAt || w.EventSequence != event.Sequence || event.Sequence != a.ExpectedEventSequence+1 ||
			w.AuthorizationDigest != TeamBytesDigest(raw) || !validTeamIdentifier(w.KeyID) || len(k.PublicKey) != ed25519.PublicKeySize || k.OwnerKey != a.OwnerKey || k.RunID != a.RunID || k.AttemptID != a.AttemptID || k.AllowedProofDigest != a.Evidence.ClosureDigest || k.AllowedClaimsDigest != w.AuthorizationDigest ||
			k.NotBefore <= 0 || a.IssuedAt < k.NotBefore || a.ExpiresAt > k.ExpiresAt || !ed25519.Verify(k.PublicKey, append([]byte(TeamPlannerPreparedIngressAuthorizationSchema+"\x00"), raw...), sig) {
			return nil, teamPlannerRejectedRecoveryInvalid()
		}
		birth, err := readTeamPlannerIngressRepair(tx, attempt.RunID, strings.TrimPrefix(attempt.IdempotencyKey, teamPlannerIngressRepairPrefix))
		if err != nil {
			return nil, err
		}
		if birth == nil || birth.AttemptID != attempt.ID || birth.AuthorizationDigest != a.BirthAuthorizationDigest || birth.KeyID == w.KeyID || bytes.Equal(birth.HistoricalAuthority.PublicKey, k.PublicKey) || a.RecoveryID == birth.Authorization.Recovery.RecoveryID {
			return nil, teamPlannerRejectedRecoveryInvalid()
		}
		original := attempt
		original.ClaimID, original.ClaimExpiresAt, original.AttemptStartedAt, original.AttemptDeadlineAt, original.WireProtocol, original.WireDigest = "", 0, 0, 0, "", ""
		b, err := common.Marshal(original)
		if err != nil {
			return nil, err
		}
		digest, err := TeamJSONDigest(b)
		if err != nil || digest != a.Evidence.AttemptDigest {
			return nil, teamPlannerRejectedRecoveryInvalid()
		}
		w.validated = true
		found = &w
	}
	return found, nil
}

// ReauthorizePreparedIngressRepair appends at most one window. It never changes
// the birth, child, step, frozen request, old deadline or any budget counter.
func (s TeamPlannerService) ReauthorizePreparedIngressRepair(ctx context.Context, owner TeamOwner, permit *TeamPlannerPreparedIngressPermit) (*TeamPlannerPreparedIngressWindow, error) {
	invalid := teamPlannerRejectedRecoveryInvalid()
	if permit == nil || permit.resolver == nil {
		return nil, invalid
	}
	a := permit.authorization
	sig, err := base64.StdEncoding.DecodeString(permit.signature)
	if err != nil {
		return nil, invalid
	}
	// Re-resolve the current command key at application; revoked cached permits
	// cannot create a window. The original expired key is only a birth witness.
	current, err := s.VerifyPreparedIngressAuthorization(ctx, permit.resolver, permit.keyID, a, sig)
	if err != nil {
		return nil, err
	}
	if current.digest != permit.digest || !bytes.Equal(current.authority.PublicKey, permit.authority.PublicKey) {
		return nil, invalid
	}
	now := s.plannerNow().Unix()
	var result *TeamPlannerPreparedIngressWindow
	err = s.withPlannerAuthorization(ctx, a.RunID, teamScopeKey(owner.UserID, owner.AnswerUserID), func(tx *gorm.DB, run *model.TeamRun) error {
		var attempt model.TeamPlannerAttempt
		var step model.TeamModelStep
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", a.AttemptID, run.ID).First(&step).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND owner_key = ?", a.AttemptID, run.ID, run.OwnerKey).First(&attempt).Error; err != nil {
			return err
		}
		if run.OwnerKey != a.OwnerKey || run.ParentRunID != "" || run.WorkstreamKind == "intake" || (run.State != "planning" && !(run.State == "paused" && run.NextAction == "assistant_review_planner_deadline")) || attempt.ParentAttemptID == "" || attempt.RepairGeneration != 1 || !strings.HasPrefix(attempt.IdempotencyKey, teamPlannerIngressRepairPrefix) || attempt.RunVersion != run.Version || attempt.WorkerEpoch != run.WorkerEpoch || attempt.InputSnapshotID != run.InputSnapshotID || attempt.ConfigSnapshotID != run.ConfigSnapshotID || attempt.TurnID != run.LatestTurnID {
			return invalid
		}
		_, policy, err := loadTeamPlannerDeadline(tx, attempt)
		if err != nil {
			return err
		}
		if policy == nil {
			return invalid
		}
		existing, err := readPreparedIngressWindow(tx, attempt, *policy)
		if err != nil {
			return err
		}
		if existing != nil {
			if existing.AuthorizationDigest != permit.digest || existing.KeyID != permit.keyID || existing.Signature != permit.signature {
				return invalid
			}
			result = existing
			return nil
		}
		birth, err := readTeamPlannerIngressRepair(tx, run.ID, strings.TrimPrefix(attempt.IdempotencyKey, teamPlannerIngressRepairPrefix))
		if err != nil {
			return err
		}
		if birth == nil || birth.AttemptID != attempt.ID || birth.AuthorizationDigest != a.BirthAuthorizationDigest || birth.KeyID == permit.keyID || bytes.Equal(birth.HistoricalAuthority.PublicKey, permit.authority.PublicKey) || a.RecoveryID == birth.Authorization.Recovery.RecoveryID ||
			now < policy.HardDeadlineAt || a.ExpiresAt-a.IssuedAt != policy.rootWindowSeconds() || a.ExpiresAt-now < policy.AttemptTimeoutSeconds || run.EventSequence != a.ExpectedEventSequence ||
			attempt.ClaimID != "" || attempt.ClaimExpiresAt != 0 || attempt.AttemptStartedAt != 0 || attempt.AttemptDeadlineAt != 0 || attempt.WireProtocol != "" || attempt.WireDigest != "" ||
			step.State != "prepared" || step.Sequence != 0 || step.SentAt != 0 || step.ReservedQuota != 0 || step.ActualQuota != 0 || step.BillingConfirmed != nil || step.TaskID != "" || step.GrantID != "" || step.FlowCheckID != "" || step.ResponseDigest != "" || step.StoredResponseDigest != "" || len(step.ResponseJSON) != 0 || step.UsageJSON != nil || step.UsageSnapshotJSON != nil || step.CreatedAt != attempt.CreatedAt || step.IdempotencyKey != "planner:"+teamScopeKey(attempt.IdempotencyKey) ||
			a.Evidence.ClosedAt < attempt.CreatedAt || a.Evidence.ClosedAt < step.UpdatedAt || run.ReservedQuota != 0 || run.StartedModelSteps >= run.MaxModelSteps || run.MaxAdditionalRequests > 0 && run.StartedModelSteps >= run.MaxAdditionalRequests || run.SettledQuota >= run.MaxCostQuota {
			return invalid
		}
		scope, err := TeamPlannerPreparedExpiryScopeDigest(*run)
		if err != nil {
			return err
		}
		attemptRaw, err := common.Marshal(attempt)
		if err != nil {
			return err
		}
		attemptDigest, err := TeamJSONDigest(attemptRaw)
		if err != nil {
			return err
		}
		stepRaw, err := common.Marshal(step)
		if err != nil {
			return err
		}
		stepDigest, err := TeamJSONDigest(stepRaw)
		if err != nil || scope != a.Evidence.ScopeDigest || attemptDigest != a.Evidence.AttemptDigest || stepDigest != a.StepDigest || a.RequestDigest != attempt.RequestDigest {
			return invalid
		}
		var latest model.TeamRunEvent
		if err := tx.Where("run_id = ? AND sequence = ?", run.ID, run.EventSequence).First(&latest).Error; err != nil {
			return err
		}
		var payload struct {
			AttemptID string `json:"attempt_id"`
		}
		if common.Unmarshal([]byte(latest.Payload), &payload) != nil || payload.AttemptID != attempt.ID || (run.State == "planning" && (run.NextAction != "planner_repair_prepared" || latest.Kind != "planner.repair_prepared")) || (run.State == "paused" && latest.Kind != "planner.deadline_exhausted") {
			return invalid
		}
		var active int64
		if err := tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND id <> ? AND state IN ?", run.ID, attempt.ID, []string{"prepared", "reserved", "sent", "unknown"}).Count(&active).Error; err != nil {
			return err
		}
		if active != 0 {
			return invalid
		}
		var binding model.TeamWorkspaceBinding
		if err := tx.Where("id = ? AND owner_key = ?", run.BindingID, run.OwnerKey).First(&binding).Error; err != nil {
			return err
		}
		if binding.LatestReceiptID != attempt.InputSnapshotID || binding.SessionID != run.SessionID || binding.ClientInstanceID != run.ClientInstanceID || binding.WorkspaceID != run.WorkspaceID || binding.WorkspaceEpoch != run.WorkspaceEpoch {
			return invalid
		}
		result = &TeamPlannerPreparedIngressWindow{Schema: "team-planner-prepared-ingress-window/v1", Authorization: a, AuthorizationDigest: permit.digest, KeyID: permit.keyID, Signature: permit.signature, HistoricalAuthority: permit.authority, AppliedAt: now, EventSequence: run.EventSequence + 1, validated: true}
		if err := persistTeamRunEventTx(tx, run, teamPlannerPreparedIngressEvent, result); err != nil {
			return err
		}
		run.State, run.NextAction, run.NextCheckAt, run.UpdatedAt = "planning", "planner_repair_prepared", 0, now
		return tx.Save(run).Error
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ReadPreparedIngressWindow verifies the original lineage and appended signed
// event without claiming, renewing authority or changing an expired window.
func (s TeamPlannerService) ReadPreparedIngressWindow(ctx context.Context, owner TeamOwner, runID, attemptID string) (*TeamPlannerPreparedIngressWindow, error) {
	var attempt model.TeamPlannerAttempt
	if err := s.DB.WithContext(ctx).Where("id = ? AND run_id = ? AND owner_key = ?", attemptID, runID, teamScopeKey(owner.UserID, owner.AnswerUserID)).First(&attempt).Error; err != nil {
		return nil, err
	}
	_, policy, err := loadTeamPlannerDeadline(s.DB.WithContext(ctx), attempt)
	if err != nil {
		return nil, err
	}
	if policy == nil {
		return nil, teamPlannerRejectedRecoveryInvalid()
	}
	return readPreparedIngressWindow(s.DB.WithContext(ctx), attempt, *policy)
}
