package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamBudgetDefaultRequiresConfiguredVersionAndPreservesReplay(t *testing.T) {
	t.Setenv("TEAM_DEFAULT_MAX_MODEL_STEPS", "")
	t.Setenv("TEAM_DEFAULT_MAX_COST_QUOTA", "")
	require.False(t, ReadTeamDefaultBudget().Configured)
	s, _, owner, _, receipt := teamRunFixture(t)
	request := dto.TeamStartRequest{Model: "team:11", ContextReceiptID: receipt.SnapshotID, ClientTurnID: "turn1", IdempotencyKey: "start1", Input: json.RawMessage(`"开发并测试"`)}
	_, err := s.Start(context.Background(), owner, request)
	requireTeamContextError(t, err, "team_budget_required")
	t.Setenv("TEAM_DEFAULT_MAX_MODEL_STEPS", "8")
	t.Setenv("TEAM_DEFAULT_MAX_COST_QUOTA", "10000")
	policy := ReadTeamDefaultBudget()
	require.True(t, policy.Configured)
	request.BudgetPolicyVersion = policy.PolicyVersion
	request.MaxCostQuota = 1
	_, err = s.Start(context.Background(), owner, request)
	requireTeamContextError(t, err, "team_budget_policy_mismatch")
	request.MaxCostQuota = 0
	run, err := s.Start(context.Background(), owner, request)
	require.NoError(t, err)
	stored, err := s.Read(context.Background(), owner, run.RunID)
	require.NoError(t, err)
	require.Equal(t, 8, stored.MaxModelSteps)
	require.EqualValues(t, 10000, stored.MaxCostQuota)
	require.Equal(t, policy.PolicyVersion, stored.BudgetPolicyVersion)
	t.Setenv("TEAM_DEFAULT_MAX_COST_QUOTA", "20000")
	replay, err := s.Start(context.Background(), owner, request)
	require.NoError(t, err)
	require.Equal(t, run, replay)
	requireTeamContextError(t, resolveTeamBudget(&request), "team_budget_policy_changed")
}

func TestTeamBudgetNoImplicitCostAndStrictConfiguration(t *testing.T) {
	for _, value := range []string{"0", "-1", "bad", "2147483648"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("TEAM_DEFAULT_MAX_MODEL_STEPS", "10")
			t.Setenv("TEAM_DEFAULT_MAX_COST_QUOTA", value)
			require.False(t, ReadTeamDefaultBudget().Configured)
		})
	}
	request := dto.TeamStartRequest{MaxModelSteps: 2, MaxCostQuota: 100}
	require.NoError(t, resolveTeamBudget(&request), "explicit user budgets are independent from server defaults")
}

func TestTeamBudgetExplicitStartReplayAfterGrantAndPolicyChange(t *testing.T) {
	t.Setenv("TEAM_DEFAULT_MAX_MODEL_STEPS", "8")
	t.Setenv("TEAM_DEFAULT_MAX_COST_QUOTA", "10000")
	policy := ReadTeamDefaultBudget()
	require.True(t, policy.Configured)
	s, contexts, owner, envelope, receipt := teamRunFixture(t)
	ctx := context.Background()
	request := dto.TeamStartRequest{
		Model: "team:11", ContextReceiptID: receipt.SnapshotID,
		ClientTurnID: "turn1", IdempotencyKey: "start1", Input: []byte(`"开发并测试"`),
		MaxModelSteps: policy.MaxModelSteps, MaxCostQuota: policy.MaxCostQuota,
		BudgetPolicyVersion: policy.PolicyVersion,
	}
	savedStartBody, err := common.Marshal(request)
	require.NoError(t, err)
	accepted, err := s.Start(ctx, owner, request)
	require.NoError(t, err)
	acceptTeamPlan(t, s, contexts, owner, envelope, receipt, accepted)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", accepted.RunID, "code").First(&task).Error)
	grant, err := s.IssueGrant(ctx, owner, accepted.RunID, task.ID, "client1")
	require.NoError(t, err)
	require.NotEmpty(t, grant.GrantID)
	before, err := s.Read(ctx, owner, accepted.RunID)
	require.NoError(t, err)
	require.NotEqual(t, receipt.SnapshotID, before.InputSnapshotID, "real plan commit/ACK advances the current receipt")
	require.Equal(t, "running", before.State)

	// A lost grant response must not turn a retry into another user turn, grant,
	// model call or tool operation, even when capabilities now advertise a new budget.
	counts := make(map[string]int64)
	for _, table := range []string{"team_run_turns", "team_tasks", "team_grants", "team_run_events", "team_model_steps", "team_tool_operations"} {
		var count int64
		require.NoError(t, s.DB.Table(table).Where("run_id = ?", accepted.RunID).Count(&count).Error)
		counts[table] = count
	}
	require.EqualValues(t, 1, counts["team_grants"])
	require.Zero(t, counts["team_model_steps"])
	require.Zero(t, counts["team_tool_operations"])
	t.Setenv("TEAM_DEFAULT_MAX_MODEL_STEPS", "16")
	t.Setenv("TEAM_DEFAULT_MAX_COST_QUOTA", "20000")
	newPolicy := ReadTeamDefaultBudget()
	require.NotEqual(t, policy.PolicyVersion, newPolicy.PolicyVersion)
	var original dto.TeamStartRequest
	require.NoError(t, common.Unmarshal(savedStartBody, &original))
	replayed, err := s.Start(ctx, owner, original)
	require.NoError(t, err)
	assert.Equal(t, accepted.RunID, replayed.RunID)
	assert.Equal(t, accepted.Version, replayed.Version)
	assert.Equal(t, "running", replayed.State, "replay must not restart planning")

	for _, field := range []string{"max_model_steps", "max_cost_quota", "budget_policy_version", "context_receipt_id"} {
		t.Run(field, func(t *testing.T) {
			changed := original
			switch field {
			case "max_model_steps":
				changed.MaxModelSteps = newPolicy.MaxModelSteps
			case "max_cost_quota":
				changed.MaxCostQuota = newPolicy.MaxCostQuota
			case "budget_policy_version":
				changed.BudgetPolicyVersion = newPolicy.PolicyVersion
			case "context_receipt_id":
				changed.ContextReceiptID = before.InputSnapshotID
			}
			_, err := s.Start(ctx, owner, changed)
			requireTeamContextError(t, err, "team_idempotency_conflict")
		})
	}
	last, err := s.Start(ctx, owner, original)
	require.NoError(t, err)
	assert.Equal(t, replayed, last, "rejected retries must not poison the original request")
	after, err := s.Read(ctx, owner, accepted.RunID)
	require.NoError(t, err)
	assert.Equal(t, before, after, "run budget, epochs, current receipt and state must stay unchanged")
	for table, want := range counts {
		var got int64
		require.NoError(t, s.DB.Table(table).Where("run_id = ?", accepted.RunID).Count(&got).Error)
		assert.Equal(t, want, got, table)
	}
	var runs int64
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Count(&runs).Error)
	assert.EqualValues(t, 1, runs)
}
