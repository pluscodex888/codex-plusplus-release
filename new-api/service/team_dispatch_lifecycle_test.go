package service

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func dispatchRoleRelay(t *testing.T, s TeamRunService, owner TeamOwner, grant *dto.TeamExecutionGrant, key string) *TeamRoleRelay {
	t.Helper()
	body, err := common.Marshal(map[string]any{"model": grant.Model, "input": "execute frozen assignment"})
	require.NoError(t, err)
	authorization, err := s.AuthorizeRoleRelay(t.Context(), owner, TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: grant.RunID, TaskID: grant.TaskID, GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: grant.ClientInstanceID, ModelStepIdempotencyKey: key, BundleDigest: grant.BundleDigest}, body)
	require.NoError(t, err)
	relay := &TeamRoleRelay{Service: s, Authorization: authorization}
	_, err = relay.Reserve(t.Context(), &relaycommon.RelayInfo{UserId: owner.UserID, AnswerUserID: owner.AnswerUserID, OriginModelName: grant.Model, ReasoningEffort: grant.ReasoningEffort, PriceData: types.PriceData{UsePrice: true, ModelPrice: 0.001, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}})
	require.NoError(t, err)
	return relay
}

func finishDispatchRoleRelay(t *testing.T, relay *TeamRoleRelay, result []byte) {
	t.Helper()
	response, err := common.Marshal(map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": string(result)}}}}, "usage": map[string]any{"input_tokens": 10, "output_tokens": 5, "total_tokens": 15}})
	require.NoError(t, err)
	relay.Billing.recordBilling(100, nil)
	relay.ObserveResponse(response)
	require.NoError(t, relay.Finish(t.Context()))
}

func assertDispatchLifecycle(t *testing.T, s TeamRunService, id string, states ...string) model.TeamDispatchRecord {
	t.Helper()
	var row model.TeamDispatchRecord
	var events []model.TeamDispatchEvent
	require.NoError(t, s.DB.First(&row, "id = ?", id).Error)
	require.NoError(t, s.DB.Where("dispatch_id = ?", id).Order("sequence").Find(&events).Error)
	actual := make([]string, len(events))
	for i, event := range events {
		actual[i] = event.State
		assert.EqualValues(t, i+1, event.Sequence)
		assert.NotContains(t, string(event.Payload), "grant_token")
	}
	assert.Equal(t, states, actual)
	assert.Equal(t, states[len(states)-1], row.State)
	assert.EqualValues(t, len(states), row.EventSequence)
	return row
}

func TestTeamDispatchLifecycleRequiresSemanticAcceptanceAfterActualRelay(t *testing.T) {
	s, owner, task, dispatch, token := newDispatchGrantReplayFixture(t)
	grant, err := s.IssueGrantWithDispatchToken(t.Context(), owner, task.RunID, task.ID, "client1", dispatch.ID, token)
	require.NoError(t, err)
	op := teamRecordedTestOperation(t, s, owner, grant, "source-self-test")
	prepared, err := s.ReadRoleBundle(t.Context(), owner, task.RunID, task.ID)
	require.NoError(t, err)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: task.ID, RoleKey: task.RoleKey, ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: prepared.Bundle.InputSnapshotID, ActivityKind: prepared.Bundle.ActivityKind, Outcome: "delivered", Summary: "actual relay result", Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}, TestResults: []dto.TeamRoleTestResult{{AcceptanceID: "accept1", Status: "pass", EvidenceRef: "operation:" + op.ID}}, NextRecipient: model.TeamRoleRegressionTesting}
	body, err := common.Marshal(result)
	require.NoError(t, err)
	relay := dispatchRoleRelay(t, s, owner, grant, "source-relay")
	assertDispatchLifecycle(t, s, dispatch.ID, "pending", "leased")
	require.NoError(t, relay.BeginWireSend(t.Context(), "responses", relay.Authorization.Request))
	requireTeamContextError(t, relay.BeginWireSend(t.Context(), "responses", relay.Authorization.Request), "team_step_already_sent")
	finishDispatchRoleRelay(t, relay, body)
	assertDispatchLifecycle(t, s, dispatch.ID, "pending", "leased", "sent")
	// A subsequent model generation belongs to the same assignment and must
	// not manufacture another sent event or complete the dispatch.
	relay = dispatchRoleRelay(t, s, owner, grant, "source-final-relay")
	require.NoError(t, relay.BeginWireSend(t.Context(), "responses", relay.Authorization.Request))
	finishDispatchRoleRelay(t, relay, body)
	assertDispatchLifecycle(t, s, dispatch.ID, "pending", "leased", "sent")
	request := TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: token, ClientInstanceID: "client1", ModelStepID: relay.Step.ID, Result: body}
	candidate, err := s.SubmitRoleResult(t.Context(), owner, task.RunID, request)
	require.NoError(t, err)
	_, err = s.SubmitRoleResult(t.Context(), owner, task.RunID, request)
	require.NoError(t, err)
	assertDispatchLifecycle(t, s, dispatch.ID, "pending", "leased", "sent")
	commitTeamRoleCandidate(t, s, TeamContextService{DB: s.DB}, owner, candidate)
	assertDispatchLifecycle(t, s, dispatch.ID, "pending", "leased", "sent")
	var review model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", task.RunID, "test").First(&review).Error)
	freezeTeamTestBundle(t, s, owner, review)
	reviewDispatch, err := s.EnqueueTaskDispatch(t.Context(), owner, task.RunID, review.ID, "client1", "review-dispatch", nil)
	require.NoError(t, err)
	reviewGrant, err := s.IssueGrantWithDispatchToken(t.Context(), owner, task.RunID, review.ID, "client1", reviewDispatch.ID, strings.Repeat("b2", 32))
	require.NoError(t, err)
	reviewOp := teamRecordedTestOperation(t, s, owner, reviewGrant, "independent-review")
	var submission model.TeamRoleSubmission
	require.NoError(t, s.DB.Where("task_id = ?", task.ID).First(&submission).Error)
	decision, err := common.Marshal(TeamReviewDecision{SubmissionID: submission.ID, ResultDigest: submission.ResultDigest, Decision: "accept", EvidenceRefs: []string{"operation:" + reviewOp.ID}, Reason: "independent actual verification"})
	require.NoError(t, err)
	reviewer := dispatchRoleRelay(t, s, owner, reviewGrant, "review-relay")
	require.NoError(t, reviewer.BeginWireSend(t.Context(), "responses", reviewer.Authorization.Request))
	finishDispatchRoleRelay(t, reviewer, decision)
	require.NoError(t, s.AcceptRoleReview(t.Context(), owner, task.RunID, review.ID, reviewer.Step.ID, decision))
	before := assertDispatchLifecycle(t, s, dispatch.ID, "pending", "leased", "sent", "succeeded")
	require.NoError(t, s.AcceptRoleReview(t.Context(), owner, task.RunID, review.ID, reviewer.Step.ID, decision))
	assert.Equal(t, before, assertDispatchLifecycle(t, s, dispatch.ID, "pending", "leased", "sent", "succeeded"))
	assertDispatchLifecycle(t, s, reviewDispatch.ID, "pending", "leased", "sent")
	assert.Contains(t, string(before.ResultJSON), submission.ResultDigest)
	assert.NotContains(t, string(before.ResultJSON), token)
}

func TestTeamDispatchLifecycleSentBindingFailureRollsBackActualWireClaim(t *testing.T) {
	s, owner, task, dispatch, token := newDispatchGrantReplayFixture(t)
	grant, err := s.IssueGrantWithDispatchToken(t.Context(), owner, task.RunID, task.ID, "client1", dispatch.ID, token)
	require.NoError(t, err)
	relay := dispatchRoleRelay(t, s, owner, grant, "bound-relay")
	require.NoError(t, s.DB.Model(&model.TeamDispatchRecord{}).Where("id = ?", dispatch.ID).Update("owner_key", "foreign-owner").Error)
	requireTeamContextError(t, relay.BeginWireSend(t.Context(), "responses", relay.Authorization.Request), "team_dispatch_binding_conflict")
	var step model.TeamModelStep
	var attempt model.TeamRoleRelayAttempt
	require.NoError(t, s.DB.First(&step, "id = ?", relay.Step.ID).Error)
	require.NoError(t, s.DB.First(&attempt, "id = ?", relay.Attempt.ID).Error)
	assert.Equal(t, "reserved", step.State)
	assert.Empty(t, attempt.WireDigest)
	assertDispatchLifecycle(t, s, dispatch.ID, "pending", "leased")
	require.NoError(t, s.DB.Model(&model.TeamDispatchRecord{}).Where("id = ?", dispatch.ID).Update("owner_key", dispatch.OwnerKey).Error)
	require.NoError(t, relay.BeginWireSend(t.Context(), "responses", relay.Authorization.Request))
	assertDispatchLifecycle(t, s, dispatch.ID, "pending", "leased", "sent")
}

func TestTeamDispatchLifecycleCancelWaitsForActualUnknownOutcome(t *testing.T) {
	s, owner, task, dispatch, token := newDispatchGrantReplayFixture(t)
	grant, err := s.IssueGrantWithDispatchToken(t.Context(), owner, task.RunID, task.ID, "client1", dispatch.ID, token)
	require.NoError(t, err)
	relay := dispatchRoleRelay(t, s, owner, grant, "cancel-relay")
	require.NoError(t, relay.BeginWireSend(t.Context(), "responses", relay.Authorization.Request))
	relay.Billing.recordBilling(100, nil)
	require.NoError(t, relay.Finish(t.Context()))
	require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", grant.GrantID).Update("expires_at", 1).Error)
	require.NoError(t, s.Cancel(t.Context(), owner, task.RunID))
	requireTeamContextError(t, s.ReconcileQuiescence(t.Context(), owner, task.RunID, "client1"), "team_operations_unresolved")
	assertDispatchLifecycle(t, s, dispatch.ID, "pending", "leased", "sent")
	finishDispatchRoleRelay(t, relay, []byte(`{"late":"terminal"}`))
	require.NoError(t, s.ReconcileQuiescence(t.Context(), owner, task.RunID, "client1"))
	assertDispatchLifecycle(t, s, dispatch.ID, "pending", "leased", "sent", "canceled")
	var step model.TeamModelStep
	require.NoError(t, s.DB.First(&step, "id = ?", relay.Step.ID).Error)
	assert.Equal(t, "discarded", step.State, "late model completion cannot resurrect canceled work")
}

func TestTeamDispatchLifecycleCancelWaitsForUnknownTool(t *testing.T) {
	s, owner, task, dispatch, token := newDispatchGrantReplayFixture(t)
	grant, err := s.IssueGrantWithDispatchToken(t.Context(), owner, task.RunID, task.ID, "client1", dispatch.ID, token)
	require.NoError(t, err)
	op, err := s.AdmitToolOperation(t.Context(), owner, grant.GrantID, token, "client1", "unknown-tool", "exec", []byte(`{"cmd":"fixture"}`))
	require.NoError(t, err)
	require.NoError(t, s.RecordToolResult(t.Context(), owner, op.ID, "client1", []byte(`{"unknown":true}`), "unknown"))
	require.NoError(t, s.Cancel(t.Context(), owner, task.RunID))
	requireTeamContextError(t, s.ReconcileQuiescence(t.Context(), owner, task.RunID, "client1"), "team_operations_unresolved")
	assertDispatchLifecycle(t, s, dispatch.ID, "pending", "leased")
	require.NoError(t, s.RecordToolResult(t.Context(), owner, op.ID, "client1", []byte(`{"exit_code":0}`), "completed"))
	require.NoError(t, s.ReconcileQuiescence(t.Context(), owner, task.RunID, "client1"))
	assertDispatchLifecycle(t, s, dispatch.ID, "pending", "leased", "canceled")
}

func TestTeamDispatchLifecycleCancelClosesOnlyOwnedQuiescedAdmission(t *testing.T) {
	for _, lease := range []bool{false, true} {
		t.Run(map[bool]string{false: "pending", true: "leased"}[lease], func(t *testing.T) {
			s, owner, task, dispatch, token := newDispatchGrantReplayFixture(t)
			states := []string{"pending"}
			if lease {
				_, err := s.IssueGrantWithDispatchToken(t.Context(), owner, task.RunID, task.ID, "client1", dispatch.ID, token)
				require.NoError(t, err)
				states = append(states, "leased")
			}
			foreign := *dispatch
			foreign.ID, foreign.RunID, foreign.OwnerKey = common.GetUUID(), "other-run", "other-owner"
			require.NoError(t, s.DB.Create(&foreign).Error)
			require.NoError(t, s.Cancel(t.Context(), owner, task.RunID))
			assertDispatchLifecycle(t, s, dispatch.ID, states...)
			require.NoError(t, s.ReconcileQuiescence(t.Context(), owner, task.RunID, "client1"))
			assertDispatchLifecycle(t, s, dispatch.ID, append(states, "canceled")...)
			var after model.TeamDispatchRecord
			require.NoError(t, s.DB.First(&after, "id = ?", foreign.ID).Error)
			assert.Equal(t, foreign, after)
		})
	}
}
