package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLeadArtContractIsVersionedAndDoesNotExpandImageRole(t *testing.T) {
	lead, err := GetTeamRoleContract(model.TeamRoleLeadArt, model.TeamLeadArtContractVersion)
	require.NoError(t, err)
	assert.Equal(t, "assigned_grant_only", lead.ToolPolicy)
	assert.Equal(t, "exclusive_assigned_scope", lead.WritePolicy)
	assert.NotEmpty(t, lead.Outputs)
	assert.Contains(t, lead.Acceptance[2], "regression_testing")
	lead.Outputs[0] = "caller mutation"
	again, err := GetTeamRoleContract(model.TeamRoleLeadArt, model.TeamLeadArtContractVersion)
	require.NoError(t, err)
	assert.NotEqual(t, lead.Outputs, again.Outputs)
	_, err = GetTeamRoleContract(model.TeamRoleLeadArt, model.TeamRoleContractVersion)
	require.Error(t, err, "old v1 cannot silently acquire the new role")
	_, err = GetTeamRoleContract(model.TeamRoleArt, model.TeamLeadArtContractVersion)
	require.Error(t, err)
	art, err := GetTeamRoleContract(model.TeamRoleArt, model.TeamRoleContractVersion)
	require.NoError(t, err)
	assert.Equal(t, "image_protocol_only", art.ToolPolicy)
	assert.Equal(t, "assigned_asset_outputs_only", art.WritePolicy)
}

func TestLeadArtBundleUsesBoundedToolsAndAssistantOwnedCoordination(t *testing.T) {
	input := roleBundleFixture(t)
	var config model.TeamExecutionConfig
	require.NoError(t, common.UnmarshalJsonStr(input.Snapshot.ConfigJSON, &config))
	config.TemplateKey = model.TeamTemplateHeavy
	config.Roles = append(config.Roles, model.TeamExecutionRole{RoleKey: model.TeamRoleLeadArt, ContractVersion: model.TeamLeadArtContractVersion, EffectiveModel: "gpt-5.6-sol", ReasoningEffort: "high"})
	body, err := common.Marshal(config)
	require.NoError(t, err)
	input.Snapshot.ConfigJSON, input.Snapshot.Digest = string(body), TeamBytesDigest(body)
	input.Run.ConfigSnapshotDigest = input.Snapshot.Digest
	input.Task.RoleKey, input.Task.Model = model.TeamRoleLeadArt, "gpt-5.6-sol"
	input.Task.Specification = `{"task_key":"visual","role_key":"lead_art","goal":"produce verified slices","allowed_tools":["exec","apply_patch"],"write_paths":["assets"]}`
	discovery, err := BuildRoleBundle(input)
	require.NoError(t, err)
	assert.True(t, discovery.Ready)
	assert.Equal(t, model.TeamLeadArtContractVersion, discovery.Contract.ContractVersion)
	assert.Equal(t, []string{"exec", "apply_patch"}, discovery.AllowedTools)
	assert.Equal(t, []string{"assets"}, discovery.WritePaths)
	assert.Equal(t, model.TeamRoleAssistant, discovery.Responsibility.CoordinatorRole)
	assert.Equal(t, model.TeamRoleRegressionTesting, discovery.Responsibility.AcceptanceOwner)
	input.ActivityKind = "implementation"
	missing, err := BuildRoleBundle(input)
	require.NoError(t, err)
	assert.False(t, missing.Ready)
	require.Len(t, missing.Gaps, 2)
	for _, gap := range missing.Gaps {
		assert.Equal(t, model.TeamRoleAssistant, gap.Coordinator)
		assert.NotEmpty(t, gap.NextAction)
	}
	for _, key := range []string{"requirements", "platform_constraints"} {
		input.Inputs = append(input.Inputs, TeamRoleInput{Key: key, Source: key + ".md", Version: "v1", State: "loaded", Body: key, Digest: TeamBytesDigest([]byte(key))})
	}
	ready, err := BuildRoleBundle(input)
	require.NoError(t, err)
	assert.True(t, ready.Ready)
	input.Task.Specification = `{"role_key":"lead_art","allowed_tools":["ungranted_admin"]}`
	_, err = BuildRoleBundle(input)
	require.Error(t, err)
}

func TestLeadArtPlannerSeesIndependentContractAndCanProposeTask(t *testing.T) {
	runs, _, owner, _, receipt := teamRunFixture(t)
	db := runs.DB
	require.NoError(t, db.AutoMigrate(&model.TeamPlannerAttempt{}))
	var previous model.TeamExecutionSnapshot
	require.NoError(t, db.First(&previous, 1).Error)
	var config model.TeamExecutionConfig
	require.NoError(t, common.UnmarshalJsonStr(previous.ConfigJSON, &config))
	config.TemplateKey, config.TemplateRevision, config.ExecutionConfigRevision = model.TeamTemplateHeavy, 2, 2
	config.Roles = append(config.Roles,
		model.TeamExecutionRole{RoleKey: model.TeamRoleLeadArt, ContractVersion: model.TeamLeadArtContractVersion, EffectiveModel: "gpt-5.6-sol", ReasoningEffort: "high", ActivationMode: "on_assignment"},
		model.TeamExecutionRole{RoleKey: model.TeamRoleArt, ContractVersion: model.TeamRoleContractVersion, EffectiveModel: "gpt-image-2", ReasoningEffort: "high", ActivationMode: "on_assignment"},
		model.TeamExecutionRole{RoleKey: model.TeamRoleBusinessArchitecture, ContractVersion: model.TeamRoleContractVersion, EffectiveModel: "gpt-6-astra", ReasoningEffort: "xhigh", ActivationMode: "on_assignment"},
		model.TeamExecutionRole{RoleKey: model.TeamRoleTechnicalArchitecture, ContractVersion: model.TeamRoleContractVersion, EffectiveModel: "gpt-6-astra", ReasoningEffort: "xhigh", ActivationMode: "on_assignment"})
	body, err := common.Marshal(config)
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.TeamExecutionSnapshot{ID: 2, TeamID: 11, UserID: 1, ExecutionConfigRevision: 2, TemplateRevision: 2, Digest: TeamBytesDigest(body), ConfigJSON: string(body)}).Error)
	require.NoError(t, db.Model(&model.Team{}).Where("id = ?", 11).Updates(map[string]any{"execution_config_revision": 2, "template_revision": 2, "template_key": model.TeamTemplateHeavy}).Error)
	run, _ := startTeamRun(t, runs, owner, receipt)
	attempt, _, err := (TeamPlannerService{DB: db}).Prepare(context.Background(), owner, run.RunID, "lead-art-planner")
	require.NoError(t, err)
	assert.Contains(t, string(attempt.RequestJSON), "team-lead-art/v1")
	assert.Contains(t, string(attempt.RequestJSON), "gpt-5.6-sol")
	assert.Contains(t, string(attempt.RequestJSON), "image_protocol_only")
	plan := dto.TeamPlan{Version: 1, Action: "create", Summary: "主美完成规格和真实切图", Tasks: []dto.TeamPlannedTask{{TaskKey: "visual", RoleKey: model.TeamRoleLeadArt, Goal: "规格和切图", InputRefs: []string{"context:" + receipt.SnapshotID}, AcceptanceCriteria: []string{"真实切图符合规格且记录实际检查"}, AllowedTools: []string{"exec"}, WritePaths: []string{"assets"}, MaxModelSteps: 2}}}
	plan.ComplexityAssessment = complexityAssessment(teamComplexityRoutine)
	plan.ComplexityAssessment.EvidenceRefs = []string{"context:" + receipt.SnapshotID}
	plan.Tasks = append(plan.Tasks,
		dto.TeamPlannedTask{TaskKey: "verify", RoleKey: model.TeamRoleRegressionTesting, Goal: "独立检查切图", ActivityKind: "verification", InputRefs: []string{"task:visual"}, AcceptanceCriteria: []string{"实际核验资源和清单"}, Dependencies: []string{"visual"}, MaxModelSteps: 2},
		dto.TeamPlannedTask{TaskKey: "close", RoleKey: model.TeamRoleAssistant, Goal: "协调最终交接", ActivityKind: "handoff", InputRefs: []string{"task:verify"}, AcceptanceCriteria: []string{"验收与交接闭合"}, Dependencies: []string{"verify"}, MaxModelSteps: 1})
	require.NoError(t, ValidateTeamPlanClosure(plan))
	candidate, err := runs.ProposePlan(context.Background(), owner, run.RunID, run.Version, plan)
	require.NoError(t, err)
	assert.NotNil(t, candidate)
	assert.Contains(t, string(candidate.Content), "lead_art")
	var original model.TeamExecutionSnapshot
	require.NoError(t, db.First(&original, previous.ID).Error)
	assert.Equal(t, previous, original, "starting the new version never mutates the original snapshot")
}
