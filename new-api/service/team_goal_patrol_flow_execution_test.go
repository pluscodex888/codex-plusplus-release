package service

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func flowExecutionFixture(t *testing.T, kind string) (TeamRunService, TeamOwner, *TeamFlowCheckExecutionPrepared, dto.TeamFlowCheckClaimRequest, model.TeamRoleQuote) {
	t.Helper()
	t.Setenv("TEAM_FLOW_CHECK_ENABLED", "false")
	t.Setenv("TEAM_FLOW_CHECK_EXECUTION_ENABLED", "false")
	s, _, owner, run := newPatrolProducerFixture(t, func(e *dto.TeamContextEnvelope) {
		var caps map[string]json.RawMessage
		require.NoError(t, common.Unmarshal(e.ToolsCapabilities, &caps))
		caps["flow_check_lane"] = json.RawMessage(`{"schema":"team-flow-check-lane/v1","scheduling":"independent","max_parallel":2}`)
		e.ToolsCapabilities, _ = common.Marshal(caps)
		e.CapabilitiesDigest, _ = TeamJSONDigest(e.ToolsCapabilities)
	})
	require.NoError(t, s.DB.AutoMigrate(&model.TeamGoalPatrolCheck{}, &model.TeamRoleQuote{}))
	t.Setenv("TEAM_FLOW_CHECK_ENABLED", "true")
	flowCheckReport(t, s, run, time.Now().Unix())
	t.Setenv("TEAM_FLOW_CHECK_EXECUTION_ENABLED", "true")
	var check model.TeamGoalPatrolCheck
	require.NoError(t, s.DB.Where("canonical_root_id = ? AND kind = ?", run.ID, kind).First(&check).Error)
	p, err := s.PrepareFlowCheckExecution(t.Context(), owner, run.ID, check.ID, run.ClientInstanceID)
	require.NoError(t, err)
	req := dto.TeamFlowCheckClaimRequest{Schema: teamFlowClaimSchema, ClientInstanceID: run.ClientInstanceID, ClaimKey: "flow-claim-key", GrantToken: strings.Repeat("a", 64)}
	digest, _ := TeamJSONDigest([]byte(`{"fixture":"synthetic-price"}`))
	quote := model.TeamRoleQuote{ID: common.GetUUID(), RunID: run.ID, TaskID: p.Task.ID, OwnerKey: run.OwnerKey, Model: p.Task.Model, ReasoningEffort: p.Task.ReasoningEffort, InputSnapshotID: run.InputSnapshotID, PriceDigest: digest, PricesJSON: `{"fixture":"synthetic-price"}`, EstimatedInputBytes: p.InputBytes, MaxOutputTokens: 8192, EstimatedQuota: 500, ExpiresAt: time.Now().Unix() + 3600, CreatedAt: time.Now().Unix()}
	return s, owner, p, req, quote
}
func claimFlowFixture(t *testing.T, s TeamRunService, owner TeamOwner, p *TeamFlowCheckExecutionPrepared, req dto.TeamFlowCheckClaimRequest, quote model.TeamRoleQuote) *dto.TeamFlowCheckClaim {
	t.Helper()
	claim, err := s.ClaimFlowCheckExecution(t.Context(), owner, p.Run.ID, p.Check.ID, req, quote, time.Now().Unix()+600)
	require.NoError(t, err)
	return claim
}
func flowRelayFixture(t *testing.T, s TeamRunService, owner TeamOwner, p *TeamFlowCheckExecutionPrepared, claim *dto.TeamFlowCheckClaim) (*TeamRoleRelay, *relaycommon.RelayInfo) {
	t.Helper()
	meta := TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: p.Run.ID, TaskID: claim.Grant.TaskID, GrantID: claim.Grant.GrantID, GrantToken: claim.Grant.Token, ClientInstanceID: claim.Grant.ClientInstanceID, ModelStepIdempotencyKey: claim.ModelStepIdempotencyKey, BundleDigest: claim.Grant.BundleDigest}
	body, _ := common.Marshal(map[string]any{"model": p.Task.Model, "input": "Perform the assigned read-only check", "max_output_tokens": claim.MaxOutputTokens})
	a, err := s.AuthorizeRoleRelay(t.Context(), owner, meta, body)
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{UserId: owner.UserID, AnswerUserID: owner.AnswerUserID, OriginModelName: p.Task.Model, ReasoningEffort: p.Task.ReasoningEffort, PriceData: types.PriceData{UsePrice: true, ModelPrice: 0.001, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
	return &TeamRoleRelay{Service: s, Authorization: a}, info
}

func TestTeamFlowExecutionGateOffNoDatabase(t *testing.T) {
	t.Setenv("TEAM_FLOW_CHECK_EXECUTION_ENABLED", "false")
	_, err := (TeamRunService{}).PrepareFlowCheckExecution(t.Context(), TeamOwner{}, "run", strings.Repeat("a", 64), "client")
	requireTeamContextError(t, err, "team_flow_execution_disabled")
}

func TestTeamFlowExecutionActiveWaitStates(t *testing.T) {
	for _, state := range []string{"planning", "awaiting_client_commit", "running", "awaiting_quiescence", "awaiting_user"} {
		for _, kind := range []string{TeamAssistantFlowCheck, TeamExpertFlowCheck} {
			t.Run(state+"/"+kind, func(t *testing.T) {
				s, owner, p, req, quote := flowExecutionFixture(t, kind)
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", p.Run.ID).Update("state", state).Error)
				claim := claimFlowFixture(t, s, owner, p, req, quote)
				replay := claimFlowFixture(t, s, owner, p, req, quote)
				assert.True(t, replay.Replay)
				assert.False(t, replay.ReconciliationRequired)
				assert.Equal(t, claim.Grant, replay.Grant)
				assert.Empty(t, claim.Grant.AllowedTools)
				assert.Empty(t, claim.Grant.WritePaths)
				relay, info := flowRelayFixture(t, s, owner, p, claim)
				_, err := relay.Reserve(t.Context(), info)
				require.NoError(t, err)
				require.NoError(t, relay.BeginWireSend(t.Context(), "responses", relay.Authorization.Request))
				current, err := s.Read(t.Context(), owner, p.Run.ID)
				require.NoError(t, err)
				assert.Equal(t, state, current.State, "read-only checks do not accept plans, user decisions or resume business work")
				assert.Equal(t, p.Run.Version, current.Version)
				assert.Equal(t, p.Run.WorkerEpoch, current.WorkerEpoch)
				assert.Equal(t, p.Run.InputSnapshotID, current.InputSnapshotID)
				assert.Equal(t, p.Run.StartedModelSteps+1, current.StartedModelSteps)
				assert.Equal(t, p.Run.ReservedQuota+quote.EstimatedQuota, current.ReservedQuota)
			})
		}
	}
}

func TestTeamFlowExecutionInactiveStatesDenied(t *testing.T) {
	for _, state := range []string{"paused", "cancel_requested", "canceled", "completed", "failed", "unknown_state"} {
		t.Run(state, func(t *testing.T) {
			s, owner, p, req, quote := flowExecutionFixture(t, TeamAssistantFlowCheck)
			setState := func(state string) {
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", p.Run.ID).Update("state", state).Error)
			}
			setState(state)
			_, err := s.ClaimFlowCheckExecution(t.Context(), owner, p.Run.ID, p.Check.ID, req, quote, time.Now().Unix()+600)
			requireTeamContextError(t, err, "team_flow_run_not_active")
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("flow_check_id = ?", p.Check.ID).Count(&count).Error)
			assert.Zero(t, count)
			setState("running")
			claim := claimFlowFixture(t, s, owner, p, req, quote)
			relay, info := flowRelayFixture(t, s, owner, p, claim)
			setState(state)
			replay := claimFlowFixture(t, s, owner, p, req, quote)
			assert.True(t, replay.ReconciliationRequired)
			assert.Equal(t, claim.StepID, replay.StepID)
			_, err = relay.Reserve(t.Context(), info)
			require.Error(t, err)
			setState("running")
			_, err = relay.Reserve(t.Context(), info)
			require.NoError(t, err)
			setState(state)
			require.Error(t, relay.BeginWireSend(t.Context(), "responses", relay.Authorization.Request))
			var step model.TeamModelStep
			require.NoError(t, s.DB.First(&step, "id = ?", claim.StepID).Error)
			assert.Equal(t, "reserved", step.State)
			assert.Zero(t, step.SentAt)
		})
	}
}

func TestTeamFlowExecutionOrdinaryRunStateGateUnchanged(t *testing.T) {
	for _, state := range []string{"planning", "awaiting_client_commit", "awaiting_quiescence", "awaiting_user"} {
		t.Run(state, func(t *testing.T) {
			s, owner, p, req, quote := flowExecutionFixture(t, TeamExpertFlowCheck)
			claimFlowFixture(t, s, owner, p, req, quote)
			var task model.TeamTask
			require.NoError(t, s.DB.Where("run_id = ? AND state = ?", p.Run.ID, "ready").First(&task).Error)
			grant, err := s.IssueGrant(t.Context(), owner, p.Run.ID, task.ID, p.Run.ClientInstanceID)
			require.NoError(t, err, "ordinary running baseline remains admitted")
			require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", p.Run.ID).Update("state", state).Error)
			_, err = s.IssueGrant(t.Context(), owner, p.Run.ID, task.ID, p.Run.ClientInstanceID)
			requireTeamContextError(t, err, "team_grant_denied")
			meta := TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: p.Run.ID, TaskID: task.ID, GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: p.Run.ClientInstanceID, ModelStepIdempotencyKey: "ordinary-wait-gate", BundleDigest: grant.BundleDigest}
			body, err := common.Marshal(map[string]any{"model": task.Model, "input": "ordinary work must retain its original state gate"})
			require.NoError(t, err)
			_, err = s.AuthorizeRoleRelay(t.Context(), owner, meta, body)
			requireTeamContextError(t, err, "team_grant_denied")
		})
	}
}

func TestTeamFlowExecutionFrozenMaxOutputTokens(t *testing.T) {
	for _, kind := range []string{TeamAssistantFlowCheck, TeamExpertFlowCheck} {
		t.Run(kind, func(t *testing.T) {
			s, owner, p, req, quote := flowExecutionFixture(t, kind)
			quote.MaxOutputTokens = 3072
			authorizationDeadline := time.Now().Unix() + 120
			claim, err := s.ClaimFlowCheckExecution(t.Context(), owner, p.Run.ID, p.Check.ID, req, quote, authorizationDeadline)
			require.NoError(t, err)
			require.Equal(t, 3072, claim.MaxOutputTokens)
			assert.Equal(t, authorizationDeadline, claim.DeadlineAt)
			assert.Equal(t, claim.DeadlineAt, claim.Grant.ExpiresAt)
			prepared, err := s.ReadRoleBundle(t.Context(), owner, p.Run.ID, claim.Grant.TaskID)
			require.NoError(t, err)
			assert.Equal(t, claim.DeadlineAt, prepared.Bundle.Deadline)
			wire, err := common.Marshal(claim)
			require.NoError(t, err)
			var fields map[string]json.RawMessage
			require.NoError(t, common.Unmarshal(wire, &fields))
			assert.JSONEq(t, `3072`, string(fields["max_output_tokens"]))
			quote.MaxOutputTokens = 16384 // A retry cannot replace frozen pricing inputs.
			replay := claimFlowFixture(t, s, owner, p, req, quote)
			assert.True(t, replay.Replay)
			assert.False(t, replay.ReconciliationRequired)
			assert.Equal(t, claim.MaxOutputTokens, replay.MaxOutputTokens)
			_, _ = flowRelayFixture(t, s, owner, p, replay)
			require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", claim.Grant.GrantID).Update("expires_at", time.Now().Unix()-1).Error)
			replay = claimFlowFixture(t, s, owner, p, req, quote)
			assert.True(t, replay.ReconciliationRequired)
			assert.Equal(t, claim.MaxOutputTokens, replay.MaxOutputTokens)
			assert.Equal(t, claim.DeadlineAt, replay.DeadlineAt)
			assert.Equal(t, claim.StepID, replay.StepID)
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamRoleQuote{}).Where("run_id = ?", p.Run.ID).Count(&count).Error)
			assert.EqualValues(t, 1, count)
		})
	}
}

func TestTeamFlowExecutionRejectsInconsistentFrozenTokenLimit(t *testing.T) {
	s, owner, p, req, quote := flowExecutionFixture(t, TeamAssistantFlowCheck)
	claimFlowFixture(t, s, owner, p, req, quote)
	require.NoError(t, s.DB.Model(&model.TeamGoalPatrolCheck{}).Where("id = ?", p.Check.ID).Update("execution_max_output_tokens", 4096).Error)
	_, err := s.ClaimFlowCheckExecution(t.Context(), owner, p.Run.ID, p.Check.ID, req, quote, time.Now().Unix()+600)
	requireTeamContextError(t, err, "team_flow_contract_invalid")
}
func TestTeamFlowExecutionClaimOriginalIdentityAndBudget(t *testing.T) {
	for _, kind := range []string{TeamAssistantFlowCheck, TeamExpertFlowCheck} {
		t.Run(kind, func(t *testing.T) {
			s, owner, p, req, quote := flowExecutionFixture(t, kind)
			require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("run_id = ?", p.Run.ID).Update("state", "waiting_tool").Error)
			require.NoError(t, s.DB.Create(&model.TeamModelStep{ID: common.GetUUID(), RunID: p.Run.ID, TaskID: "ordinary-stuck", IdempotencyKey: "ordinary-unknown", State: "unknown"}).Error)
			before, err := s.Read(t.Context(), owner, p.Run.ID)
			require.NoError(t, err)
			claim := claimFlowFixture(t, s, owner, p, req, quote)
			assert.Len(t, claim.Grant.TaskID, 32)
			assert.Empty(t, claim.Grant.AllowedTools)
			assert.Empty(t, claim.Grant.WritePaths)
			if kind == TeamExpertFlowCheck {
				assert.Equal(t, p.report.ExpertScheduledTaskID, claim.Grant.TaskID)
			}
			replay := claimFlowFixture(t, s, owner, p, req, quote)
			assert.True(t, replay.Replay)
			assert.Equal(t, claim.Grant.GrantID, replay.Grant.GrantID)
			assert.Equal(t, claim.DeadlineAt, replay.DeadlineAt)
			after, err := s.Read(t.Context(), owner, p.Run.ID)
			require.NoError(t, err)
			assert.Equal(t, before.StartedModelSteps+1, after.StartedModelSteps)
			assert.Equal(t, before.ReservedQuota+500, after.ReservedQuota)
			assert.Equal(t, before.EventSequence, after.EventSequence)
			var quotes int64
			require.NoError(t, s.DB.Model(&model.TeamRoleQuote{}).Count(&quotes).Error)
			assert.EqualValues(t, 1, quotes)
			other := req
			other.ClientInstanceID = "other-client"
			_, err = s.ClaimFlowCheckExecution(t.Context(), owner, p.Run.ID, p.Check.ID, other, quote, time.Now().Unix()+600)
			require.Error(t, err)
			other = req
			other.ClaimKey = "different-key"
			_, err = s.ClaimFlowCheckExecution(t.Context(), owner, p.Run.ID, p.Check.ID, other, quote, time.Now().Unix()+600)
			require.Error(t, err)
			_, err = s.RenewGrant(t.Context(), owner, p.Run.ID, claim.Grant.GrantID, claim.Grant.Token, req.ClientInstanceID)
			requireTeamContextError(t, err, "team_flow_fixed_deadline")
		})
	}
}
func TestTeamFlowExecutionTwoInstancesReplayOneReservation(t *testing.T) {
	s, owner, p, req, quote := flowExecutionFixture(t, TeamAssistantFlowCheck)
	s2 := TeamRunService{DB: s.DB}
	start := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]*dto.TeamFlowCheckClaim, 2)
	errs := make([]error, 2)
	for i, service := range []TeamRunService{s, s2} {
		wg.Add(1)
		go func(i int, service TeamRunService) {
			defer wg.Done()
			<-start
			results[i], errs[i] = service.ClaimFlowCheckExecution(t.Context(), owner, p.Run.ID, p.Check.ID, req, quote, time.Now().Unix()+600)
		}(i, service)
	}
	close(start)
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	assert.Equal(t, results[0].StepID, results[1].StepID)
	run, err := s.Read(t.Context(), owner, p.Run.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 1, run.StartedModelSteps)
	assert.EqualValues(t, 500, run.ReservedQuota)
}
func TestTeamFlowExecutionRelayTakesPreparedStepOnce(t *testing.T) {
	s, owner, p, req, quote := flowExecutionFixture(t, TeamAssistantFlowCheck)
	claim := claimFlowFixture(t, s, owner, p, req, quote)
	o, info := flowRelayFixture(t, s, owner, p, claim)
	quota, err := o.Reserve(t.Context(), info)
	require.NoError(t, err)
	assert.Equal(t, 500, quota)
	assert.Equal(t, claim.StepID, o.Step.ID)
	duplicate := &TeamRoleRelay{Service: s, Authorization: o.Authorization}
	_, err = duplicate.Reserve(t.Context(), info)
	require.Error(t, err)
	run, err := s.Read(t.Context(), owner, p.Run.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 1, run.StartedModelSteps)
	assert.EqualValues(t, 500, run.ReservedQuota)
	require.NoError(t, o.BeginWireSend(t.Context(), "responses", o.Authorization.Request))
	require.Error(t, o.BeginWireSend(t.Context(), "responses", o.Authorization.Request))
	require.NoError(t, o.Finish(t.Context()))
	run, err = s.Read(t.Context(), owner, p.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, "running", run.State)
	assert.EqualValues(t, 500, run.ReservedQuota)
	replay := claimFlowFixture(t, s, owner, p, req, quote)
	assert.True(t, replay.ReconciliationRequired)
	assert.Equal(t, claim.StepID, replay.StepID)
	var ordinary int64
	require.NoError(t, teamOrdinarySteps(s.DB, *run).Where("run_id = ? AND state = ?", run.ID, "unknown").Count(&ordinary).Error)
	assert.Zero(t, ordinary)
	o.Billing.recordBilling(500, nil)
	o.ObserveResponse([]byte(`{"status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":1,"total_tokens":11}}`))
	require.NoError(t, o.Finish(t.Context()))
	run, err = s.Read(t.Context(), owner, p.Run.ID)
	require.NoError(t, err)
	assert.EqualValues(t, 0, run.ReservedQuota)
	assert.EqualValues(t, 500, run.SettledQuota)
	var check model.TeamGoalPatrolCheck
	require.NoError(t, s.DB.First(&check, "id = ?", p.Check.ID).Error)
	assert.Equal(t, "awaiting_result_validation", check.State, "provider terminal cannot finish the check or release its pending slot")
	assert.NotEmpty(t, check.OriginalResultDigest)
}
func TestTeamFlowExecutionScopeAndToolBoundaries(t *testing.T) {
	s, owner, p, req, quote := flowExecutionFixture(t, TeamAssistantFlowCheck)
	claim := claimFlowFixture(t, s, owner, p, req, quote)
	o, _ := flowRelayFixture(t, s, owner, p, claim)
	body, _ := common.Marshal(map[string]any{"model": p.Task.Model, "input": "x", "tools": []any{map[string]any{"type": "web_search"}}})
	_, err := s.AuthorizeRoleRelay(t.Context(), owner, o.Authorization.Metadata, body)
	require.Error(t, err)
	_, err = s.ReserveModelStep(t.Context(), owner, claim.Grant.GrantID, claim.Grant.Token, req.ClientInstanceID, "fake-direct", []byte(`{}`), 0)
	requireTeamContextError(t, err, "team_flow_trusted_relay_required")
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", p.Run.ID).Update("session_id", "other-session").Error)
	_, err = s.AuthorizeRoleRelay(t.Context(), owner, o.Authorization.Metadata, []byte(`{}`))
	require.Error(t, err)
	replay := claimFlowFixture(t, s, owner, p, req, quote)
	assert.True(t, replay.ReconciliationRequired)
	assert.Equal(t, claim.DeadlineAt, replay.DeadlineAt)
}

func TestTeamFlowExecutionOriginalDescriptorAfterScopeChange(t *testing.T) {
	s, owner, p, req, quote := flowExecutionFixture(t, TeamAssistantFlowCheck)
	claim := claimFlowFixture(t, s, owner, p, req, quote)
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", p.Run.ID).Updates(map[string]any{"workspace_id": "other-workspace", "capabilities_digest": strings.Repeat("b", 64), "version": p.Run.Version + 1}).Error)
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", claim.Grant.TaskID).Updates(map[string]any{"model": "changed-model", "reasoning_effort": "low", "role_key": model.TeamRoleMainProgram}).Error)
	replay := claimFlowFixture(t, s, owner, p, req, quote)
	assert.True(t, replay.ReconciliationRequired)
	assert.Equal(t, claim.Grant, replay.Grant)
	assert.Equal(t, claim.DeadlineAt, replay.DeadlineAt)
}

func TestTeamFlowExecutionReplayTaskOnlyDrift(t *testing.T) {
	for _, field := range []string{"version", "specification", "model", "reasoning_effort", "role_key", "plan_version", "worker_epoch", "state", "started_model_steps", "max_model_steps"} {
		t.Run(field, func(t *testing.T) {
			s, owner, p, req, quote := flowExecutionFixture(t, TeamAssistantFlowCheck)
			claim := claimFlowFixture(t, s, owner, p, req, quote)
			before, err := s.Read(t.Context(), owner, p.Run.ID)
			require.NoError(t, err)
			var value any = "changed"
			if field == "version" || field == "plan_version" || field == "worker_epoch" || field == "started_model_steps" || field == "max_model_steps" {
				value = int64(999)
			}
			require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", claim.Grant.TaskID).Update(field, value).Error)
			replay := claimFlowFixture(t, s, owner, p, req, quote)
			assert.True(t, replay.ReconciliationRequired)
			assert.Equal(t, claim.Grant, replay.Grant)
			assert.Equal(t, claim.DeadlineAt, replay.DeadlineAt)
			after, err := s.Read(t.Context(), owner, p.Run.ID)
			require.NoError(t, err)
			assert.Equal(t, *before, *after, "run scope and accounting stay unchanged")
		})
	}
}

func TestTeamFlowExecutionDeadlinePauseAndBudget(t *testing.T) {
	for _, mode := range []string{"deadline", "paused", "budget", "original_bundle"} {
		t.Run(mode, func(t *testing.T) {
			s, owner, p, req, quote := flowExecutionFixture(t, TeamExpertFlowCheck)
			if mode == "deadline" {
				quote.ExpiresAt = time.Now().Unix() - 1
			}
			if mode == "paused" {
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", p.Run.ID).Update("state", "paused").Error)
			}
			if mode == "budget" {
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", p.Run.ID).Update("max_cost_quota", 499).Error)
			}
			if mode == "original_bundle" {
				require.NoError(t, s.DB.Create(&model.TeamRoleBundleRecord{ID: common.GetUUID(), RunID: p.Run.ID, TaskID: p.Task.ID}).Error)
			}
			_, err := s.ClaimFlowCheckExecution(t.Context(), owner, p.Run.ID, p.Check.ID, req, quote, time.Now().Unix()+600)
			require.Error(t, err)
			for _, table := range []any{&model.TeamGrant{}, &model.TeamModelStep{}, &model.TeamRoleQuote{}} {
				var count int64
				require.NoError(t, s.DB.Model(table).Count(&count).Error)
				assert.Zero(t, count)
			}
		})
	}
}

func TestTeamFlowExecutionLaneAndForgedPurposeStayDenied(t *testing.T) {
	s, owner, p, _, _ := flowExecutionFixture(t, TeamAssistantFlowCheck)
	var receipt model.TeamContextReceipt
	require.NoError(t, s.DB.First(&receipt, "id = ?", p.Run.InputSnapshotID).Error)
	run := p.Run
	run.CapabilitiesDigest = strings.Repeat("f", 64)
	require.Error(t, validateTeamFlowLane(run, receipt))
	task := model.TeamTask{ID: common.GetUUID(), RunID: p.Run.ID, Purpose: teamFlowAssistantPurpose, RoleKey: model.TeamRoleAssistant, State: "running", MaxModelSteps: 1, StartedModelSteps: 1}
	require.NoError(t, s.DB.Create(&task).Error)
	var count int64
	require.NoError(t, teamOrdinaryTasks(s.DB, p.Run).Where("id = ?", task.ID).Count(&count).Error)
	assert.EqualValues(t, 1, count, "purpose does not exempt ordinary active work")
	_, err := s.PrepareFlowCheckExecution(t.Context(), TeamOwner{UserID: owner.UserID, AnswerUserID: "foreign"}, p.Run.ID, p.Check.ID, p.Run.ClientInstanceID)
	require.Error(t, err)
}

func TestTeamFlowExecutionExpertDoesNotBlockOrdinaryGrantOrRelay(t *testing.T) {
	s, owner, p, req, quote := flowExecutionFixture(t, TeamExpertFlowCheck)
	claim := claimFlowFixture(t, s, owner, p, req, quote)
	flow, info := flowRelayFixture(t, s, owner, p, claim)
	_, err := flow.Reserve(t.Context(), info)
	require.NoError(t, err)
	require.NoError(t, flow.BeginWireSend(t.Context(), "responses", flow.Authorization.Request))
	require.NoError(t, flow.Finish(t.Context()))
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND state = ?", p.Run.ID, "ready").First(&task).Error)
	grant, err := s.IssueGrant(t.Context(), owner, p.Run.ID, task.ID, p.Run.ClientInstanceID)
	require.NoError(t, err)
	meta := TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: p.Run.ID, TaskID: task.ID, GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: p.Run.ClientInstanceID, ModelStepIdempotencyKey: "ordinary-after-flow", BundleDigest: grant.BundleDigest}
	body, _ := common.Marshal(map[string]any{"model": task.Model, "input": "ordinary task continues"})
	a, err := s.AuthorizeRoleRelay(t.Context(), owner, meta, body)
	require.NoError(t, err)
	ordinary := &TeamRoleRelay{Service: s, Authorization: a}
	ordinaryInfo := *info
	ordinaryInfo.OriginModelName = task.Model
	ordinaryInfo.ReasoningEffort = task.ReasoningEffort
	_, err = ordinary.Reserve(t.Context(), &ordinaryInfo)
	require.NoError(t, err)
}

func TestTeamFlowExecutionCancelPreparedAndClaimedAccounting(t *testing.T) {
	for _, reserve := range []bool{false, true} {
		t.Run(map[bool]string{false: "prepared", true: "relay_claimed"}[reserve], func(t *testing.T) {
			s, owner, p, req, quote := flowExecutionFixture(t, TeamAssistantFlowCheck)
			claim := claimFlowFixture(t, s, owner, p, req, quote)
			var o *TeamRoleRelay
			if reserve {
				var info *relaycommon.RelayInfo
				o, info = flowRelayFixture(t, s, owner, p, claim)
				_, err := o.Reserve(t.Context(), info)
				require.NoError(t, err)
			}
			require.NoError(t, s.Cancel(t.Context(), owner, p.Run.ID))
			if reserve {
				requireTeamContextError(t, s.ReconcileQuiescence(t.Context(), owner, p.Run.ID, p.Run.ClientInstanceID), "team_operations_unresolved")
				o.Billing.recordBilling(0, nil)
				require.NoError(t, o.Finish(t.Context()))
			}
			require.NoError(t, s.ReconcileQuiescence(t.Context(), owner, p.Run.ID, p.Run.ClientInstanceID))
			run, err := s.Read(t.Context(), owner, p.Run.ID)
			require.NoError(t, err)
			assert.Zero(t, run.ReservedQuota)
			assert.Equal(t, "canceled", run.State)
			replay := claimFlowFixture(t, s, owner, p, req, quote)
			assert.True(t, replay.ReconciliationRequired)
			assert.Equal(t, claim.StepID, replay.StepID)
		})
	}
}

func TestTeamFlowExecutionProjectionPreservesOriginalTerminal(t *testing.T) {
	for _, kind := range []string{TeamAssistantFlowCheck, TeamExpertFlowCheck} {
		t.Run(kind, func(t *testing.T) {
			s, owner, p, req, quote := flowExecutionFixture(t, kind)
			claim := claimFlowFixture(t, s, owner, p, req, quote)
			view, err := s.ListFlowChecks(t.Context(), owner, p.Run.ID)
			require.NoError(t, err)
			for _, item := range view.Items {
				if item.ID == claim.CheckID {
					assert.Equal(t, "inspect_original_prepared_step", item.NextAction)
				}
			}
			o, info := flowRelayFixture(t, s, owner, p, claim)
			_, err = o.Reserve(t.Context(), info)
			require.NoError(t, err)
			require.NoError(t, o.BeginWireSend(t.Context(), "responses", o.Authorization.Request))
			o.Billing.recordBilling(500, nil)
			o.ObserveResponse([]byte(`{"status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":1,"total_tokens":11}}`))
			require.NoError(t, o.Finish(t.Context()))
			var before model.TeamGoalPatrolCheck
			require.NoError(t, s.DB.First(&before, "id = ?", claim.CheckID).Error)
			// A stale patrol result must not overwrite the independent check's
			// trusted provider evidence, including for the original expert role.
			require.NoError(t, s.DB.Model(&model.TeamGoalPatrolReport{}).Where("id = ?", p.Check.ReportID).Update("expert_result_digest", strings.Repeat("f", 64)).Error)
			view, err = s.ListFlowChecks(t.Context(), owner, p.Run.ID)
			require.NoError(t, err)
			found := false
			for _, item := range view.Items {
				if item.ID == claim.CheckID {
					found = true
					assert.Equal(t, "awaiting_result_validation", item.State)
					assert.Equal(t, "validate_original_model_result", item.NextAction)
					assert.Equal(t, before.OriginalResultDigest, item.OriginalResultDigest)
					assert.Equal(t, claim.StepID, item.OriginalModelStepID)
					assert.False(t, item.CheckPerformed)
					assert.Equal(t, "none", item.Authorization)
				}
			}
			assert.True(t, found)
			var after model.TeamGoalPatrolCheck
			require.NoError(t, s.DB.First(&after, "id = ?", claim.CheckID).Error)
			assert.Equal(t, before, after, "projection never updates the original fact")
		})
	}
}
