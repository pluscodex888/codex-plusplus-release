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

type imageOperationDownstreamFixture struct {
	s         TeamRunService
	owner     TeamOwner
	consumer  model.TeamTask
	source    model.TeamTask
	operation *model.TeamToolOperation
	result    json.RawMessage
	facts     json.RawMessage
}

// This is a persisted service handoff, with explicitly synthetic client/tool
// facts. It does not claim to execute a real crop or prove visual quality.
func imageOperationDownstream(t *testing.T, image bool, pageWriter ...bool) imageOperationDownstreamFixture {
	t.Helper()
	ctx := context.Background()
	s, contexts, owner, e, receipt := teamRunFixture(t)
	e.ToolsCapabilities = json.RawMessage(`{"tools":["exec","apply_patch","crop_image"],"cancel":true}`)
	if len(pageWriter) > 0 && pageWriter[0] {
		e.ToolsCapabilities = json.RawMessage(`{"tools":["exec","apply_patch","crop_image","write_file"],"cancel":true}`)
	}
	e.CapabilitiesDigest, _ = TeamJSONDigest(e.ToolsCapabilities)
	e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "downstream-capabilities"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	receipt, err := contexts.Submit(ctx, owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	run, _ := startTeamRun(t, s, owner, receipt)
	plan := simpleTeamPlan(receipt.SnapshotID)
	plan.Tasks[0].AllowedTools = []string{"exec", "crop_image"}
	plan.Tasks[0].WritePaths = []string{"assets"}
	plan.Tasks = append(plan.Tasks, dto.TeamPlannedTask{TaskKey: "integrate", RoleKey: model.TeamRoleMainProgram, ActivityKind: "discovery", Goal: "Integrate the accepted image using its actual provenance", InputRefs: []string{"task:code"}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "accepted_design", Ref: "task:code"}, {Key: "candidate_assets", Ref: "task:code"}}, Dependencies: []string{"code"}, AcceptanceCriteria: []string{"Use the accepted output"}, MaxModelSteps: 1})
	if len(pageWriter) > 0 && pageWriter[0] {
		plan.Tasks[len(plan.Tasks)-1].AllowedTools = []string{"write_file"}
		plan.Tasks[len(plan.Tasks)-1].WritePaths = []string{"web"}
	}
	plan.Tasks[1].InputBindings = []dto.TeamPlannedInputBinding{{Key: "candidate_assets", Ref: "task:code"}}
	plan.Tasks[1].ActivityKind = "discovery"
	plan.Tasks[1].AcceptanceIDs = []string{"accept1"}
	candidate, err := s.ProposePlan(ctx, owner, run.RunID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	var source, review, consumer model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&source).Error)
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "test").First(&review).Error)
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "integrate").First(&consumer).Error)
	bundle := freezeTeamTestBundle(t, s, owner, source)
	grant, err := s.IssueGrant(ctx, owner, run.RunID, source.ID, "client1")
	require.NoError(t, err)
	var operation *model.TeamToolOperation
	var facts json.RawMessage
	var deliverables []dto.TeamRoleDeliverable
	if image {
		request, result := imageOperationSyntheticEvidence(t, "crop_image")
		operation, err = s.AdmitToolOperation(ctx, owner, grant.GrantID, grant.Token, "client1", "source-crop", "crop_image", request)
		require.NoError(t, err)
		require.NoError(t, s.RecordToolResult(ctx, owner, operation.ID, "client1", mustImageEvidenceJSON(t, result), "completed"))
		require.NoError(t, s.DB.First(operation, "id = ?", operation.ID).Error)
		facts = mustImageEvidenceJSON(t, result["facts"])
		deliverables = []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + operation.ID + ":assets/crop.png", Digest: TeamBytesDigest([]byte("fixture crop")), Status: "draft", AcceptanceIDs: []string{"accept1"}}}
	} else {
		operation = teamRecordedTestOperation(t, s, owner, grant, "ordinary-self-test")
	}
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: source.ID, RoleKey: source.RoleKey, ContractVersion: bundle.Contract.ContractVersion, InputSnapshotID: bundle.InputSnapshotID, ActivityKind: bundle.ActivityKind, Outcome: "delivered", Summary: "Synthetic processing result; independent review remains required", NextRecipient: model.TeamRoleRegressionTesting, Deliverables: deliverables, Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: operation.ResultDigest, ActualResultRef: "operation:" + operation.ID}}}
	raw := mustImageEvidenceJSON(t, result)
	step := teamCompletedJSONStep(t, s, owner, grant, "processing-report", raw)
	candidate, err = s.SubmitRoleResult(ctx, owner, run.RunID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	_, err = s.IssueGrant(ctx, owner, run.RunID, consumer.ID, "client1")
	requireTeamContextError(t, err, "team_task_not_ready")
	reviewBundle, err := s.PrepareRoleBundleFromPlan(ctx, owner, run.RunID, review.ID, "fixture-review-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	if image {
		visible := 0
		for _, input := range reviewBundle.Inputs {
			if input.Key == "image_operations_code" {
				visible++
			}
		}
		require.Equal(t, 1, visible, "the designated reviewer may read locally committed image facts before acceptance")
	}
	reviewGrant, err := s.IssueGrant(ctx, owner, run.RunID, review.ID, "client1")
	require.NoError(t, err)
	reviewOp := teamRecordedTestOperation(t, s, owner, reviewGrant, "independent-test")
	reviewTeamRoleFixture(t, s, owner, reviewGrant, source.ID, reviewOp.ID, "independent-acceptance")
	commitTeamRoleCandidate(t, s, contexts, owner, completeTeamRoleFixture(t, s, owner, reviewGrant, reviewOp, "review-report"))
	require.NoError(t, s.DB.First(&source, "id = ?", source.ID).Error)
	require.Equal(t, "succeeded", source.State)
	return imageOperationDownstreamFixture{s, owner, consumer, source, operation, raw, facts}
}

func TestTeamImageOperationsReachOrdinaryDownstreamUnchanged(t *testing.T) {
	f := imageOperationDownstream(t, true)
	bundle, err := f.s.PrepareRoleBundleFromPlan(context.Background(), f.owner, f.consumer.RunID, f.consumer.ID, "fixture-code-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	require.True(t, bundle.Ready)
	originals, extras := 0, 0
	for _, input := range bundle.Inputs {
		if input.Key == "accepted_design" || input.Key == "candidate_assets" {
			require.Equal(t, string(f.result), input.Body)
			originals++
		}
		if input.Key == "image_operations_code" {
			extras++
			var payload struct {
				Schema       string `json:"schema"`
				SourceTaskID string `json:"source_task_id"`
				Operations   []struct {
					OperationID string          `json:"operation_id"`
					Facts       json.RawMessage `json:"facts"`
				} `json:"operations"`
			}
			require.NoError(t, common.Unmarshal([]byte(input.Body), &payload))
			require.Equal(t, "team-image-operation-input/v1", payload.Schema)
			require.Equal(t, f.source.ID, payload.SourceTaskID)
			require.Len(t, payload.Operations, 1)
			require.Equal(t, f.operation.ID, payload.Operations[0].OperationID)
			require.JSONEq(t, string(f.facts), string(payload.Operations[0].Facts))
			require.Equal(t, TeamBytesDigest([]byte(input.Body)), input.Digest)
		}
	}
	require.Equal(t, 2, originals)
	require.Equal(t, 1, extras, "ordinary downstream needs the complete crop source/output/preview/rect facts, deduplicated across bindings")
	_, err = f.s.IssueGrant(context.Background(), f.owner, f.consumer.RunID, f.consumer.ID, "client1")
	require.NoError(t, err)
}

func TestTeamImageOperationsRejectForgedDownstreamProvenance(t *testing.T) {
	for _, change := range []string{"operation-run", "operation-task", "operation-tool", "grant-run", "grant-epoch", "request", "result", "source-result", "missing-operation"} {
		t.Run(change, func(t *testing.T) {
			f := imageOperationDownstream(t, true)
			switch change {
			case "operation-run":
				require.NoError(t, f.s.DB.Model(f.operation).Update("run_id", "foreign").Error)
			case "operation-task":
				require.NoError(t, f.s.DB.Model(f.operation).Update("task_id", f.consumer.ID).Error)
			case "operation-tool":
				require.NoError(t, f.s.DB.Model(f.operation).Update("tool_name", "exec").Error)
			case "grant-run":
				require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", f.operation.GrantID).Update("run_id", "foreign").Error)
			case "grant-epoch":
				require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", f.operation.GrantID).Update("worker_epoch", 99).Error)
			case "request":
				require.NoError(t, f.s.DB.Model(f.operation).Update("request_json", `{"path":"other.png"}`).Error)
			case "result":
				var result map[string]any
				require.NoError(t, common.Unmarshal([]byte(f.operation.ResultJSON), &result))
				result["facts"].(map[string]any)["output"].(map[string]any)["path"] = "assets/wrong.png"
				raw := mustImageEvidenceJSON(t, result)
				digest, err := TeamJSONDigest(raw)
				require.NoError(t, err)
				require.NoError(t, f.s.DB.Model(f.operation).Updates(map[string]any{"result_json": string(raw), "result_digest": digest}).Error)
			case "source-result":
				var result dto.TeamRoleResult
				require.NoError(t, common.Unmarshal(f.result, &result))
				result.Summary = "Changed accepted task"
				raw := mustImageEvidenceJSON(t, result)
				digest, err := TeamJSONDigest(raw)
				require.NoError(t, err)
				require.NoError(t, f.s.DB.Model(&f.source).Updates(map[string]any{"result_json": string(raw), "result_digest": digest}).Error)
			case "missing-operation":
				require.NoError(t, f.s.DB.Delete(f.operation).Error)
			}
			_, err := f.s.PrepareRoleBundleFromPlan(context.Background(), f.owner, f.consumer.RunID, f.consumer.ID, "fixture-code-quote", time.Now().Unix()+600)
			require.Error(t, err)
			var count int64
			require.NoError(t, f.s.DB.Model(&model.TeamRoleBundleRecord{}).Where("task_id = ?", f.consumer.ID).Count(&count).Error)
			require.Zero(t, count)
		})
	}
}

func TestTeamImageOperationsLeaveOrdinaryInputsAndBundleStable(t *testing.T) {
	f := imageOperationDownstream(t, false)
	deadline := time.Now().Unix() + 600
	bundle, err := f.s.PrepareRoleBundleFromPlan(context.Background(), f.owner, f.consumer.RunID, f.consumer.ID, "fixture-code-quote", deadline)
	require.NoError(t, err)
	require.Len(t, bundle.Inputs, 2)
	for _, input := range bundle.Inputs {
		require.Equal(t, string(f.result), input.Body)
		require.Equal(t, f.source.ResultDigest, input.Version)
		require.Equal(t, TeamBytesDigest(f.result), input.Digest)
	}
	require.NotContains(t, string(mustImageEvidenceJSON(t, bundle)), "image_operations_")
	require.NotContains(t, string(mustImageEvidenceJSON(t, bundle)), "image_facts")
	replay, err := f.s.PrepareRoleBundleFromPlan(context.Background(), f.owner, f.consumer.RunID, f.consumer.ID, "fixture-code-quote", deadline)
	require.NoError(t, err)
	require.Equal(t, bundle.Digest, replay.Digest)
	require.Equal(t, mustImageEvidenceJSON(t, bundle), mustImageEvidenceJSON(t, replay))
	foreign := f.owner
	foreign.AnswerUserID = "foreign-answer"
	_, err = f.s.PrepareRoleBundleFromPlan(context.Background(), foreign, f.consumer.RunID, f.consumer.ID, "fixture-code-quote", deadline)
	requireTeamContextError(t, err, "team_run_not_found")
}
