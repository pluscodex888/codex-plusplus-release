package service

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamFeatureDeliveryPlannerRetainsPreparedRequest(t *testing.T) {
	s, runs, owner, attempt := plannerFixture(t)
	request, view := projectMemoryPlannerView(t, []byte(attempt.RequestJSON))
	instructions := waitPolicyInstructions(t, []byte(attempt.RequestJSON))
	require.Contains(t, instructions, teamFeatureDeliveryInstruction)
	// Persist a pre-policy prepared request in this isolated test database.
	// A source upgrade must not inject new text or recompute its digest.
	request["instructions"], _ = common.Marshal(strings.ReplaceAll(instructions, "\n\n"+teamFeatureDeliveryInstruction, ""))
	var contracts []TeamRoleContract
	require.NoError(t, common.Unmarshal(view["role_contracts"], &contracts))
	for i := range contracts {
		contracts[i].FeatureDeliveryPolicy = ""
	}
	view["role_contracts"], _ = common.Marshal(contracts)
	body, err := common.Marshal(view)
	require.NoError(t, err)
	request["input"], err = common.Marshal([]map[string]any{{"role": "user", "content": string(body)}})
	require.NoError(t, err)
	legacy, err := common.Marshal(request)
	require.NoError(t, err)
	digest, err := TeamJSONDigest(legacy)
	require.NoError(t, err)
	for _, row := range []any{&model.TeamPlannerAttempt{}, &model.TeamModelStep{}} {
		require.NoError(t, runs.DB.Model(row).Where("id = ?", attempt.ID).Updates(map[string]any{"request_json": model.TeamDocument(legacy), "request_digest": digest}).Error)
	}
	again, step, err := s.Prepare(t.Context(), owner, attempt.RunID, attempt.IdempotencyKey)
	require.NoError(t, err)
	require.Equal(t, legacy, []byte(again.RequestJSON))
	require.Equal(t, legacy, []byte(step.RequestJSON))
	require.Equal(t, digest, again.RequestDigest)
}

func TestTeamFeatureDeliveryActualRoleRequests(t *testing.T) {
	t.Run("developer", func(t *testing.T) {
		relay, _ := roleRelayFixture(t)
		require.Equal(t, model.TeamRoleMainProgram, relay.Authorization.Task.RoleKey)
		require.Contains(t, waitPolicyInstructions(t, relay.Authorization.Request), teamFeatureDeliveryInstruction)
	})
	t.Run("assistant", func(t *testing.T) {
		f := newSmallDesignFixture(t, false)
		before, err := common.Marshal(f.bundle)
		require.NoError(t, err)
		request, err := common.Marshal(map[string]any{"model": f.source.Model, "input": "Continue the bounded assigned task"})
		require.NoError(t, err)
		meta := TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: f.run.ID, TaskID: f.source.ID,
			GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1",
			ModelStepIdempotencyKey: "feature-delivery-step", BundleDigest: f.grant.BundleDigest}
		a, err := f.s.AuthorizeRoleRelay(t.Context(), f.owner, meta, request)
		require.NoError(t, err)
		require.Contains(t, waitPolicyInstructions(t, a.Request), teamFeatureDeliveryInstruction)
		after, err := common.Marshal(a.Bundle)
		require.NoError(t, err)
		require.Equal(t, before, after, "delivering guidance must not mutate frozen permissions or budget")
	})
	t.Run("expert", func(t *testing.T) {
		s, owner, run, _, grant := admittedPatrolFixture(t)
		meta := TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: run.ID, TaskID: grant.TaskID,
			GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: run.ClientInstanceID,
			ModelStepIdempotencyKey: "feature-delivery-expert", BundleDigest: grant.BundleDigest}
		request, err := common.Marshal(map[string]any{"model": grant.Model, "input": "Inspect frozen interface conflicts"})
		require.NoError(t, err)
		a, err := s.AuthorizeRoleRelay(t.Context(), owner, meta, request)
		require.NoError(t, err)
		require.Contains(t, waitPolicyInstructions(t, a.Request), teamFeatureDeliveryInstruction)
		require.Empty(t, a.Bundle.AllowedTools)
		require.Empty(t, a.Bundle.WritePaths)
	})
}

func TestTeamFeatureDeliveryLegacyBundlesPreserveBytes(t *testing.T) {
	input := roleBundleFixture(t)
	for _, policy := range []string{"", teamFeatureDeliveryPolicy, "unsupported-policy"} {
		t.Run(policy, func(t *testing.T) {
			original, err := BuildRoleBundle(input)
			require.NoError(t, err)
			original.Contract.FeatureDeliveryPolicy = policy
			original.Digest = ""
			raw, err := common.Marshal(original)
			require.NoError(t, err)
			original.Digest, err = TeamJSONDigest(raw)
			require.NoError(t, err)
			before, err := common.Marshal(original)
			require.NoError(t, err)
			replayed, err := buildRoleBundle(input, original)
			if policy == "unsupported-policy" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			after, err := common.Marshal(replayed)
			require.NoError(t, err)
			require.Equal(t, before, after)
		})
	}
}

func TestTeamFeatureDeliveryLegacyRelayHasNoAddedGuidance(t *testing.T) {
	relay, _ := roleRelayFixture(t)
	a := relay.Authorization
	a.Bundle.Contract.FeatureDeliveryPolicy = ""
	request, err := common.Marshal(map[string]any{"model": a.Task.Model, "input": "Continue original frozen work"})
	require.NoError(t, err)
	got, err := buildTeamRoleRelayRequest(a, request)
	require.NoError(t, err)
	require.NotContains(t, waitPolicyInstructions(t, got.Request), teamFeatureDeliveryPolicy)
	a.Bundle.Contract.FeatureDeliveryPolicy = "unsupported-policy"
	_, err = buildTeamRoleRelayRequest(a, request)
	require.Error(t, err)
}

func TestTeamFeatureDeliveryRoleScope(t *testing.T) {
	for _, role := range []string{model.TeamRoleAssistant, model.TeamRoleMainProgram, model.TeamRoleRegressionTesting,
		model.TeamRoleBusinessArchitecture, model.TeamRoleTechnicalArchitecture, model.TeamRoleTechnicalExpert, model.TeamRoleArt} {
		contract, err := GetTeamRoleContract(role, model.TeamRoleContractVersion)
		require.NoError(t, err)
		if role == model.TeamRoleArt {
			require.Empty(t, contract.FeatureDeliveryPolicy)
		} else {
			require.Equal(t, teamFeatureDeliveryPolicy, contract.FeatureDeliveryPolicy)
		}
	}
}
