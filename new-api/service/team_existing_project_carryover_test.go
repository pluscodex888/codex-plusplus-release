package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTeamExistingProjectCarryoverAdmissionPersistsAndCapsStartBudget(t *testing.T) {
	s, contexts, owner, e, _ := teamRunFixture(t)
	installCarryoverSource(t, s, owner)
	e.ProjectID = ""
	e.WorkspaceID, e.SessionID, e.ClientTurnID, e.IdempotencyKey = "carryover-workspace", "carryover-session", "carryover-turn", "carryover-context"
	e.SourceProjectRef, e.Carryover = "source-project-20261012", nil
	receipt, err := contexts.Adopt(context.Background(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	accepted, err := s.Start(context.Background(), owner, dto.TeamStartRequest{
		Model: "team:11", ContextReceiptID: receipt.SnapshotID, ClientTurnID: e.ClientTurnID, IdempotencyKey: "carryover-start",
		Input: json.RawMessage(`"continue the existing project"`), MaxModelSteps: 20, MaxCostQuota: 10000,
	})
	require.NoError(t, err)
	var run model.TeamRun
	require.NoError(t, s.DB.First(&run, "id = ?", accepted.RunID).Error)
	assert.Equal(t, "source-project-20261012", run.SourceProjectRef)
	assert.Equal(t, 4, run.OriginalConsumedRequests)
	assert.Equal(t, 8, run.MaxAdditionalRequests)
	assert.Equal(t, 8, run.MaxModelSteps, "the continuation ceiling caps an oversized requested/default budget")
	assert.Zero(t, run.StartedModelSteps, "historical requests are not charged to the new run")
	var project model.TeamProject
	require.NoError(t, s.DB.First(&project, "id = ?", receipt.ProjectID).Error)
	assert.Equal(t, "source-project-20261012", project.CarryoverSourceProjectID)
	assert.Equal(t, "source-run-20261012", project.CarryoverSourceRunID)
	assert.Equal(t, 12, project.CarryoverOriginalMaxRequests)
	assert.Equal(t, 4, project.CarryoverOriginalConsumed)
	assert.Equal(t, 8, project.CarryoverMaxAdditionalRequests)
	var source model.TeamProject
	require.NoError(t, s.DB.First(&source, "id = ?", "source-project-20261012").Error)
	assert.Equal(t, receipt.ProjectID, source.CarryoverContinuationProjectID)
}

func TestTeamExistingProjectCarryoverPlannerViewUsesRemainingBudget(t *testing.T) {
	s, contexts, owner, e, _ := teamRunFixture(t)
	installCarryoverSource(t, s, owner)
	e.ProjectID = ""
	e.WorkspaceID, e.SessionID, e.ClientTurnID, e.IdempotencyKey = "carryover-planner-workspace", "carryover-planner-session", "carryover-planner-turn", "carryover-planner-context"
	e.SourceProjectRef, e.Carryover = "source-project-20261012", nil
	receipt, err := contexts.Adopt(context.Background(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	accepted, err := s.Start(context.Background(), owner, dto.TeamStartRequest{
		Model: "team:11", ContextReceiptID: receipt.SnapshotID, ClientTurnID: e.ClientTurnID, IdempotencyKey: "carryover-planner",
		Input: json.RawMessage(`"continue the existing project"`), MaxModelSteps: 8, MaxCostQuota: 10000,
	})
	require.NoError(t, err)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
	attempt, _, err := (&TeamPlannerService{DB: s.DB}).Prepare(context.Background(), owner, accepted.RunID, "carryover-planner-attempt")
	require.NoError(t, err)
	var request struct {
		Input []struct {
			Content string `json:"content"`
		} `json:"input"`
	}
	require.NoError(t, json.Unmarshal([]byte(attempt.RequestJSON), &request))
	require.Len(t, request.Input, 1)
	var view map[string]any
	require.NoError(t, json.Unmarshal([]byte(request.Input[0].Content), &view))
	assert.Equal(t, float64(7), view["remaining_model_steps"], "the planner generation itself consumes one of eight remaining requests")
	carryover, ok := view["existing_project_carryover"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, float64(4), carryover["original_consumed_requests"])
	assert.Equal(t, float64(8), carryover["max_additional_requests"])
	assert.Equal(t, float64(8), carryover["remaining_additional_requests"])
}

func installCarryoverSource(t *testing.T, s TeamRunService, owner TeamOwner) {
	t.Helper()
	ownerKey := teamScopeKey(owner.UserID, owner.AnswerUserID)
	require.NoError(t, s.DB.Create(&model.TeamProject{ID: "source-project-20261012", OwnerKey: ownerKey, SourceKey: "source-physical-20261012", UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: 11, ProjectKey: "source-project", Version: 1}).Error)
	require.NoError(t, s.DB.Create(&model.TeamRun{ID: "source-run-20261012", OwnerKey: ownerKey, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: 11, ProjectID: "source-project-20261012", MaxModelSteps: 12, StartedModelSteps: 4, State: "completed", Version: 1, WorkerEpoch: 1}).Error)
}

func TestTeamExistingProjectCarryoverRequiresSourceReference(t *testing.T) {
	contexts, owner, envelope := teamContextFixture(t)
	envelope.Carryover = &dto.TeamContextCarryover{SchemaVersion: 1, OriginalConsumedRequests: 4, MaxAdditionalRequests: 8}
	_, err := contexts.Adopt(context.Background(), owner, encodeTeamContext(t, envelope))
	requireTeamContextError(t, err, "team_carryover_invalid")
}

func TestTeamExistingProjectCarryoverRejectsForgedBudget(t *testing.T) {
	s, contexts, owner, e, _ := teamRunFixture(t)
	installCarryoverSource(t, s, owner)
	e.ProjectID = ""
	e.WorkspaceID, e.SessionID, e.ClientTurnID, e.IdempotencyKey = "carryover-forged-workspace", "carryover-forged-session", "carryover-forged-turn", "carryover-forged-context"
	e.SourceProjectRef = "source-project-20261012"
	e.Carryover = &dto.TeamContextCarryover{SchemaVersion: 1, SourceRunID: "source-run-20261012", OriginalConsumedRequests: 0, MaxAdditionalRequests: 99}
	_, err := contexts.Adopt(context.Background(), owner, encodeTeamContext(t, e))
	requireTeamContextError(t, err, "team_carryover_invalid")
}

func TestTeamExistingProjectCarryoverSettlementIsIdempotent(t *testing.T) {
	s, contexts, owner, e, _ := teamRunFixture(t)
	installCarryoverSource(t, s, owner)
	e.ProjectID = ""
	e.WorkspaceID, e.SessionID, e.ClientTurnID, e.IdempotencyKey = "carryover-settle-workspace", "carryover-settle-session", "carryover-settle-turn", "carryover-settle-context"
	e.SourceProjectRef = "source-project-20261012"
	receipt, err := contexts.Adopt(context.Background(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	accepted, err := s.Start(context.Background(), owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: receipt.SnapshotID, ClientTurnID: e.ClientTurnID, IdempotencyKey: "carryover-settle-start", Input: json.RawMessage(`"continue"`), MaxModelSteps: 8, MaxCostQuota: 10000})
	require.NoError(t, err)
	var run model.TeamRun
	require.NoError(t, s.DB.First(&run, "id = ?", accepted.RunID).Error)
	run.StartedModelSteps = 3
	run.State = "completed"
	require.NoError(t, s.DB.Save(&run).Error)
	require.NoError(t, s.DB.Transaction(func(tx *gorm.DB) error { return settleTeamProjectCarryoverTx(tx, &run) }))
	var project model.TeamProject
	require.NoError(t, s.DB.First(&project, "id = ?", receipt.ProjectID).Error)
	assert.Equal(t, 3, project.CarryoverConsumedRequests)
	assert.True(t, run.CarryoverSettled)
	require.NoError(t, s.DB.Transaction(func(tx *gorm.DB) error { return settleTeamProjectCarryoverTx(tx, &run) }))
	require.NoError(t, s.DB.First(&project, "id = ?", receipt.ProjectID).Error)
	assert.Equal(t, 3, project.CarryoverConsumedRequests, "recovery must not charge the same run twice")
}

func TestTeamExistingProjectCarryoverSettlementUsesPersistedRunFence(t *testing.T) {
	s, contexts, owner, e, _ := teamRunFixture(t)
	installCarryoverSource(t, s, owner)
	e.ProjectID = ""
	e.WorkspaceID, e.SessionID, e.ClientTurnID, e.IdempotencyKey = "carryover-stale-workspace", "carryover-stale-session", "carryover-stale-turn", "carryover-stale-context"
	e.SourceProjectRef = "source-project-20261012"
	receipt, err := contexts.Adopt(context.Background(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	accepted, err := s.Start(context.Background(), owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: receipt.SnapshotID, ClientTurnID: e.ClientTurnID, IdempotencyKey: "carryover-stale-start", Input: json.RawMessage(`"continue"`), MaxModelSteps: 8, MaxCostQuota: 10000})
	require.NoError(t, err)
	var run model.TeamRun
	require.NoError(t, s.DB.First(&run, "id = ?", accepted.RunID).Error)
	run.StartedModelSteps = 3
	run.State = "completed"
	require.NoError(t, s.DB.Save(&run).Error)
	var stale model.TeamRun
	require.NoError(t, s.DB.First(&stale, "id = ?", accepted.RunID).Error)
	require.NoError(t, s.DB.Transaction(func(tx *gorm.DB) error { return settleTeamProjectCarryoverTx(tx, &run) }))
	require.NoError(t, s.DB.Transaction(func(tx *gorm.DB) error { return settleTeamProjectCarryoverTx(tx, &stale) }))
	var project model.TeamProject
	require.NoError(t, s.DB.First(&project, "id = ?", receipt.ProjectID).Error)
	assert.Equal(t, 3, project.CarryoverConsumedRequests, "a stale recovery snapshot must not charge a settled run twice")
}

func TestTeamExistingProjectCarryoverRejectsUnreservedIntakeBranch(t *testing.T) {
	f := newTeamWorkstreamFixture(t)
	ctx := context.Background()
	require.NoError(t, f.runs.DB.Model(&model.TeamRun{}).Where("id = ?", f.parent.ID).Updates(map[string]any{
		"source_project_ref": "source-project-20261012", "original_consumed_requests": 4, "max_additional_requests": 8,
	}).Error)
	require.NoError(t, f.runs.DB.Model(&model.TeamProject{}).Where("id = ?", f.project.ID).Updates(map[string]any{
		"carryover_source_project_id": "source-project-20261012", "carryover_source_run_id": "source-run-20261012", "carryover_original_max_requests": 12, "carryover_original_consumed": 4, "carryover_max_additional_requests": 8,
	}).Error)
	envelope := f.envelope(t, "carryover-intake")
	envelope.SourceProjectRef = "source-project-20261012"
	envelope.Carryover = &dto.TeamContextCarryover{SchemaVersion: 1, SourceRunID: "source-run-20261012", OriginalConsumedRequests: 4, MaxAdditionalRequests: 8}
	receipt, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	_, err = f.runs.Start(ctx, f.owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: receipt.SnapshotID, ClientTurnID: envelope.ClientTurnID, IdempotencyKey: "carryover-intake-start", Input: json.RawMessage(`"side request"`), MaxModelSteps: 2, MaxCostQuota: 100, WorkstreamProtocol: TeamWorkstreamProtocol, ParentRunID: f.parent.ID})
	requireTeamContextError(t, err, "team_workstream_carryover_unsupported")
}

func TestTeamExistingProjectCarryoverSerializesDestinationClaims(t *testing.T) {
	s, contexts, owner, e, _ := teamRunFixture(t)
	installCarryoverSource(t, s, owner)
	first := e
	first.ProjectID = ""
	first.WorkspaceID, first.SessionID, first.ClientTurnID, first.IdempotencyKey = "carryover-claim-workspace-1", "carryover-claim-session-1", "carryover-claim-turn-1", "carryover-claim-context-1"
	first.SourceProjectRef = "source-project-20261012"
	firstReceipt, err := contexts.Adopt(context.Background(), owner, encodeTeamContext(t, first))
	require.NoError(t, err)
	_, err = s.Start(context.Background(), owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: firstReceipt.SnapshotID, ClientTurnID: first.ClientTurnID, IdempotencyKey: "carryover-claim-start-1", Input: json.RawMessage(`"continue"`), MaxModelSteps: 8, MaxCostQuota: 10000})
	require.NoError(t, err)
	second := e
	second.ProjectID = ""
	second.WorkspaceID, second.SessionID, second.ClientTurnID, second.IdempotencyKey = "carryover-claim-workspace-2", "carryover-claim-session-2", "carryover-claim-turn-2", "carryover-claim-context-2"
	second.SourceProjectRef = "source-project-20261012"
	secondReceipt, err := contexts.Adopt(context.Background(), owner, encodeTeamContext(t, second))
	require.NoError(t, err)
	_, err = s.Start(context.Background(), owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: secondReceipt.SnapshotID, ClientTurnID: second.ClientTurnID, IdempotencyKey: "carryover-claim-start-2", Input: json.RawMessage(`"continue"`), MaxModelSteps: 8, MaxCostQuota: 10000})
	requireTeamContextError(t, err, "team_carryover_source_claimed")
}
