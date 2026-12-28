package service

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func ingressRepairPermit(t *testing.T, s TeamPlannerService, auth TeamPlannerIngressRepairAuthorization) (*TeamPlannerIngressRepairPermit, ingressTestKeys, ed25519.PrivateKey) {
	t.Helper()
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	keys := ingressTestKeys{a: TeamPlannerIngressRejectionAuthority{PublicKey: pub, OwnerKey: auth.OwnerKey, RunID: auth.Recovery.RunID, AttemptID: auth.AttemptID, AllowedProofDigest: auth.ProofDigest, AllowedClaimsDigest: ingressDigest(t, auth), NotBefore: auth.Recovery.IssuedAt - 1, ExpiresAt: auth.Recovery.ExpiresAt}}
	raw, err := common.Marshal(auth)
	require.NoError(t, err)
	permit, err := s.VerifyIngressRepairAuthorization(context.Background(), keys, "maintenance-fixture-only", auth, ed25519.Sign(private, append([]byte(TeamPlannerIngressRepairAuthorizationSchema+"\x00"), raw...)))
	require.NoError(t, err)
	return permit, keys, private
}

func reconciledIngressRepairFixture(t *testing.T) (TeamPlannerService, contextOutputFixture, *model.TeamPlannerAttempt, *model.TeamPlannerAttempt, *TeamPlannerValidatedIngressRejection, TeamPlannerIngressRepairAuthorization, *TeamPlannerIngressRepairPermit) {
	t.Helper()
	s, f, parent, recovery := expiredRejectedContinuationFixture(t)
	ctx := context.Background()
	old, _, err := s.ResumeExpiredRejectedPlanner(ctx, f.owner, recovery)
	require.NoError(t, err)
	prior, err := readTeamPlannerRejectedRecovery(s.DB, *old)
	require.NoError(t, err)
	claimed, err := s.Claim(ctx, old)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.Reserve(ctx, *old, 500))
	require.NoError(t, s.BeginSend(ctx, *old, "responses", strings.Repeat("a", 64)))
	require.NoError(t, s.DB.First(old, "id = ?", old.ID).Error)
	require.NoError(t, s.Finish(ctx, *old, nil, false, true, 0))
	var step model.TeamModelStep
	var run model.TeamRun
	var finished model.TeamRunEvent
	require.NoError(t, s.DB.First(&step, "id = ?", old.ID).Error)
	require.NoError(t, s.DB.First(&run, "id = ?", old.RunID).Error)
	require.NoError(t, s.DB.Where("run_id = ? AND kind = ?", old.RunID, "planner.finished").Order("sequence desc").First(&finished).Error)
	sha := strings.Repeat("b", 64)
	realNow := time.Now().Unix()
	c := TeamPlannerIngressRejectionClaims{Schema: TeamPlannerIngressRejectionSchema, ProofDigest: sha, RunID: old.RunID, AttemptID: old.ID, OwnerKey: old.OwnerKey, ClaimID: old.ClaimID, RunVersion: old.RunVersion, WorkerEpoch: old.WorkerEpoch, RequestDigest: old.RequestDigest, WireDigest: old.WireDigest, WireProtocol: old.WireProtocol,
		AttemptSnapshotDigest: ingressDigest(t, old), StepSnapshotDigest: ingressDigest(t, step), StepBeforeBillingConfirmed: step.BillingConfirmed, StepBeforeUpdatedAt: step.UpdatedAt, FinishedSequence: finished.Sequence, FinishedPayloadDigest: TeamBytesDigest([]byte(finished.Payload)), StartedModelSteps: run.StartedModelSteps, RunReservedQuota: run.ReservedQuota, StepReservedQuota: step.ReservedQuota, SettledQuota: run.SettledQuota, SentAt: step.SentAt, ObservedAt: realNow, ClosedAt: realNow, OwnerExited: true, LiveAuthorityRevoked: true, ClosureDigest: sha, BridgeLedgerDigest: sha, LocalIntentDigest: sha, ConsumedIntents: 7, BridgeSent: true,
		Receiver: TeamPlannerIngressReceiverProof{CanonicalPlannerWireDigest: old.WireDigest, PlannerRequestFileSHA: sha, ProofTemplateBodySHA: sha, ProofStepID: old.ID, ProofRunID: old.RunID, ProofBindingDigest: sha, BridgeRequestID: "bridge-ingress-repair", BridgeWireSHA: sha, NewAPIIngressSHA: sha, NewAPIRequestID: "RID-ingress-repair", NewAPIUpstreamSHA: sha, CPAIngressSHA: sha, CPADownstreamSHA: sha, NewAPIResponseSHA: sha, BridgeResponseSHA: sha, BridgeHTTPStatus: 409, ArchiveDigest: sha, RuntimeDigest: sha, ReceiverSource: strings.Repeat("c", 40), ReceiverBinarySHA: sha, Branch: "poolExecution/typed-billing-context-required", Code: "pool_billing_context_required", HTTPStatus: 409, ProviderNotExecuted: true},
		Billing:  TeamPlannerIngressBillingProof{LocalOutcome: "known_zero_provider_execution", WalletRequestID: "RID-ingress-repair", WalletDebitedQuota: 700, WalletRefundedQuota: 700, WalletReceiptDigest: sha, TokenAdjustment: "unproven"}}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	keys := ingressTestKeys{a: TeamPlannerIngressRejectionAuthority{PublicKey: pub, OwnerKey: old.OwnerKey, RunID: old.RunID, AttemptID: old.ID, AllowedProofDigest: c.ProofDigest, AllowedClaimsDigest: ingressDigest(t, c), NotBefore: realNow - 1, ExpiresAt: realNow + 300}}
	r, err := s.ReconcileIngressRejection(ctx, ingressSigned(t, c, keys, priv))
	require.NoError(t, err)
	p, err := s.ReadReconciledIngressRejection(ctx, f.owner, old.RunID, old.ID, r.ReceiptSequence, keys)
	require.NoError(t, err)
	require.True(t, p.Validated())
	require.NoError(t, s.DB.First(&run, "id = ?", old.RunID).Error)
	now := old.CreatedAt + 361
	s.now = func() time.Time { return time.Unix(now, 0) }
	recovery.RecoveryID = "ingress-successor-distinct-authorization"
	recovery.ClosedAt, recovery.IssuedAt, recovery.ExpiresAt = c.ClosedAt, now, now+60
	recovery.ClosureDigest, recovery.LedgerDigest = c.ClosureDigest, c.BridgeLedgerDigest
	recovery.ScopeDigest, err = TeamPlannerPreparedExpiryScopeDigest(run)
	require.NoError(t, err)
	auth := TeamPlannerIngressRepairAuthorization{Schema: TeamPlannerIngressRepairAuthorizationSchema, OwnerKey: old.OwnerKey, AttemptID: old.ID, Recovery: recovery, FixSourceCommit: strings.Repeat("d", 40), FixEvidenceDigest: sha, PriorAuthorizationDigest: prior.AuthorizationDigest, ProofDigest: c.ProofDigest, ClaimsDigest: p.ClaimsDigest, ObservedPayloadDigest: p.ObservedPayloadDigest, ReconciledPayloadDigest: p.ReconciledPayloadDigest}
	permit, _, _ := ingressRepairPermit(t, s, auth)
	return s, f, parent, old, p, auth, permit
}

func ingressRepairHistory(t *testing.T, s TeamPlannerService, runID string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, table := range []string{"team_tasks", "team_grants", "team_tool_operations", "team_handoff_candidates", "team_dispatch_records", "team_role_submissions", "team_role_bundle_records", "team_context_continuations"} {
		var rows []map[string]any
		require.NoError(t, s.DB.Table(table).Where("run_id = ?", runID).Order("id").Find(&rows).Error)
		b, err := common.Marshal(rows)
		require.NoError(t, err)
		out[table] = string(b)
	}
	return out
}

func TestTeamPlannerIngressRepairPreservesAndReconnects(t *testing.T) {
	s, f, parent, old, p, auth, permit := reconciledIngressRepairFixture(t)
	ctx := context.Background()
	before, err := f.s.Read(ctx, f.owner, old.RunID)
	require.NoError(t, err)
	var oldStep model.TeamModelStep
	require.NoError(t, s.DB.First(&oldStep, "id = ?", old.ID).Error)
	history := ingressRepairHistory(t, s, old.RunID)
	next, step, err := s.ResumeReconciledIngressRepair(ctx, f.owner, p, permit)
	require.NoError(t, err)
	assert.Equal(t, "prepared", step.State)
	assert.Equal(t, teamPlannerIngressRepairPrefix+old.ID, next.IdempotencyKey)
	assert.Equal(t, parent.ID, next.ParentAttemptID)
	assert.Equal(t, 1, next.RepairGeneration)
	assert.Empty(t, next.ClaimID)
	assert.Empty(t, next.WireDigest)
	assert.Zero(t, next.AttemptDeadlineAt)
	after, err := f.s.Read(ctx, f.owner, old.RunID)
	require.NoError(t, err)
	assert.Equal(t, "planning", after.State)
	assert.Equal(t, before.EventSequence+3, after.EventSequence)
	assert.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
	assert.Equal(t, before.SettledQuota, after.SettledQuota)
	assert.Equal(t, before.ReservedQuota, after.ReservedQuota)
	assert.Equal(t, before.MaxModelSteps, after.MaxModelSteps)
	assert.Equal(t, before.MaxCostQuota, after.MaxCostQuota)
	var savedOld model.TeamPlannerAttempt
	var savedStep model.TeamModelStep
	require.NoError(t, s.DB.First(&savedOld, "id = ?", old.ID).Error)
	require.NoError(t, s.DB.First(&savedStep, "id = ?", old.ID).Error)
	assert.Equal(t, *old, savedOld)
	assert.Equal(t, oldStep, savedStep)
	assert.Equal(t, history, ingressRepairHistory(t, s, old.RunID))
	again, _, err := s.ResumeReconciledIngressRepair(ctx, f.owner, p, permit)
	require.NoError(t, err)
	assert.Equal(t, next.ID, again.ID)
	selected, _, err := s.PrepareForControl(ctx, f.owner, parent.RunID, parent.IdempotencyKey)
	require.NoError(t, err)
	assert.Equal(t, next.ID, selected.ID)
	_, _, err = s.ExecutionDeadlines(ctx, *old)
	requireTeamContextError(t, err, "team_planner_claim_lost")
	claimed, err := s.Claim(ctx, old)
	requireTeamContextError(t, err, "team_planner_claim_lost")
	assert.False(t, claimed)
	// The committed birth survives both original-key and new-permit expiry;
	// reconnecting only reads history, with no resolver or reauthorization.
	restarted := TeamPlannerService{DB: s.DB, now: func() time.Time { return time.Unix(auth.Recovery.ExpiresAt+1, 0) }}
	selected, _, err = restarted.PrepareForControl(ctx, f.owner, parent.RunID, parent.IdempotencyKey)
	require.NoError(t, err)
	assert.Equal(t, next.ID, selected.ID)
	claimed, err = restarted.Claim(ctx, selected)
	require.NoError(t, err)
	assert.True(t, claimed)
	root, execution, err := restarted.ExecutionDeadlines(ctx, *selected)
	require.NoError(t, err)
	assert.Equal(t, next.CreatedAt+360, root.Unix())
	assert.Equal(t, selected.AttemptStartedAt+180, execution.Unix())
	// Fix/authority changes cannot be used to create a second sibling.
	changed := auth
	changed.FixSourceCommit = strings.Repeat("e", 40)
	other, _, _ := ingressRepairPermit(t, s, changed)
	_, _, err = s.ResumeReconciledIngressRepair(ctx, f.owner, p, other)
	require.Error(t, err)
}

func TestTeamPlannerIngressRepairRejectsUnsafeRecovery(t *testing.T) {
	for _, name := range []string{"unsealed-proof", "changed-proof", "unsealed-permit", "changed-permit", "owner", "cancel", "pause-event", "epoch", "input", "workspace", "active-claim", "unknown", "unbilled", "cost", "reserved", "budget", "additional-budget", "other-active", "source-event", "parent-response", "current-turn", "expired", "authority-expired"} {
		t.Run(name, func(t *testing.T) {
			s, f, parent, old, p, _, permit := reconciledIngressRepairFixture(t)
			owner := f.owner
			switch name {
			case "unsealed-proof":
				p = &TeamPlannerValidatedIngressRejection{Claims: p.Claims}
			case "changed-proof":
				p.Claims.ConsumedIntents++
			case "unsealed-permit":
				permit = &TeamPlannerIngressRepairPermit{}
			case "changed-permit":
				permit.authorization.FixSourceCommit = strings.Repeat("f", 40)
			case "owner":
				owner.UserID++
			case "cancel":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", old.RunID).Update("state", "cancelled").Error)
			case "pause-event":
				var run model.TeamRun
				require.NoError(t, s.DB.First(&run, "id = ?", old.RunID).Error)
				require.NoError(t, persistTeamRunEventTx(s.DB, &run, "run.paused", map[string]any{"reason": "user"}))
			case "epoch":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", old.RunID).Update("worker_epoch", old.WorkerEpoch+1).Error)
			case "input":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", old.RunID).Update("input_snapshot_id", "changed").Error)
			case "workspace":
				require.NoError(t, s.DB.Model(&model.TeamWorkspaceBinding{}).Where("id = (SELECT binding_id FROM team_runs WHERE id = ?)", old.RunID).Update("workspace_epoch", "changed").Error)
			case "active-claim":
				now := old.ClaimExpiresAt - 1
				s.now = func() time.Time { return time.Unix(now, 0) }
			case "unknown":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", old.ID).Update("state", "unknown").Error)
			case "unbilled":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", old.ID).Update("billing_confirmed", false).Error)
			case "cost":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", old.ID).Update("actual_quota", 1).Error)
			case "reserved":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", old.RunID).Update("reserved_quota", 1).Error)
			case "budget":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", old.RunID).Update("max_model_steps", 1).Error)
			case "additional-budget":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", old.RunID).Update("max_additional_requests", 1).Error)
			case "other-active":
				require.NoError(t, s.DB.Create(&model.TeamModelStep{ID: common.GetUUID(), RunID: old.RunID, IdempotencyKey: "other", State: "unknown"}).Error)
			case "source-event":
				require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND sequence = ?", old.RunID, p.ObservedSequence).Update("payload", `{}`).Error)
			case "parent-response":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", parent.ID).Update("response_digest", strings.Repeat("f", 64)).Error)
			case "current-turn":
				require.NoError(t, s.DB.Model(&model.TeamRunTurn{}).Where("id = ?", old.TurnID).Update("input_json", `"changed"`).Error)
			case "expired":
				s.now = func() time.Time { return time.Unix(permit.authorization.Recovery.ExpiresAt, 0) }
			case "authority-expired":
				permit.authority.ExpiresAt = s.plannerNow().Unix()
			}
			before, err := f.s.Read(context.Background(), f.owner, old.RunID)
			require.NoError(t, err)
			_, _, err = s.ResumeReconciledIngressRepair(context.Background(), owner, p, permit)
			require.Error(t, err)
			after, err := f.s.Read(context.Background(), f.owner, old.RunID)
			require.NoError(t, err)
			assert.Equal(t, before, after)
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("run_id = ? AND idempotency_key = ?", old.RunID, teamPlannerIngressRepairPrefix+old.ID).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestTeamPlannerIngressRepairRejectsChangedBirthAndCancellationReplay(t *testing.T) {
	for _, name := range []string{"fix", "signature", "original-ingress", "cancel-after-birth"} {
		t.Run(name, func(t *testing.T) {
			s, f, parent, old, p, _, permit := reconciledIngressRepairFixture(t)
			_, _, err := s.ResumeReconciledIngressRepair(context.Background(), f.owner, p, permit)
			require.NoError(t, err)
			if name == "cancel-after-birth" {
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", old.RunID).Update("state", "cancelled").Error)
				_, _, err = s.ResumeReconciledIngressRepair(context.Background(), f.owner, p, permit)
				require.Error(t, err)
				return
			}
			if name == "original-ingress" {
				require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND sequence = ?", old.RunID, p.ObservedSequence).Update("payload", `{}`).Error)
			} else {
				var event model.TeamRunEvent
				require.NoError(t, s.DB.Where("run_id = ? AND kind = ?", old.RunID, "planner.ingress_repair_recovered").First(&event).Error)
				var birth teamPlannerIngressRepairBirth
				require.NoError(t, common.Unmarshal([]byte(event.Payload), &birth))
				if name == "fix" {
					birth.Authorization.FixEvidenceDigest = strings.Repeat("f", 64)
				} else {
					birth.Signature = "invalid"
				}
				b, e := common.Marshal(birth)
				require.NoError(t, e)
				require.NoError(t, s.DB.Model(&event).Update("payload", string(b)).Error)
			}
			_, _, err = s.PrepareForControl(context.Background(), f.owner, parent.RunID, parent.IdempotencyKey)
			require.Error(t, err)
		})
	}
}

func TestTeamPlannerIngressRepairAuthorizationRequiresNewScopedSignature(t *testing.T) {
	s, _, _, _, _, auth, _ := reconciledIngressRepairFixture(t)
	_, keys, private := ingressRepairPermit(t, s, auth)
	raw, err := common.Marshal(auth)
	require.NoError(t, err)
	signature := ed25519.Sign(private, append([]byte(TeamPlannerIngressRepairAuthorizationSchema+"\x00"), raw...))
	for _, name := range []string{"scope-owner", "scope-run", "scope-attempt", "proof-pin", "claims-pin", "expired-key", "future-key", "wrong-key", "unknown-key", "wrong-domain"} {
		t.Run(name, func(t *testing.T) {
			k := keys
			sig := signature
			switch name {
			case "scope-owner":
				k.a.OwnerKey = "another-owner"
			case "scope-run":
				k.a.RunID = "another-run"
			case "scope-attempt":
				k.a.AttemptID = "another-attempt"
			case "proof-pin":
				k.a.AllowedProofDigest = strings.Repeat("f", 64)
			case "claims-pin":
				k.a.AllowedClaimsDigest = strings.Repeat("f", 64)
			case "expired-key":
				k.a.ExpiresAt = s.plannerNow().Unix()
			case "future-key":
				k.a.NotBefore = s.plannerNow().Unix() + 1
			case "wrong-key":
				pub, _, e := ed25519.GenerateKey(rand.Reader)
				require.NoError(t, e)
				k.a.PublicKey = pub
			case "unknown-key":
				k.err = errors.New("revoked maintenance key")
			case "wrong-domain":
				sig = ed25519.Sign(private, append([]byte(TeamPlannerIngressRejectionSchema+"\x00"), raw...))
			}
			_, err := s.VerifyIngressRepairAuthorization(context.Background(), k, "maintenance-fixture-only", auth, sig)
			require.Error(t, err)
		})
	}
	for _, name := range []string{"commit-not-hex", "commit-length", "missing-fix-proof", "missing-prior", "schema", "future-issued", "expired-authorization"} {
		t.Run(name, func(t *testing.T) {
			a := auth
			k := keys
			switch name {
			case "commit-not-hex":
				a.FixSourceCommit = strings.Repeat("z", 40)
			case "commit-length":
				a.FixSourceCommit = "4c269"
			case "missing-fix-proof":
				a.FixEvidenceDigest = ""
			case "missing-prior":
				a.PriorAuthorizationDigest = ""
			case "schema":
				a.Schema = "untrusted-json"
			case "future-issued":
				a.Recovery.IssuedAt = s.plannerNow().Unix() + 1
			case "expired-authorization":
				a.Recovery.ExpiresAt = s.plannerNow().Unix()
			}
			b, e := common.Marshal(a)
			require.NoError(t, e)
			k.a.AllowedClaimsDigest = TeamBytesDigest(b)
			_, err := s.VerifyIngressRepairAuthorization(context.Background(), k, "maintenance-fixture-only", a, ed25519.Sign(private, append([]byte(TeamPlannerIngressRepairAuthorizationSchema+"\x00"), b...)))
			require.Error(t, err)
		})
	}
	_, err = s.VerifyIngressRepairAuthorization(context.Background(), nil, "maintenance-fixture-only", auth, signature)
	require.Error(t, err)
}

func TestTeamPlannerIngressRepairPreparationRollsBackAtomically(t *testing.T) {
	s, f, _, old, p, _, permit := reconciledIngressRepairFixture(t)
	before, err := f.s.Read(context.Background(), f.owner, old.RunID)
	require.NoError(t, err)
	var beforeEvents []model.TeamRunEvent
	require.NoError(t, s.DB.Where("run_id = ?", old.RunID).Order("sequence asc").Find(&beforeEvents).Error)
	require.NoError(t, s.DB.Callback().Create().Before("gorm:create").Register("ingress-repair-fail-auth-event", func(db *gorm.DB) {
		if e, ok := db.Statement.Dest.(*model.TeamRunEvent); ok && e.Kind == "planner.rejected_recovery_authorized" {
			db.AddError(errors.New("fixture failure after birth before recovery authorization"))
		}
	}))
	t.Cleanup(func() { s.DB.Callback().Create().Remove("ingress-repair-fail-auth-event") })
	_, _, err = s.ResumeReconciledIngressRepair(context.Background(), f.owner, p, permit)
	require.Error(t, err)
	after, err := f.s.Read(context.Background(), f.owner, old.RunID)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	var afterEvents []model.TeamRunEvent
	require.NoError(t, s.DB.Where("run_id = ?", old.RunID).Order("sequence asc").Find(&afterEvents).Error)
	assert.Equal(t, beforeEvents, afterEvents)
	var nextCount int64
	require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("idempotency_key = ?", teamPlannerIngressRepairPrefix+old.ID).Count(&nextCount).Error)
	assert.Zero(t, nextCount)
}
