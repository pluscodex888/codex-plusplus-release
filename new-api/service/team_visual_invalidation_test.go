package service

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// These decisions use actual challenge/display/signature/CAS services. Only
// the image bytes, UI events and provider terminal are synthetic test inputs.
func TestTeamVisualInvalidationRejectAndReplaceSettlesExactGrant(t *testing.T) {
	for _, decision := range []string{"reject", "approve"} {
		for _, outcome := range []string{"complete_known", "billing_unknown"} {
			t.Run(decision+"/"+outcome, func(t *testing.T) {
				f := newVisualExecutionFixture(t)
				o, info := visualWithdrawalRelay(t, f)
				ctx, release := RegisterTeamAuthorizedRoleRelayRequest(t.Context(), o)
				defer release()
				planner, releasePlanner := RegisterTeamRoleRelayRequest(t.Context(), f.f.task.RunID)
				defer releasePlanner()
				before, err := f.f.s.Read(t.Context(), f.f.owner, f.f.task.RunID)
				require.NoError(t, err)
				quota, err := o.Reserve(t.Context(), info)
				require.NoError(t, err)
				o.Billing.BillingStarted()
				require.NoError(t, o.BeginWireSend(t.Context(), "responses", o.Authorization.Request))
				f.visual.request.StateIDs = f.visual.request.StateIDs[:1]
				request, _ := visualDecisionRequest(t, f.visual, decision, "invalidate-"+decision, decision == "approve")
				changed, err := visualDecide(t, f.visual, request)
				require.NoError(t, err)
				_, err = checkTeamVisualRequests(t.Context(), map[string]*TeamRoleRelay{f.f.grant.GrantID: o}, "")
				require.NoError(t, err)
				require.ErrorIs(t, context.Cause(ctx), errTeamVisualGrantRevoked)
				require.NoError(t, planner.Err())
				_, err = f.f.s.AdmitToolOperation(t.Context(), f.f.owner, f.f.grant.GrantID, f.f.grant.Token, "client1", "late-write", "create_file", f.request)
				require.Error(t, err, "old approval cannot issue another operation")
				if outcome == "complete_known" {
					raw := []byte(`{"status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":0,"total_tokens":10}}`)
					o.Billing.observeTeamUsageEnvelope(raw, "provider_usage_envelope")
					o.ObserveResponse(raw) // The response can arrive after invalidation.
					o.Billing.recordBilling(25, nil)
				} else {
					o.Billing.ObserveSurcharge(25, nil)
					o.Billing.ObserveSurcharge(0, errors.New("settlement unavailable"))
				}
				require.NoError(t, o.Finish(t.Context()))
				require.NoError(t, o.Finish(t.Context()))
				invalidated, err := reconcileTeamVisualGrant(t.Context(), f.f.s.DB, f.f.grant.GrantID)
				require.NoError(t, err)
				require.True(t, invalidated)
				var step model.TeamModelStep
				var grant model.TeamGrant
				var task model.TeamTask
				require.NoError(t, f.f.s.DB.First(&step, "id = ?", o.Step.ID).Error)
				require.NoError(t, f.f.s.DB.First(&grant, "id = ?", f.f.grant.GrantID).Error)
				require.NoError(t, f.f.s.DB.First(&task, "id = ?", f.f.task.ID).Error)
				run, err := f.f.s.Read(t.Context(), f.f.owner, f.f.task.RunID)
				require.NoError(t, err)
				require.Equal(t, changed.DecisionID, grant.VisualRevokeDecisionID)
				require.EqualValues(t, 25, step.ActualQuota)
				require.Equal(t, before.SettledQuota+25, run.SettledQuota)
				if outcome == "billing_unknown" {
					require.Equal(t, "unknown", step.State)
					require.Equal(t, "paused", run.State)
					require.False(t, *step.BillingConfirmed)
					require.EqualValues(t, quota-25, step.ReservedQuota)
					require.Zero(t, grant.VisualRevokeClosedAt)
					require.Equal(t, "running", task.State)
				} else {
					require.Equal(t, "discarded", step.State)
					require.Contains(t, string(step.ResponseJSON), `"status":"completed"`)
					require.NotEmpty(t, step.ResponseDigest)
					require.Equal(t, "canceled", task.State)
					require.Positive(t, grant.VisualRevokeClosedAt)
				}
			})
		}
	}
}

func TestTeamVisualInvalidationRollbackAndUnrelatedState(t *testing.T) {
	for _, decision := range []string{"reject", "approve"} {
		t.Run(decision, func(t *testing.T) {
			f := newVisualExecutionFixture(t)
			o, _ := visualWithdrawalRelay(t, f)
			ctx, release := RegisterTeamAuthorizedRoleRelayRequest(t.Context(), o)
			defer release()
			selected := append([]string(nil), f.visual.request.StateIDs...)
			f.visual.request.StateIDs = selected[:1]
			request, _ := visualDecisionRequest(t, f.visual, decision, "rollback-"+decision, decision == "approve")
			callback := "test:visual_invalidation_rollback"
			require.NoError(t, f.f.s.DB.Callback().Create().After("gorm:create").Register(callback, func(tx *gorm.DB) {
				if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "TeamVisualDecisionRecord" {
					tx.AddError(errors.New("injected decision transaction failure"))
				}
			}))
			_, err := visualDecide(t, f.visual, request)
			require.Error(t, err)
			require.NoError(t, f.f.s.DB.Callback().Create().Remove(callback))
			_, err = checkTeamVisualRequests(t.Context(), map[string]*TeamRoleRelay{f.f.grant.GrantID: o}, "")
			require.NoError(t, err)
			require.NoError(t, ctx.Err())
			f.visual.request.StateIDs = selected[1:2]
			other, _ := visualDecisionRequest(t, f.visual, decision, "unrelated-"+decision, decision == "approve")
			_, err = visualDecide(t, f.visual, other)
			require.NoError(t, err)
			invalidated, err := reconcileTeamVisualGrant(t.Context(), f.f.s.DB, f.f.grant.GrantID)
			require.NoError(t, err)
			require.False(t, invalidated)
			require.NoError(t, ctx.Err())
			_, err = f.f.s.AdmitToolOperation(t.Context(), f.f.owner, f.f.grant.GrantID, f.f.grant.Token, "client1", "unrelated-still-authorized", "create_file", f.request)
			require.NoError(t, err)
		})
	}
}

func TestTeamVisualInvalidationEarliestCauseSurvivesLaterApprovalAndRestart(t *testing.T) {
	f := newVisualExecutionFixture(t)
	f.visual.request.StateIDs = f.visual.request.StateIDs[:1]
	request, _ := visualDecisionRequest(t, f.visual, "reject", "first-invalidation", false)
	first, err := visualDecide(t, f.visual, request)
	require.NoError(t, err)
	// No maintenance has pinned a cause yet. A later approval must not change
	// the immutable cause returned to a client holding a pending handoff fact.
	request, _ = visualDecisionRequest(t, f.visual, "approve", "later-approval", true)
	_, err = visualDecide(t, f.visual, request)
	require.NoError(t, err)
	run, err := f.f.s.Read(t.Context(), f.f.owner, f.f.task.RunID)
	require.NoError(t, err)
	cause, err := teamVisualGrantRevocation(f.f.s.DB, *run, f.f.grant.GrantID, false)
	require.NoError(t, err)
	require.Equal(t, first.DecisionID, cause)
	path := filepath.Join(t.TempDir(), "invalidation-restart.db")
	require.NoError(t, f.f.s.DB.Exec("VACUUM INTO ?", path).Error)
	for i := 0; i < 2; i++ {
		db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
		require.NoError(t, err)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		sqlDB.SetMaxOpenConns(1)
		_, err = runTeamVisualRevocationRecovery(t.Context(), db, "")
		require.NoError(t, err)
		var grant model.TeamGrant
		require.NoError(t, db.First(&grant, "id = ?", f.f.grant.GrantID).Error)
		require.Equal(t, first.DecisionID, grant.VisualRevokeDecisionID)
		require.Positive(t, grant.VisualRevokeClosedAt)
		var count int64
		require.NoError(t, db.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", run.ID, "visual.grant_revoked").Count(&count).Error)
		require.EqualValues(t, 1, count)
		require.NoError(t, sqlDB.Close())
	}
}

func TestTeamVisualInvalidationSavedHandoffUsesOriginalCause(t *testing.T) {
	for _, decision := range []string{"reject", "approve"} {
		t.Run(decision, func(t *testing.T) {
			f, candidate, envelope := visualRecoveryCandidate(t, true)
			receipt, err := f.f.contexts.Submit(t.Context(), f.f.owner, encodeTeamContext(t, envelope))
			require.NoError(t, err)
			f.visual.request.StateIDs = f.visual.request.StateIDs[:1]
			request, _ := visualDecisionRequest(t, f.visual, decision, "handoff-invalidate", decision == "approve")
			first, err := visualDecide(t, f.visual, request)
			require.NoError(t, err)
			require.Error(t, f.f.s.AcceptHandoff(t.Context(), f.f.owner, candidate.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
			pending, err := f.f.s.ReadVisualHandoffRecovery(t.Context(), f.f.owner, candidate.RunID, candidate.ID)
			require.NoError(t, err)
			require.Equal(t, first.DecisionID, pending.RevokeDecisionID)
			request, _ = visualDecisionRequest(t, f.visual, "approve", "handoff-later-approval", true)
			_, err = visualDecide(t, f.visual, request)
			require.NoError(t, err)
			got, err := f.f.s.RecoverVisualHandoff(t.Context(), f.f.owner, candidate.RunID, candidate.ID, visualRecoveryRequest(candidate, receipt.SnapshotID))
			require.NoError(t, err)
			require.Equal(t, first.DecisionID, got.RevokeDecisionID)
			require.Equal(t, teamVisualHandoffCommitted, got.Disposition)
			require.False(t, got.SemanticAccepted)
			require.False(t, got.MayExecute)
			require.False(t, got.QuiescencePending)
			_, err = f.f.s.ReplanForOpenGaps(t.Context(), f.f.owner, candidate.RunID)
			require.NoError(t, err)
			require.NoError(t, f.f.s.ReconcileQuiescence(t.Context(), f.f.owner, candidate.RunID, "client1"))
			run, err := f.f.s.Read(t.Context(), f.f.owner, candidate.RunID)
			require.NoError(t, err)
			require.Equal(t, "planning", run.State)
			got, err = f.f.s.RecoverVisualHandoff(t.Context(), f.f.owner, candidate.RunID, candidate.ID, visualRecoveryRequest(candidate, receipt.SnapshotID))
			require.NoError(t, err)
			require.True(t, got.Replayed)
			require.Equal(t, first.DecisionID, got.RevokeDecisionID)
		})
	}
}

func TestTeamVisualInvalidationReplacementOnlyAuthorizesNewGrant(t *testing.T) {
	f := newVisualExecutionFixture(t)
	request, _ := visualDecisionRequest(t, f.visual, "approve", "replace-old-approval", true)
	_, err := visualDecide(t, f.visual, request)
	require.NoError(t, err)
	invalidated, err := reconcileTeamVisualGrant(t.Context(), f.f.s.DB, f.f.grant.GrantID)
	require.NoError(t, err)
	require.True(t, invalidated)
	_, err = f.f.s.ReplanForOpenGaps(t.Context(), f.f.owner, f.f.task.RunID)
	require.NoError(t, err)
	require.NoError(t, f.f.s.ReconcileQuiescence(t.Context(), f.f.owner, f.f.task.RunID, "client1"))
	run, err := f.f.s.Read(t.Context(), f.f.owner, f.f.task.RunID)
	require.NoError(t, err)
	var gap model.TeamGap
	require.NoError(t, f.f.s.DB.Where("run_id = ? AND state = ?", run.ID, "open").First(&gap).Error)
	plan := contextOutputPlan(t, run.InputSnapshotID, "create_file")
	plan.Tasks[0].ContextOutputs = nil
	plan.Tasks[0].AllowedTools = []string{"create_file", "read_file"}
	plan.Tasks[0].WritePaths = []string{"web/checkout"}
	plan.Tasks[0].VisualDesignRefs = f.f.bundle.VisualDesignRefs
	plan.DeferredGapIDs = []string{gap.ID}
	plan.ComplexityAssessment = complexityAssessment(teamComplexityRoutine)
	plan.ComplexityAssessment.EvidenceRefs = []string{"context:" + run.InputSnapshotID}
	candidate, err := f.f.s.ProposePlan(t.Context(), f.f.owner, run.ID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.f.s, f.f.contexts, f.f.owner, candidate)
	var task model.TeamTask
	require.NoError(t, f.f.s.DB.Where("run_id = ? AND task_key = ? AND plan_version = ?", run.ID, "code", candidate.RunVersion).First(&task).Error)
	_, err = f.f.s.PrepareRoleBundleFromPlan(t.Context(), f.f.owner, run.ID, task.ID, "replacement-approved-write", time.Now().Unix()+600)
	require.NoError(t, err)
	grant, err := f.f.s.IssueGrant(t.Context(), f.f.owner, run.ID, task.ID, "client1")
	require.NoError(t, err)
	invalidated, err = reconcileTeamVisualGrant(t.Context(), f.f.s.DB, grant.GrantID)
	require.NoError(t, err)
	require.False(t, invalidated)
	_, err = f.f.s.AdmitToolOperation(t.Context(), f.f.owner, f.f.grant.GrantID, f.f.grant.Token, "client1", "old-grant-still-denied", "create_file", f.request)
	require.Error(t, err)
	_, err = f.f.s.AdmitToolOperation(t.Context(), f.f.owner, grant.GrantID, grant.Token, "client1", "new-grant-authorized", "create_file", f.request)
	require.NoError(t, err)
}

// More than 32 later, unrelated decisions must not hide this state's actual
// invalidation. The DB filters exact JSON state membership before LIMIT.
func TestTeamVisualInvalidationSkipsLongUnrelatedHistory(t *testing.T) {
	f := newVisualExecutionFixture(t)
	selected := append([]string(nil), f.visual.request.StateIDs...)
	f.visual.request.StateIDs = selected[1:2]
	for i := 0; i < 33; i++ {
		request, _ := visualDecisionRequest(t, f.visual, "reject", fmt.Sprintf("unrelated-history-%d", i), false)
		_, err := visualDecide(t, f.visual, request)
		require.NoError(t, err)
	}
	invalidated, err := reconcileTeamVisualGrant(t.Context(), f.f.s.DB, f.f.grant.GrantID)
	require.NoError(t, err)
	require.False(t, invalidated)
	f.visual.request.StateIDs = selected[:1]
	request, _ := visualDecisionRequest(t, f.visual, "reject", "after-unrelated-history", false)
	first, err := visualDecide(t, f.visual, request)
	require.NoError(t, err)
	invalidated, err = reconcileTeamVisualGrant(t.Context(), f.f.s.DB, f.f.grant.GrantID)
	require.NoError(t, err)
	require.True(t, invalidated)
	var grant model.TeamGrant
	require.NoError(t, f.f.s.DB.First(&grant, "id = ?", f.f.grant.GrantID).Error)
	require.Equal(t, first.DecisionID, grant.VisualRevokeDecisionID)
}
