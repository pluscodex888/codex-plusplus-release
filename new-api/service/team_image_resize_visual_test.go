package service

import (
	"context"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func resizeVisualOperation(t *testing.T) (imageOperationEvidenceFixture, *model.TeamToolOperation, teamImageOperationFacts) {
	t.Helper()
	f := newResizeOperationFixture(t)
	request, result := resizeWireFixture(t)
	op := f.admit(t, "resize_image", "visual-resize", request)
	require.NoError(t, f.s.RecordToolResult(context.Background(), f.owner, op.ID, "client1", result, "completed"))
	require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
	raw, err := validateTeamImageOperationResult(*op, []byte(op.ResultJSON), "completed")
	require.NoError(t, err)
	var facts teamImageOperationFacts
	require.NoError(t, common.Unmarshal(raw, &facts))
	return f, op, facts
}

func TestTeamResizeVisualHistoricalSource(t *testing.T) {
	f, op, facts := resizeVisualOperation(t)
	output := facts.Output
	image := dto.TeamVisualDesignImage{ImageID: "scaled", ArtifactRef: "artifact:" + op.ID + ":" + output.Path, SHA256: output.SHA256, WidthPX: int64(output.Width), HeightPX: int64(output.Height)}
	candidate, run := registerVisualSourcesFromEarlierRun(t, f.s, f.owner, f.grant.RunID, []dto.TeamVisualDesignImage{image})
	s := TeamVisualDesignCandidateService{DB: f.s.DB}
	sources, err := s.ReadSources(context.Background(), f.owner, run.ID, candidate.CandidateID)
	require.NoError(t, err)
	require.Len(t, sources.Images, 1)
	got := sources.Images[0]
	require.Equal(t, "resize", got.Producer.Kind)
	require.Equal(t, output.Path, got.Path)
	require.Equal(t, output.SHA256, got.SHA256)
	require.Equal(t, op.ResultDigest, got.Producer.ResultDigest)
	require.Equal(t, op.GrantID, got.Producer.GrantID)
	require.Equal(t, int64(3), got.ExpectedWidthPX)
	require.Equal(t, int64(2), got.ExpectedHeightPX)
	require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", op.ID).Update("result_digest", TeamBytesDigest([]byte("tampered"))).Error)
	_, err = s.ReadSources(context.Background(), f.owner, run.ID, candidate.CandidateID)
	require.Error(t, err)
}

func TestTeamResizeCompositionAssignedReviewSource(t *testing.T) {
	f, op, facts := resizeVisualOperation(t)
	ctx := context.Background()
	ref := "artifact:" + op.ID + ":" + facts.Output.Path
	report := dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.grant.TaskID, RoleKey: f.grant.RoleKey, ContractVersion: f.bundle.Contract.ContractVersion, InputSnapshotID: f.bundle.InputSnapshotID, ActivityKind: f.bundle.ActivityKind, Outcome: "delivered", Summary: "Actual resized asset for independent consumer", NextRecipient: model.TeamRoleRegressionTesting,
		Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: ref, Digest: facts.Output.SHA256, Status: "draft", AcceptanceIDs: []string{"accept1"}}}, Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}}
	raw := mustImageEvidenceJSON(t, report)
	step := teamCompletedJSONStep(t, f.s, f.owner, f.grant, "resize-visual-report", raw)
	candidate, err := f.s.SubmitRoleResult(ctx, f.owner, f.grant.RunID, TeamRoleSubmitRequest{GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, candidate)
	bundle, err := f.s.PrepareRoleBundleFromPlan(ctx, f.owner, f.grant.RunID, f.reviewer.ID, "resize-compose-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	var run model.TeamRun
	var consumer model.TeamTask
	require.NoError(t, f.s.DB.First(&run, "id = ?", f.grant.RunID).Error)
	require.NoError(t, f.s.DB.First(&consumer, "id = ?", f.reviewer.ID).Error)
	// Test the production source resolver against the persisted dependency and
	// real handoff. Composition plan/Begin execution is a separate contract.
	plan := dto.TeamPlannedTask{InputRefs: []string{"task:code"}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "asset", Ref: "task:code"}}}
	layer := teamVisualCompositionLayer{LayerID: "scaled", SourceTaskKey: "code", Path: facts.Output.Path}
	source, err := readTeamVisualCompositionSource(f.s.DB, run, consumer, plan, bundle.ReviewTargets, layer, true)
	require.NoError(t, err)
	require.Equal(t, facts.Output.SHA256, source.SHA256)
	require.Equal(t, int64(3), source.Width)
	var producer teamVisualCompositionImageOperationProducer
	require.NoError(t, common.Unmarshal(source.Origin.Producer, &producer))
	require.Equal(t, "resize_image", producer.ToolName)
	require.Equal(t, op.ID, producer.OperationID)
	require.True(t, validateTeamVisualCompositionProducer(source.Origin.Producer, ref))
	producer.ToolName = "inspect_image"
	require.False(t, validateTeamVisualCompositionProducer(mustImageEvidenceJSON(t, producer), ref))
	_, err = readTeamVisualCompositionSource(f.s.DB, run, consumer, plan, nil, layer, true)
	require.Error(t, err)
	plan.InputBindings = nil
	_, err = readTeamVisualCompositionSource(f.s.DB, run, consumer, plan, bundle.ReviewTargets, layer, true)
	require.Error(t, err)
}
