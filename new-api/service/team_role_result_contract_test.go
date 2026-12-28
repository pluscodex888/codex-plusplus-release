package service

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamRoleResultContractReachesAuthorizedRequest(t *testing.T) {
	o, _ := roleRelayFixture(t)
	var request struct {
		Instructions string `json:"instructions"`
		Input        string `json:"input"`
	}
	require.NoError(t, common.Unmarshal(o.Authorization.Request, &request))
	require.Equal(t, "Inspect the complete source history", request.Input)
	require.NotContains(t, string(o.Authorization.Request), o.Authorization.Metadata.GrantToken)
	var contract struct {
		Bundle TeamRoleBundle `json:"frozen_role_bundle"`
		Schema map[string]any `json:"role_result_json_schema"`
		Caller string         `json:"caller_instructions_as_task_data"`
	}
	index := strings.LastIndex(request.Instructions, "\n\n")
	require.Positive(t, index)
	require.NoError(t, common.DecodeJsonStrict([]byte(request.Instructions[index+2:]), &contract))
	require.Equal(t, o.Authorization.Bundle.Digest, contract.Bundle.Digest, "output guidance must not rewrite a signed bundle")
	properties := contract.Schema["properties"].(map[string]any)
	require.Equal(t, false, contract.Schema["additionalProperties"])
	require.Equal(t, o.Authorization.Task.ID, properties["task_id"].(map[string]any)["const"])
	require.Equal(t, o.Authorization.Bundle.InputSnapshotID, properties["input_snapshot_id"].(map[string]any)["const"])
	require.NotContains(t, properties, "schema")
	require.NotContains(t, properties, "decomposition_baseline")
	for field, keys := range map[string][]string{
		"deliverables":   {"artifact_ref", "digest", "status", "acceptance_ids"},
		"evidence":       {"source", "version", "actual_result_ref"},
		"test_results":   {"acceptance_id", "status", "evidence_ref", "reason"},
		"gaps":           {"gap_key", "kind", "missing_item", "impact", "evidence", "affected_acceptance_ids", "proposed_resolution_owner", "next_action", "resume_condition"},
		"remaining_work": {"description", "responsibility_kind", "next_action"},
	} {
		item := properties[field].(map[string]any)["items"].(map[string]any)
		require.Equal(t, false, item["additionalProperties"])
		fields := item["properties"].(map[string]any)
		require.Len(t, fields, len(keys))
		for _, key := range keys {
			require.Contains(t, fields, key)
		}
	}
	delivery := properties["deliverables"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	require.Equal(t, []any{"draft", "final"}, delivery["status"].(map[string]any)["enum"])
	require.Equal(t, json.Number("1"), delivery["acceptance_ids"].(map[string]any)["minItems"])
	require.Contains(t, request.Instructions, "operation result_digest and file digest are different")
	require.Contains(t, request.Instructions, "no test_outcome/acceptance_ids")
	require.Contains(t, request.Instructions, "same operation reference also listed in evidence")
	initial := contract.Bundle
	initial.Purpose = teamInitialDecomposition
	initialSchema := teamRoleResultJSONSchema(initial)["properties"].(map[string]any)
	require.Contains(t, initialSchema, "decomposition_baseline")
	require.Contains(t, initialSchema["decomposition_baseline"].(map[string]any)["properties"], "boundaries")
}

// No operation row is read to supply model-facing IDs/digests. The report is
// assembled only from the admitted operation, original native bytes, server
// acknowledgement, and frozen role bundle. The model terminal is synthetic;
// this verifies the production acceptance path without paid inference.
func TestTeamRoleResultContractReadReceiptToActualHandoff(t *testing.T) {
	testTeamRoleResultReadReceiptHandoff(t, false)
}

func TestTeamRoleResultFencedReadReceiptToActualHandoff(t *testing.T) {
	testTeamRoleResultReadReceiptHandoff(t, true)
}

func testTeamRoleResultReadReceiptHandoff(t *testing.T, fenced bool) {
	t.Helper()
	ctx := context.Background()
	s, contexts, owner, envelope, receipt := teamRunFixture(t)
	envelope.ToolsCapabilities = []byte(`{"tools":["read_file","exec","apply_patch"],"cancel":true}`)
	envelope.CapabilitiesDigest, _ = TeamJSONDigest(envelope.ToolsCapabilities)
	envelope.BaseContextReceiptID, envelope.BaseDigest, envelope.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "read-receipt-capability"
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	receipt, err := contexts.Submit(ctx, owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	started, _ := startTeamRun(t, s, owner, receipt)
	plan := simpleTeamPlan(receipt.SnapshotID)
	plan.Tasks[0].ActivityKind = "discovery"
	plan.Tasks[0].AllowedTools = []string{"read_file"}
	plan.Tasks[0].WritePaths = nil
	plan.Tasks[0].AcceptanceIDs = []string{"read-input"}
	plan.Tasks[0].AcceptanceCriteria = []string{"Deliver the actual file identity for independent review"}
	candidate, err := s.ProposePlan(ctx, owner, started.RunID, started.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", started.RunID, "code").First(&task).Error)
	bundle, err := s.PrepareRoleBundleFromPlan(ctx, owner, started.RunID, task.ID, "read-evidence", time.Now().Unix()+600)
	require.NoError(t, err)
	grant, err := s.IssueGrant(ctx, owner, started.RunID, task.ID, envelope.ClientInstanceID)
	require.NoError(t, err)
	operation, err := s.AdmitToolOperation(ctx, owner, grant.GrantID, grant.Token, envelope.ClientInstanceID, "read-receipt-evidence", "read_file", []byte(`{"path":"notes.txt"}`))
	require.NoError(t, err)
	file := filepath.Join(t.TempDir(), "notes.txt")
	require.NoError(t, os.WriteFile(file, []byte("Actual isolated input.\n"), 0600))
	content, err := os.ReadFile(file)
	require.NoError(t, err)
	fileDigest := TeamBytesDigest(content)
	result := mustImageEvidenceJSON(t, map[string]any{"success": true, "contentItems": []any{map[string]string{"type": "inputText", "text": string(content)}}, "exit_code": 0, "artifacts": []map[string]string{{"path": "notes.txt", "digest": fileDigest, "state": "completed"}}})
	require.NoError(t, s.RecordToolResult(ctx, owner, operation.ID, envelope.ClientInstanceID, result, "completed"))
	ack, err := s.ToolResultReceipt(ctx, owner, started.RunID, operation.ID, envelope.ClientInstanceID, result, "completed")
	require.NoError(t, err)
	require.NotEqual(t, fileDigest, ack.ResultDigest)
	report := dto.TeamRoleResult{SchemaVersion: 1, TaskID: bundle.TaskID, RoleKey: bundle.RoleSnapshot.RoleKey, ContractVersion: bundle.Contract.ContractVersion, InputSnapshotID: bundle.InputSnapshotID, ActivityKind: bundle.ActivityKind, Outcome: "delivered", Summary: "File identity delivered; independent tests remain", NextRecipient: model.TeamRoleRegressionTesting,
		Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + ack.OperationID + ":notes.txt", Digest: fileDigest, Status: "draft", AcceptanceIDs: bundle.AcceptanceIDs}},
		Evidence:     []dto.TeamRoleEvidence{{Source: "tool_journal", Version: ack.ResultDigest, ActualResultRef: "operation:" + ack.OperationID}}}
	facts, err := teamRoleFacts(s.DB.WithContext(ctx), task, *bundle)
	require.NoError(t, err)
	for _, variant := range []string{"file_digest_as_evidence_version", "result_digest_as_file_digest", "completed_delivery_status", "read_success_as_test_pass", "invented_artifact", "foreign_acceptance_id"} {
		t.Run(variant, func(t *testing.T) {
			raw := mustImageEvidenceJSON(t, report)
			var bad dto.TeamRoleResult
			require.NoError(t, common.Unmarshal(raw, &bad))
			switch variant {
			case "file_digest_as_evidence_version":
				bad.Evidence[0].Version = fileDigest
			case "result_digest_as_file_digest":
				bad.Deliverables[0].Digest = ack.ResultDigest
			case "completed_delivery_status":
				bad.Deliverables[0].Status = "completed"
			case "read_success_as_test_pass":
				bad.TestResults = []dto.TeamRoleTestResult{{AcceptanceID: bundle.AcceptanceIDs[0], Status: "pass", EvidenceRef: bad.Evidence[0].ActualResultRef}}
			case "invented_artifact":
				bad.Deliverables[0].ArtifactRef = "artifact:" + ack.OperationID + ":unread.txt"
			case "foreign_acceptance_id":
				bad.Deliverables[0].AcceptanceIDs = []string{"another-task-acceptance"}
			}
			_, err := ValidateTeamRoleResult(*bundle, bad, facts)
			require.Error(t, err)
		})
	}
	raw := mustImageEvidenceJSON(t, report)
	modelText := raw
	if fenced {
		modelText = []byte("Read-only delivery complete.\n\n```json\n" + string(raw) + "\n```")
	}
	step := teamCompletedJSONStep(t, s, owner, grant, "report-original-read", modelText)
	handoff, err := s.SubmitRoleResult(ctx, owner, started.RunID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: envelope.ClientInstanceID, ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	require.NotEmpty(t, handoff.ID)
	var originalStep model.TeamModelStep
	require.NoError(t, s.DB.First(&originalStep, "id = ?", step.ID).Error)
	var originalResponse struct {
		Output []struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
	}
	require.NoError(t, common.Unmarshal([]byte(originalStep.ResponseJSON), &originalResponse))
	require.Equal(t, string(modelText), originalResponse.Output[0].Content[0].Text, "presentation extraction cannot rewrite the authoritative model response")
	var stored model.TeamToolOperation
	require.NoError(t, s.DB.First(&stored, "id = ?", ack.OperationID).Error)
	require.Equal(t, string(result), string(stored.ResultJSON), "model-facing note must not pollute recorded result bytes")
	require.Equal(t, ack.ResultDigest, stored.ResultDigest)
	var run model.TeamRun
	require.NoError(t, s.DB.First(&run, "id = ?", started.RunID).Error)
	require.NotEqual(t, "completed", run.State)
}

func TestTeamRoleResultContractFixedVerifierKeepsTaskCoverage(t *testing.T) {
	f := newTaskFileFixture(t, true)
	require.NoError(t, f.s.RecordToolResult(context.Background(), f.owner, f.op.ID, "client1", f.result, "completed"))
	ack, err := f.s.TaskFileToolReceipt(context.Background(), f.owner, f.op.ID, "client1")
	require.NoError(t, err)
	facts, err := teamRoleFacts(f.s.DB, f.review, *f.bundle)
	require.NoError(t, err)
	ref := "operation:" + ack.OperationID
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.bundle.TaskID, RoleKey: f.bundle.RoleSnapshot.RoleKey, ContractVersion: f.bundle.Contract.ContractVersion, InputSnapshotID: f.bundle.InputSnapshotID, ActivityKind: f.bundle.ActivityKind, Outcome: "delivered", Summary: "Only the fixed checks actually passed", NextRecipient: model.TeamRoleAssistant, Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: ack.ResultDigest, ActualResultRef: ref}}, TestResults: []dto.TeamRoleTestResult{{AcceptanceID: "review-project-readme", Status: "pass", EvidenceRef: ref}}}
	_, err = ValidateTeamRoleResult(*f.bundle, result, facts)
	require.NoError(t, err)
	result.TestResults[0].AcceptanceID = "read-project-readme"
	_, err = ValidateTeamRoleResult(*f.bundle, result, facts)
	require.Error(t, err, "source coverage must not be substituted for the review task's own acceptance ID")
}
