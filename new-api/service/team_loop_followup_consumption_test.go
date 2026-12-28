package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

// The preceding assistant opinion is a fixture. All consumer transitions use
// actual services; the provider response is synthetic and never sent upstream.
func TestTeamLoopFollowupRecognizesExactConsumerAndAcknowledgedDelivery(t *testing.T) {
	ctx := context.Background()
	s, contexts, owner, envelope, receipt := teamRunFixture(t)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamProjectDocumentVersion{}))
	var project model.TeamProject
	require.NoError(t, s.DB.First(&project, "id = ?", receipt.ProjectID).Error)
	finding := model.TeamLoopPersistentFinding{ID: "consumer-followup-fixture", FirstDetectedAt: 3000, State: "assistant_disposition_recorded", DispositionRef: "role-submission:preceding-assistant"}
	disposition := teamLoopPatrolResult{Policy: teamLoopPatrolPolicy, ReportID: "preceding-review", ResultRef: finding.DispositionRef, Assistant: &teamLoopAssistantDisposition{FindingID: finding.ID, Disposition: "adopt", Owner: "developer", NextAction: "read exact recommendation", ResumeCondition: "independent original-node verification"}}
	raw, err := common.Marshal(disposition)
	require.NoError(t, err)
	finding.DispositionJSON = model.TeamDocument(raw)
	key := teamScopeKey(finding.ID, finding.DispositionRef)
	require.NoError(t, storeTeamLoopEvidence(s.DB, project, "disposition", key, teamLoopEvidence{Schema: teamLoopPatrolPolicy, ProjectID: project.ID, WorkflowID: "preceding-review-fixture", PatrolResult: &disposition}, 3200))
	var doc model.TeamProjectDocumentVersion
	require.NoError(t, s.DB.First(&doc, "id = ?", teamLoopEvidenceID("disposition", key)).Error)
	body, err := TeamProjectDocumentBytes(doc)
	require.NoError(t, err)
	envelope.FileContext = append(envelope.FileContext, dto.TeamContextFile{Path: doc.LogicalPath, State: "loaded", Body: string(body), Digest: doc.ContentSHA256})
	envelope.ToolsCapabilities = []byte(`{"tools":["read_file","exec","apply_patch"],"cancel":true}`)
	envelope.CapabilitiesDigest, _ = TeamJSONDigest(envelope.ToolsCapabilities)
	envelope.BaseContextReceiptID, envelope.BaseDigest, envelope.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "followup-consumer-context"
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	receipt, err = contexts.Submit(ctx, owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	started, _ := startTeamRun(t, s, owner, receipt)
	plan := simpleTeamPlan(receipt.SnapshotID)
	plan.Tasks[0].ActivityKind = "discovery"
	plan.Tasks[0].AllowedTools, plan.Tasks[0].WritePaths = []string{"read_file"}, nil
	plan.Tasks[0].AcceptanceIDs = []string{"recommendation-read"}
	plan.Tasks[0].AcceptanceCriteria = []string{"Deliver the exact recommendation identity, without claiming its fix works"}
	ref := "file:" + doc.LogicalPath
	plan.Tasks[0].InputRefs = append(plan.Tasks[0].InputRefs, ref)
	plan.Tasks[0].InputBindings = []dto.TeamPlannedInputBinding{{Key: "source_code", Ref: ref}, {Key: "accepted_design", Ref: ref}}
	candidate, err := s.ProposePlan(ctx, owner, started.RunID, started.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	var run model.TeamRun
	var task model.TeamTask
	require.NoError(t, s.DB.First(&run, "id = ?", started.RunID).Error)
	require.NoError(t, s.DB.First(&task, "run_id = ? AND task_key = ?", run.ID, "code").Error)
	before, err := readTeamLoopFollowup(s.DB, run, finding)
	require.NoError(t, err)
	require.Len(t, before.Consumers, 1)
	require.True(t, before.Consumers[0].PlanBound, "accepted plan must populate the document adoption index")
	require.False(t, before.Consumers[0].ModelInputProven)

	bundle, err := s.PrepareRoleBundleFromPlan(ctx, owner, run.ID, task.ID, "followup-consumer", time.Now().Unix()+600)
	require.NoError(t, err)
	grant, err := s.IssueGrant(ctx, owner, run.ID, task.ID, envelope.ClientInstanceID)
	require.NoError(t, err)
	args, err := common.Marshal(map[string]string{"path": doc.LogicalPath})
	require.NoError(t, err)
	op, err := s.AdmitToolOperation(ctx, owner, grant.GrantID, grant.Token, grant.ClientInstanceID, "read-recommendation", "read_file", args)
	require.NoError(t, err)
	toolResult := mustImageEvidenceJSON(t, map[string]any{"success": true, "contentItems": []any{map[string]string{"type": "inputText", "text": string(body)}}, "exit_code": 0, "artifacts": []map[string]string{{"path": doc.LogicalPath, "digest": doc.ContentSHA256, "state": "completed"}}})
	require.NoError(t, s.RecordToolResult(ctx, owner, op.ID, grant.ClientInstanceID, toolResult, "completed"))
	ack, err := s.ToolResultReceipt(ctx, owner, run.ID, op.ID, grant.ClientInstanceID, toolResult, "completed")
	require.NoError(t, err)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: task.ID, RoleKey: bundle.RoleSnapshot.RoleKey, ContractVersion: bundle.Contract.ContractVersion, InputSnapshotID: bundle.InputSnapshotID, ActivityKind: bundle.ActivityKind, Outcome: "delivered", Summary: "Read recommendation only; original-node verification remains", NextRecipient: model.TeamRoleRegressionTesting,
		Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + op.ID + ":" + doc.LogicalPath, Digest: doc.ContentSHA256, Status: "draft", AcceptanceIDs: bundle.AcceptanceIDs}},
		Evidence:     []dto.TeamRoleEvidence{{Source: "tool_journal", Version: ack.ResultDigest, ActualResultRef: "operation:" + op.ID}}}
	resultBody := mustImageEvidenceJSON(t, result)
	request := mustImageEvidenceJSON(t, map[string]any{"model": grant.Model, "reasoning": map[string]string{"effort": grant.ReasoningEffort}, "input": "Deliver exact recommendation identity"})
	meta := TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: run.ID, TaskID: task.ID, GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: grant.ClientInstanceID, ModelStepIdempotencyKey: "consumer-result", BundleDigest: grant.BundleDigest}
	authorization, err := s.AuthorizeRoleRelay(ctx, owner, meta, request)
	require.NoError(t, err)
	relay := &TeamRoleRelay{Service: s, Authorization: authorization}
	_, err = relay.Reserve(ctx, &relaycommon.RelayInfo{UserId: owner.UserID, AnswerUserID: owner.AnswerUserID, OriginModelName: task.Model, ReasoningEffort: task.ReasoningEffort, PriceData: types.PriceData{FreeModel: true}})
	require.NoError(t, err)
	require.NoError(t, relay.BeginWireSend(ctx, "responses", authorization.Request))
	relay.ObserveResponse(mustImageEvidenceJSON(t, map[string]any{"status": "completed", "output": []any{map[string]any{"type": "message", "role": "assistant", "content": []any{map[string]string{"type": "output_text", "text": string(resultBody)}}}}, "usage": map[string]int{"input_tokens": 1, "output_tokens": 1, "total_tokens": 2}}))
	require.NoError(t, relay.Finish(ctx))
	candidate, err = s.SubmitRoleResult(ctx, owner, run.ID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: grant.ClientInstanceID, ModelStepID: relay.Step.ID, Result: resultBody})
	require.NoError(t, err)
	pending, err := readTeamLoopFollowup(s.DB, run, finding)
	require.NoError(t, err)
	require.True(t, pending.Consumers[0].ModelInputProven, "the actual authorized request carries the exact frozen document")
	require.Zero(t, pending.Consumers[0].QualifyingResultAt, "submission without acknowledgement is not a committed delivery")
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	delivered, err := readTeamLoopFollowup(s.DB, run, finding)
	require.NoError(t, err)
	require.True(t, delivered.Consumers[0].ModelInputProven)
	require.Equal(t, relay.Step.ID, delivered.Consumers[0].ModelStepID)
	require.Positive(t, delivered.Consumers[0].QualifyingResultAt)
	require.NotEmpty(t, delivered.Consumers[0].ResultAnchor)
	require.EqualValues(t, 3000, delivered.FirstDetectedAt)
	require.Equal(t, "assistant_disposition_recorded", finding.State)
	// Corrupted wire provenance must revoke proof, even with a valid delivery.
	require.NoError(t, s.DB.Model(&model.TeamRoleRelayAttempt{}).Where("id = ?", relay.Step.ID).Update("wire_digest", "invalid").Error)
	unproven, err := readTeamLoopFollowup(s.DB, run, finding)
	require.NoError(t, err)
	require.False(t, unproven.Consumers[0].ModelInputProven)
	require.Zero(t, unproven.Consumers[0].QualifyingResultAt)
	require.Equal(t, "model_consumption_unproven", unproven.Consumers[0].Gap)
}
