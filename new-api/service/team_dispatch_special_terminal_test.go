package service

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamDispatchSpecialRenewPreservesAdmissionRevision(t *testing.T) {
	s, owner, task, admission, token := newDispatchGrantReplayFixture(t)
	grant, err := s.IssueGrantWithDispatchToken(t.Context(), owner, task.RunID, task.ID, "client1", admission.ID, token)
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", grant.GrantID).Update("expires_at", 1).Error)
	renewed, err := s.RenewGrant(t.Context(), owner, task.RunID, grant.GrantID, token, "client1")
	require.NoError(t, err)
	require.Equal(t, grant.GrantID, renewed.GrantID)
	require.Equal(t, admission.ID, renewed.DispatchID)
	var current model.TeamTask
	require.NoError(t, s.DB.First(&current, "id = ?", task.ID).Error)
	require.Equal(t, admission.TaskRevision+1, current.Version)
	relay := dispatchRoleRelay(t, s, owner, renewed, "renewed-wire")
	require.NoError(t, relay.BeginWireSend(t.Context(), "responses", relay.Authorization.Request))
	assertDispatchLifecycle(t, s, admission.ID, "pending", "leased", "sent")
}

func TestTeamDispatchSpecialAdmissionWatchUsesTrustedRunTeamID(t *testing.T) {
	f := newTeamDispatchFixture(t)
	f.request.Payload = []byte(`{"team_id":999,"role_key":"main_program"}`)
	admission, err := f.s.Enqueue(t.Context(), f.owner, f.request)
	require.NoError(t, err)
	assert.Equal(t, f.run.TeamID, admission.TeamID)
	query := TeamDispatchWatchQuery{RunID: f.run.ID, SessionID: f.run.SessionID, WorkspaceEpoch: f.run.WorkspaceEpoch, RunVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch}
	page, err := f.s.Watch(t.Context(), f.owner, query)
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	assert.Equal(t, f.run.TeamID, page.Items[0].Record.TeamID)
	assert.Equal(t, model.TeamDocument(f.request.Payload), page.Items[0].Record.RequestJSON)
	// Historical metadata is immutable during replay. Repairing new writes
	// cannot silently rewrite a previously journaled request or its events.
	require.NoError(t, f.s.DB.Model(&model.TeamDispatchRecord{}).Where("id = ?", admission.ID).Update("team_id", 0).Error)
	legacy := *admission
	legacy.TeamID = 0
	replayed, err := f.s.Enqueue(t.Context(), f.owner, f.request)
	require.NoError(t, err)
	assert.Equal(t, legacy, *replayed)
	after, err := f.s.Watch(t.Context(), f.owner, query)
	require.NoError(t, err)
	require.Len(t, after.Items, 1)
	assert.Equal(t, legacy, *after.Items[0].Record)
	assert.Equal(t, page.Items[0].Events, after.Items[0].Events)
}

func TestTeamDispatchSpecialMissingTaskReturnsStableGrantDenial(t *testing.T) {
	for _, mode := range []string{"missing", "other_run"} {
		t.Run(mode, func(t *testing.T) {
			s, owner, task, admission, token := newDispatchGrantReplayFixture(t)
			taskID := strings.Repeat("9", 32)
			if mode == "other_run" {
				foreign := task
				foreign.ID, foreign.RunID = taskID, "another-run"
				require.NoError(t, s.DB.Create(&foreign).Error)
			}
			prepared, err := s.ReadRoleBundle(t.Context(), owner, task.RunID, task.ID)
			require.NoError(t, err)
			var beforeRun model.TeamRun
			require.NoError(t, s.DB.First(&beforeRun, "id = ?", task.RunID).Error)
			_, err = s.ReplayDispatchGrant(t.Context(), owner, task.RunID, taskID, "client1", "", token)
			requireTeamDispatchError(t, err, "team_grant_denied")
			var denied *dto.TeamProtocolError
			require.ErrorAs(t, err, &denied)
			assert.Equal(t, 409, denied.HTTPStatus)
			_, err = s.RecoverDispatchGrant(t.Context(), owner, task.RunID, taskID, "client1", "", token, dto.TeamGrantRecoveryBinding{SessionID: admission.SessionID, WorkspaceEpoch: admission.WorkspaceEpoch, RunVersion: admission.RunVersion, WorkerEpoch: admission.WorkerEpoch, TaskRevision: admission.TaskRevision, BundleDigest: prepared.Record.Digest})
			requireTeamDispatchError(t, err, "team_grant_denied")
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("run_id = ?", task.RunID).Count(&count).Error)
			assert.Zero(t, count)
			var afterRun model.TeamRun
			require.NoError(t, s.DB.First(&afterRun, "id = ?", task.RunID).Error)
			assert.Equal(t, beforeRun, afterRun)
			assertDispatchLifecycle(t, s, admission.ID, "pending")
		})
	}
}

func TestTeamDispatchSpecialVisualWithdrawalWaitsForConfirmedSettlement(t *testing.T) {
	for _, mode := range []string{"unstarted", "unknown_sent"} {
		t.Run(mode, func(t *testing.T) {
			f := newVisualExecutionFixtureVariant(t, "dispatch")
			s, owner, grant := f.f.s, f.f.owner, f.f.grant
			relay, info := visualWithdrawalRelay(t, f)
			_, release := RegisterTeamAuthorizedRoleRelayRequest(t.Context(), relay)
			defer release()
			states := []string{"pending", "leased"}
			if mode == "unknown_sent" {
				_, err := relay.Reserve(t.Context(), info)
				require.NoError(t, err)
				relay.Billing.BillingStarted()
				require.NoError(t, relay.BeginWireSend(t.Context(), "responses", relay.Authorization.Request))
				states = append(states, "sent")
			}
			revoke := visualRevokeRequest(t, f.visual, f.decision, f.visual.request.StateIDs[:1], "dispatch-withdraw-"+mode, f.decision.CurrentScopeVersion)
			_, err := visualRevoke(t, f.visual, revoke)
			require.NoError(t, err)
			_, err = reconcileTeamVisualGrant(t.Context(), s.DB, grant.GrantID)
			require.NoError(t, err)
			if mode == "unknown_sent" {
				assertDispatchLifecycle(t, s, grant.DispatchID, states...)
				require.NoError(t, relay.Finish(t.Context()))
				assertDispatchLifecycle(t, s, grant.DispatchID, states...)
				var unresolved model.TeamGrant
				require.NoError(t, s.DB.First(&unresolved, "id = ?", grant.GrantID).Error)
				assert.Zero(t, unresolved.VisualRevokeClosedAt)
				relay.Billing.recordBilling(25, nil)
				require.NoError(t, relay.Finish(t.Context()))
			}
			before := assertDispatchLifecycle(t, s, grant.DispatchID, append(states, "canceled")...)
			_, err = reconcileTeamVisualGrant(t.Context(), s.DB, grant.GrantID)
			require.NoError(t, err)
			assert.Equal(t, before, assertDispatchLifecycle(t, s, grant.DispatchID, append(states, "canceled")...))
			run, err := s.Read(t.Context(), owner, grant.RunID)
			require.NoError(t, err)
			assert.NotEqual(t, "canceled", run.State, "scoped withdrawal must not cancel the entire run")
		})
	}
}

func TestTeamDispatchSpecialContinuationClosesOnlyExplicitReplacement(t *testing.T) {
	for _, mode := range []string{"pending", "sent_unresolved"} {
		t.Run(mode, func(t *testing.T) {
			f, gap := firstGapContinuationFixture(t)
			t.Setenv("TEAM_EXECUTION_ENABLED", "true")
			freezeTeamTestBundle(t, f.s, f.owner, f.reviewer)
			admission, err := f.s.EnqueueTaskDispatch(t.Context(), f.owner, f.run.ID, f.reviewer.ID, "client1", "replacement-dispatch", nil)
			require.NoError(t, err)
			states := []string{"pending"}
			var relay *TeamRoleRelay
			if mode == "sent_unresolved" {
				grant, err := f.s.IssueGrantWithDispatchToken(t.Context(), f.owner, f.run.ID, f.reviewer.ID, "client1", admission.ID, strings.Repeat("d4", 32))
				require.NoError(t, err)
				relay = dispatchRoleRelay(t, f.s, f.owner, grant, "replaced-wire")
				require.NoError(t, relay.BeginWireSend(t.Context(), "responses", relay.Authorization.Request))
				states = append(states, "leased", "sent")
			}
			if relay != nil {
				_, err = f.s.ReplanForOpenGaps(t.Context(), f.owner, f.run.ID)
				requireTeamContextError(t, err, "team_operations_pending")
				assertDispatchLifecycle(t, f.s, admission.ID, states...)
				finishDispatchRoleRelay(t, relay, []byte(`{"resolved":"actual terminal before replacement"}`))
			}
			_, err = f.s.ReplanForOpenGaps(t.Context(), f.owner, f.run.ID)
			require.NoError(t, err)
			require.NoError(t, f.s.ReconcileQuiescence(t.Context(), f.owner, f.run.ID, "client1"))
			assertDispatchLifecycle(t, f.s, admission.ID, states...)
			current, err := f.s.Read(t.Context(), f.owner, f.run.ID)
			require.NoError(t, err)
			var continuation model.TeamContextContinuation
			require.NoError(t, f.s.DB.First(&continuation, "id = ?", current.ContextContinuationID).Error)
			contexts := TeamContextService{DB: f.s.DB}
			plan := continuationTestPlan(t, contextOutputFixture{s: f.s, contexts: contexts, owner: f.owner, task: f.source}, continuation)
			for i := range plan.Tasks {
				if plan.Tasks[i].RoleKey == f.reviewer.RoleKey {
					plan.Tasks[i].ResolvesGapIDs = []string{gap.ID}
					plan.Tasks[i].MaxModelSteps = 2
				}
			}
			plan.Tasks = append(plan.Tasks, dto.TeamPlannedTask{TaskKey: "final", RoleKey: model.TeamRoleAssistant, Goal: "confirm original and replacement obligations", ActivityKind: "handoff", InputRefs: []string{"task:test"}, Dependencies: []string{"test"}, AcceptanceCriteria: []string{"all deliveries independently accepted"}, MaxModelSteps: 1})
			candidate, err := f.s.ProposePlan(t.Context(), f.owner, current.ID, current.Version, plan)
			require.NoError(t, err)
			commitTeamRoleCandidate(t, f.s, contexts, f.owner, candidate)
			closed := assertDispatchLifecycle(t, f.s, admission.ID, append(states, "canceled")...)
			assert.Equal(t, admission.RunVersion, closed.RunVersion, "original assignment identity survives coordinator advance")
			var source, replacement model.TeamTask
			require.NoError(t, f.s.DB.First(&source, "id = ?", f.source.ID).Error)
			require.Equal(t, "handed_off", source.State)
			require.NoError(t, f.s.DB.Where("run_id = ? AND plan_version = ? AND task_key = ?", current.ID, current.Version, f.reviewer.TaskKey).First(&replacement).Error)
			assert.NotEqual(t, f.reviewer.ID, replacement.ID)
			assert.EqualValues(t, 1, replacement.Version)
			assert.NotEqual(t, "canceled", replacement.State)
		})
	}
}

func TestTeamDispatchSpecialPatrolKnownFailureAndUnknownStayDistinct(t *testing.T) {
	for _, mode := range []string{"known_unsent", "unknown_sent", "discarded_after_cancel"} {
		t.Run(mode, func(t *testing.T) {
			s, owner, run, _, grant := admittedPatrolFixture(t, true)
			relay := dispatchRoleRelay(t, s, owner, grant, "patrol-close-wire")
			states := []string{"pending", "leased"}
			if mode != "known_unsent" {
				require.NoError(t, relay.BeginWireSend(t.Context(), "responses", relay.Authorization.Request))
				states = append(states, "sent")
			}
			relay.Billing.recordBilling(0, nil)
			if mode == "discarded_after_cancel" {
				require.NoError(t, s.Cancel(t.Context(), owner, run.ID))
				finishDispatchRoleRelay(t, relay, []byte(`{"late":"patrol result"}`))
			} else {
				require.NoError(t, relay.Finish(t.Context()))
			}
			if mode == "known_unsent" {
				states = append(states, "failed")
			} else if mode == "discarded_after_cancel" {
				states = append(states, "canceled")
			}
			before := assertDispatchLifecycle(t, s, grant.DispatchID, states...)
			if mode == "known_unsent" {
				assert.Equal(t, "team_patrol_execution_failed", before.ErrorCode)
			}
			require.NoError(t, relay.Finish(t.Context()))
			assert.Equal(t, before, assertDispatchLifecycle(t, s, grant.DispatchID, states...))
		})
	}
}

func unissuedPatrolDispatch(t *testing.T) (TeamRunService, TeamOwner, *model.TeamRun, model.TeamGoalPatrolReport, *model.TeamDispatchRecord) {
	t.Helper()
	s, _, owner, run := newPatrolProducerFixture(t, nil)
	_, err := s.PatrolTeamGoals(t.Context(), 16)
	require.NoError(t, err)
	var report model.TeamGoalPatrolReport
	require.NoError(t, s.DB.Where("run_id = ?", run.ID).First(&report).Error)
	_, err = s.AdmitTeamPatrolReservation(t.Context(), owner, run.ID, report.ExpertScheduledTaskID, run.ClientInstanceID, func(string) error { return nil })
	require.NoError(t, err)
	_, err = s.PrepareRoleBundleFromPlan(t.Context(), owner, run.ID, report.ExpertScheduledTaskID, "patrol-cleanup-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	require.NoError(t, s.BindTeamGoalPatrolExpertTask(t.Context(), owner, run.ID, report.ID, report.ExpertScheduledTaskID))
	t.Setenv("TEAM_EXECUTION_ENABLED", "true")
	dispatch, err := s.EnqueueTaskDispatch(t.Context(), owner, run.ID, report.ExpertScheduledTaskID, run.ClientInstanceID, "patrol-unissued-dispatch", nil)
	require.NoError(t, err)
	return s, owner, run, report, dispatch
}

func TestTeamDispatchSpecialPatrolAbandonCancelsOnlyNeverIssuedAdmission(t *testing.T) {
	for _, issued := range []bool{false, true} {
		t.Run(map[bool]string{false: "pending", true: "leased"}[issued], func(t *testing.T) {
			s, owner, run, report, dispatch := unissuedPatrolDispatch(t)
			states := []string{"pending"}
			if issued {
				_, err := s.IssueGrantWithDispatchToken(t.Context(), owner, run.ID, report.ExpertScheduledTaskID, run.ClientInstanceID, dispatch.ID, strings.Repeat("e5", 32))
				require.NoError(t, err)
				states = append(states, "leased")
			}
			require.NoError(t, s.AbandonUnsentTeamPatrolAdmission(t.Context(), owner, run.ID, report.ExpertScheduledTaskID))
			if !issued {
				states = append(states, "canceled")
			}
			before := assertDispatchLifecycle(t, s, dispatch.ID, states...)
			if !issued {
				assert.Contains(t, string(before.ResultJSON), "patrol_admission_failed")
				assert.Empty(t, before.ErrorCode, "never-leased work must not be represented as an execution failure")
			}
			require.NoError(t, s.AbandonUnsentTeamPatrolAdmission(t.Context(), owner, run.ID, report.ExpertScheduledTaskID))
			assert.Equal(t, before, assertDispatchLifecycle(t, s, dispatch.ID, states...))
		})
	}
}

func TestTeamDispatchSpecialPatrolRetirementKeepsUnresolvedDispatch(t *testing.T) {
	for _, mode := range []string{"pending", "leased", "sent_unresolved"} {
		t.Run(mode, func(t *testing.T) {
			s, owner, run, report, dispatch := unissuedPatrolDispatch(t)
			states := []string{"pending"}
			if mode != "pending" {
				grant, err := s.IssueGrantWithDispatchToken(t.Context(), owner, run.ID, report.ExpertScheduledTaskID, run.ClientInstanceID, dispatch.ID, strings.Repeat("f6", 32))
				require.NoError(t, err)
				states = append(states, "leased")
				if mode == "sent_unresolved" {
					relay := dispatchRoleRelay(t, s, owner, grant, "retired-patrol-wire")
					require.NoError(t, relay.BeginWireSend(t.Context(), "responses", relay.Authorization.Request))
					states = append(states, "sent")
				}
			}
			require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("worker_epoch", run.WorkerEpoch+1).Error)
			_, err := s.patrolTeamGoalsAt(t.Context(), 16, time.Now().Unix()+3600)
			require.NoError(t, err)
			if mode == "pending" {
				states = append(states, "canceled")
			}
			assertDispatchLifecycle(t, s, dispatch.ID, states...)
			var original model.TeamGoalPatrolReport
			require.NoError(t, s.DB.First(&original, "id = ?", report.ID).Error)
			if mode != "pending" {
				assert.Equal(t, "pending", original.ExpertState)
			} else {
				assert.Equal(t, "canceled", original.ExpertState)
				assert.Equal(t, "stale_before_send", original.ExpertQueueState)
			}
		})
	}
}
