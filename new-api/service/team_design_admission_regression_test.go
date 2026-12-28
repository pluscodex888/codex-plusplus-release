package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Read the canonical synthetic-case evidence in its owning Answer repository.
// These tests neither copy/rewrite that evidence nor call a model or transport.
func teamDesignAdmissionR26File(t *testing.T, kind, id, digest string) (string, []byte) {
	t.Helper()
	file := filepath.Join("..", "..", "..", "..", "docs", "maintenance", "team-live-sidecar-native-20261005", "delivery-live-r26", "provider-"+kind+"-"+id+".json")
	raw, err := os.ReadFile(file)
	require.NoError(t, err)
	require.Equal(t, digest, TeamBytesDigest(raw))
	t.Cleanup(func() {
		after, err := os.ReadFile(file)
		require.NoError(t, err)
		assert.Equal(t, raw, after, "offline diagnosis must preserve the captured original")
	})
	return file, raw
}

func TestTeamDesignAdmissionR26RejectsNewPolicyBeforeEffects(t *testing.T) {
	const id = "7144697891c7321623926f1749c97849"
	path, _ := teamDesignAdmissionR26File(t, "request", id, "c65785fa36f7b2803fd1cea385842dfa0709f1576b368a22f18ac817736b986a")
	_, raw := teamDesignAdmissionR26File(t, "response", id, "6e687b50e7a9ac41004dc2ef85753c403bb688b1b827dea80773380d3cdd1110")
	// Reuse the recorded context/config/plan under a newly prepared, synthetic
	// frozen request. The old r26 request itself did not have this policy.
	s, runs, _, owner, attempt := capturedTeamPlannerFixture(t, path, "c65785fa36f7b2803fd1cea385842dfa0709f1576b368a22f18ac817736b986a", true)
	assert.Contains(t, string(attempt.RequestJSON), "plan_design_admission_policy")
	plan, err := ParseTeamPlannerResponse(raw)
	require.NoError(t, err)
	require.Len(t, plan.Tasks, 3)
	require.NotNil(t, plan.ObjectivesUpdate)
	before, err := common.Marshal(plan)
	require.NoError(t, err)
	ctx := context.Background()
	require.NoError(t, runs.ValidatePlanClosure(ctx, owner, attempt.RunID, *plan), "legacy public validation must not acquire the new policy implicitly")
	requireTeamContextError(t, runs.validatePlanClosure(ctx, owner, attempt.RunID, *plan, true), "team_design_document_invalid")
	var receiptBefore model.TeamContextReceipt
	require.NoError(t, s.DB.First(&receiptBefore, "id = ?", attempt.InputSnapshotID).Error)
	finishLiveR5Offline(t, s, attempt, raw)
	requireTeamContextError(t, s.ProposeStored(ctx, owner, *attempt), "team_design_document_invalid")
	run, err := runs.Read(ctx, owner, attempt.RunID)
	require.NoError(t, err)
	diagnostics, err := teamPlannerPinnedDiagnostics(s.DB, *run, *attempt)
	require.NoError(t, err)
	assert.Contains(t, diagnostics, teamPlannerDiagnostic{Path: "$.tasks", Reason: "design_document_missing_draft_coverage"})
	for _, table := range []any{&model.TeamTask{}, &model.TeamGrant{}, &model.TeamHandoffCandidate{}, &model.TeamGap{}} {
		var count int64
		require.NoError(t, s.DB.Model(table).Where("run_id = ?", run.ID).Count(&count).Error)
		assert.Zero(t, count, "reject before dispatch, local commit, or gap-driven cancellation")
	}
	var stored model.TeamModelStep
	require.NoError(t, s.DB.First(&stored, "id = ?", attempt.ID).Error)
	assert.Equal(t, string(raw), string(stored.ResponseJSON))
	var receiptAfter model.TeamContextReceipt
	require.NoError(t, s.DB.First(&receiptAfter, "id = ?", attempt.InputSnapshotID).Error)
	assert.Equal(t, receiptBefore, receiptAfter)
	after, err := common.Marshal(plan)
	require.NoError(t, err)
	assert.Equal(t, before, after, "validation cannot inject a writer or change the original plan")
}

func TestTeamDesignAdmissionR26MissingActivityIsDiagnosedNotFilled(t *testing.T) {
	const id = "1bffbf9ffd7792b8be31a4f3dad56bc1"
	_, request := teamDesignAdmissionR26File(t, "request", id, "f4e2f44ab9b4f71aadb3370d1d9997948e1e04c8c9a7bec0084ed2df4d1de693")
	_, response := teamDesignAdmissionR26File(t, "response", id, "c5af67c1998d4b741de3e8438d7c3f729277cff7c90bce6247d71e7ed32c60ae")
	var req struct{ Input []struct{ Content string } }
	require.NoError(t, common.Unmarshal(request, &req))
	require.Len(t, req.Input, 1)
	var view struct {
		Context dto.TeamContextEnvelope   `json:"context"`
		Config  model.TeamExecutionConfig `json:"role_config"`
	}
	require.NoError(t, common.Unmarshal([]byte(req.Input[0].Content), &view))
	var wire struct {
		Output []struct {
			Type    string
			Content []struct{ Type, Text string }
		}
	}
	require.NoError(t, common.Unmarshal(response, &wire))
	var text string
	for _, item := range wire.Output {
		if item.Type == "message" {
			for _, content := range item.Content {
				if content.Type == "output_text" {
					text += content.Text
				}
			}
		}
	}
	plan, err := ParseTeamPlannerResponse(response)
	require.NoError(t, err)
	require.Equal(t, teamDesignDocumentPurpose, plan.Tasks[0].Purpose)
	require.Empty(t, plan.Tasks[0].ActivityKind)
	before, err := common.Marshal(plan)
	require.NoError(t, err)
	diagnostics := teamPlannerContextDiagnostics([]byte(text), view.Context)
	assert.Contains(t, diagnostics, teamPlannerDiagnostic{Path: "$.tasks[0].activity_kind", Reason: "design_document_activity_kind_requires_draft"})
	_, err = teamPlanAcceptanceOwners(*plan, view.Config, view.Context)
	requireTeamContextError(t, err, "team_design_document_invalid")
	after, err := common.Marshal(plan)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	assert.Empty(t, plan.Tasks[0].ActivityKind, "diagnosis is not permission to patch the provider response")
}

func TestTeamDesignAdmissionClosureCompatibilityAndAuthority(t *testing.T) {
	for _, kind := range []string{"valid-draft", "loaded-design", "not-loaded-design", "legacy-no-update", "ordinary-side-response", "wrong-role", "unavailable-tool", "wrong-path", "missing-consumer", "duplicate-consumer"} {
		t.Run(kind, func(t *testing.T) {
			runs, _, owner, _, receipt := teamRunFixture(t, func(e *dto.TeamContextEnvelope) {
				e.ToolsCapabilities = mustImageEvidenceJSON(t, map[string]any{"tools": []string{"write_file", "create_file", "read_file", "exec"}})
				e.CapabilitiesDigest, _ = TeamJSONDigest(e.ToolsCapabilities)
				e.FileContext = []dto.TeamContextFile{{Path: "README.md", Scope: "project", State: "loaded", Body: "Bounded project", Digest: TeamBytesDigest([]byte("Bounded project"))}}
				if kind == "loaded-design" || kind == "not-loaded-design" {
					for _, path := range []string{"business-design.md", "technical-design.md"} {
						f := dto.TeamContextFile{Path: path, Scope: "project", State: "not_loaded"}
						if kind == "loaded-design" {
							f.State, f.Body = "loaded", "Actual bounded design: "+path
							f.Digest = TeamBytesDigest([]byte(f.Body))
						}
						e.FileContext = append(e.FileContext, f)
					}
				}
			})
			run, _ := startTeamRun(t, runs, owner, receipt)
			plan := smallDesignPlan(receipt.SnapshotID, false)
			wantInvalid := false
			switch kind {
			case "loaded-design", "not-loaded-design", "legacy-no-update":
				plan.Tasks = plan.Tasks[1:]
				plan.Tasks[0].Dependencies = nil
				plan.Tasks[0].InputRefs = []string{"file:README.md", "context:" + receipt.SnapshotID}
				plan.Tasks[0].InputBindings = []dto.TeamPlannedInputBinding{{Key: "accepted_design", Ref: "file:README.md"}, {Key: "source_code", Ref: "file:README.md"}}
				if kind == "legacy-no-update" {
					plan.ObjectivesUpdate = nil
				}
				wantInvalid = kind == "not-loaded-design"
			case "ordinary-side-response":
				// A bounded side/status response does not initialize project designs.
				plan = dto.TeamPlan{Version: 1, Action: "respond", Summary: "A bounded unrelated status response"}
				require.NoError(t, runs.DB.Model(&model.TeamRun{}).Where("id = ?", run.RunID).Update("workstream_kind", "intake").Error)
			case "wrong-role":
				plan.Tasks[0].RoleKey, wantInvalid = model.TeamRoleMainProgram, true
			case "unavailable-tool":
				plan.Tasks[0].AllowedTools, wantInvalid = []string{"exec_command"}, true
			case "wrong-path":
				plan.Tasks[0].WritePaths, wantInvalid = []string{"unrelated.md"}, true
			case "missing-consumer":
				plan.Tasks[1].InputBindings, wantInvalid = nil, true
			case "duplicate-consumer":
				plan.Tasks[1].InputBindings = append(plan.Tasks[1].InputBindings, dto.TeamPlannedInputBinding{Key: "accepted_design", Ref: "task:design"})
				wantInvalid = true
			}
			before, err := common.Marshal(plan)
			require.NoError(t, err)
			err = runs.validatePlanClosure(context.Background(), owner, run.RunID, plan, true)
			if wantInvalid {
				requireTeamContextError(t, err, "team_design_document_invalid")
			} else {
				require.NoError(t, err)
			}
			after, err := common.Marshal(plan)
			require.NoError(t, err)
			assert.Equal(t, before, after)
			var count int64
			require.NoError(t, runs.DB.Model(&model.TeamTask{}).Where("run_id = ?", run.RunID).Count(&count).Error)
			assert.Zero(t, count, "read-only validation does not dispatch")
		})
	}
}

// The historical frozen-request branch retains its existing acceptance rules;
// only the local synthetic request changes, never the r26 capture above.
func TestTeamDesignAdmissionLegacyFrozenRequestRemainsCompatible(t *testing.T) {
	const id = "7144697891c7321623926f1749c97849"
	path, _ := teamDesignAdmissionR26File(t, "request", id, "c65785fa36f7b2803fd1cea385842dfa0709f1576b368a22f18ac817736b986a")
	_, response := teamDesignAdmissionR26File(t, "response", id, "6e687b50e7a9ac41004dc2ef85753c403bb688b1b827dea80773380d3cdd1110")
	s, _, _, owner, attempt := capturedTeamPlannerFixture(t, path, "c65785fa36f7b2803fd1cea385842dfa0709f1576b368a22f18ac817736b986a", true)
	freezeTeamDesignAdmissionLegacyRequest(t, s, attempt)
	finishLiveR5Offline(t, s, attempt, response)
	require.NoError(t, s.ProposeStored(context.Background(), owner, *attempt))
}

// Explicitly preserve a pre-policy synthetic fixture before Claim. Both saved
// request identities change together; no historical capture is rewritten.
func freezeTeamDesignAdmissionLegacyRequest(t *testing.T, s TeamPlannerService, attempt *model.TeamPlannerAttempt) {
	t.Helper()
	require.Empty(t, attempt.ClaimID)
	var request map[string]json.RawMessage
	require.NoError(t, common.Unmarshal([]byte(attempt.RequestJSON), &request))
	var input []struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	require.NoError(t, common.Unmarshal(request["input"], &input))
	require.Len(t, input, 1)
	var view map[string]json.RawMessage
	require.NoError(t, common.Unmarshal([]byte(input[0].Content), &view))
	require.Contains(t, view, "plan_design_admission_policy")
	delete(view, "plan_design_admission_policy")
	body, err := common.Marshal(view)
	require.NoError(t, err)
	input[0].Content = string(body)
	request["input"], err = common.Marshal(input)
	require.NoError(t, err)
	body, err = common.Marshal(request)
	require.NoError(t, err)
	digest, err := TeamJSONDigest(body)
	require.NoError(t, err)
	for _, row := range []any{&model.TeamPlannerAttempt{}, &model.TeamModelStep{}} {
		require.NoError(t, s.DB.Model(row).Where("id = ?", attempt.ID).Updates(map[string]any{"request_json": string(body), "request_digest": digest}).Error)
	}
	attempt.RequestJSON, attempt.RequestDigest = model.TeamDocument(body), digest
}

// This is a synthetic corrected plan, not a replacement for the r26 evidence.
// Keep the original product graph, objectives, file checks and available tools;
// add only the required design writer and its unique direct main-program intake.
func teamDesignAdmissionCorrectedPlan(t *testing.T, raw []byte, receipt string) dto.TeamPlan {
	t.Helper()
	plan, err := ParseTeamPlannerResponse(raw)
	require.NoError(t, err)
	require.Len(t, plan.Tasks, 3)
	require.Equal(t, "delivery-create", plan.Tasks[0].TaskKey)
	design := dto.TeamPlannedTask{
		TaskKey: "design-docs", RoleKey: model.TeamRoleAssistant,
		Purpose: teamDesignDocumentPurpose, ActivityKind: "draft",
		Goal:               "Write the bounded business and technical design from the actual frozen requirements",
		InputRefs:          []string{"context:" + receipt, "file:readme-verification.json"},
		InputBindings:      []dto.TeamPlannedInputBinding{{Key: "requirements", Ref: "context:" + receipt}},
		WritePaths:         []string{"business-design.md", "technical-design.md"},
		AllowedTools:       []string{"write_file", "read_file"},
		AcceptanceIDs:      []string{"design-body"},
		AcceptanceCriteria: []string{"Main program receives both actual ACKed design bodies against the frozen requirements"},
		MaxModelSteps:      2,
	}
	plan.Tasks[0].Dependencies = append(plan.Tasks[0].Dependencies, design.TaskKey)
	plan.Tasks[0].InputRefs = append(plan.Tasks[0].InputRefs, "task:"+design.TaskKey)
	var consumers int
	for i := range plan.Tasks[0].InputBindings {
		if plan.Tasks[0].InputBindings[i].Key == "accepted_design" {
			plan.Tasks[0].InputBindings[i].Ref = "task:" + design.TaskKey
			consumers++
		}
	}
	require.Equal(t, 1, consumers)
	plan.Tasks = append([]dto.TeamPlannedTask{design}, plan.Tasks...)
	return *plan
}

func teamDesignAdmissionResponse(t *testing.T, plan dto.TeamPlan) []byte {
	t.Helper()
	encoded, err := common.Marshal(plan)
	require.NoError(t, err)
	return plannerSchemaResponse(t, string(encoded))
}

func TestTeamDesignAdmissionCoverageRepairCommit(t *testing.T) {
	ctx := context.Background()
	const id = "7144697891c7321623926f1749c97849"
	path, _ := teamDesignAdmissionR26File(t, "request", id, "c65785fa36f7b2803fd1cea385842dfa0709f1576b368a22f18ac817736b986a")
	_, raw := teamDesignAdmissionR26File(t, "response", id, "6e687b50e7a9ac41004dc2ef85753c403bb688b1b827dea80773380d3cdd1110")
	s, runs, contexts, owner, parent := capturedTeamPlannerFixture(t, path, "c65785fa36f7b2803fd1cea385842dfa0709f1576b368a22f18ac817736b986a", true)
	finishLiveR5Offline(t, s, parent, raw)
	cause := s.ProposeStored(ctx, owner, *parent)
	requireTeamContextError(t, cause, "team_design_document_invalid")
	repair, step, err := s.RejectAndPrepareRepair(ctx, owner, *parent, cause)
	require.NoError(t, err)
	require.NotNil(t, repair)
	assert.Equal(t, "prepared", step.State)
	assert.Equal(t, parent.ID, repair.ParentAttemptID)
	assert.Equal(t, 1, repair.RepairGeneration)
	assert.Equal(t, parent.Model, repair.Model)
	assert.Equal(t, parent.ReasoningEffort, repair.ReasoningEffort)
	policy, err := teamPlannerFrozenDesignAdmissionPolicy([]byte(repair.RequestJSON))
	require.NoError(t, err)
	require.True(t, policy)
	var request struct{ Input []struct{ Content string } }
	require.NoError(t, common.Unmarshal([]byte(repair.RequestJSON), &request))
	require.Len(t, request.Input, 1)
	var view struct {
		RemainingModelSteps int   `json:"remaining_model_steps"`
		RemainingCostQuota  int64 `json:"remaining_cost_quota"`
		Repair              struct {
			Diagnostics []teamPlannerDiagnostic `json:"validation_errors"`
		} `json:"planner_repair"`
	}
	require.NoError(t, common.Unmarshal([]byte(request.Input[0].Content), &view))
	assert.Equal(t, 10, view.RemainingModelSteps)
	assert.EqualValues(t, 49880, view.RemainingCostQuota)
	assert.Contains(t, view.Repair.Diagnostics, teamPlannerDiagnostic{Path: "$.tasks", Reason: "design_document_missing_draft_coverage"})
	again, _, err := s.PrepareRepair(ctx, owner, *parent)
	require.NoError(t, err)
	assert.Equal(t, repair.ID, again.ID, "reconnect reuses the one durable correction")
	plan := teamDesignAdmissionCorrectedPlan(t, raw, parent.InputSnapshotID)
	finishLiveR5Offline(t, s, repair, teamDesignAdmissionResponse(t, plan))
	require.NoError(t, s.ProposeStored(ctx, owner, *repair))
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("run_id = ?", parent.RunID).Count(&count).Error)
	assert.Zero(t, count, "a model plan is not dispatched before the client ACK")
	var candidate model.TeamHandoffCandidate
	require.NoError(t, s.DB.Where("run_id = ? AND kind = ?", parent.RunID, "plan").First(&candidate).Error)
	local := objectiveCandidateEnvelope(t, contexts, owner, &candidate)
	for _, path := range []string{"business-design.md", "technical-design.md"} {
		var found bool
		for _, file := range local.FileContext {
			if file.Path == path {
				found = true
				assert.Equal(t, "not_loaded", file.State, "plan ACK does not invent document bodies")
			}
		}
		require.True(t, found)
	}
	committed, err := contexts.Submit(ctx, owner, encodeTeamContext(t, local))
	require.NoError(t, err)
	require.NoError(t, runs.AcceptPlan(ctx, owner, parent.RunID, candidate.ID, candidate.CommitID, committed.SnapshotID))
	run, err := runs.Read(ctx, owner, parent.RunID)
	require.NoError(t, err)
	assert.Equal(t, "running", run.State)
	assert.Equal(t, 12, run.MaxModelSteps)
	assert.EqualValues(t, 50000, run.MaxCostQuota)
	assert.Equal(t, 2, run.StartedModelSteps)
	assert.EqualValues(t, 240, run.SettledQuota)
	assert.Zero(t, run.ReservedQuota)
	var tasks []model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ?", parent.RunID).Order("id").Find(&tasks).Error)
	require.Len(t, tasks, 4)
	var design model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", parent.RunID, "design-docs").First(&design).Error)
	assert.Equal(t, model.TeamRoleAssistant, design.RoleKey)
	assert.Equal(t, model.TeamRoleMainProgram, design.AcceptanceOwner)
	var gaps []model.TeamGap
	require.NoError(t, s.DB.Where("run_id = ? AND state = ?", parent.RunID, "open").Find(&gaps).Error)
	require.Len(t, gaps, 2)
	for _, gap := range gaps {
		assert.Equal(t, design.ID, gap.ResolutionTaskID)
	}
	coordinated, err := runs.ReplanForOpenGaps(ctx, owner, parent.RunID)
	require.NoError(t, err)
	assert.Equal(t, "resolution_in_progress", coordinated.Reason)
	after, err := runs.Read(ctx, owner, parent.RunID)
	require.NoError(t, err)
	assert.Equal(t, run.Version, after.Version)
	var tasksAfter []model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ?", parent.RunID).Order("id").Find(&tasksAfter).Error)
	assert.Equal(t, tasks, tasksAfter, "the covered design gap must not cancel and replace the accepted graph")
	_, _, err = s.PrepareRepair(ctx, owner, *repair)
	requireTeamContextError(t, err, "team_planner_repair_denied")
	require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("parent_attempt_id = ?", parent.ID).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	var original model.TeamModelStep
	require.NoError(t, s.DB.First(&original, "id = ?", parent.ID).Error)
	assert.Equal(t, string(raw), string(original.ResponseJSON))
}

func TestTeamDesignAdmissionMissingActivityRepairAuthority(t *testing.T) {
	for _, kind := range []string{"empty", "invalid-nonempty", "wrong-role", "unavailable-tool"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			const id = "7144697891c7321623926f1749c97849"
			path, _ := teamDesignAdmissionR26File(t, "request", id, "c65785fa36f7b2803fd1cea385842dfa0709f1576b368a22f18ac817736b986a")
			_, original := teamDesignAdmissionR26File(t, "response", id, "6e687b50e7a9ac41004dc2ef85753c403bb688b1b827dea80773380d3cdd1110")
			s, _, _, owner, parent := capturedTeamPlannerFixture(t, path, "c65785fa36f7b2803fd1cea385842dfa0709f1576b368a22f18ac817736b986a", true)
			plan := teamDesignAdmissionCorrectedPlan(t, original, parent.InputSnapshotID)
			plan.Tasks[0].ActivityKind = ""
			switch kind {
			case "invalid-nonempty":
				plan.Tasks[0].ActivityKind = "implementation"
			case "wrong-role":
				plan.Tasks[0].RoleKey = model.TeamRoleMainProgram
			case "unavailable-tool":
				plan.Tasks[0].AllowedTools = []string{"exec_command"}
			}
			raw := teamDesignAdmissionResponse(t, plan)
			finishLiveR5Offline(t, s, parent, raw)
			cause := s.ProposeStored(ctx, owner, *parent)
			requireTeamContextError(t, cause, "team_design_document_invalid")
			repair, _, err := s.RejectAndPrepareRepair(ctx, owner, *parent, cause)
			var count int64
			if kind == "empty" {
				require.NoError(t, err)
				require.NotNil(t, repair)
				assert.Contains(t, string(repair.RequestJSON), "design_document_missing_activity_kind")
				assert.Equal(t, 1, repair.RepairGeneration)
				// No automatic patch or acceptance: only a new complete synthetic
				// response can supply the missing activity and become a candidate.
				require.NoError(t, s.DB.Model(&model.TeamHandoffCandidate{}).Where("run_id = ?", parent.RunID).Count(&count).Error)
				assert.Zero(t, count)
				plan.Tasks[0].ActivityKind = "draft"
				finishLiveR5Offline(t, s, repair, teamDesignAdmissionResponse(t, plan))
				require.NoError(t, s.ProposeStored(ctx, owner, *repair))
				_, _, err = s.PrepareRepair(ctx, owner, *repair)
				requireTeamContextError(t, err, "team_planner_repair_denied")
			} else {
				requireTeamContextError(t, err, "team_planner_repair_denied")
				assert.Nil(t, repair)
			}
			require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("parent_attempt_id = ?", parent.ID).Count(&count).Error)
			if kind == "empty" {
				assert.EqualValues(t, 1, count)
			} else {
				assert.Zero(t, count)
			}
			var stored model.TeamModelStep
			require.NoError(t, s.DB.First(&stored, "id = ?", parent.ID).Error)
			assert.Equal(t, string(raw), string(stored.ResponseJSON), "repair permission cannot rewrite the pinned response")
		})
	}
}
