package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func waitPolicyInstructions(t *testing.T, raw []byte) string {
	t.Helper()
	var body struct {
		Instructions string `json:"instructions"`
	}
	require.NoError(t, common.Unmarshal(raw, &body))
	return body.Instructions
}

func TestTeamAssistantWaitPolicyActualRequests(t *testing.T) {
	ctx := context.Background()
	t.Run("planner_and_prepared_replay", func(t *testing.T) {
		s, _, owner, attempt := plannerFixture(t)
		require.Contains(t, waitPolicyInstructions(t, []byte(attempt.RequestJSON)), teamAssistantWaitPolicyInstruction)
		require.Contains(t, waitPolicyInstructions(t, []byte(attempt.RequestJSON)), teamIncrementalSchedulingInstruction)
		require.Contains(t, waitPolicyInstructions(t, []byte(attempt.RequestJSON)), teamAssistantLinearProgressInstruction)
		original := append([]byte(nil), attempt.RequestJSON...)
		again, _, err := s.Prepare(ctx, owner, attempt.RunID, "planner1")
		require.NoError(t, err)
		require.Equal(t, attempt.ID, again.ID)
		require.Equal(t, original, []byte(again.RequestJSON))
		require.Equal(t, attempt.RequestDigest, again.RequestDigest)
	})
	t.Run("intake_planner_keeps_primary", func(t *testing.T) {
		f := newTeamWorkstreamFixture(t)
		intake, err := f.runs.Start(ctx, f.owner, f.request(t, "wait-policy"))
		require.NoError(t, err)
		attempt, _, err := (TeamPlannerService{DB: f.runs.DB}).Prepare(ctx, f.owner, intake.RunID, "wait-intake")
		require.NoError(t, err)
		require.Contains(t, waitPolicyInstructions(t, []byte(attempt.RequestJSON)), teamAssistantWaitPolicyInstruction)
		require.Contains(t, waitPolicyInstructions(t, []byte(attempt.RequestJSON)), teamIncrementalSchedulingInstruction)
		require.Contains(t, waitPolicyInstructions(t, []byte(attempt.RequestJSON)), teamAssistantLinearProgressInstruction)
		f.assertPrimaryUnchanged(t)
	})
	t.Run("assistant_relay_preserves_frozen_contract", func(t *testing.T) {
		f := newSmallDesignFixture(t, false)
		frozen, err := common.Marshal(f.bundle.Contract)
		require.NoError(t, err)
		request, err := common.Marshal(map[string]any{"model": f.source.Model, "input": "Continue the bounded assigned task"})
		require.NoError(t, err)
		meta := TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: f.run.ID, TaskID: f.source.ID,
			GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1",
			ModelStepIdempotencyKey: "wait-policy-step", BundleDigest: f.grant.BundleDigest}
		authorized, err := f.s.AuthorizeRoleRelay(ctx, f.owner, meta, request)
		require.NoError(t, err)
		require.Equal(t, model.TeamRoleAssistant, authorized.Task.RoleKey)
		require.Contains(t, waitPolicyInstructions(t, authorized.Request), teamAssistantWaitPolicyInstruction)
		require.Contains(t, waitPolicyInstructions(t, authorized.Request), teamIncrementalSchedulingInstruction)
		require.Contains(t, waitPolicyInstructions(t, authorized.Request), teamAssistantLinearProgressInstruction)
		require.Equal(t, teamAssistantLinearProgressPolicyVersion, authorized.Bundle.Contract.ProgressPolicyVersion)
		require.Equal(t, teamAssistantLinearProgressRules, authorized.Bundle.Contract.ProgressRules)
		after, err := common.Marshal(authorized.Bundle.Contract)
		require.NoError(t, err)
		require.Equal(t, frozen, after)
		require.Equal(t, f.bundle.Digest, authorized.Bundle.Digest)
		require.Equal(t, model.TeamRoleContractVersion, authorized.Bundle.Contract.ContractVersion)
	})
	t.Run("non_assistant_role_keeps_original_instructions", func(t *testing.T) {
		relay, _ := roleRelayFixture(t)
		require.NotEqual(t, model.TeamRoleAssistant, relay.Authorization.Task.RoleKey)
		require.NotContains(t, waitPolicyInstructions(t, relay.Authorization.Request), "team-assistant-wait-policy/v1")
		if relay.Authorization.Task.RoleKey != model.TeamRoleTechnicalExpert {
			require.NotContains(t, waitPolicyInstructions(t, relay.Authorization.Request), teamIncrementalSchedulingInstruction)
		}
	})
}
