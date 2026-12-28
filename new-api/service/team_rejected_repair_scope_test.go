package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

// Real service authorization/rejection; pixel and role messages are explicit
// local fixtures. Actual page rendering has separate archived native receipts.
func TestTeamRejectedVisualRepairPreservesFrozenContract(t *testing.T) {
	f := newVisualPixelServiceFixture(t, "one_channel_delta_one", false, false, func(config *model.TeamExecutionConfig) {
		for i := range config.Roles {
			if config.Roles[i].RoleKey == model.TeamRoleAssistant {
				config.Roles[i].EffectiveModel, config.Roles[i].ReasoningEffort = "glm-5.3-flash", "high"
			}
		}
	})
	reviewer, grant := f.prepare(t, "test")
	op, _ := f.compare(t, reviewer, grant, "known-pixel-defect", "completed")
	source := f.task(t, "code")
	var submission model.TeamRoleSubmission
	require.NoError(t, f.s.DB.Where("task_id = ?", source.ID).First(&submission).Error)
	raw := mustImageEvidenceJSON(t, TeamReviewDecision{SubmissionID: submission.ID, ResultDigest: submission.ResultDigest, Decision: "needs_revision", Reason: "restore exact frozen RGBA; change only defective artifact", EvidenceRefs: []string{"operation:" + op.ID}})
	step := teamCompletedJSONStep(t, f.s, f.owner, grant, "reject-pixel-defect", raw)
	require.NoError(t, f.s.AcceptRoleReview(t.Context(), f.owner, f.runID, grant.TaskID, step.ID, raw))
	var gap model.TeamGap
	require.NoError(t, f.s.DB.Where("run_id = ? AND task_id = ? AND kind = ?", f.runID, source.ID, "acceptance_failed").First(&gap).Error)
	require.Equal(t, source.RoleKey, gap.ResolutionOwner)
	var record model.TeamRoleBundleRecord
	require.NoError(t, f.s.DB.Where("id = ?", submission.BundleID).First(&record).Error)
	frozen, err := decodeTeamRoleBundle(record)
	require.NoError(t, err)
	var original dto.TeamPlannedTask
	require.NoError(t, common.Unmarshal([]byte(source.Specification), &original))
	require.NotEmpty(t, original.ImageAcceptanceRules)
	original.TaskKey = "minimal-repair"
	original.AcceptanceIDs = frozen.AcceptanceIDs
	original.ResolvesGapIDs = []string{gap.ID}
	require.NotEmpty(t, frozen.WritePaths)
	original.WritePaths = []string{frozen.WritePaths[0] + "/crop.png"}
	for _, tc := range []struct {
		name   string
		mutate func(*dto.TeamPlannedTask)
	}{
		{"unchanged_contract_narrow_write", nil},
		{"weaker_criteria", func(p *dto.TeamPlannedTask) { p.AcceptanceCriteria = []string{"looks close enough"} }},
		{"new_acceptance_id", func(p *dto.TeamPlannedTask) { p.AcceptanceIDs = []string{"easier"} }},
		{"drop_pixel_rule", func(p *dto.TeamPlannedTask) { p.ImageAcceptanceRules = nil }},
		{"change_pixel_spec", func(p *dto.TeamPlannedTask) {
			p.ImageAcceptanceRules[0].SpecSHA256 = TeamBytesDigest([]byte("weakened"))
		}},
		{"change_visual_reference", func(p *dto.TeamPlannedTask) {
			p.VisualDesignRefs = append(p.VisualDesignRefs, dto.TeamVisualDesignRef{SourceRunID: "different-run", CandidateID: "different-candidate", StateIDs: []string{"different-state"}})
		}},
		{"unrelated_write_directory", func(p *dto.TeamPlannedTask) { p.WritePaths = []string{"unrelated"} }},
		{"path_escape", func(p *dto.TeamPlannedTask) { p.WritePaths = []string{frozen.WritePaths[0] + "/../unrelated"} }},
		{"different_responsible_role", func(p *dto.TeamPlannedTask) { p.RoleKey = model.TeamRoleAssistant }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var planned dto.TeamPlannedTask
			require.NoError(t, common.Unmarshal(mustImageEvidenceJSON(t, original), &planned))
			if tc.mutate != nil {
				tc.mutate(&planned)
			}
			err := validateTeamPlanGapAssignments(f.s.DB, f.runID, dto.TeamPlan{Action: "continue", Tasks: []dto.TeamPlannedTask{planned}})
			if tc.mutate == nil {
				require.NoError(t, err)
			} else {
				require.Error(t, err, "a repair assignment must not replace its rejected source contract")
			}
		})
	}
	var retained model.TeamRoleSubmission
	require.NoError(t, f.s.DB.First(&retained, "id = ?", submission.ID).Error)
	require.Equal(t, "needs_revision", retained.State)
	require.NoError(t, f.s.DB.First(&gap, "id = ?", gap.ID).Error)
	require.Equal(t, "open", gap.State)
	projection, err := projectTeamRejectedRepairContracts(f.s.DB, f.runID)
	require.NoError(t, err)
	require.Len(t, projection, 1)
	require.Equal(t, gap.ID, projection[0]["gap_id"])
	require.Equal(t, frozen.AcceptanceIDs, projection[0]["acceptance_ids"])
	require.Equal(t, original.ImageAcceptanceRules, projection[0]["image_acceptance_rules"])
	require.Equal(t, frozen.WritePaths, projection[0]["maximum_write_paths"])
	transition, err := f.s.ReplanForOpenGaps(t.Context(), f.owner, f.runID)
	require.NoError(t, err)
	require.Equal(t, "awaiting_quiescence", transition.State)
	require.NoError(t, f.s.ReconcileQuiescence(t.Context(), f.owner, f.runID, "client1"))
	require.NoError(t, f.s.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
	attempt, plannedStep, err := (TeamPlannerService{DB: f.s.DB}).Prepare(t.Context(), f.owner, f.runID, "repair-contract-planning-input")
	require.NoError(t, err)
	require.Equal(t, "prepared", plannedStep.State, "input preparation is not a model invocation")
	var wire struct {
		Input []struct {
			Content string `json:"content"`
		} `json:"input"`
	}
	require.NoError(t, common.Unmarshal([]byte(attempt.RequestJSON), &wire))
	require.Len(t, wire.Input, 1)
	var view map[string]any
	require.NoError(t, common.Unmarshal([]byte(wire.Input[0].Content), &view))
	require.JSONEq(t, string(mustImageEvidenceJSON(t, projection)), string(mustImageEvidenceJSON(t, view["rejected_delivery_repair_contracts"])))
	t.Logf("repair_contract delivered_in_actual_planner_input=true source_task=%s gap=%s frozen_spec=%s model_sent=false", source.ID, gap.ID, original.ImageAcceptanceRules[0].SpecSHA256)
}
