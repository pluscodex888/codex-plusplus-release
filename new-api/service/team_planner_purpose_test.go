package service

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func liveR5PlannerFixture(t *testing.T) (TeamPlannerService, TeamRunService, TeamContextService, TeamOwner, *model.TeamPlannerAttempt) {
	return capturedTeamPlannerFixture(t, "testdata/team-planner-live-r5-request-1.json", "1e8edbf1c60a049c355564d22f82199e6864b1bb595527d28c9594f0a009be71")
}

func capturedTeamPlannerFixture(t *testing.T, requestPath, requestSHA string, freshInputPolicy ...bool) (TeamPlannerService, TeamRunService, TeamContextService, TeamOwner, *model.TeamPlannerAttempt) {
	t.Helper()
	runs, contexts, owner, _, _ := teamRunFixture(t)
	require.NoError(t, runs.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
	raw, err := os.ReadFile(requestPath)
	require.NoError(t, err)
	require.Equal(t, requestSHA, TeamBytesDigest(raw))
	var request struct{ Input []struct{ Content string } }
	require.NoError(t, common.Unmarshal(raw, &request))
	require.Len(t, request.Input, 1)
	var view struct {
		Context   dto.TeamContextEnvelope   `json:"context"`
		Config    model.TeamExecutionConfig `json:"role_config"`
		Input     json.RawMessage           `json:"current_input"`
		ReceiptID string                    `json:"input_snapshot_id"`
		Digest    string                    `json:"input_digest"`
	}
	require.NoError(t, common.Unmarshal([]byte(request.Input[0].Content), &view))
	body, err := common.Marshal(view.Config)
	require.NoError(t, err)
	require.NoError(t, runs.DB.Create(&model.TeamExecutionSnapshot{ID: 2, TeamID: 11, UserID: owner.UserID, ExecutionConfigRevision: view.Config.ExecutionConfigRevision, TemplateRevision: view.Config.TemplateRevision, Digest: TeamBytesDigest(body), ConfigJSON: string(body)}).Error)
	require.NoError(t, runs.DB.Model(&model.Team{}).Where("id = ?", 11).Update("execution_config_revision", view.Config.ExecutionConfigRevision).Error)
	e := view.Context
	ownerKey := teamScopeKey(owner.UserID, owner.AnswerUserID)
	require.NoError(t, runs.DB.Create(&model.TeamProject{ID: e.ProjectID, OwnerKey: ownerKey, SourceKey: teamScopeKey(ownerKey, int64(11), e.ClientInstanceID, e.WorkspaceID, e.ProjectKey), UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: 11, ProjectKey: e.ProjectKey}).Error)
	receipt, err := contexts.Submit(context.Background(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	require.Equal(t, view.Digest, receipt.Digest)
	// Preserve the captured response's source references without rewriting its
	// bytes. Only this isolated fixture-generated receipt key is assigned its
	// captured identity; context bodies/digests still pass production Submit.
	require.NoError(t, runs.DB.Model(&model.TeamContextReceipt{}).Where("id = ?", receipt.SnapshotID).Update("id", view.ReceiptID).Error)
	require.NoError(t, runs.DB.Model(&model.TeamWorkspaceBinding{}).Where("latest_receipt_id = ?", receipt.SnapshotID).Update("latest_receipt_id", view.ReceiptID).Error)
	run, err := runs.Start(context.Background(), owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: view.ReceiptID, ClientTurnID: e.ClientTurnID, IdempotencyKey: "offline-r5-start", Input: view.Input, MaxModelSteps: 12, MaxCostQuota: 50000})
	require.NoError(t, err)
	planner := TeamPlannerService{DB: runs.DB}
	attempt, _, err := planner.Prepare(context.Background(), owner, run.RunID, "offline-r5-planner")
	require.NoError(t, err)
	if len(freshInputPolicy) == 0 || !freshInputPolicy[0] {
		// Captures preceding this policy represent historical frozen attempts.
		// Preserve that explicit absence; new-policy tests opt in to fresh Prepare.
		var frozen map[string]json.RawMessage
		require.NoError(t, common.Unmarshal([]byte(attempt.RequestJSON), &frozen))
		var inputs []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		}
		require.NoError(t, common.Unmarshal(frozen["input"], &inputs))
		var view map[string]json.RawMessage
		require.NoError(t, common.Unmarshal([]byte(inputs[0].Content), &view))
		delete(view, "plan_input_edge_policy")
		delete(view, "plan_review_budget_policy")
		encoded, err := common.Marshal(view)
		require.NoError(t, err)
		inputs[0].Content = string(encoded)
		frozen["input"], err = common.Marshal(inputs)
		require.NoError(t, err)
		encoded, err = common.Marshal(frozen)
		require.NoError(t, err)
		digest, err := TeamJSONDigest(encoded)
		require.NoError(t, err)
		require.NoError(t, runs.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", attempt.ID).Updates(map[string]any{"request_json": string(encoded), "request_digest": digest}).Error)
		require.NoError(t, runs.DB.Model(&model.TeamModelStep{}).Where("id = ?", attempt.ID).Updates(map[string]any{"request_json": string(encoded), "request_digest": digest}).Error)
		attempt.RequestJSON, attempt.RequestDigest = model.TeamDocument(encoded), digest
	}
	return planner, runs, contexts, owner, attempt
}

func liveR5Response(t *testing.T, number string) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/team-planner-live-r5-response-" + number + ".json")
	require.NoError(t, err)
	expected := map[string]string{"1": "402172529a54c3751b8a830b4c1c32ef336251c32492edf4dc833c102fe4038f", "2": "51f97355fa2fdba000b77873e70ccf9d343a8cd37f5599f5bab9f1b4f9aeac20"}
	require.Equal(t, expected[number], TeamBytesDigest(raw))
	return raw
}

func finishLiveR5Offline(t *testing.T, s TeamPlannerService, attempt *model.TeamPlannerAttempt, raw []byte) {
	t.Helper()
	ctx := context.Background()
	claimed, err := s.Claim(ctx, attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.Reserve(ctx, *attempt, 500))
	require.NoError(t, s.BeginSend(ctx, *attempt, "responses", "offline-captured-r5"))
	// Synthetic local accounting, not the external provider invoice.
	require.NoError(t, s.Finish(ctx, *attempt, raw, true, true, 120))
}

func TestTeamPlannerLiveR5OriginalResponsesAndSingleRepair(t *testing.T) {
	s, runs, _, owner, attempt := liveR5PlannerFixture(t)
	ctx := context.Background()
	first := liveR5Response(t, "1")
	finishLiveR5Offline(t, s, attempt, first)
	cause := s.ProposeStored(ctx, owner, *attempt)
	requireTeamContextError(t, cause, "team_planner_invalid")
	var schema *teamPlannerValidationError
	require.ErrorAs(t, cause, &schema)
	assert.Contains(t, schema.diagnostics, teamPlannerDiagnostic{"$.context_continuation", "unknown_field"})
	repair, _, err := s.RejectAndPrepareRepair(ctx, owner, *attempt, cause)
	require.NoError(t, err)
	require.NotNil(t, repair)
	var repairRequest struct{ Input []struct{ Content string } }
	require.NoError(t, common.Unmarshal([]byte(repair.RequestJSON), &repairRequest))
	var repairInput struct {
		Repair struct {
			Errors []teamPlannerDiagnostic `json:"validation_errors"`
		} `json:"planner_repair"`
	}
	require.NoError(t, common.Unmarshal([]byte(repairRequest.Input[0].Content), &repairInput))
	require.Len(t, repairInput.Repair.Errors, 7)
	assert.Contains(t, repairInput.Repair.Errors, teamPlannerDiagnostic{"$.context_continuation", "unknown_field"})
	assert.Contains(t, repairInput.Repair.Errors, teamPlannerDiagnostic{"$.tasks[0].purpose", "unknown_task_purpose"})
	assert.Contains(t, repairInput.Repair.Errors, teamPlannerDiagnostic{"$.tasks[1].purpose", "unknown_task_purpose"})
	assert.Contains(t, repairInput.Repair.Errors, teamPlannerDiagnostic{"$.tasks[0].dependencies", "missing_source_delivery_dependency"})
	assert.Contains(t, repairInput.Repair.Errors, teamPlannerDiagnostic{"$.tasks[0].file_acceptance_rules[2].check_ids", "coverage_checks_must_match_declared_set"})
	second := liveR5Response(t, "2")
	finishLiveR5Offline(t, s, repair, second)
	cause = s.ProposeStored(ctx, owner, *repair)
	requireTeamContextError(t, cause, "team_plan_invalid")
	assert.Contains(t, cause.Error(), "unknown team task purpose")
	_, _, err = s.RejectAndPrepareRepair(ctx, owner, *repair, cause)
	requireTeamContextError(t, err, "team_planner_repair_denied")
	run, err := runs.Read(ctx, owner, attempt.RunID)
	require.NoError(t, err)
	assert.Equal(t, "paused", run.State)
	assert.Equal(t, 2, run.StartedModelSteps)
	assert.EqualValues(t, 240, run.SettledQuota)
	assert.Zero(t, run.ReservedQuota)
	for _, entry := range []struct {
		attempt *model.TeamPlannerAttempt
		raw     []byte
	}{{attempt, first}, {repair, second}} {
		var step model.TeamModelStep
		require.NoError(t, s.DB.First(&step, "id = ?", entry.attempt.ID).Error)
		assert.Equal(t, "completed", step.State)
		assert.Equal(t, string(entry.raw), string(step.ResponseJSON))
	}
	for _, table := range []any{&model.TeamTask{}, &model.TeamGrant{}, &model.TeamHandoffCandidate{}} {
		var count int64
		require.NoError(t, s.DB.Model(table).Where("run_id = ?", run.ID).Count(&count).Error)
		assert.Zero(t, count)
	}
}

func TestTeamPlannerLiveR5DiagnosticOnlyProjectionsKeepStrictBusinessGates(t *testing.T) {
	_, runs, _, owner, attempt := liveR5PlannerFixture(t)
	ctx := context.Background()
	plan, err := ParseTeamPlannerResponse(liveR5Response(t, "2"))
	require.NoError(t, err)
	_, err = runs.ProposePlan(ctx, owner, attempt.RunID, attempt.RunVersion, *plan)
	requireTeamContextError(t, err, "team_plan_invalid")
	// Test-only projections expose later independent failures. Production never
	// edits these original model fields and the captured fixture stays immutable.
	for i := range plan.Tasks {
		plan.Tasks[i].Purpose = ""
	}
	_, err = runs.ProposePlan(ctx, owner, attempt.RunID, attempt.RunVersion, *plan)
	requireTeamContextError(t, err, "team_task_file_invalid")
	for i := range plan.Tasks {
		for j := range plan.Tasks[i].FileAcceptanceRules {
			plan.Tasks[i].FileAcceptanceRules[j].CheckIDs = []string{"bytes", "text", "contains"}
		}
	}
	_, err = runs.ProposePlan(ctx, owner, attempt.RunID, attempt.RunVersion, *plan)
	requireTeamContextError(t, err, "team_task_file_invalid")
	assert.Contains(t, err.Error(), "declared source delivery dependency")
	for _, table := range []any{&model.TeamTask{}, &model.TeamGrant{}, &model.TeamHandoffCandidate{}} {
		var count int64
		require.NoError(t, runs.DB.Model(table).Where("run_id = ?", attempt.RunID).Count(&count).Error)
		assert.Zero(t, count, "a known empty source graph must fail before plan commit or grant")
	}
}

func TestTeamPlannerPurposeDiagnosticsUsePinnedSourcesNotEventText(t *testing.T) {
	for _, kind := range []string{"event-text", "receipt-changed", "database-unavailable", "coverage-repair", "missing-source-repair"} {
		t.Run(kind, func(t *testing.T) {
			s, runs, _, owner, attempt := liveR5PlannerFixture(t)
			ctx := context.Background()
			raw := liveR5Response(t, "1")
			if kind == "coverage-repair" || kind == "missing-source-repair" {
				plan, err := ParseTeamPlannerResponse(liveR5Response(t, "2"))
				require.NoError(t, err)
				for i := range plan.Tasks {
					plan.Tasks[i].Purpose = ""
					if kind == "missing-source-repair" {
						for j := range plan.Tasks[i].FileAcceptanceRules {
							plan.Tasks[i].FileAcceptanceRules[j].CheckIDs = []string{"bytes", "text", "contains"}
						}
					}
				}
				body, err := common.Marshal(plan)
				require.NoError(t, err)
				raw = plannerSchemaResponse(t, string(body))
			}
			finishLiveR5Offline(t, s, attempt, raw)
			cause := s.ProposeStored(ctx, owner, *attempt)
			require.Error(t, cause)
			if kind == "database-unavailable" {
				injected := errors.New("planner context database unavailable")
				require.NoError(t, s.DB.Callback().Query().Before("gorm:query").Register("planner_diag_storage", func(tx *gorm.DB) {
					if tx.Statement.Table == "team_context_receipts" {
						tx.AddError(injected)
					}
				}))
				_, _, err := s.RejectAndPrepareRepair(ctx, owner, *attempt, cause)
				require.ErrorIs(t, err, injected)
				require.NoError(t, s.DB.Callback().Query().Remove("planner_diag_storage"))
				run, err := runs.Read(ctx, owner, attempt.RunID)
				require.NoError(t, err)
				assert.Equal(t, "planning", run.State, "failed diagnostic storage rolls back the rejection rather than inventing model errors")
				return
			}
			require.NoError(t, s.Reject(ctx, *attempt, cause))
			if kind == "receipt-changed" {
				require.NoError(t, s.DB.Model(&model.TeamContextReceipt{}).Where("id = ?", attempt.InputSnapshotID).Update("digest", "changed").Error)
			} else if kind == "event-text" {
				var event model.TeamRunEvent
				require.NoError(t, s.DB.First(&event, "run_id = ? AND kind = ?", attempt.RunID, "planner.rejected").Error)
				var payload map[string]json.RawMessage
				require.NoError(t, common.Unmarshal([]byte(event.Payload), &payload))
				payload["validation_errors"] = json.RawMessage(`[{"path":"secret-provider-field","reason":"secret-provider-value"}]`)
				body, err := common.Marshal(payload)
				require.NoError(t, err)
				require.NoError(t, s.DB.Model(&event).Update("payload", string(body)).Error)
			}
			repair, _, err := s.PrepareRepair(ctx, owner, *attempt)
			if kind == "receipt-changed" {
				require.Error(t, err)
				require.Nil(t, repair)
				return
			}
			require.NoError(t, err)
			assert.NotContains(t, string(repair.RequestJSON), "secret-provider-")
			if kind == "missing-source-repair" {
				assert.Contains(t, string(repair.RequestJSON), "missing_source_delivery_dependency")
				assert.NotContains(t, string(repair.RequestJSON), "coverage_checks_must_match_declared_set")
			} else {
				assert.Contains(t, string(repair.RequestJSON), "coverage_checks_must_match_declared_set")
			}
			var children int64
			require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("parent_attempt_id = ?", attempt.ID).Count(&children).Error)
			assert.EqualValues(t, 1, children)
		})
	}
}

func TestTeamPlannerFileSourceGatePreservesExistingSourceKinds(t *testing.T) {
	// This gate only detects an empty graph. It must not replace the later
	// authenticated acceptance/continuation/policy checks with new authority.
	for _, kind := range []string{"direct-read", "intermediate-handoff", "accepted-source", "continuation-source", "continuation-assignment"} {
		t.Run(kind, func(t *testing.T) {
			task := dto.TeamPlannedTask{TaskKey: "verify", AllowedTools: []string{teamTaskFileTool}}
			plan := dto.TeamPlan{Tasks: []dto.TeamPlannedTask{task}}
			switch kind {
			case "direct-read":
				task.Dependencies = []string{"read"}
				plan.Tasks = append(plan.Tasks, dto.TeamPlannedTask{TaskKey: "read", AllowedTools: []string{"read_file"}})
			case "intermediate-handoff":
				task.Dependencies = []string{"handoff"}
				plan.Tasks = append(plan.Tasks, dto.TeamPlannedTask{TaskKey: "handoff", Dependencies: []string{"read"}}, dto.TeamPlannedTask{TaskKey: "read", AllowedTools: []string{"read_file"}})
			case "accepted-source":
				task.InputRefs = []string{"accepted:" + strings.Repeat("a", 32)}
			case "continuation-source":
				task.InputRefs = []string{"continuation:" + strings.Repeat("b", 32)}
			case "continuation-assignment":
				plan.ContextContinuation = &dto.TeamContextContinuationPlan{Reviews: []dto.TeamContextContinuationReview{{SourceTaskID: strings.Repeat("c", 32), ReviewTaskKey: task.TaskKey}}}
			}
			plan.Tasks[0] = task
			require.NoError(t, validateTeamTaskFileSourceDependencies(plan))
			assert.Empty(t, task.WritePaths, "source delivery is allowed to remain read-only")
		})
	}
	plan := dto.TeamPlan{Tasks: []dto.TeamPlannedTask{{TaskKey: "verify", AllowedTools: []string{teamTaskFileTool}, InputRefs: []string{"context:existing", "file:README.md", "file:spec.json"}}}}
	requireTeamContextError(t, validateTeamTaskFileSourceDependencies(plan), "team_task_file_invalid")
	plan.Tasks[0].AllowedTools = []string{"read_file"}
	require.NoError(t, validateTeamTaskFileSourceDependencies(plan), "ordinary reading does not require a prior role delivery")
}
