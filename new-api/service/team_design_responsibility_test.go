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

func TestTeamDesignResponsibilityUsesActualTemplate(t *testing.T) {
	for _, template := range []string{model.TeamTemplateSmallElite, model.TeamTemplateMedium, model.TeamTemplateHeavy, ""} {
		t.Run(template, func(t *testing.T) {
			config := model.TeamExecutionConfig{TemplateKey: template, Roles: []model.TeamExecutionRole{{RoleKey: model.TeamRoleAssistant}, {RoleKey: model.TeamRoleMainProgram}, {RoleKey: model.TeamRoleRegressionTesting}}}
			if template == model.TeamTemplateHeavy {
				config.Roles = append(config.Roles, model.TeamExecutionRole{RoleKey: model.TeamRoleBusinessArchitecture}, model.TeamExecutionRole{RoleKey: model.TeamRoleTechnicalArchitecture})
			}
			for _, kind := range []string{"requirements", "business_decision", "interface", "design_conflict", "implementation", "test_infrastructure", "unknown"} {
				t.Run(kind, func(t *testing.T) {
					owner, err := ResolveTeamResponsibility(config, kind, "resolve the recorded gap")
					require.NoError(t, err)
					expected := model.TeamRoleMainProgram
					design := kind == "requirements" || kind == "business_decision" || kind == "interface" || kind == "design_conflict"
					if template == model.TeamTemplateSmallElite && design || kind == "unknown" {
						expected = model.TeamRoleAssistant
					} else if template == model.TeamTemplateHeavy && design {
						expected = model.TeamRoleTechnicalArchitecture
						if kind == "requirements" || kind == "business_decision" {
							expected = model.TeamRoleBusinessArchitecture
						}
					} else if kind == "test_infrastructure" {
						expected = model.TeamRoleRegressionTesting
					}
					assert.Equal(t, expected, owner.ExecutionOwner)
					assert.Equal(t, model.TeamRoleAssistant, owner.CoordinatorRole)
					if template == model.TeamTemplateSmallElite && design {
						assert.Empty(t, owner.ActingFor, "assistant does its own document work without an invented architect handoff")
					}
				})
			}
		})
	}
}

func TestTeamSmallDesignGapSubmissionUsesFrozenSnapshot(t *testing.T) {
	s, contexts, owner, envelope, receipt := teamRunFixture(t)
	run, _ := startTeamRun(t, s, owner, receipt)
	acceptTeamPlan(t, s, contexts, owner, envelope, receipt, run)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&task).Error)
	grant, err := s.IssueGrant(context.Background(), owner, run.RunID, task.ID, "client1")
	require.NoError(t, err)
	prepared, err := s.ReadRoleBundle(context.Background(), owner, run.RunID, task.ID)
	require.NoError(t, err)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: task.ID, RoleKey: task.RoleKey, ContractVersion: model.TeamRoleContractVersion, InputSnapshotID: prepared.Bundle.InputSnapshotID, ActivityKind: prepared.Bundle.ActivityKind, Outcome: "needs_decision", Summary: "design boundary needs a recorded decision", Gaps: []dto.TeamRoleGapProposal{{GapKey: "business", Kind: "requirements", MissingItem: "business decision", Impact: "implementation needs a boundary", ProposedResolutionOwner: model.TeamRoleMainProgram, NextAction: "write the business design", ResumeCondition: "decision recorded"}}, RemainingWork: []dto.TeamRoleRemainingWork{{Description: "document the accepted interface", ResponsibilityKind: "interface", NextAction: "update technical design"}}, NextRecipient: model.TeamRoleAssistant}
	body, err := common.Marshal(result)
	require.NoError(t, err)
	step := teamCompletedJSONStep(t, s, owner, grant, "design-gaps", body)
	// A user's live team configuration is not the run's frozen assignment.
	require.NoError(t, s.DB.Model(&model.Team{}).Where("id = ?", 11).Update("template_key", model.TeamTemplateHeavy).Error)
	request := TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: body}
	first, err := s.SubmitRoleResult(context.Background(), owner, run.RunID, request)
	require.NoError(t, err)
	retry, err := s.SubmitRoleResult(context.Background(), owner, run.RunID, request)
	require.NoError(t, err)
	assert.Equal(t, first.ID, retry.ID)
	var gaps []model.TeamGap
	require.NoError(t, s.DB.Where("run_id = ? AND task_id = ?", run.RunID, task.ID).Order("gap_key").Find(&gaps).Error)
	require.Len(t, gaps, 2)
	for _, gap := range gaps {
		assert.Equal(t, model.TeamRoleAssistant, gap.ResolutionOwner)
		assert.Equal(t, model.TeamRoleAssistant, gap.CoordinatorRole)
		assert.Equal(t, "open", gap.State)
		assert.NotEmpty(t, gap.NextAction)
	}
	var submission model.TeamRoleSubmission
	require.NoError(t, s.DB.Where("task_id = ?", task.ID).First(&submission).Error)
	var validation TeamRoleResultValidation
	require.NoError(t, common.Unmarshal([]byte(submission.ValidationJSON), &validation))
	require.Len(t, validation.RemainingWork, 1)
	assert.Equal(t, model.TeamRoleAssistant, validation.RemainingWork[0].ExecutionOwner)
	assert.Equal(t, model.TeamRoleMainProgram, validation.Responsibility.ExecutionOwner, "a gap does not reassign the accepted coding task")
	assert.False(t, validation.ProjectComplete)
	changed := prepared.Run
	changed.ConfigSnapshotDigest = "different"
	requireTeamContextError(t, prepared.ValidateLocked(s.DB, changed, prepared.Task), "team_role_bundle_conflict")
}
