package service

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamProjectMemoryRetentionPlannerFrozenReplay(t *testing.T) {
	s, runs, owner, attempt := plannerFixture(t)
	request, view := projectMemoryPlannerView(t, []byte(attempt.RequestJSON))
	require.JSONEq(t, `"team-project-memory-retention/v1"`, string(view["project_memory_retention_policy"]))
	guidance := waitPolicyInstructions(t, []byte(attempt.RequestJSON))
	require.Contains(t, guidance, teamProjectMemoryRetentionInstruction)
	// A pre-policy request saved in an isolated DB must not acquire policy on
	// replay, even though new requests on this binary use the added guidance.
	delete(view, "project_memory_retention_policy")
	request["instructions"], _ = common.Marshal(strings.ReplaceAll(guidance, "\n\n"+teamProjectMemoryRetentionInstruction, ""))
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
	require.NotContains(t, waitPolicyInstructions(t, []byte(again.RequestJSON)), teamProjectMemoryRetentionPolicy)
}

func TestTeamProjectMemoryRetentionAssistantActualRequest(t *testing.T) {
	f := newSmallDesignFixture(t, false)
	before, err := common.Marshal(f.bundle)
	require.NoError(t, err)
	request, err := common.Marshal(map[string]any{"model": f.source.Model, "input": "Continue the assigned work; retain the original failure and resume point"})
	require.NoError(t, err)
	meta := TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: f.run.ID, TaskID: f.source.ID,
		GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1",
		ModelStepIdempotencyKey: "memory-retention-step", BundleDigest: f.grant.BundleDigest}
	authorized, err := f.s.AuthorizeRoleRelay(t.Context(), f.owner, meta, request)
	require.NoError(t, err)
	require.Equal(t, teamProjectMemoryRetentionPolicy, authorized.Bundle.Contract.MemoryRetentionPolicy)
	require.Contains(t, waitPolicyInstructions(t, authorized.Request), teamProjectMemoryRetentionInstruction)
	after, err := common.Marshal(authorized.Bundle)
	require.NoError(t, err)
	require.Equal(t, before, after, "instruction delivery cannot expand tools, writes, budget or mutate the frozen bundle")
	relay, _ := roleRelayFixture(t)
	require.NotEqual(t, model.TeamRoleAssistant, relay.Authorization.Task.RoleKey)
	require.NotContains(t, waitPolicyInstructions(t, relay.Authorization.Request), teamProjectMemoryRetentionPolicy)
}

func TestTeamProjectMemoryRetentionLegacyBundle(t *testing.T) {
	f := newSmallDesignFixture(t, false)
	p, err := f.s.ReadRoleBundle(t.Context(), f.owner, f.run.ID, f.source.ID)
	require.NoError(t, err)
	p.Bundle.Contract.MemoryRetentionPolicy = ""
	p.Bundle.Digest = ""
	raw, err := common.Marshal(p.Bundle)
	require.NoError(t, err)
	p.Bundle.Digest, err = TeamJSONDigest(raw)
	require.NoError(t, err)
	raw, err = common.Marshal(p.Bundle)
	require.NoError(t, err)
	p.Record.Content, p.Record.Digest = model.TeamDocument(raw), p.Bundle.Digest
	require.NoError(t, f.s.DB.Save(&p.Record).Error)
	p, err = f.s.ReadRoleBundle(t.Context(), f.owner, f.run.ID, f.source.ID)
	require.NoError(t, err)
	replayed, err := f.s.FreezeRoleBundle(t.Context(), f.owner, refreezeLifetimeInput(p))
	require.NoError(t, err)
	after, err := common.Marshal(replayed)
	require.NoError(t, err)
	require.Equal(t, raw, after)
	guidance, err := teamProjectMemoryRetentionGuidance(replayed.Contract.MemoryRetentionPolicy)
	require.NoError(t, err)
	require.Empty(t, guidance)
	changed := refreezeLifetimeInput(p)
	changed.Deadline++
	_, err = f.s.FreezeRoleBundle(t.Context(), f.owner, changed)
	require.Error(t, err, "compatibility must not bypass actual input changes")
}

func TestTeamProjectMemoryRetentionExpertActualBundle(t *testing.T) {
	for _, policy := range []string{teamProjectMemoryRetentionPolicy, "", "future-unknown"} {
		t.Run(policy, func(t *testing.T) {
			s, _, owner, run := newPatrolProducerFixture(t, nil)
			_, err := s.PatrolTeamGoals(t.Context(), 16)
			require.NoError(t, err)
			var report model.TeamGoalPatrolReport
			require.NoError(t, s.DB.Where("run_id = ?", run.ID).First(&report).Error)
			var input teamPatrolCompleteInput
			require.NoError(t, common.DecodeJsonStrict([]byte(report.ExpertInputJSON), &input))
			require.Equal(t, teamProjectMemoryRetentionPolicy, input.ProjectMemoryRetentionPolicy)
			input.ProjectMemoryRetentionPolicy = policy
			raw, err := common.Marshal(input)
			require.NoError(t, err)
			report.ExpertInputJSON, report.ExpertInputDigest = model.TeamDocument(raw), TeamBytesDigest(raw)
			require.NoError(t, s.DB.Save(&report).Error)
			_, err = s.AdmitTeamPatrolReservation(t.Context(), owner, run.ID, report.ExpertScheduledTaskID, run.ClientInstanceID, func(string) error { return nil })
			require.NoError(t, err)
			bundle, err := s.PrepareRoleBundleFromPlan(t.Context(), owner, run.ID, report.ExpertScheduledTaskID, "retention-quote", time.Now().Unix()+600)
			if policy == "future-unknown" {
				requireTeamContextError(t, err, "team_project_memory_retention_invalid")
				return
			}
			require.NoError(t, err)
			if policy == "" {
				require.NotContains(t, bundle.Contract.Responsibilities, teamProjectMemoryRetentionInstruction)
			} else {
				require.Contains(t, bundle.Contract.Responsibilities, teamProjectMemoryRetentionInstruction)
			}
			require.Empty(t, bundle.AllowedTools)
			require.Empty(t, bundle.WritePaths)
			prepared, err := s.ReadRoleBundle(t.Context(), owner, run.ID, report.ExpertScheduledTaskID)
			require.NoError(t, err)
			replayed, err := s.FreezeRoleBundle(t.Context(), owner, refreezeLifetimeInput(prepared))
			require.NoError(t, err)
			require.Equal(t, prepared.Bundle.Digest, replayed.Digest)
			require.NoError(t, s.DB.First(&report, "id = ?", report.ID).Error)
			require.Equal(t, raw, []byte(report.ExpertInputJSON))
		})
	}
}
