package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTeamWorkstreamCancelCleansPreparedChildAndIsIdempotent(t *testing.T) {
	f := newTeamWorkstreamFixture(t)
	ctx := context.Background()
	accepted, err := f.runs.Start(ctx, f.owner, f.request(t, "cancel-prepared"))
	require.NoError(t, err)
	planner := TeamPlannerService{DB: f.runs.DB}
	attempt, _, err := planner.Prepare(ctx, f.owner, accepted.RunID, "not-yet-claimed")
	require.NoError(t, err)
	primaryWorker, closePrimary := RegisterTeamRoleRelayRequest(ctx, f.parent.ID)
	defer closePrimary()
	childWorker, closeChild := RegisterTeamRoleRelayRequest(ctx, accepted.RunID)
	defer closeChild()
	// Closing admission later cannot skip cleanup of an existing workstream.
	t.Setenv("TEAM_WORKSTREAM_ENABLED", "false")
	require.NoError(t, f.runs.Cancel(ctx, f.owner, f.parent.ID))
	assert.ErrorIs(t, primaryWorker.Err(), context.Canceled)
	assert.ErrorIs(t, childWorker.Err(), context.Canceled)
	child, err := f.runs.Read(ctx, f.owner, accepted.RunID)
	require.NoError(t, err)
	assert.Equal(t, "needs_rebase", child.State)
	assert.Equal(t, "await_primary_rebase", child.NextAction)
	assert.Zero(t, child.ReservedQuota)
	assert.Zero(t, child.SettledQuota)
	var step model.TeamModelStep
	require.NoError(t, f.runs.DB.Where("id = ?", attempt.ID).First(&step).Error)
	assert.Equal(t, "canceled", step.State)
	require.NoError(t, f.runs.Cancel(ctx, f.owner, f.parent.ID))
	again, err := f.runs.Read(ctx, f.owner, child.ID)
	require.NoError(t, err)
	assert.Equal(t, *child, *again)
	var events int64
	require.NoError(t, f.runs.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", child.ID, "workstream.source_stopped").Count(&events).Error)
	assert.EqualValues(t, 1, events)
	require.NoError(t, f.runs.ReconcileQuiescence(ctx, f.owner, f.parent.ID, f.parent.ClientInstanceID))
	parent, err := f.runs.Read(ctx, f.owner, f.parent.ID)
	require.NoError(t, err)
	assert.Equal(t, "canceled", parent.State)
	assert.Equal(t, f.parent.InputSnapshotID, parent.InputSnapshotID)
	assert.Equal(t, f.parent.SettledQuota, parent.SettledQuota)
}

func TestTeamWorkstreamCancelReleasesOnlyUnsentLedgerAndWaitsForToolFacts(t *testing.T) {
	f, run, task := teamWorkstreamExecutionFixture(t)
	ctx := context.Background()
	grant := issueTeamWorkstreamExecutionGrant(t, f, run, task)
	step, err := f.runs.ReserveModelStep(ctx, f.owner, grant.GrantID, grant.Token, run.ClientInstanceID, "unclaimed-reservation", []byte(`{"model":"glm-5.3-flash","reasoning":{"effort":"high"}}`), 200)
	require.NoError(t, err)
	op, err := f.runs.AdmitToolOperation(ctx, f.owner, grant.GrantID, grant.Token, run.ClientInstanceID, "already-running-tool", "exec", []byte(`{"cmd":"inspect side file"}`))
	require.NoError(t, err)
	require.NoError(t, f.runs.Cancel(ctx, f.owner, f.parent.ID))
	var stored model.TeamModelStep
	require.NoError(t, f.runs.DB.Where("id = ?", step.ID).First(&stored).Error)
	assert.Equal(t, "canceled", stored.State)
	assert.Zero(t, stored.ReservedQuota)
	assert.Zero(t, stored.ActualQuota)
	child, err := f.runs.Read(ctx, f.owner, run.ID)
	require.NoError(t, err)
	assert.Zero(t, child.ReservedQuota)
	assert.Equal(t, run.SettledQuota, child.SettledQuota)
	requireTeamContextError(t, f.runs.ReconcileQuiescence(ctx, f.owner, f.parent.ID, run.ClientInstanceID), "team_operations_unresolved")
	requireTeamContextError(t, f.runs.BeginModelSend(ctx, f.owner, grant.GrantID, grant.Token, run.ClientInstanceID, step.ID), "team_run_stopping")
	result := []byte(`{"exit_code":130,"interrupted":true,"stdout":"partial tool output retained"}`)
	require.NoError(t, f.runs.RecordToolResult(ctx, f.owner, op.ID, run.ClientInstanceID, result, "canceled"))
	require.NoError(t, f.runs.RecordToolResult(ctx, f.owner, op.ID, run.ClientInstanceID, result, "canceled"))
	var operation model.TeamToolOperation
	require.NoError(t, f.runs.DB.Where("id = ?", op.ID).First(&operation).Error)
	assert.JSONEq(t, string(result), string(operation.ResultJSON))
	require.NoError(t, f.runs.ReconcileQuiescence(ctx, f.owner, f.parent.ID, run.ClientInstanceID))
	child, err = f.runs.Read(ctx, f.owner, run.ID)
	require.NoError(t, err)
	assert.Equal(t, "needs_rebase", child.State)
	assert.Equal(t, "await_primary_rebase", child.NextAction)
}

func TestTeamWorkstreamCancelPreservesClaimedPreconsumeUntilRealObserver(t *testing.T) {
	f, run, task := teamWorkstreamExecutionFixture(t)
	ctx := context.Background()
	grant := issueTeamWorkstreamExecutionGrant(t, f, run, task)
	metadata := TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: run.ID, TaskID: task.ID, GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: run.ClientInstanceID, ModelStepIdempotencyKey: "side-claimed-preconsume", BundleDigest: grant.BundleDigest}
	a, err := f.runs.AuthorizeRoleRelay(ctx, f.owner, metadata, []byte(`{"model":"glm-5.3-flash","input":"inspect side material"}`))
	require.NoError(t, err)
	relay := &TeamRoleRelay{Service: f.runs, Authorization: a}
	info := &relaycommon.RelayInfo{UserId: f.owner.UserID, AnswerUserID: f.owner.AnswerUserID, OriginModelName: task.Model, ReasoningEffort: task.ReasoningEffort, PriceData: types.PriceData{UsePrice: true, ModelPrice: 0.001, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
	quota, err := relay.Reserve(ctx, info)
	require.NoError(t, err)
	ordinary, err := f.runs.ReserveModelStep(ctx, f.owner, grant.GrantID, grant.Token, run.ClientInstanceID, "ordinary-next-to-claimed", []byte(`{"model":"glm-5.3-flash","reasoning":{"effort":"high"}}`), 100)
	require.NoError(t, err)
	require.NoError(t, f.runs.Cancel(ctx, f.owner, f.parent.ID))
	child, err := f.runs.Read(ctx, f.owner, run.ID)
	require.NoError(t, err)
	assert.EqualValues(t, quota, child.ReservedQuota)
	assert.Equal(t, run.SettledQuota, child.SettledQuota)
	requireTeamContextError(t, f.runs.ReconcileQuiescence(ctx, f.owner, f.parent.ID, run.ClientInstanceID), "team_operations_unresolved")
	var released model.TeamModelStep
	require.NoError(t, f.runs.DB.Where("id = ?", ordinary.ID).First(&released).Error)
	assert.Equal(t, "canceled", released.State, "failed reconciliation cannot roll back the prior committed release")
	assert.Zero(t, released.ReservedQuota)
	requireTeamContextError(t, relay.BeginWireSend(ctx, "responses", a.Request), "team_run_stopping")
	// Only the existing ordinary billing observer establishes that the real
	// pre-consumption was refunded; cancellation itself cannot assume zero.
	relay.Billing.recordBilling(0, nil)
	require.NoError(t, relay.Finish(ctx))
	require.NoError(t, relay.Finish(ctx))
	child, err = f.runs.Read(ctx, f.owner, run.ID)
	require.NoError(t, err)
	assert.Zero(t, child.ReservedQuota)
	assert.Equal(t, run.SettledQuota, child.SettledQuota)
	require.NoError(t, f.runs.ReconcileQuiescence(ctx, f.owner, f.parent.ID, run.ClientInstanceID))
}

func TestTeamWorkstreamPlannerStopRetainsBillingAndUnknownOutcomes(t *testing.T) {
	for _, outcome := range []string{"never_sent", "completed_after_stop", "unknown_after_stop"} {
		t.Run(outcome, func(t *testing.T) {
			f := newTeamWorkstreamFixture(t)
			ctx := context.Background()
			planner, attempt, run := startTeamIntakePlanner(t, f)
			if outcome != "never_sent" {
				require.NoError(t, planner.BeginSend(ctx, *attempt))
			}
			require.NoError(t, f.runs.Cancel(ctx, f.owner, f.parent.ID))
			stopped, err := f.runs.Read(ctx, f.owner, run.ID)
			require.NoError(t, err)
			assert.Equal(t, "needs_rebase", stopped.State)
			assert.EqualValues(t, 300, stopped.ReservedQuota)
			requireTeamContextError(t, f.runs.ReconcileQuiescence(ctx, f.owner, f.parent.ID, run.ClientInstanceID), "team_operations_unresolved")
			switch outcome {
			case "never_sent":
				require.NoError(t, planner.Finish(ctx, *attempt, nil, false, true, 0))
			case "completed_after_stop":
				require.NoError(t, planner.Finish(ctx, *attempt, teamIntakePlannerResponse(t, *run), true, true, 90))
			case "unknown_after_stop":
				require.NoError(t, planner.Finish(ctx, *attempt, nil, false, true, 25))
			}
			var step model.TeamModelStep
			require.NoError(t, f.runs.DB.Where("id = ?", attempt.ID).First(&step).Error)
			stopped, err = f.runs.Read(ctx, f.owner, run.ID)
			require.NoError(t, err)
			assert.Equal(t, "needs_rebase", stopped.State)
			if outcome == "unknown_after_stop" {
				assert.Equal(t, "unknown", step.State)
				assert.EqualValues(t, 275, stopped.ReservedQuota)
				assert.EqualValues(t, 25, stopped.SettledQuota)
				requireTeamContextError(t, f.runs.ReconcileQuiescence(ctx, f.owner, f.parent.ID, run.ClientInstanceID), "team_operations_unresolved")
			} else {
				assert.Zero(t, stopped.ReservedQuota)
				if outcome == "completed_after_stop" {
					assert.Equal(t, "discarded", step.State)
					assert.NotEmpty(t, step.ResponseDigest)
					assert.NotEmpty(t, step.ResponseJSON)
					assert.EqualValues(t, 90, stopped.SettledQuota)
				} else {
					assert.Equal(t, "failed", step.State)
					assert.Zero(t, stopped.SettledQuota)
				}
				require.NoError(t, f.runs.ReconcileQuiescence(ctx, f.owner, f.parent.ID, run.ClientInstanceID))
			}
			require.NoError(t, planner.ProposeStored(ctx, f.owner, *attempt))
			var tasks int64
			require.NoError(t, f.runs.DB.Model(&model.TeamTask{}).Where("run_id = ?", run.ID).Count(&tasks).Error)
			assert.Zero(t, tasks, "late classification cannot create execution work after stop")
		})
	}
}

func TestTeamWorkstreamPrimaryAmendmentStopsSideAndReplansOnlyPrimary(t *testing.T) {
	f, run, task := teamWorkstreamExecutionFixture(t)
	ctx := context.Background()
	grant := issueTeamWorkstreamExecutionGrant(t, f, run, task)
	_, err := f.runs.ReserveModelStep(ctx, f.owner, grant.GrantID, grant.Token, run.ClientInstanceID, "old-side-reservation", []byte(`{"model":"glm-5.3-flash","reasoning":{"effort":"high"}}`), 200)
	require.NoError(t, err)
	previous, err := f.contexts.Read(ctx, f.owner, f.parent.InputSnapshotID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(previous.EnvelopeJSON), &envelope))
	envelope.ClientTurnID, envelope.IdempotencyKey = "primary-amendment", "primary-amendment-context"
	envelope.BaseContextReceiptID, envelope.BaseDigest = previous.ID, previous.Digest
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: previous.ID}
	receipt, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	worker, unregister := RegisterTeamRoleRelayRequest(ctx, run.ID)
	defer unregister()
	changed, err := f.runs.Start(ctx, f.owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: receipt.SnapshotID, ClientTurnID: envelope.ClientTurnID, IdempotencyKey: "amend-primary", Input: json.RawMessage(`"change the primary design"`), MaxModelSteps: 8, MaxCostQuota: 10000})
	require.NoError(t, err)
	assert.True(t, changed.Amendment)
	assert.Equal(t, f.parent.ID, changed.RunID)
	assert.ErrorIs(t, worker.Err(), context.Canceled)
	require.NoError(t, f.runs.ReconcileQuiescence(ctx, f.owner, f.parent.ID, run.ClientInstanceID))
	parent, err := f.runs.Read(ctx, f.owner, f.parent.ID)
	require.NoError(t, err)
	assert.Equal(t, "planning", parent.State)
	assert.Equal(t, receipt.SnapshotID, parent.InputSnapshotID)
	child, err := f.runs.Read(ctx, f.owner, run.ID)
	require.NoError(t, err)
	assert.Equal(t, "needs_rebase", child.State)
	assert.Equal(t, run.SourceRunVersion, child.SourceRunVersion)
	assert.Equal(t, run.InputSnapshotID, child.InputSnapshotID)
	assert.Zero(t, child.ReservedQuota)
	assert.Equal(t, run.SettledQuota, child.SettledQuota)
	_, err = f.runs.IssueGrant(ctx, f.owner, run.ID, task.ID, run.ClientInstanceID)
	requireTeamContextError(t, err, "team_run_stopping")
	var project model.TeamProject
	require.NoError(t, f.runs.DB.Where("id = ?", parent.ProjectID).First(&project).Error)
	assert.Equal(t, parent.ID, project.ActiveRunID)
}

func TestTeamWorkstreamPrimaryPauseStopsChildWithoutRefundingUnknownPrimary(t *testing.T) {
	f, run, task := teamWorkstreamExecutionFixture(t)
	ctx := context.Background()
	grant := issueTeamWorkstreamExecutionGrant(t, f, run, task)
	_, err := f.runs.ReserveModelStep(ctx, f.owner, grant.GrantID, grant.Token, run.ClientInstanceID, "side-not-sent", []byte(`{"model":"glm-5.3-flash","reasoning":{"effort":"high"}}`), 200)
	require.NoError(t, err)
	step, err := f.runs.ReserveModelStep(ctx, f.owner, f.grant.ID, f.grantToken, f.parent.ClientInstanceID, "primary-unknown", []byte(`{"model":"gemini-3.1-pro","reasoning":{"effort":"high"}}`), 300)
	require.NoError(t, err)
	require.NoError(t, f.runs.BeginModelSend(ctx, f.owner, f.grant.ID, f.grantToken, f.parent.ClientInstanceID, step.ID))
	worker, unregister := RegisterTeamRoleRelayRequest(ctx, run.ID)
	defer unregister()
	require.NoError(t, f.runs.FinishModelStep(ctx, f.owner, step.ID, nil, false, "unknown", 0))
	parent, err := f.runs.Read(ctx, f.owner, f.parent.ID)
	require.NoError(t, err)
	assert.Equal(t, "paused", parent.State)
	assert.EqualValues(t, 300, parent.ReservedQuota)
	assert.EqualValues(t, 0, parent.SettledQuota)
	child, err := f.runs.Read(ctx, f.owner, run.ID)
	require.NoError(t, err)
	assert.Equal(t, "needs_rebase", child.State)
	assert.Zero(t, child.ReservedQuota)
	assert.Equal(t, run.SettledQuota, child.SettledQuota)
	assert.ErrorIs(t, worker.Err(), context.Canceled)
}

func TestTeamWorkstreamCanceledSourceStillAcceptsOnlyAuthenticCompletedSideReport(t *testing.T) {
	f := newTeamWorkstreamFixture(t)
	ctx := context.Background()
	run, task, _ := startAssistantSideTask(t, f, "late-report", nil)
	grant := grantAssistantSideTask(t, f, run, task)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: task.ID, RoleKey: "assistant", ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: run.InputSnapshotID, ActivityKind: "discovery", Outcome: "delivered", Summary: "An actual completed draft, retained as stopped-source evidence.", NextRecipient: "assistant"}
	raw, err := common.Marshal(result)
	require.NoError(t, err)
	step := teamCompletedJSONStep(t, f.runs, f.owner, grant, "before-cancel-report", raw)
	require.NoError(t, f.runs.Cancel(ctx, f.owner, f.parent.ID))
	request := TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: "wrong-token", ClientInstanceID: run.ClientInstanceID, ModelStepID: step.ID, Result: raw}
	_, err = f.runs.SubmitRoleResult(ctx, f.owner, run.ID, request)
	requireTeamContextError(t, err, "team_grant_denied")
	request.GrantToken = grant.Token
	answer, err := f.runs.SubmitRoleResult(ctx, f.owner, run.ID, request)
	require.NoError(t, err)
	assert.Equal(t, result.Summary, string(answer.Content))
	child, err := f.runs.Read(ctx, f.owner, run.ID)
	require.NoError(t, err)
	assert.Equal(t, "needs_rebase", child.State)
	assert.NotEqual(t, "publish_assistant_reply", child.NextAction)
	_, err = f.runs.SubmitRoleResult(ctx, f.owner, run.ID, request)
	require.NoError(t, err)
	var count int64
	require.NoError(t, f.runs.DB.Model(&model.TeamTask{}).Where("run_id = ?", run.ID).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestTeamWorkstreamStopRollbackDoesNotCancelWorkersOrChangeLedger(t *testing.T) {
	f, run, task := teamWorkstreamExecutionFixture(t)
	issueTeamWorkstreamExecutionGrant(t, f, run, task)
	ctx, unregister := RegisterTeamRoleRelayRequest(context.Background(), run.ID)
	defer unregister()
	before, err := f.runs.Read(context.Background(), f.owner, run.ID)
	require.NoError(t, err)
	callback := "test:reject-root-stop-event"
	require.NoError(t, f.runs.DB.Callback().Create().Before("gorm:create").Register(callback, func(tx *gorm.DB) {
		if event, ok := tx.Statement.Dest.(*model.TeamRunEvent); ok && event.RunID == f.parent.ID && event.Kind == "run.cancel_requested" {
			tx.AddError(errors.New("controlled cancellation rollback"))
		}
	}))
	t.Cleanup(func() { f.runs.DB.Callback().Create().Remove(callback) })
	err = f.runs.Cancel(context.Background(), f.owner, f.parent.ID)
	require.ErrorContains(t, err, "controlled cancellation rollback")
	assert.NoError(t, ctx.Err())
	f.assertPrimaryUnchanged(t)
	after, err := f.runs.Read(context.Background(), f.owner, run.ID)
	require.NoError(t, err)
	assert.Equal(t, *before, *after)
}

func TestTeamWorkstreamConcurrentCancelBeforeSendCannotEscapeStop(t *testing.T) {
	f, run, task := teamWorkstreamExecutionFixture(t)
	ctx := context.Background()
	grant := issueTeamWorkstreamExecutionGrant(t, f, run, task)
	step, err := f.runs.ReserveModelStep(ctx, f.owner, grant.GrantID, grant.Token, run.ClientInstanceID, "race-unsent", []byte(`{"model":"glm-5.3-flash","reasoning":{"effort":"high"}}`), 200)
	require.NoError(t, err)
	entered, release := make(chan struct{}), make(chan struct{})
	callback := "test:hold-parent-stop-before-save"
	require.NoError(t, f.runs.DB.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
		if parent, ok := tx.Statement.Dest.(*model.TeamRun); ok && parent.ID == f.parent.ID && parent.State == "cancel_requested" {
			close(entered)
			<-release
		}
	}))
	t.Cleanup(func() { f.runs.DB.Callback().Update().Remove(callback) })
	canceled := make(chan error, 1)
	go func() { canceled <- f.runs.Cancel(ctx, f.owner, f.parent.ID) }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("cancel did not enter its controlled transaction")
	}
	sending, sent := make(chan struct{}), make(chan error, 1)
	go func() {
		close(sending)
		sent <- f.runs.BeginModelSend(ctx, f.owner, grant.GrantID, grant.Token, run.ClientInstanceID, step.ID)
	}()
	<-sending
	close(release)
	require.NoError(t, <-canceled)
	requireTeamContextError(t, <-sent, "team_run_stopping")
	var stored model.TeamModelStep
	require.NoError(t, f.runs.DB.Where("id = ?", step.ID).First(&stored).Error)
	assert.Equal(t, "canceled", stored.State)
	assert.Zero(t, stored.ActualQuota)
}
