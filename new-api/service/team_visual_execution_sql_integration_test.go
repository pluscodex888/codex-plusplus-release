package service

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTeamVisualExecutionDefaultFixtureIgnoresSQLVariables(t *testing.T) {
	t.Setenv("TEAM_VISUAL_EXECUTION_SQL_DSN", "not-a-database-must-not-be-opened")
	t.Setenv("TEAM_VISUAL_EXECUTION_SQL_ACK", "CREATE_DROP_ISOLATED_DATABASES")
	s, _, _ := teamContextFixture(t)
	require.Equal(t, "sqlite", s.DB.Dialector.Name())
}

func TestTeamVisualExecutionSQLIntegration(t *testing.T) {
	enableTeamIsolatedSQLFixtures(t, "visual-execution")
	for _, test := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"begin_and_readback", TestTeamVisualExecutionActualACKApproveGrantBeginAndRecovery},
		{"revoke_before_begin", TestTeamVisualExecutionRevokeBeforeBeginAndUnrelatedState},
		{"concurrent_begin", testTeamVisualSQLConcurrentBegin},
		{"concurrent_recovery", testTeamVisualSQLConcurrentRecovery},
		{"commit_only_and_scoped", TestTeamVisualWithdrawalCommitOnlyAndExactGrant},
		{"settlement", TestTeamVisualWithdrawalConfirmedAndUnknownSettlement},
		{"old_revoke_new_approval", TestTeamVisualWithdrawalOldNoticeDoesNotCancelNewApprovalGrant},
		{"late_role_handoff", TestTeamVisualExecutionWithdrawalFencesRoleAndHandoffAdoption},
		{"handoff_recovery", testTeamVisualSQLHandoffRecovery},
	} {
		t.Run(test.name, test.run)
	}
}

func testTeamVisualSQLHandoffRecovery(t *testing.T) {
	t.Run("saved_fact_and_assistant", TestTeamVisualHandoffRecoverySavedFactReplansWithoutAcceptance)
	t.Run("concurrent_lost_ack", func(t *testing.T) {
		f, candidate, envelope := visualRecoveryCandidate(t, false)
		receipt, err := f.f.contexts.Submit(t.Context(), f.f.owner, encodeTeamContext(t, envelope))
		require.NoError(t, err)
		withdrawRecoveryCandidate(t, f)
		request := visualRecoveryRequest(candidate, receipt.SnapshotID)
		responses := make(chan *dto.TeamVisualHandoffRecoveryResponse, 2)
		errors := raceTeamVisualSQLCurrentReads(t, f.f.s.DB, func(ctx context.Context, db *gorm.DB) error {
			result, err := (TeamRunService{DB: db}).RecoverVisualHandoff(ctx, f.f.owner, candidate.RunID, candidate.ID, request)
			if err == nil {
				responses <- result
			}
			return err
		})
		for _, err := range errors {
			require.NoError(t, err)
		}
		first, second := <-responses, <-responses
		require.NotEqual(t, first.Replayed, second.Replayed)
		for _, got := range []*dto.TeamVisualHandoffRecoveryResponse{first, second} {
			require.Equal(t, candidate.ID, got.CandidateID)
			require.Equal(t, receipt.SnapshotID, got.ContextReceiptID)
			require.Equal(t, teamVisualHandoffCommitted, got.Disposition)
			require.False(t, got.SemanticAccepted)
			require.False(t, got.MayExecute)
		}
		cfg := visualCandidateSQLConfig(t, f.f.s.DB)
		pool, err := f.f.s.DB.DB()
		require.NoError(t, err)
		require.NoError(t, pool.Close())
		db := openTeamImageSelfSQLConnection(t, cfg)
		s := TeamRunService{DB: db}
		got, err := s.ReadVisualHandoffRecovery(t.Context(), f.f.owner, candidate.RunID, candidate.ID)
		require.NoError(t, err)
		require.Equal(t, receipt.SnapshotID, got.ContextReceiptID)
		for _, kind := range []string{"handoff.withdrawn_local_committed", "visual.grant_quiescent"} {
			var count int64
			require.NoError(t, db.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", candidate.RunID, kind).Count(&count).Error)
			require.EqualValues(t, 1, count, "one durable fact across RR workers and reopened pool")
		}
		var count int64
		require.NoError(t, db.Model(&model.TeamSemanticAcceptance{}).Where("run_id = ?", candidate.RunID).Count(&count).Error)
		require.Zero(t, count)
	})
}

// Both real MySQL transactions must establish a consistent read before either
// takes a run lock. This protects against a race hidden by SQLite serialization.
func raceTeamVisualSQLCurrentReads(t *testing.T, first *gorm.DB, work func(context.Context, *gorm.DB) error) []error {
	t.Helper()
	dbs := []*gorm.DB{first, openTeamImageSelfSQLConnection(t, visualCandidateSQLConfig(t, first))}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	arrived, release := make(chan struct{}, 2), make(chan struct{})
	var workers sync.WaitGroup
	t.Cleanup(func() { cancel(); workers.Wait() })
	ids := make([]uint64, 2)
	for i, db := range dbs {
		require.NoError(t, db.Raw("SELECT CONNECTION_ID()").Scan(&ids[i]).Error)
		var isolation string
		require.NoError(t, db.Raw("SELECT @@transaction_isolation").Scan(&isolation).Error)
		require.Equal(t, "REPEATABLE-READ", strings.ToUpper(isolation))
		t.Logf("visual execution connection=%d isolation=%s", ids[i], isolation)
		once := new(atomic.Bool)
		require.NoError(t, db.Callback().Query().After("gorm:query").Register("test_visual_execution_rr_barrier", func(tx *gorm.DB) {
			_, transaction := tx.Statement.ConnPool.(gorm.TxCommitter)
			_, locking := tx.Statement.Clauses["FOR"]
			if !transaction || locking || tx.Statement.Schema == nil || tx.Statement.Schema.Name != "TeamRun" || !once.CompareAndSwap(false, true) {
				return
			}
			arrived <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				tx.AddError(ctx.Err())
			}
		}))
	}
	require.NotEqual(t, ids[0], ids[1])
	out := make(chan error, 2)
	for _, db := range dbs {
		workers.Add(1)
		go func(db *gorm.DB) { defer workers.Done(); out <- work(ctx, db) }(db)
	}
	for range dbs {
		select {
		case <-arrived:
		case <-ctx.Done():
			require.NoError(t, ctx.Err(), "both real transactions must reach the consistent-read barrier")
		}
	}
	close(release)
	errors := make([]error, 0, 2)
	for range dbs {
		select {
		case err := <-out:
			errors = append(errors, err)
		case <-ctx.Done():
			require.NoError(t, ctx.Err())
		}
	}
	workers.Wait()
	for _, db := range dbs {
		require.NoError(t, db.Callback().Query().Remove("test_visual_execution_rr_barrier"))
	}
	t.Log("both independent RR transactions passed the consistent-read barrier; no retry or isolation downgrade")
	return errors
}

func testTeamVisualSQLConcurrentBegin(t *testing.T) {
	f := newVisualExecutionFixture(t)
	op, err := f.f.s.AdmitToolOperation(t.Context(), f.f.owner, f.f.grant.GrantID, f.f.grant.Token, "client1", "sql-begin", "create_file", f.request)
	require.NoError(t, err)
	r := dto.TeamToolOperationBeginRequest{OperationID: op.ID, GrantID: op.GrantID, GrantToken: f.f.grant.Token, ClientInstanceID: "client1", RequestDigest: op.RequestDigest, BindingDigest: op.VisualBindingDigest}
	permissions := make(chan *dto.TeamToolOperationBeginResponse, 2)
	errors := raceTeamVisualSQLCurrentReads(t, f.f.s.DB, func(ctx context.Context, db *gorm.DB) error {
		value, err := (TeamRunService{DB: db}).BeginToolOperation(ctx, f.f.owner, op.RunID, r)
		if err == nil {
			permissions <- value
		}
		return err
	})
	successes := 0
	for _, err := range errors {
		if err == nil {
			successes++
		} else {
			requireTeamContextError(t, err, "team_operation_already_begun")
		}
	}
	require.Equal(t, 1, successes)
	permission := <-permissions
	require.True(t, permission.MayExecute)
	var count int64
	require.NoError(t, f.f.s.DB.Model(&model.TeamToolOperationStart{}).Where("operation_id = ?", op.ID).Count(&count).Error)
	require.EqualValues(t, 1, count)
	cfg := visualCandidateSQLConfig(t, f.f.s.DB)
	pool, err := f.f.s.DB.DB()
	require.NoError(t, err)
	require.NoError(t, pool.Close())
	reader := TeamRunService{DB: openTeamImageSelfSQLConnection(t, cfg)}
	got, err := reader.ReadToolOperationStart(t.Context(), f.f.owner, op.RunID, op.ID)
	require.NoError(t, err)
	require.Equal(t, permission.StartID, got.StartID)
	require.False(t, got.MayExecute, "reopened connection reads a fact, not another execution permission")
}

func testTeamVisualSQLConcurrentRecovery(t *testing.T) {
	f := newVisualExecutionFixture(t)
	request := visualDesignJSON(t, map[string]any{"model": f.f.task.Model, "reasoning": map[string]string{"effort": f.f.task.ReasoningEffort}, "input": "unsent"})
	step, err := f.f.s.ReserveModelStep(t.Context(), f.f.owner, f.f.grant.GrantID, f.f.grant.Token, "client1", "sql-unclaimed", request, 75)
	require.NoError(t, err)
	before, err := f.f.s.Read(t.Context(), f.f.owner, f.f.task.RunID)
	require.NoError(t, err)
	_, err = visualRevoke(t, f.visual, visualRevokeRequest(t, f.visual, f.decision, f.visual.request.StateIDs[:1], "sql-withdraw", f.decision.CurrentScopeVersion))
	require.NoError(t, err)
	errors := raceTeamVisualSQLCurrentReads(t, f.f.s.DB, func(ctx context.Context, db *gorm.DB) error {
		_, err := reconcileTeamVisualGrant(ctx, db, f.f.grant.GrantID)
		return err
	})
	for _, err := range errors {
		require.NoError(t, err)
	}
	cfg := visualCandidateSQLConfig(t, f.f.s.DB)
	pool, err := f.f.s.DB.DB()
	require.NoError(t, err)
	require.NoError(t, pool.Close())
	db := openTeamImageSelfSQLConnection(t, cfg)
	var got model.TeamModelStep
	require.NoError(t, db.First(&got, "id = ?", step.ID).Error)
	require.Equal(t, "canceled", got.State)
	require.Zero(t, got.ReservedQuota)
	var run model.TeamRun
	require.NoError(t, db.First(&run, "id = ?", before.ID).Error)
	require.Equal(t, before.ReservedQuota-75, run.ReservedQuota)
	require.Equal(t, before.SettledQuota, run.SettledQuota)
	for _, kind := range []string{"visual.grant_revoked", "visual.grant_quiescent"} {
		var count int64
		require.NoError(t, db.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", run.ID, kind).Count(&count).Error)
		require.EqualValues(t, 1, count, "durable event emitted once across two RR workers")
	}
	s := TeamRunService{DB: db}
	transition, err := s.ReplanForOpenGaps(t.Context(), f.f.owner, run.ID)
	require.NoError(t, err)
	require.Equal(t, "gap_replan", transition.Reason)
	require.NoError(t, s.ReconcileQuiescence(t.Context(), f.f.owner, run.ID, "client1"))
	after, err := s.Read(t.Context(), f.f.owner, run.ID)
	require.NoError(t, err)
	require.Equal(t, "planning", after.State)
}
