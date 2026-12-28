package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamDesignAdmissionR34RejectsMissingDesignBeforeEffects(t *testing.T) {
	const id = "726ad6a8e185d812e4e6c31c8c67e11f"
	const requestSHA = "47b145a559879883c773effd0b005ba41a97c667053f9db2085bb20f0ee1b3cb"
	dir := filepath.Join("..", "..", "..", "..", "docs", "maintenance", "team-live-sidecar-native-20261005", "delivery-live-r34")
	requestPath := filepath.Join(dir, "provider-request-"+id+".json")
	request, err := os.ReadFile(requestPath)
	require.NoError(t, err)
	require.Equal(t, requestSHA, TeamBytesDigest(request))
	responsePath := filepath.Join(dir, "provider-response-"+id+".json")
	raw, err := os.ReadFile(responsePath)
	require.NoError(t, err)
	require.Equal(t, "b0ade80c8d3694536e362cd8b43c35c85658cf9ff1e2e69d9d7cb9779ab63ee8", TeamBytesDigest(raw))
	t.Cleanup(func() {
		for path, before := range map[string][]byte{requestPath: request, responsePath: raw} {
			after, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, before, after, "captured originals remain immutable")
		}
	})
	// Newly Prepare against the captured context; do not reinterpret the old
	// frozen request or invent design references/bodies in the original plan.
	s, runs, _, owner, attempt := capturedTeamPlannerFixture(t, requestPath, requestSHA, true)
	plan, err := ParseTeamPlannerResponse(raw)
	require.NoError(t, err)
	require.Nil(t, plan.ObjectivesUpdate)
	require.Equal(t, "implementation", plan.Tasks[0].ActivityKind)
	require.Contains(t, plan.Tasks[0].InputBindings, dto.TeamPlannedInputBinding{Key: "accepted_design", Ref: "context:" + attempt.InputSnapshotID})
	var receipt model.TeamContextReceipt
	require.NoError(t, s.DB.First(&receipt, "id = ?", attempt.InputSnapshotID).Error)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope))
	require.EqualValues(t, 1, envelope.Objectives.Revision)
	require.Empty(t, envelope.Objectives.BusinessDesignRefs)
	require.Empty(t, envelope.Objectives.TechnicalDesignRefs)
	ctx := context.Background()
	require.NoError(t, runs.ValidatePlanClosure(ctx, owner, attempt.RunID, *plan), "ordinary validation retains its old semantics")
	finishLiveR5Offline(t, s, attempt, raw)
	cause := s.ProposeStored(ctx, owner, *attempt)
	requireTeamContextError(t, cause, "team_design_document_invalid")
	run, err := runs.Read(ctx, owner, attempt.RunID)
	require.NoError(t, err)
	diagnostics, err := teamPlannerPinnedDiagnostics(s.DB, *run, *attempt)
	require.NoError(t, err)
	assert.Contains(t, diagnostics, teamPlannerDiagnostic{Path: "$.tasks", Reason: "design_document_missing_draft_coverage"})
	for _, table := range []any{&model.TeamTask{}, &model.TeamGrant{}, &model.TeamHandoffCandidate{}, &model.TeamGap{}} {
		var count int64
		require.NoError(t, s.DB.Model(table).Where("run_id = ?", run.ID).Count(&count).Error)
		assert.Zero(t, count, "reject before a candidate, dispatch, or gap cancellation")
	}
	var stored model.TeamModelStep
	require.NoError(t, s.DB.First(&stored, "id = ?", attempt.ID).Error)
	assert.Equal(t, string(raw), string(stored.ResponseJSON))
	var after model.TeamContextReceipt
	require.NoError(t, s.DB.First(&after, "id = ?", attempt.InputSnapshotID).Error)
	assert.Equal(t, receipt, after)

	// Exercise the existing one-correction lifecycle, retaining the original
	// 12-step cap (two planners plus a 10-step corrected role graph).
	repair, _, err := s.RejectAndPrepareRepair(ctx, owner, *attempt, cause)
	require.NoError(t, err)
	require.Equal(t, 1, repair.RepairGeneration)
	assert.Contains(t, string(repair.RequestJSON), "design_document_missing_draft_coverage")
	plan.ObjectivesUpdate = &dto.TeamObjectivesUpdate{Mode: "refine", BaseRevision: envelope.Objectives.Revision, BaseDigest: envelope.Objectives.Digest, MidTerm: envelope.Objectives.MidTerm, ShortTerm: envelope.Objectives.ShortTerm}
	design := dto.TeamPlannedTask{
		TaskKey: "design-docs", RoleKey: model.TeamRoleAssistant, Purpose: teamDesignDocumentPurpose, ActivityKind: "draft",
		Goal:          "Write both bounded design documents from the actual frozen requirements",
		InputRefs:     []string{"context:" + attempt.InputSnapshotID, "file:readme-verification.json"},
		InputBindings: []dto.TeamPlannedInputBinding{{Key: "requirements", Ref: "context:" + attempt.InputSnapshotID}},
		WritePaths:    []string{"business-design.md", "technical-design.md"}, AllowedTools: []string{"write_file", "read_file"},
		AcceptanceIDs: []string{"design-body"}, AcceptanceCriteria: []string{"Main program receives both actual ACKed design bodies against the preserved requirements"}, MaxModelSteps: 2,
	}
	plan.Tasks[0].MaxModelSteps = 3
	plan.Tasks[0].Dependencies = append(plan.Tasks[0].Dependencies, design.TaskKey)
	plan.Tasks[0].InputRefs = append(plan.Tasks[0].InputRefs, "task:"+design.TaskKey)
	for i := range plan.Tasks[0].InputBindings {
		if plan.Tasks[0].InputBindings[i].Key == "accepted_design" {
			plan.Tasks[0].InputBindings[i].Ref = "task:" + design.TaskKey
		}
	}
	plan.Tasks = append([]dto.TeamPlannedTask{design}, plan.Tasks...)
	finishLiveR5Offline(t, s, repair, teamDesignAdmissionResponse(t, *plan))
	require.NoError(t, s.ProposeStored(ctx, owner, *repair))
	var candidate model.TeamHandoffCandidate
	require.NoError(t, s.DB.Where("run_id = ? AND kind = ?", attempt.RunID, "plan").First(&candidate).Error)
	contexts := TeamContextService{DB: s.DB}
	local := objectiveCandidateEnvelope(t, contexts, owner, &candidate)
	assert.Equal(t, envelope.Objectives.LongTerm, local.Objectives.LongTerm)
	for _, file := range local.FileContext {
		if file.Path == "business-design.md" || file.Path == "technical-design.md" {
			assert.Equal(t, "not_loaded", file.State)
			assert.Empty(t, file.Body, "plan ACK cannot invent document bodies")
		}
	}
	committed, err := contexts.Submit(ctx, owner, encodeTeamContext(t, local))
	require.NoError(t, err)
	require.NoError(t, runs.AcceptPlan(ctx, owner, attempt.RunID, candidate.ID, candidate.CommitID, committed.SnapshotID))
	run, err = runs.Read(ctx, owner, attempt.RunID)
	require.NoError(t, err)
	assert.Equal(t, "running", run.State)
	assert.Equal(t, 12, run.MaxModelSteps)
	assert.Equal(t, 2, run.StartedModelSteps)
	assert.EqualValues(t, 240, run.SettledQuota)
	var tasks []model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ?", run.ID).Find(&tasks).Error)
	assert.Len(t, tasks, 4)
	coordinated, err := runs.ReplanForOpenGaps(ctx, owner, run.ID)
	require.NoError(t, err)
	assert.Equal(t, "resolution_in_progress", coordinated.Reason)
	_, _, err = s.PrepareRepair(ctx, owner, *repair)
	requireTeamContextError(t, err, "team_planner_repair_denied")
}

func TestTeamDesignAdmissionR34FrozenPolicyCompatibility(t *testing.T) {
	const id = "726ad6a8e185d812e4e6c31c8c67e11f"
	dir := filepath.Join("..", "..", "..", "..", "docs", "maintenance", "team-live-sidecar-native-20261005", "delivery-live-r34")
	raw, err := os.ReadFile(filepath.Join(dir, "provider-response-"+id+".json"))
	require.NoError(t, err)
	require.Equal(t, "b0ade80c8d3694536e362cd8b43c35c85658cf9ff1e2e69d9d7cb9779ab63ee8", TeamBytesDigest(raw))
	for _, version := range []string{"absent", teamPlannerDesignAdmissionLegacySchema} {
		t.Run(version, func(t *testing.T) {
			s, _, _, owner, attempt := capturedTeamPlannerFixture(t, filepath.Join(dir, "provider-request-"+id+".json"), "47b145a559879883c773effd0b005ba41a97c667053f9db2085bb20f0ee1b3cb", true)
			if version == "absent" {
				freezeTeamDesignAdmissionLegacyRequest(t, s, attempt)
			} else {
				// Change only this unclaimed synthetic frozen request. The
				// captured historical request and response stay immutable.
				body := strings.ReplaceAll(string(attempt.RequestJSON), teamPlannerDesignAdmissionSchema, version)
				digest, err := TeamJSONDigest([]byte(body))
				require.NoError(t, err)
				for _, row := range []any{&model.TeamPlannerAttempt{}, &model.TeamModelStep{}} {
					require.NoError(t, s.DB.Model(row).Where("id = ?", attempt.ID).Updates(map[string]any{"request_json": body, "request_digest": digest}).Error)
				}
				attempt.RequestJSON, attempt.RequestDigest = model.TeamDocument(body), digest
			}
			finishLiveR5Offline(t, s, attempt, raw)
			require.NoError(t, s.ProposeStored(context.Background(), owner, *attempt))
		})
	}
}

func TestTeamDesignAdmissionR34ReplanRejectsStaleContext(t *testing.T) {
	const id = "69430ec0a6124c68119767b9cb68215c"
	dir := filepath.Join("..", "..", "..", "..", "docs", "maintenance", "team-live-sidecar-native-20261005", "delivery-live-r34")
	raw, err := os.ReadFile(filepath.Join(dir, "provider-response-"+id+".json"))
	require.NoError(t, err)
	require.Equal(t, "4d8da242a3005f54ab8acde7c16b810741b2f53aa2375d9dae5ed7700016c2dc", TeamBytesDigest(raw))
	secondRequest, err := os.ReadFile(filepath.Join(dir, "provider-request-"+id+".json"))
	require.NoError(t, err)
	require.Equal(t, "2ae2ff76a7bedf59a43da36472755c0586a619e6783817283ec3a6ad0cff4910", TeamBytesDigest(secondRequest))
	// The replan capture has a noninitial HANDOFF and cannot be submitted as
	// the first receipt of an empty database. Keep its response unchanged and
	// create a valid isolated initial context with the second receipt identity.
	// This is a synthetic admission fixture, not a replay of historical state.
	firstRequest, err := os.ReadFile(filepath.Join(dir, "provider-request-726ad6a8e185d812e4e6c31c8c67e11f.json"))
	require.NoError(t, err)
	require.Equal(t, "47b145a559879883c773effd0b005ba41a97c667053f9db2085bb20f0ee1b3cb", TeamBytesDigest(firstRequest))
	var request map[string]json.RawMessage
	var inputs []struct{ Role, Content string }
	require.NoError(t, common.Unmarshal(firstRequest, &request))
	require.NoError(t, common.Unmarshal(request["input"], &inputs))
	var view map[string]json.RawMessage
	require.NoError(t, common.Unmarshal([]byte(inputs[0].Content), &view))
	view["input_snapshot_id"], err = common.Marshal("4cb6ec1611645586e7639d7f6e8cb0d5")
	require.NoError(t, err)
	body, err := common.Marshal(view)
	require.NoError(t, err)
	inputs[0].Content = string(body)
	request["input"], err = common.Marshal(inputs)
	require.NoError(t, err)
	body, err = common.Marshal(request)
	require.NoError(t, err)
	syntheticPath := filepath.Join(t.TempDir(), "synthetic-current-context.json")
	require.NoError(t, os.WriteFile(syntheticPath, body, 0600))
	s, runs, _, owner, attempt := capturedTeamPlannerFixture(t, syntheticPath, TeamBytesDigest(body), true)
	finishLiveR5Offline(t, s, attempt, raw)
	requireTeamContextError(t, s.ProposeStored(context.Background(), owner, *attempt), "team_plan_invalid")
	run, err := runs.Read(context.Background(), owner, attempt.RunID)
	require.NoError(t, err)
	diagnostics, err := teamPlannerPinnedDiagnostics(s.DB, *run, *attempt)
	require.NoError(t, err)
	assert.Equal(t, []teamPlannerDiagnostic{
		{Path: "$.tasks[0].input_refs", Reason: "context_ref_must_match_input_snapshot"},
		{Path: "$.tasks[1].input_refs", Reason: "context_ref_must_match_input_snapshot"},
		{Path: "$.tasks[2].input_refs", Reason: "context_ref_must_match_input_snapshot"},
		{Path: "$.tasks", Reason: "design_document_missing_draft_coverage"},
	}, diagnostics)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamHandoffCandidate{}).Where("run_id = ?", run.ID).Count(&count).Error)
	assert.Zero(t, count)
	var stored model.TeamModelStep
	require.NoError(t, s.DB.First(&stored, "id = ?", attempt.ID).Error)
	assert.Equal(t, string(raw), string(stored.ResponseJSON))
}

func TestTeamDesignAdmissionV2AvailableSourcesAndDiscovery(t *testing.T) {
	config := model.TeamExecutionConfig{TemplateKey: model.TeamTemplateSmallElite}
	envelope := dto.TeamContextEnvelope{}
	envelope.Objectives.BusinessDesignRefs = []string{"business-design.md"}
	envelope.Objectives.TechnicalDesignRefs = []string{"technical-design.md"}
	for _, path := range []string{"business-design.md", "technical-design.md"} {
		body := "Actual frozen design body: " + path
		envelope.FileContext = append(envelope.FileContext, dto.TeamContextFile{Path: path, State: "loaded", Body: body, Digest: TeamBytesDigest([]byte(body))})
	}
	for _, ref := range []string{"file:technical-design.md", "accepted:source", "task:design"} {
		t.Run(ref, func(t *testing.T) {
			plan := dto.TeamPlan{Version: 1, Action: "create", Tasks: []dto.TeamPlannedTask{{RoleKey: model.TeamRoleMainProgram, ActivityKind: "implementation", InputBindings: []dto.TeamPlannedInputBinding{{Key: "accepted_design", Ref: ref}}}}}
			require.NoError(t, validateTeamPlanDesignCoverage(plan, config, envelope, true), "other validators retain source identity/acceptance authority")
			plan.Tasks[0].InputBindings[0].Ref = "context:receipt"
			requireTeamContextError(t, validateTeamPlanDesignCoverage(plan, config, envelope, true), "team_design_document_invalid")
		})
	}
	for _, role := range []string{model.TeamRoleAssistant, model.TeamRoleMainProgram} {
		plan := dto.TeamPlan{Version: 1, Action: "create", Tasks: []dto.TeamPlannedTask{{RoleKey: role, ActivityKind: "discovery"}}}
		require.NoError(t, validateTeamPlanDesignCoverage(plan, config, dto.TeamContextEnvelope{}, true))
	}
}
