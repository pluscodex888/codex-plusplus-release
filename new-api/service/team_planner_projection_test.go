package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func plannerProjectionFixture(t *testing.T, template string, expert bool, configure ...func(*dto.TeamContextEnvelope)) (TeamPlannerService, TeamRunService, TeamContextService, TeamOwner, *dto.TeamRunAccepted) {
	t.Helper()
	runs, contexts, owner, _, receipt := teamRunFixture(t, configure...)
	require.NoError(t, runs.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
	var snapshot model.TeamExecutionSnapshot
	require.NoError(t, runs.DB.First(&snapshot, 1).Error)
	var config model.TeamExecutionConfig
	require.NoError(t, common.Unmarshal([]byte(snapshot.ConfigJSON), &config))
	config.TemplateKey = template
	roles := config.Roles[:0]
	for _, role := range config.Roles {
		if expert || role.RoleKey != model.TeamRoleTechnicalExpert {
			roles = append(roles, role)
		}
	}
	config.Roles = roles
	config.ExecutionConfigRevision++
	body, err := common.Marshal(config)
	require.NoError(t, err)
	next := model.TeamExecutionSnapshot{TeamID: snapshot.TeamID, UserID: snapshot.UserID, ExecutionConfigRevision: config.ExecutionConfigRevision, TemplateRevision: config.TemplateRevision, Digest: TeamBytesDigest(body), ConfigJSON: string(body)}
	require.NoError(t, runs.DB.Create(&next).Error)
	require.NoError(t, runs.DB.Model(&model.Team{}).Where("id = ?", snapshot.TeamID).Update("execution_config_revision", config.ExecutionConfigRevision).Error)
	accepted, _ := startTeamRun(t, runs, owner, receipt)
	return TeamPlannerService{DB: runs.DB}, runs, contexts, owner, accepted
}

func TestTeamPlannerCanonicalContextPreservesFrozenFacts(t *testing.T) {
	ctx := context.Background()
	planner, runs, contexts, owner, accepted := plannerProjectionFixture(t, model.TeamTemplateSmallElite, false, func(e *dto.TeamContextEnvelope) {
		e.CurrentGoal = "Preserve the requested project and independent acceptance"
		call, err := common.Marshal(map[string]string{"type": "function_call", "id": "fc_original", "call_id": "call_original", "name": "exec", "arguments": "{\"cmd\":\"verify\"}", "status": "completed"})
		require.NoError(t, err)
		e.History.Items = append(e.History.Items,
			json.RawMessage(call),
			json.RawMessage(`{"type":"function_call_output","call_id":"call_original","output":"Original operation result must remain intact"}`))
		e.Constraints = []dto.TeamContextFile{{Path: "CONSTRAINTS.md", State: "loaded", Body: "Write only within the authorized project; keep independent acceptance."}}
		e.Constraints[0].Digest = TeamBytesDigest([]byte(e.Constraints[0].Body))
		e.FileContext = []dto.TeamContextFile{{Path: "missing-design.md", State: "not_loaded"}}
		e.Objectives = dto.TeamObjectiveContext{SchemaVersion: 1, Revision: 1, LongTerm: "Deliver the original project", MidTerm: "Keep the accepted boundary", ShortTerm: "Reconcile the original unknown operation", DocumentRefs: []string{"goals.md"}}
		body, err := common.Marshal(e.Objectives)
		require.NoError(t, err)
		e.Objectives.Digest, err = TeamJSONDigest(body)
		require.NoError(t, err)
	})
	run, err := runs.Read(ctx, owner, accepted.RunID)
	require.NoError(t, err)
	task := model.TeamTask{ID: "original-unknown-task", RunID: run.ID, TaskKey: "original-unknown", PlanVersion: run.Version, RoleKey: model.TeamRoleMainProgram, State: "unknown", WorkerEpoch: run.WorkerEpoch, HandoffFailureCount: 3, ResultDigest: TeamBytesDigest([]byte("original report"))}
	require.NoError(t, runs.DB.Create(&task).Error)
	require.NoError(t, registerTeamGap(runs.DB, *run, task, TeamRegisteredGap{GapKey: "original-result", Kind: "input_missing", MissingItem: "original result", Impact: "do not repeat the unknown operation", ResolutionOwner: model.TeamRoleAssistant, NextAction: "query the original operation", ResumeCondition: "original operation reconciled"}, time.Now().Unix()))
	require.NoError(t, runs.DB.Model(run).Updates(map[string]any{"started_model_steps": 2, "settled_quota": 456, "reserved_quota": 123}).Error)
	attempt, step, err := planner.Prepare(ctx, owner, run.ID, "canonical-context")
	require.NoError(t, err)
	t.Logf("small fixture actual Go-serialized frozen request: bytes=%d digest=%s (not the r7 request)", len(attempt.RequestJSON), attempt.RequestDigest)
	require.Equal(t, "prepared", step.State)
	var request struct {
		Model           string            `json:"model"`
		Reasoning       map[string]string `json:"reasoning"`
		Stream          bool              `json:"stream"`
		Store           bool              `json:"store"`
		MaxOutputTokens int               `json:"max_output_tokens"`
		Instructions    string            `json:"instructions"`
		Input           []struct {
			Content string `json:"content"`
		} `json:"input"`
	}
	require.NoError(t, common.Unmarshal([]byte(attempt.RequestJSON), &request))
	require.Equal(t, "glm-5.3-flash", request.Model)
	require.Equal(t, "high", request.Reasoning["effort"])
	require.False(t, request.Stream)
	require.False(t, request.Store)
	require.Equal(t, 8192, request.MaxOutputTokens)
	require.Len(t, request.Input, 1)
	var view map[string]json.RawMessage
	require.NoError(t, common.Unmarshal([]byte(request.Input[0].Content), &view))
	require.NotContains(t, view, "contract")
	require.NotContains(t, view, "objectives")
	receipt, err := contexts.Read(ctx, owner, run.InputSnapshotID)
	require.NoError(t, err)
	require.JSONEq(t, string(receipt.EnvelopeJSON), string(view["context"]), "the complete accepted envelope, including history, permissions, objectives and HANDOFF, is retained")
	var snapshot model.TeamExecutionSnapshot
	require.NoError(t, runs.DB.First(&snapshot, run.ConfigSnapshotID).Error)
	require.JSONEq(t, snapshot.ConfigJSON, string(view["role_config"]))
	var config model.TeamExecutionConfig
	require.NoError(t, common.Unmarshal([]byte(snapshot.ConfigJSON), &config))
	var contracts []TeamRoleContract
	require.NoError(t, common.Unmarshal(view["role_contracts"], &contracts))
	require.Len(t, contracts, len(config.Roles))
	for i, role := range config.Roles {
		expected, err := GetTeamRoleContract(role.RoleKey, role.ContractVersion)
		require.NoError(t, err)
		require.Equal(t, expected, contracts[i])
	}
	var turn model.TeamRunTurn
	require.NoError(t, runs.DB.First(&turn, "id = ?", run.LatestTurnID).Error)
	require.JSONEq(t, string(turn.InputJSON), string(view["current_input"]))
	require.JSONEq(t, `"开发并测试"`, string(view["current_user_text"]))
	require.NotEmpty(t, view["objective_origin"])
	var progress []struct {
		TaskID                   string `json:"task_id"`
		State                    string `json:"state"`
		ResultDigest             string `json:"result_digest"`
		HandoffFailureCount      int    `json:"handoff_failure_count"`
		ExpertDiagnosisSuggested bool   `json:"expert_diagnosis_recommended"`
	}
	require.NoError(t, common.Unmarshal(view["progress"], &progress))
	require.Len(t, progress, 1)
	require.Equal(t, task.ID, progress[0].TaskID)
	require.Equal(t, "unknown", progress[0].State)
	require.Equal(t, task.ResultDigest, progress[0].ResultDigest)
	require.Equal(t, 3, progress[0].HandoffFailureCount)
	require.True(t, progress[0].ExpertDiagnosisSuggested)
	require.Contains(t, string(view["open_gaps"]), "query the original operation")
	require.JSONEq(t, "5", string(view["remaining_model_steps"]))
	require.JSONEq(t, "9421", string(view["remaining_cost_quota"]))
	for _, text := range []string{"context.objectives", "role_contracts", "role_key is assistant", "image_acceptance_rules", "independent acceptance", "team-assistant-wait-policy/v1", "Preserve completed work and unknown operations"} {
		require.Contains(t, request.Instructions, text)
	}
	for _, text := range []string{"For a heavy team whose HANDOFF", "When planning a heavy technical_expert initial_decomposition", "escalation_feedback entries"} {
		require.NotContains(t, request.Instructions, text)
	}
	digest, err := TeamJSONDigest([]byte(attempt.RequestJSON))
	require.NoError(t, err)
	require.Equal(t, digest, attempt.RequestDigest)
}

func TestTeamPlannerInstructionScopeUsesFrozenTemplateAndRoles(t *testing.T) {
	for _, tc := range []struct {
		name, template string
		expert         bool
	}{
		{"small_with_expert", model.TeamTemplateSmallElite, true},
		{"heavy_with_expert", model.TeamTemplateHeavy, true},
		{"heavy_without_expert", model.TeamTemplateHeavy, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			planner, _, _, owner, accepted := plannerProjectionFixture(t, tc.template, tc.expert)
			attempt, _, err := planner.Prepare(context.Background(), owner, accepted.RunID, "instruction-scope")
			require.NoError(t, err)
			instructions := waitPolicyInstructions(t, []byte(attempt.RequestJSON))
			if tc.template == model.TeamTemplateHeavy {
				require.Contains(t, instructions, "For a heavy team whose HANDOFF")
				require.Contains(t, instructions, "When planning a heavy technical_expert initial_decomposition")
			} else {
				require.NotContains(t, instructions, "For a heavy team whose HANDOFF")
				require.NotContains(t, instructions, "When planning a heavy technical_expert initial_decomposition")
			}
			if tc.expert {
				require.Contains(t, instructions, "escalation_feedback entries")
				require.Contains(t, instructions, "UTF-8 byte offsets must match current_user_text exactly")
			} else {
				require.NotContains(t, instructions, "escalation_feedback entries")
			}
			require.Contains(t, instructions, "Do not invent missing roles")
			require.Contains(t, instructions, "image_acceptance_rules")
		})
	}
}

func TestTeamPlannerHistoricalPreparedContextReplaysOriginalBytes(t *testing.T) {
	ctx := context.Background()
	planner, runs, _, owner, accepted := plannerProjectionFixture(t, model.TeamTemplateSmallElite, false)
	attempt, step, err := planner.Prepare(ctx, owner, accepted.RunID, "historical-prepared")
	require.NoError(t, err)
	var request map[string]json.RawMessage
	require.NoError(t, common.Unmarshal([]byte(attempt.RequestJSON), &request))
	// A persisted pre-compaction request contains the old duplicate fields and
	// historical instructions. A deployment must not regenerate that contract.
	request["instructions"] = json.RawMessage(`"Historical frozen planner instructions"`)
	request["input"] = json.RawMessage(`[{"role":"user","content":"{\"contract\":{\"role_key\":\"assistant\"},\"objectives\":{\"long_term\":\"original immutable goal\"},\"context\":{\"history\":\"original history\"}}"}]`)
	legacy, err := common.Marshal(request)
	require.NoError(t, err)
	digest, err := TeamJSONDigest(legacy)
	require.NoError(t, err)
	require.NoError(t, runs.DB.Model(attempt).Updates(map[string]any{"request_json": string(legacy), "request_digest": digest}).Error)
	require.NoError(t, runs.DB.Model(step).Updates(map[string]any{"request_json": string(legacy), "request_digest": digest}).Error)
	again, replayedStep, err := planner.Prepare(ctx, owner, accepted.RunID, "historical-prepared")
	require.NoError(t, err)
	require.Equal(t, attempt.ID, again.ID)
	require.Equal(t, legacy, []byte(again.RequestJSON))
	require.Equal(t, digest, again.RequestDigest)
	require.Equal(t, legacy, []byte(replayedStep.RequestJSON))
	require.Equal(t, digest, replayedStep.RequestDigest)
	require.Equal(t, "prepared", replayedStep.State)
}
