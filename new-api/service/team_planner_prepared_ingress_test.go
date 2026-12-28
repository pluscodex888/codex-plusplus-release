package service

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type preparedIngressKeys struct {
	authority TeamPlannerIngressRejectionAuthority
	err       error
}

func (k *preparedIngressKeys) ResolveIngressRejectionKey(_ context.Context, id string) (TeamPlannerIngressRejectionAuthority, error) {
	if id != "fresh-prepared-ingress-key" {
		return TeamPlannerIngressRejectionAuthority{}, errors.New("wrong key")
	}
	return k.authority, k.err
}

func preparedIngressDigest(t *testing.T, v any) string {
	t.Helper()
	b, err := common.Marshal(v)
	require.NoError(t, err)
	d, err := TeamJSONDigest(b)
	require.NoError(t, err)
	return d
}

func preparedIngressFixture(t *testing.T) (TeamPlannerService, contextOutputFixture, model.TeamPlannerAttempt, model.TeamModelStep, TeamPlannerPreparedIngressAuthorization) {
	t.Helper()
	s, f, _, _, proof, _, oldPermit := reconciledIngressRepairFixture(t)
	child, step, err := s.ResumeReconciledIngressRepair(t.Context(), f.owner, proof, oldPermit)
	require.NoError(t, err)
	run, err := f.s.Read(t.Context(), f.owner, child.RunID)
	require.NoError(t, err)
	scope, err := TeamPlannerPreparedExpiryScopeDigest(*run)
	require.NoError(t, err)
	now := child.CreatedAt + 361
	s.now = func() time.Time { return time.Unix(now, 0) }
	d := strings.Repeat("d", 64)
	e := TeamPlannerPreparedExpiryEvidence{Schema: "team-planner-prepared-expiry-evidence/v1", Source: "verified_closed_execution", ClosureDigest: d, LedgerDigest: d, SnapshotDigest: d, AuthorityDigest: d, AttemptDigest: preparedIngressDigest(t, child), ScopeDigest: scope, ClosedAt: now - 1, OwnerExited: true, AuthorityRevoked: true, LedgerClosed: true, NeverReserved: true, NeverSent: true, LedgerRequestsBefore: 7, LedgerRequestsAfter: 7}
	a := TeamPlannerPreparedIngressAuthorization{Schema: TeamPlannerPreparedIngressAuthorizationSchema, RecoveryID: "same-prepared-child-once", OwnerKey: run.OwnerKey, RunID: run.ID, AttemptID: child.ID, RequestDigest: child.RequestDigest, StepDigest: preparedIngressDigest(t, step), BirthAuthorizationDigest: oldPermit.digest, ExpectedEventSequence: run.EventSequence, IssuedAt: now, ExpiresAt: now + 360, Evidence: e}
	return s, f, *child, *step, a
}

func preparedIngressPermit(t *testing.T, s TeamPlannerService, a TeamPlannerPreparedIngressAuthorization) (*TeamPlannerPreparedIngressPermit, *preparedIngressKeys) {
	t.Helper()
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	b, err := common.Marshal(a)
	require.NoError(t, err)
	k := &preparedIngressKeys{authority: TeamPlannerIngressRejectionAuthority{PublicKey: pub, OwnerKey: a.OwnerKey, RunID: a.RunID, AttemptID: a.AttemptID, AllowedProofDigest: a.Evidence.ClosureDigest, AllowedClaimsDigest: TeamBytesDigest(b), NotBefore: a.IssuedAt - 1, ExpiresAt: a.ExpiresAt}}
	p, err := s.VerifyPreparedIngressAuthorization(t.Context(), k, "fresh-prepared-ingress-key", a, ed25519.Sign(private, append([]byte(TeamPlannerPreparedIngressAuthorizationSchema+"\x00"), b...)))
	require.NoError(t, err)
	return p, k
}

func TestTeamPlannerPreparedIngressWindowPreservesSameChild(t *testing.T) {
	s, f, child, step, a := preparedIngressFixture(t)
	permit, _ := preparedIngressPermit(t, s, a)
	before, err := f.s.Read(t.Context(), f.owner, child.RunID)
	require.NoError(t, err)
	var originalEvents []model.TeamRunEvent
	require.NoError(t, s.DB.Where("run_id = ?", child.RunID).Order("sequence").Find(&originalEvents).Error)
	history := ingressRepairHistory(t, s, child.RunID)
	w, err := s.ReauthorizePreparedIngressRepair(t.Context(), f.owner, permit)
	require.NoError(t, err)
	require.True(t, w.Validated())
	assert.Equal(t, a.ExpectedEventSequence+1, w.EventSequence)
	again, err := s.ReauthorizePreparedIngressRepair(t.Context(), f.owner, permit)
	require.NoError(t, err)
	assert.Equal(t, w, again)
	var saved model.TeamPlannerAttempt
	var savedStep model.TeamModelStep
	require.NoError(t, s.DB.First(&saved, "id = ?", child.ID).Error)
	require.NoError(t, s.DB.First(&savedStep, "id = ?", child.ID).Error)
	assert.Equal(t, child, saved)
	assert.Equal(t, step, savedStep)
	assert.Equal(t, history, ingressRepairHistory(t, s, child.RunID))
	after, err := f.s.Read(t.Context(), f.owner, child.RunID)
	require.NoError(t, err)
	assert.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
	assert.Equal(t, before.SettledQuota, after.SettledQuota)
	assert.Equal(t, before.ReservedQuota, after.ReservedQuota)
	assert.Equal(t, before.MaxModelSteps, after.MaxModelSteps)
	assert.Equal(t, before.MaxCostQuota, after.MaxCostQuota)
	var events []model.TeamRunEvent
	require.NoError(t, s.DB.Where("run_id = ?", child.RunID).Order("sequence").Find(&events).Error)
	require.Len(t, events, len(originalEvents)+1)
	assert.Equal(t, originalEvents, events[:len(originalEvents)])
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("run_id = ? AND idempotency_key = ?", child.RunID, child.IdempotencyKey).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	claimed, err := s.Claim(t.Context(), &saved)
	require.NoError(t, err)
	require.True(t, claimed)
	root, attempt, err := s.ExecutionDeadlines(t.Context(), saved)
	require.NoError(t, err)
	assert.Equal(t, a.ExpiresAt, root.Unix())
	assert.Equal(t, a.IssuedAt+180, attempt.Unix())
	frozen, err := teamPlannerRequestDeadline(saved.RequestJSON)
	require.NoError(t, err)
	assert.Equal(t, child.CreatedAt+360, frozen.HardDeadlineAt)
	restarted := TeamPlannerService{DB: s.DB, now: s.now}
	read, err := restarted.ReadPreparedIngressWindow(t.Context(), f.owner, child.RunID, child.ID)
	require.NoError(t, err)
	assert.True(t, read.Validated())
	assert.Equal(t, w.AuthorizationDigest, read.AuthorizationDigest)
	changed := a
	changed.RecoveryID = "cannot-slide-same-child"
	other, _ := preparedIngressPermit(t, s, changed)
	_, err = s.ReauthorizePreparedIngressRepair(t.Context(), f.owner, other)
	require.Error(t, err)
}

func TestTeamPlannerPreparedIngressWindowRejectsUnsafeState(t *testing.T) {
	for _, name := range []string{"claim", "claim-expiry", "attempt-started", "wire", "reserved", "sent", "unknown", "billing", "sequence", "response", "cancel", "pause", "run-version", "input", "budget", "additional-budget", "cost", "scope-counter", "event", "birth", "step-digest", "other-active", "binding"} {
		t.Run(name, func(t *testing.T) {
			s, f, child, _, a := preparedIngressFixture(t)
			permit, _ := preparedIngressPermit(t, s, a)
			var err error
			switch name {
			case "claim":
				err = s.DB.Model(&child).Update("claim_id", "claimed-once").Error
			case "claim-expiry":
				err = s.DB.Model(&child).Update("claim_expires_at", 1).Error
			case "attempt-started":
				err = s.DB.Model(&child).Updates(map[string]any{"attempt_started_at": child.CreatedAt + 1, "attempt_deadline_at": child.CreatedAt + 181}).Error
			case "wire":
				err = s.DB.Model(&child).Update("wire_digest", strings.Repeat("a", 64)).Error
			case "reserved", "sent", "unknown":
				err = s.DB.Model(&model.TeamModelStep{}).Where("id = ?", child.ID).Update("state", name).Error
			case "billing":
				err = s.DB.Model(&model.TeamModelStep{}).Where("id = ?", child.ID).Update("billing_confirmed", false).Error
			case "sequence":
				err = s.DB.Model(&model.TeamModelStep{}).Where("id = ?", child.ID).Update("sequence", 10).Error
			case "response":
				err = s.DB.Model(&model.TeamModelStep{}).Where("id = ?", child.ID).Update("response_digest", strings.Repeat("a", 64)).Error
			case "cancel":
				err = s.DB.Model(&model.TeamRun{}).Where("id = ?", child.RunID).Update("state", "cancelled").Error
			case "pause":
				err = s.DB.Model(&model.TeamRun{}).Where("id = ?", child.RunID).Updates(map[string]any{"state": "paused", "next_action": "user_paused"}).Error
			case "run-version":
				err = s.DB.Model(&model.TeamRun{}).Where("id = ?", child.RunID).Update("version", child.RunVersion+1).Error
			case "input":
				err = s.DB.Model(&model.TeamRun{}).Where("id = ?", child.RunID).Update("input_snapshot_id", "changed").Error
			case "budget":
				err = s.DB.Model(&model.TeamRun{}).Where("id = ?", child.RunID).Update("max_model_steps", 1).Error
			case "additional-budget":
				err = s.DB.Model(&model.TeamRun{}).Where("id = ?", child.RunID).Update("max_additional_requests", 1).Error
			case "cost":
				err = s.DB.Model(&model.TeamRun{}).Where("id = ?", child.RunID).Update("max_cost_quota", 1).Error
			case "scope-counter":
				err = s.DB.Model(&model.TeamRun{}).Where("id = ?", child.RunID).Update("settled_quota", gorm.Expr("settled_quota + 1")).Error
			case "event":
				err = s.DB.Model(&model.TeamRun{}).Where("id = ?", child.RunID).Update("event_sequence", a.ExpectedEventSequence+1).Error
			case "birth":
				err = s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", child.RunID, "planner.ingress_repair_recovered").Update("payload", "{}").Error
			case "step-digest":
				err = s.DB.Model(&model.TeamModelStep{}).Where("id = ?", child.ID).Update("updated_at", a.Evidence.ClosedAt-1).Error
			case "other-active":
				err = s.DB.Create(&model.TeamModelStep{ID: "other-active", RunID: child.RunID, IdempotencyKey: "other-active", State: "unknown"}).Error
			case "binding":
				err = s.DB.Model(&model.TeamWorkspaceBinding{}).Where("owner_key = ?", child.OwnerKey).Update("workspace_epoch", "changed").Error
			}
			require.NoError(t, err)
			_, err = s.ReauthorizePreparedIngressRepair(t.Context(), f.owner, permit)
			require.Error(t, err)
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", child.RunID, teamPlannerPreparedIngressEvent).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestTeamPlannerPreparedIngressWindowSignatureAndBounds(t *testing.T) {
	s, f, child, _, a := preparedIngressFixture(t)
	permit, keys := preparedIngressPermit(t, s, a)
	for _, name := range []string{"signature", "revoked-key", "owner-exit", "authority-revoked", "ledger-open", "sent", "reserved", "ledger-growth", "old-snapshot", "missing-digest", "short-window", "expired", "future", "old-birth"} {
		t.Run(name, func(t *testing.T) {
			changed := *permit
			changed.authorization = a
			k := *keys
			changed.resolver = &k
			switch name {
			case "signature":
				changed.signature = strings.Repeat("A", 88)
			case "revoked-key":
				k.err = errors.New("revoked")
			case "owner-exit":
				changed.authorization.Evidence.OwnerExited = false
			case "authority-revoked":
				changed.authorization.Evidence.AuthorityRevoked = false
			case "ledger-open":
				changed.authorization.Evidence.LedgerClosed = false
			case "sent":
				changed.authorization.Evidence.NeverSent = false
			case "reserved":
				changed.authorization.Evidence.NeverReserved = false
			case "ledger-growth":
				changed.authorization.Evidence.LedgerRequestsAfter++
			case "old-snapshot":
				changed.authorization.Evidence.AttemptDigest = strings.Repeat("b", 64)
			case "missing-digest":
				changed.authorization.StepDigest = ""
			case "short-window":
				changed.authorization.ExpiresAt = a.IssuedAt + 179
			case "expired":
				changed.authorization.ExpiresAt = a.IssuedAt
			case "future":
				changed.authorization.IssuedAt++
			case "old-birth":
				changed.authorization.BirthAuthorizationDigest = strings.Repeat("b", 64)
			}
			_, err := s.ReauthorizePreparedIngressRepair(t.Context(), f.owner, &changed)
			require.Error(t, err)
		})
	}
	// A correctly signed but insufficient remaining full attempt still rejects.
	s.now = func() time.Time { return time.Unix(a.ExpiresAt-179, 0) }
	_, err := s.ReauthorizePreparedIngressRepair(t.Context(), f.owner, permit)
	require.Error(t, err)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", child.RunID, teamPlannerPreparedIngressEvent).Count(&count).Error)
	assert.Zero(t, count)
}

func TestTeamPlannerPreparedIngressWindowConcurrentIdempotencyAndRollback(t *testing.T) {
	s, f, child, _, a := preparedIngressFixture(t)
	permit, _ := preparedIngressPermit(t, s, a)
	sql, err := s.DB.DB()
	require.NoError(t, err)
	sql.SetMaxOpenConns(1)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.ReauthorizePreparedIngressRepair(context.Background(), f.owner, permit)
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	for err := range results {
		require.NoError(t, err)
	}
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", child.RunID, teamPlannerPreparedIngressEvent).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	t.Run("rollback", func(t *testing.T) {
		s, f, child, _, a := preparedIngressFixture(t)
		permit, _ := preparedIngressPermit(t, s, a)
		require.NoError(t, s.DB.Callback().Create().Before("gorm:create").Register("fail-prepared-ingress-event", func(db *gorm.DB) {
			if e, ok := db.Statement.Dest.(*model.TeamRunEvent); ok && e.Kind == teamPlannerPreparedIngressEvent {
				db.AddError(errors.New("injected event failure"))
			}
		}))
		t.Cleanup(func() { s.DB.Callback().Create().Remove("fail-prepared-ingress-event") })
		_, err := s.ReauthorizePreparedIngressRepair(t.Context(), f.owner, permit)
		require.Error(t, err)
		run, err := f.s.Read(t.Context(), f.owner, child.RunID)
		require.NoError(t, err)
		assert.Equal(t, a.ExpectedEventSequence, run.EventSequence)
		var saved model.TeamPlannerAttempt
		require.NoError(t, s.DB.First(&saved, "id = ?", child.ID).Error)
		assert.Equal(t, child, saved)
	})
}
