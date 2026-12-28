package service

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func imageAcceptancePlanFixture(t *testing.T) ([]byte, model.TeamExecutionConfig, dto.TeamContextEnvelope) {
	t.Helper()
	body, err := os.ReadFile("../docs/team-image-verification-contract-20261001/spec.json")
	require.NoError(t, err)
	ref := "file:docs/image-checks.json"
	rules := []map[string]any{{"acceptance_id": "slice-machine-rules", "kind": "machine_image_v1", "spec_ref": ref,
		"spec_sha256": TeamBytesDigest(body), "check_ids": []string{"slice-dimensions", "slice-mime", "slice-max_bytes", "slice-alpha"}}}
	plan := map[string]any{"version": 1, "action": "create", "summary": "Deliver one asset with separate machine checks", "tasks": []any{map[string]any{
		"task_key": "asset", "role_key": "main_program", "goal": "Deliver the selected image", "input_refs": []string{ref},
		"acceptance_ids": []string{"slice-machine-rules", "visual-quality"}, "acceptance_criteria": []string{"Exact frozen machine rules", "Independent visual review"},
		"input_bindings": []map[string]string{{"key": "asset_specification", "ref": ref}}, "allowed_tools": []string{}, "write_paths": []string{},
		"dependencies": []string{}, "max_model_steps": 1, "image_acceptance_rules": rules}}}
	raw, err := common.Marshal(plan)
	require.NoError(t, err)
	config := model.TeamExecutionConfig{TemplateKey: model.TeamTemplateSmallElite, Roles: []model.TeamExecutionRole{{RoleKey: model.TeamRoleMainProgram, EffectiveModel: "fixture-model"}}}
	envelope := dto.TeamContextEnvelope{ToolsCapabilities: json.RawMessage(`{"tools":[]}`), FileContext: []dto.TeamContextFile{{Path: "docs/image-checks.json", State: "loaded", Body: string(body), Digest: TeamBytesDigest(body)}}}
	return raw, config, envelope
}

func TestTeamImageAcceptancePlanStrictDeclaration(t *testing.T) {
	raw, config, envelope := imageAcceptancePlanFixture(t)
	var plan dto.TeamPlan
	require.NoError(t, common.DecodeJsonStrict(raw, &plan), "an explicit versioned machine-only authorization must survive the strict accepted plan decoder")
	require.NoError(t, ValidateTeamPlan(plan, config, envelope, "receipt", 4))
	stored, err := common.Marshal(plan)
	require.NoError(t, err)
	require.Contains(t, string(stored), `"image_acceptance_rules"`)
	require.Contains(t, string(stored), `"visual-quality"`, "machine coverage does not erase independent visual acceptance")
}

func TestTeamImageAcceptancePlanRejectsWeakenedOrUnboundCoverage(t *testing.T) {
	cases := map[string]func(*dto.TeamPlannedTask, *dto.TeamContextEnvelope){
		"unknown acceptance": func(p *dto.TeamPlannedTask, _ *dto.TeamContextEnvelope) {
			p.ImageAcceptanceRules[0].AcceptanceID = "unaccepted"
		},
		"duplicate acceptance": func(p *dto.TeamPlannedTask, _ *dto.TeamContextEnvelope) {
			p.ImageAcceptanceRules = append(p.ImageAcceptanceRules, p.ImageAcceptanceRules[0])
		},
		"visual kind": func(p *dto.TeamPlannedTask, _ *dto.TeamContextEnvelope) {
			p.ImageAcceptanceRules[0].Kind = "visual_quality"
		},
		"wrong spec sha": func(p *dto.TeamPlannedTask, _ *dto.TeamContextEnvelope) {
			p.ImageAcceptanceRules[0].SpecSHA256 = strings.Repeat("0", 64)
		},
		"missing source":    func(_ *dto.TeamPlannedTask, e *dto.TeamContextEnvelope) { e.FileContext = nil },
		"source not loaded": func(_ *dto.TeamPlannedTask, e *dto.TeamContextEnvelope) { e.FileContext[0].State = "not_loaded" },
		"body changed":      func(_ *dto.TeamPlannedTask, e *dto.TeamContextEnvelope) { e.FileContext[0].Body += " " },
		"duplicate file identity": func(_ *dto.TeamPlannedTask, e *dto.TeamContextEnvelope) {
			e.Constraints = append(e.Constraints, e.FileContext[0])
		},
		"wrong semantic binding":      func(p *dto.TeamPlannedTask, _ *dto.TeamContextEnvelope) { p.InputBindings[0].Key = "source_code" },
		"missing declaration binding": func(p *dto.TeamPlannedTask, _ *dto.TeamContextEnvelope) { p.InputBindings = nil },
		"invented file ref": func(p *dto.TeamPlannedTask, _ *dto.TeamContextEnvelope) {
			p.ImageAcceptanceRules[0].SpecRef = "file:docs/other.json"
		},
		"omitted check": func(p *dto.TeamPlannedTask, _ *dto.TeamContextEnvelope) {
			p.ImageAcceptanceRules[0].CheckIDs = p.ImageAcceptanceRules[0].CheckIDs[:3]
		},
		"duplicate check": func(p *dto.TeamPlannedTask, _ *dto.TeamContextEnvelope) {
			p.ImageAcceptanceRules[0].CheckIDs[3] = p.ImageAcceptanceRules[0].CheckIDs[0]
		},
		"invented check": func(p *dto.TeamPlannedTask, _ *dto.TeamContextEnvelope) {
			p.ImageAcceptanceRules[0].CheckIDs[3] = "looks-good"
		},
		"implicit acceptance ids": func(p *dto.TeamPlannedTask, _ *dto.TeamContextEnvelope) { p.AcceptanceIDs = nil },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			raw, config, envelope := imageAcceptancePlanFixture(t)
			var plan dto.TeamPlan
			require.NoError(t, common.DecodeJsonStrict(raw, &plan))
			mutate(&plan.Tasks[0], &envelope)
			err := ValidateTeamPlan(plan, config, envelope, "receipt", 4)
			require.ErrorContains(t, err, "team_image_acceptance_plan_invalid")
		})
	}
}

func TestTeamImageAcceptancePlanPreservesLegacyAndDoesNotAuthorizeFromSpecAlone(t *testing.T) {
	raw, config, envelope := imageAcceptancePlanFixture(t)
	var plan dto.TeamPlan
	require.NoError(t, common.DecodeJsonStrict(raw, &plan))
	plan.Tasks[0].ImageAcceptanceRules = nil
	require.NoError(t, ValidateTeamPlan(plan, config, envelope, "receipt", 4))
	stored, err := common.Marshal(plan)
	require.NoError(t, err)
	require.NotContains(t, string(stored), "image_acceptance_rules")
	var roundTrip dto.TeamPlan
	require.NoError(t, common.DecodeJsonStrict(stored, &roundTrip))
	require.Empty(t, roundTrip.Tasks[0].ImageAcceptanceRules, "a spec's own coverage must not create typed authority")
	storedAgain, err := common.Marshal(roundTrip)
	require.NoError(t, err)
	require.Equal(t, string(stored), string(storedAgain))
}

func TestTeamImageAcceptancePlanCheckOrderDoesNotWeakenCoverage(t *testing.T) {
	raw, config, envelope := imageAcceptancePlanFixture(t)
	var plan dto.TeamPlan
	require.NoError(t, common.DecodeJsonStrict(raw, &plan))
	ids := plan.Tasks[0].ImageAcceptanceRules[0].CheckIDs
	ids[0], ids[3] = ids[3], ids[0]
	require.NoError(t, ValidateTeamPlan(plan, config, envelope, "receipt", 4))
}

func TestTeamImageAcceptancePlanPersistsOnlyAfterActualContextAndPlanAck(t *testing.T) {
	s, contexts, owner, envelope, receipt := teamRunFixture(t)
	raw, _, source := imageAcceptancePlanFixture(t)
	envelope.FileContext = append(envelope.FileContext, source.FileContext...)
	envelope.BaseContextReceiptID, envelope.BaseDigest = receipt.SnapshotID, receipt.Digest
	envelope.IdempotencyKey = "image-spec-upload"
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	loaded, err := contexts.Submit(context.Background(), owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	run, _ := startTeamRun(t, s, owner, loaded)
	var plan dto.TeamPlan
	require.NoError(t, common.DecodeJsonStrict(raw, &plan))
	candidate, err := s.ProposePlan(context.Background(), owner, run.RunID, run.Version, plan)
	require.NoError(t, err)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("run_id = ?", run.RunID).Count(&count).Error)
	require.Zero(t, count, "a proposal does not create an executable machine authorization")
	envelope.BaseContextReceiptID, envelope.BaseDigest = loaded.SnapshotID, loaded.Digest
	envelope.IdempotencyKey = "image-plan-commit"
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: loaded.SnapshotID}
	envelope.Handoff = dto.TeamContextHandoff{Epoch: envelope.Handoff.Epoch, Revision: envelope.Handoff.Revision + 1,
		Content: string(candidate.Content), PayloadDigest: candidate.PayloadDigest, FileDigest: candidate.FileDigest}
	committed, err := contexts.Submit(context.Background(), owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	require.NoError(t, s.AcceptPlan(context.Background(), owner, run.RunID, candidate.ID, candidate.CommitID, committed.SnapshotID))
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "asset").First(&task).Error)
	var stored dto.TeamPlannedTask
	require.NoError(t, common.DecodeJsonStrict([]byte(task.Specification), &stored))
	require.Equal(t, plan.Tasks[0].ImageAcceptanceRules, stored.ImageAcceptanceRules)
	require.Equal(t, plan.Tasks[0].AcceptanceIDs, stored.AcceptanceIDs)
	require.NotEmpty(t, stored.GoalAnchorDigest)
}

func TestTeamImageAcceptancePlanAuthorityKeepsVisualIDsSeparate(t *testing.T) {
	raw, _, envelope := imageAcceptancePlanFixture(t)
	var plan dto.TeamPlan
	require.NoError(t, common.DecodeJsonStrict(raw, &plan))
	body, err := os.ReadFile("../docs/team-image-verification-contract-20261001/binding.json")
	require.NoError(t, err)
	binding, _, err := parseTeamImageVerificationBinding(body)
	require.NoError(t, err)
	specification, err := common.Marshal(plan.Tasks[0])
	require.NoError(t, err)
	source := model.TeamTask{ID: binding.Target.TaskID, RunID: binding.RunID, RoleKey: model.TeamRoleMainProgram, PlanVersion: 1, Specification: model.TeamDocument(specification)}
	file := envelope.FileContext[0]
	bundle := TeamRoleBundle{TaskID: source.ID, RunID: source.RunID, Digest: binding.Target.SourceBundleDigest,
		InputSnapshotID: binding.SpecOrigin.ContextReceiptID, AcceptanceIDs: plan.Tasks[0].AcceptanceIDs,
		Inputs: []TeamRoleInput{{Key: "asset_specification", Source: "file:" + file.Path, State: "loaded", Body: file.Body, Digest: file.Digest, Version: file.Digest}}}
	ids, ok := teamImageVerificationMachineAuthority(source, bundle, *binding)
	require.True(t, ok)
	require.Equal(t, []string{"slice-machine-rules"}, ids)
	require.NotContains(t, ids, "visual-quality")
	t.Run("another input key for identical file is harmless", func(t *testing.T) {
		copy := bundle
		duplicate := bundle.Inputs[0]
		duplicate.Key = "reference_assets"
		copy.Inputs = append(append([]TeamRoleInput{}, bundle.Inputs...), duplicate)
		_, ok := teamImageVerificationMachineAuthority(source, copy, *binding)
		require.True(t, ok)
	})
	for _, variant := range []string{"different source task", "different plan version", "different source digest", "spec only", "shorter check set", "changed input body"} {
		t.Run(variant, func(t *testing.T) {
			s, b := source, bundle
			b.Inputs = append([]TeamRoleInput{}, bundle.Inputs...)
			var task dto.TeamPlannedTask
			require.NoError(t, common.DecodeJsonStrict(specification, &task))
			switch variant {
			case "different source task":
				s.ID = strings.Repeat("a", 32)
			case "different plan version":
				s.PlanVersion++
			case "different source digest":
				b.Digest = strings.Repeat("a", 64)
			case "spec only":
				task.ImageAcceptanceRules = nil
			case "shorter check set":
				task.ImageAcceptanceRules[0].CheckIDs = task.ImageAcceptanceRules[0].CheckIDs[:3]
			case "changed input body":
				b.Inputs[0].Body += " "
			}
			updated, err := common.Marshal(task)
			require.NoError(t, err)
			s.Specification = model.TeamDocument(updated)
			ids, ok := teamImageVerificationMachineAuthority(s, b, *binding)
			require.False(t, ok)
			require.Empty(t, ids)
		})
	}
}
