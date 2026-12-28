package service

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func visualWithdrawalRelay(t *testing.T, f visualExecutionFixture) (*TeamRoleRelay, *relaycommon.RelayInfo) {
	t.Helper()
	meta := TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: f.f.task.RunID, TaskID: f.f.task.ID, GrantID: f.f.grant.GrantID, GrantToken: f.f.grant.Token, ClientInstanceID: "client1", ModelStepIdempotencyKey: "visual-withdrawal-step", BundleDigest: f.f.grant.BundleDigest}
	body := visualDesignJSON(t, map[string]any{"model": f.f.task.Model, "input": "Implement the approved visual state"})
	a, err := f.f.s.AuthorizeRoleRelay(t.Context(), f.f.owner, meta, body)
	require.NoError(t, err)
	o := &TeamRoleRelay{Service: f.f.s, Authorization: a}
	info := &relaycommon.RelayInfo{UserId: a.Owner.UserID, AnswerUserID: a.Owner.AnswerUserID, OriginModelName: a.Task.Model, ReasoningEffort: a.Task.ReasoningEffort, PriceData: types.PriceData{UsePrice: true, ModelPrice: 0.001, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
	return o, info
}

func TestTeamVisualWithdrawalCommitOnlyAndExactGrant(t *testing.T) {
	f := newVisualExecutionFixture(t)
	o, _ := visualWithdrawalRelay(t, f)
	ctx, release := RegisterTeamAuthorizedRoleRelayRequest(t.Context(), o)
	defer release()
	planner, releasePlanner := RegisterTeamRoleRelayRequest(t.Context(), f.f.task.RunID)
	defer releasePlanner()
	revoke := visualRevokeRequest(t, f.visual, f.decision, f.visual.request.StateIDs[:1], "durable-withdraw", f.decision.CurrentScopeVersion)
	callback := "test:visual_withdraw_rollback"
	require.NoError(t, f.f.s.DB.Callback().Create().After("gorm:create").Register(callback, func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && tx.Statement.Schema.Name == "TeamVisualDecisionRecord" {
			tx.AddError(errors.New("injected commit failure"))
		}
	}))
	_, err := visualRevoke(t, f.visual, revoke)
	require.Error(t, err)
	require.NoError(t, f.f.s.DB.Callback().Create().Remove(callback))
	_, err = checkTeamVisualRequests(t.Context(), map[string]*TeamRoleRelay{f.f.grant.GrantID: o}, "")
	require.NoError(t, err)
	require.NoError(t, ctx.Err(), "rolled-back decision must not cancel")
	var revokeCount int64
	require.NoError(t, f.f.s.DB.Model(&model.TeamVisualDecisionRecord{}).Where("decision = ?", "revoke").Count(&revokeCount).Error)
	require.Zero(t, revokeCount)
	_, err = visualRevoke(t, f.visual, revoke)
	require.NoError(t, err)
	_, err = visualRevoke(t, f.visual, revoke)
	require.NoError(t, err)
	_, err = checkTeamVisualRequests(t.Context(), map[string]*TeamRoleRelay{f.f.grant.GrantID: o}, "")
	require.NoError(t, err)
	require.ErrorIs(t, context.Cause(ctx), errTeamVisualGrantRevoked)
	require.NoError(t, planner.Err(), "partial revoke cannot cancel the run planner")
	for i := 0; i < 2; i++ {
		revoked, err := reconcileTeamVisualGrant(t.Context(), f.f.s.DB, f.f.grant.GrantID)
		require.NoError(t, err)
		require.True(t, revoked)
	}
	var events int64
	require.NoError(t, f.f.s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", f.f.task.RunID, "visual.grant_revoked").Count(&events).Error)
	require.EqualValues(t, 1, events)
	run, err := f.f.s.Read(t.Context(), f.f.owner, f.f.task.RunID)
	require.NoError(t, err)
	require.Equal(t, "running", run.State)
}

func TestTeamVisualWithdrawalUnrelatedStateAndOrdinaryDisconnect(t *testing.T) {
	f := newVisualExecutionFixture(t)
	o, info := visualWithdrawalRelay(t, f)
	ctx, release := RegisterTeamAuthorizedRoleRelayRequest(t.Context(), o)
	defer release()
	_, err := o.Reserve(t.Context(), info)
	require.NoError(t, err)
	revoke := visualRevokeRequest(t, f.visual, f.decision, f.visual.request.StateIDs[1:2], "unrelated-withdraw", f.decision.CurrentScopeVersion)
	_, err = visualRevoke(t, f.visual, revoke)
	require.NoError(t, err)
	_, err = checkTeamVisualRequests(t.Context(), map[string]*TeamRoleRelay{f.f.grant.GrantID: o}, "")
	require.NoError(t, err)
	require.NoError(t, ctx.Err())
	revoked, err := reconcileTeamVisualGrant(t.Context(), f.f.s.DB, f.f.grant.GrantID)
	require.NoError(t, err)
	require.False(t, revoked)
	require.NoError(t, o.BeginWireSend(t.Context(), "responses", o.Authorization.Request))
	release() // ordinary local disconnect cannot masquerade as visual withdrawal.
	o.Billing.recordBilling(0, nil)
	require.NoError(t, o.Finish(t.Context()))
	var step model.TeamModelStep
	require.NoError(t, f.f.s.DB.First(&step, "id = ?", o.Step.ID).Error)
	require.Equal(t, "unknown", step.State)
	run, err := f.f.s.Read(t.Context(), f.f.owner, f.f.task.RunID)
	require.NoError(t, err)
	require.Equal(t, "paused", run.State)
}

func TestTeamVisualWithdrawalConfirmedAndUnknownSettlement(t *testing.T) {
	for _, mode := range []string{"unsent_known", "sent_known", "complete_known", "billing_unknown", "over_budget"} {
		t.Run(mode, func(t *testing.T) {
			f := newVisualExecutionFixture(t)
			o, info := visualWithdrawalRelay(t, f)
			ctx, release := RegisterTeamAuthorizedRoleRelayRequest(t.Context(), o)
			defer release()
			before, err := f.f.s.Read(t.Context(), f.f.owner, f.f.task.RunID)
			require.NoError(t, err)
			quota, err := o.Reserve(t.Context(), info)
			require.NoError(t, err)
			o.Billing.BillingStarted()
			if mode != "unsent_known" {
				require.NoError(t, o.BeginWireSend(t.Context(), "responses", o.Authorization.Request))
			}
			if mode == "complete_known" {
				raw := []byte(`{"status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":0,"total_tokens":10}}`)
				o.Billing.observeTeamUsageEnvelope(raw, "provider_usage_envelope")
				o.ObserveResponse(raw)
			}
			if mode == "over_budget" {
				require.NoError(t, f.f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.f.task.RunID).Update("max_cost_quota", before.SettledQuota+10).Error)
			}
			revoke := visualRevokeRequest(t, f.visual, f.decision, f.visual.request.StateIDs[:1], "cancel-"+mode, f.decision.CurrentScopeVersion)
			_, err = visualRevoke(t, f.visual, revoke)
			require.NoError(t, err)
			revoked, err := reconcileTeamVisualGrant(t.Context(), f.f.s.DB, f.f.grant.GrantID)
			require.NoError(t, err)
			require.True(t, revoked)
			require.ErrorIs(t, context.Cause(ctx), errTeamVisualGrantRevoked)
			middle, err := f.f.s.Read(t.Context(), f.f.owner, f.f.task.RunID)
			require.NoError(t, err)
			require.EqualValues(t, quota, middle.ReservedQuota-before.ReservedQuota, "claimed preconsume cannot be refunded by revoke")
			if mode == "billing_unknown" {
				o.Billing.ObserveSurcharge(25, nil)
				o.Billing.ObserveSurcharge(0, errors.New("settlement unavailable"))
			} else {
				o.Billing.recordBilling(25, nil)
			}
			require.NoError(t, o.Finish(t.Context()))
			require.NoError(t, o.Finish(t.Context()))
			var step model.TeamModelStep
			require.NoError(t, f.f.s.DB.First(&step, "id = ?", o.Step.ID).Error)
			run, err := f.f.s.Read(t.Context(), f.f.owner, f.f.task.RunID)
			require.NoError(t, err)
			require.EqualValues(t, 25, step.ActualQuota)
			require.Equal(t, before.SettledQuota+25, run.SettledQuota)
			switch mode {
			case "billing_unknown":
				require.Equal(t, "unknown", step.State)
				require.False(t, *step.BillingConfirmed)
				require.EqualValues(t, quota-25, step.ReservedQuota)
				require.Equal(t, "paused", run.State)
			case "complete_known":
				require.Equal(t, "discarded", step.State)
				require.Contains(t, string(step.ResponseJSON), `"status":"completed"`)
				require.NotEmpty(t, step.ResponseDigest)
				require.NotNil(t, step.UsageJSON)
				require.Equal(t, "running", run.State)
			default:
				require.Equal(t, "canceled", step.State)
				require.Empty(t, step.ResponseJSON)
				require.Zero(t, step.ReservedQuota)
				if mode == "over_budget" {
					require.Equal(t, "paused", run.State)
				} else {
					require.Equal(t, "running", run.State)
				}
			}
			var task model.TeamTask
			require.NoError(t, f.f.s.DB.First(&task, "id = ?", f.f.task.ID).Error)
			var grant model.TeamGrant
			require.NoError(t, f.f.s.DB.First(&grant, "id = ?", f.f.grant.GrantID).Error)
			if mode == "billing_unknown" {
				require.Equal(t, "running", task.State)
				require.Zero(t, grant.VisualRevokeClosedAt)
			} else {
				require.Equal(t, "canceled", task.State)
				require.Positive(t, grant.VisualRevokeClosedAt)
			}
		})
	}
}

func TestTeamVisualWithdrawalRestartRecoveryKeepsOtherAccounting(t *testing.T) {
	f := newVisualExecutionFixture(t)
	request := visualDesignJSON(t, map[string]any{"model": f.f.task.Model, "reasoning": map[string]string{"effort": f.f.task.ReasoningEffort}, "input": "unsent test"})
	step, err := f.f.s.ReserveModelStep(t.Context(), f.f.owner, f.f.grant.GrantID, f.f.grant.Token, "client1", "unclaimed-recovery", request, 75)
	require.NoError(t, err)
	before, err := f.f.s.Read(t.Context(), f.f.owner, f.f.task.RunID)
	require.NoError(t, err)
	revoke := visualRevokeRequest(t, f.visual, f.decision, f.visual.request.StateIDs[:1], "restart-withdraw", f.decision.CurrentScopeVersion)
	_, err = visualRevoke(t, f.visual, revoke)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "withdrawal-restart.db")
	require.NoError(t, f.f.s.DB.Exec("VACUUM INTO ?", path).Error)
	for i := 0; i < 2; i++ {
		db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
		require.NoError(t, err)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		sqlDB.SetMaxOpenConns(1)
		result, err := runTeamVisualRevocationRecovery(t.Context(), db, "")
		require.NoError(t, err)
		if i == 0 {
			require.Equal(t, 1, result.Revoked)
		} else {
			require.Zero(t, result.Revoked)
		}
		var got model.TeamModelStep
		require.NoError(t, db.First(&got, "id = ?", step.ID).Error)
		require.Equal(t, "canceled", got.State)
		require.Zero(t, got.ReservedQuota)
		var run model.TeamRun
		require.NoError(t, db.First(&run, "id = ?", f.f.task.RunID).Error)
		require.Equal(t, before.SettledQuota, run.SettledQuota)
		require.Equal(t, before.ReservedQuota-75, run.ReservedQuota)
		require.Equal(t, before.State, run.State)
		var events int64
		require.NoError(t, db.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", run.ID, "visual.grant_revoked").Count(&events).Error)
		require.EqualValues(t, 1, events)
		if i == 1 {
			s := TeamRunService{DB: db}
			gaps, err := s.OpenGapProjection(t.Context(), f.f.owner, run.ID)
			require.NoError(t, err)
			require.Len(t, gaps, 1)
			require.Equal(t, model.TeamRoleAssistant, gaps[0]["resolution_owner"])
			transition, err := s.ReplanForOpenGaps(t.Context(), f.f.owner, run.ID)
			require.NoError(t, err)
			require.Equal(t, "gap_replan", transition.Reason)
			require.NoError(t, s.ReconcileQuiescence(t.Context(), f.f.owner, run.ID, "client1"))
			after, err := s.Read(t.Context(), f.f.owner, run.ID)
			require.NoError(t, err)
			require.Equal(t, "planning", after.State)
		}
		require.NoError(t, sqlDB.Close())
	}
}

func TestTeamVisualWithdrawalRecoverySkipsOrdinaryGrants(t *testing.T) {
	f := newVisualExecutionFixture(t)
	// Pagination pressure only: these ordinary grants have no visual binding
	// and must not consume the protected recovery batch or touch their ledgers.
	rows := make([]model.TeamGrant, 129)
	for i := range rows {
		rows[i] = model.TeamGrant{ID: fmt.Sprintf("%032d", i), TokenHash: TeamBytesDigest([]byte(fmt.Sprint(i))), RunID: "ordinary-fixture-run", State: "active"}
	}
	require.NoError(t, f.f.s.DB.Create(&rows).Error)
	revoke := visualRevokeRequest(t, f.visual, f.decision, f.visual.request.StateIDs[:1], "not-diluted", f.decision.CurrentScopeVersion)
	_, err := visualRevoke(t, f.visual, revoke)
	require.NoError(t, err)
	result, err := runTeamVisualRevocationRecovery(t.Context(), f.f.s.DB, "")
	require.NoError(t, err)
	require.Equal(t, 1, result.Scanned)
	require.Equal(t, 1, result.Revoked)
	var count int64
	require.NoError(t, f.f.s.DB.Model(&model.TeamGrant{}).Where("run_id = ? AND state = ?", "ordinary-fixture-run", "active").Count(&count).Error)
	require.EqualValues(t, 129, count)
}

func TestTeamVisualWithdrawalOldNoticeDoesNotCancelNewApprovalGrant(t *testing.T) {
	f := newVisualExecutionFixture(t)
	revoke := visualRevokeRequest(t, f.visual, f.decision, f.visual.request.StateIDs[:1], "old-approval-withdraw", f.decision.CurrentScopeVersion)
	_, err := visualRevoke(t, f.visual, revoke)
	require.NoError(t, err)
	_, err = reconcileTeamVisualGrant(t.Context(), f.f.s.DB, f.f.grant.GrantID)
	require.NoError(t, err)
	approval, _ := visualDecisionRequest(t, f.visual, "approve", "new-approval-after-revoke", true)
	newDecision, err := visualDecide(t, f.visual, approval)
	require.NoError(t, err)
	require.NotEqual(t, f.decision.DecisionID, newDecision.DecisionID)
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
	_, err = f.f.s.PrepareRoleBundleFromPlan(t.Context(), f.f.owner, run.ID, task.ID, "new-approved-write", time.Now().Unix()+600)
	require.NoError(t, err)
	grant, err := f.f.s.IssueGrant(t.Context(), f.f.owner, run.ID, task.ID, "client1")
	require.NoError(t, err)
	newRevoked, err := reconcileTeamVisualGrant(t.Context(), f.f.s.DB, grant.GrantID)
	require.NoError(t, err)
	require.False(t, newRevoked)
	oldRevoked, err := reconcileTeamVisualGrant(t.Context(), f.f.s.DB, f.f.grant.GrantID)
	require.NoError(t, err)
	require.True(t, oldRevoked)
	op, err := f.f.s.AdmitToolOperation(t.Context(), f.f.owner, grant.GrantID, grant.Token, "client1", "new-approval-create", "create_file", f.request)
	require.NoError(t, err)
	started, err := f.f.s.BeginToolOperation(t.Context(), f.f.owner, run.ID, dto.TeamToolOperationBeginRequest{OperationID: op.ID, GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", RequestDigest: op.RequestDigest, BindingDigest: op.VisualBindingDigest})
	require.NoError(t, err)
	require.True(t, started.MayExecute)
}

func TestTeamVisualWithdrawalDoesNotCloseTaskWithReplacementGrant(t *testing.T) {
	f := newVisualExecutionFixture(t)
	var original model.TeamGrant
	require.NoError(t, f.f.s.DB.First(&original, "id = ?", f.f.grant.GrantID).Error)
	// Explicit concurrent replacement-state boundary, not a claim that Issue
	// permits two simultaneous writers. A stale notice cannot close either.
	replacement := original
	replacement.ID = common.GetUUID()
	replacement.TokenHash = TeamBytesDigest([]byte("replacement-token"))
	require.NoError(t, f.f.s.DB.Create(&replacement).Error)
	revoke := visualRevokeRequest(t, f.visual, f.decision, f.visual.request.StateIDs[:1], "replacement-guard", f.decision.CurrentScopeVersion)
	_, err := visualRevoke(t, f.visual, revoke)
	require.NoError(t, err)
	_, err = reconcileTeamVisualGrant(t.Context(), f.f.s.DB, original.ID)
	require.NoError(t, err)
	var task model.TeamTask
	require.NoError(t, f.f.s.DB.First(&task, "id = ?", original.TaskID).Error)
	require.Equal(t, "running", task.State)
	require.NoError(t, f.f.s.DB.First(&replacement, "id = ?", replacement.ID).Error)
	require.Equal(t, "active", replacement.State)
	require.NoError(t, f.f.s.DB.First(&original, "id = ?", original.ID).Error)
	require.Equal(t, "revoked", original.State)
	require.Zero(t, original.VisualRevokeClosedAt)
}

func TestTeamVisualWithdrawalRecoveryDefersBadGrantWithoutStarvingQueue(t *testing.T) {
	f := newVisualExecutionFixture(t)
	// A corrupt/orphan durable identity is intentionally not repaired or
	// interpreted as success. It must not hide later valid withdrawal work.
	bad := model.TeamGrant{ID: strings.Repeat("0", 32), RunID: "missing-run", TaskID: "missing-task", TokenHash: TeamBytesDigest([]byte("orphan-token")), State: "active", VisualBindingDigest: strings.Repeat("f", 64)}
	require.NoError(t, f.f.s.DB.Create(&bad).Error)
	revoke := visualRevokeRequest(t, f.visual, f.decision, f.visual.request.StateIDs[:1], "after-bad-grant", f.decision.CurrentScopeVersion)
	_, err := visualRevoke(t, f.visual, revoke)
	require.NoError(t, err)
	result, err := runTeamVisualRevocationRecovery(t.Context(), f.f.s.DB, "")
	require.Error(t, err)
	require.Equal(t, 2, result.Scanned)
	require.Equal(t, 1, result.Revoked)
	require.Equal(t, []string{bad.ID}, result.DeferredGrantIDs)
	require.Empty(t, result.AfterGrantID)
	var task model.TeamTask
	require.NoError(t, f.f.s.DB.First(&task, "id = ?", f.f.task.ID).Error)
	require.Equal(t, "canceled", task.State)
	result, err = runTeamVisualRevocationRecovery(t.Context(), f.f.s.DB, result.AfterGrantID)
	require.Error(t, err)
	require.Equal(t, 1, result.Scanned)
	require.Zero(t, result.Revoked)
	require.Equal(t, []string{bad.ID}, result.DeferredGrantIDs)
	require.NoError(t, f.f.s.DB.First(&bad, "id = ?", bad.ID).Error)
	require.Equal(t, "active", bad.State)
	require.Empty(t, bad.VisualRevokeDecisionID)
	require.Zero(t, bad.VisualRevokeClosedAt)
}

func TestTeamVisualWithdrawalKeepsProposedHandoffPending(t *testing.T) {
	f := newVisualExecutionFixture(t)
	op, err := f.f.s.AdmitToolOperation(t.Context(), f.f.owner, f.f.grant.GrantID, f.f.grant.Token, "client1", "pending-handoff-write", "create_file", f.request)
	require.NoError(t, err)
	_, err = f.f.s.BeginToolOperation(t.Context(), f.f.owner, op.RunID, dto.TeamToolOperationBeginRequest{OperationID: op.ID, GrantID: op.GrantID, GrantToken: f.f.grant.Token, ClientInstanceID: "client1", RequestDigest: op.RequestDigest, BindingDigest: op.VisualBindingDigest})
	require.NoError(t, err)
	digest := TeamBytesDigest([]byte("fixture"))
	output := visualDesignJSON(t, map[string]any{"creation": map[string]any{"path": "web/checkout/button.txt", "kind": "file", "created": true, "sha256": digest, "bytes": len("fixture")}})
	require.NoError(t, f.f.s.RecordToolResult(t.Context(), f.f.owner, op.ID, "client1", output, "completed"))
	require.NoError(t, f.f.s.DB.First(op, "id = ?", op.ID).Error)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.f.task.ID, RoleKey: f.f.task.RoleKey, ContractVersion: f.f.bundle.Contract.ContractVersion, InputSnapshotID: f.f.bundle.InputSnapshotID, ActivityKind: f.f.bundle.ActivityKind, Outcome: "delivered", Summary: "Actual started fixture write; pending local handoff", Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + op.ID + ":web/checkout/button.txt", Digest: digest, Status: "draft", AcceptanceIDs: []string{"spec-draft"}}}, Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}, NextRecipient: model.TeamRoleRegressionTesting}
	raw := visualDesignJSON(t, result)
	step := teamCompletedJSONStep(t, f.f.s, f.f.owner, f.f.grant, "pending-handoff-model", raw)
	require.NoError(t, f.f.s.DB.First(step, "id = ?", step.ID).Error)
	candidate, err := f.f.s.SubmitRoleResult(t.Context(), f.f.owner, op.RunID, TeamRoleSubmitRequest{GrantID: op.GrantID, GrantToken: f.f.grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	revoke := visualRevokeRequest(t, f.visual, f.decision, f.visual.request.StateIDs[:1], "handoff-pending-withdraw", f.decision.CurrentScopeVersion)
	_, err = visualRevoke(t, f.visual, revoke)
	require.NoError(t, err)
	revoked, err := reconcileTeamVisualGrant(t.Context(), f.f.s.DB, op.GrantID)
	require.NoError(t, err)
	require.True(t, revoked)
	var grant model.TeamGrant
	require.NoError(t, f.f.s.DB.First(&grant, "id = ?", op.GrantID).Error)
	require.Zero(t, grant.VisualRevokeClosedAt)
	var stored model.TeamHandoffCandidate
	require.NoError(t, f.f.s.DB.First(&stored, "id = ?", candidate.ID).Error)
	require.Equal(t, "proposed", stored.State)
	require.Equal(t, candidate.Content, stored.Content)
	var charged model.TeamModelStep
	require.NoError(t, f.f.s.DB.First(&charged, "id = ?", step.ID).Error)
	require.Equal(t, step.ActualQuota, charged.ActualQuota)
	require.Equal(t, step.ResponseJSON, charged.ResponseJSON)
}

// Ordinary roles never appear in the visual poll queue, even when another
// protected request has started this process's watcher.
func TestTeamVisualWithdrawalOrdinaryRoleDoesNotPoll(t *testing.T) {
	o, info := roleRelayFixture(t)
	_, release := RegisterTeamAuthorizedRoleRelayRequest(t.Context(), o)
	defer release()
	require.NotContains(t, teamVisualRequestSnapshot(), o.Authorization.Metadata.GrantID)
	// A typed cause alone is insufficient; a real binding+revocation is needed.
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(errTeamVisualGrantRevoked)
	o.requestContext = ctx
	require.Empty(t, o.Authorization.Bundle.VisualDesignRefs)
	_, err := o.Reserve(t.Context(), info)
	require.NoError(t, err)
	require.NoError(t, o.BeginWireSend(t.Context(), "responses", o.Authorization.Request))
	o.Billing.recordBilling(0, nil)
	require.NoError(t, o.Finish(t.Context()))
	var step model.TeamModelStep
	require.NoError(t, o.Service.DB.First(&step, "id = ?", o.Step.ID).Error)
	require.Equal(t, "unknown", step.State)
}
