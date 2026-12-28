package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func rejectedPlannerFixture(t *testing.T) (TeamPlannerService, TeamRunService, TeamOwner, *model.TeamPlannerAttempt) {
	t.Helper()
	s, runs, owner, parent := plannerFixture(t)
	ctx := context.Background()
	claimed, err := s.Claim(ctx, parent)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.Reserve(ctx, *parent, 500))
	require.NoError(t, s.BeginSend(ctx, *parent, "responses", "root-response-wire"))
	raw := plannerSchemaResponse(t, `{"version":1,"file_acceptance_rules":[]}`)
	require.NoError(t, s.Finish(ctx, *parent, raw, true, true, 120))
	err = s.ProposeStored(ctx, owner, *parent)
	requireTeamContextError(t, err, "team_planner_invalid")
	require.NoError(t, s.Reject(ctx, *parent, err))
	return s, runs, owner, parent
}

func TestTeamPlannerRepairOneDurableChildUsesOriginalBudget(t *testing.T) {
	s, runs, owner, parent := rejectedPlannerFixture(t)
	ctx := context.Background()
	var original model.TeamModelStep
	require.NoError(t, s.DB.First(&original, "id = ?", parent.ID).Error)
	repair, step, err := s.PrepareRepair(ctx, owner, *parent)
	require.NoError(t, err)
	assert.NotEqual(t, parent.ID, repair.ID)
	assert.Equal(t, parent.ID, repair.ParentAttemptID)
	assert.Equal(t, 1, repair.RepairGeneration)
	assert.Equal(t, parent.TurnID, repair.TurnID)
	assert.Equal(t, "prepared", step.State)
	assert.Equal(t, parent.Model, repair.Model)
	assert.Equal(t, parent.ReasoningEffort, repair.ReasoningEffort)
	assert.Empty(t, repair.ClaimID)
	assert.Empty(t, repair.WireDigest)
	assert.Contains(t, string(parent.RequestJSON), `"text":`+teamPlannerTextFormat)
	assert.Contains(t, string(repair.RequestJSON), `"text":`+teamPlannerTextFormat)
	var request struct {
		MaxOutputTokens int                        `json:"max_output_tokens"`
		Input           []struct{ Content string } `json:"input"`
	}
	require.NoError(t, common.Unmarshal([]byte(repair.RequestJSON), &request))
	assert.Equal(t, TeamPlannerMaxOutputTokens, request.MaxOutputTokens)
	require.Len(t, request.Input, 1)
	var view struct {
		RemainingModelSteps int   `json:"remaining_model_steps"`
		RemainingCostQuota  int64 `json:"remaining_cost_quota"`
		Repair              struct {
			ParentID    string                  `json:"parent_attempt_id"`
			Previous    json.RawMessage         `json:"previous_response"`
			Diagnostics []teamPlannerDiagnostic `json:"validation_errors"`
		} `json:"planner_repair"`
	}
	require.NoError(t, common.Unmarshal([]byte(request.Input[0].Content), &view))
	assert.Equal(t, 6, view.RemainingModelSteps)
	assert.EqualValues(t, 9880, view.RemainingCostQuota)
	assert.Equal(t, parent.ID, view.Repair.ParentID)
	assert.JSONEq(t, string(original.ResponseJSON), string(view.Repair.Previous))
	assert.Contains(t, view.Repair.Diagnostics, teamPlannerDiagnostic{"$.file_acceptance_rules", "task_field_at_plan_root"})
	again, _, err := s.PrepareRepair(ctx, owner, *parent)
	require.NoError(t, err)
	assert.Equal(t, repair.ID, again.ID)
	resumed, _, err := s.PrepareForControl(ctx, owner, parent.RunID, parent.IdempotencyKey)
	require.NoError(t, err)
	assert.Equal(t, repair.ID, resumed.ID)
	claimed, err := s.Claim(ctx, repair)
	require.NoError(t, err)
	require.True(t, claimed)
	claimed, err = s.Claim(ctx, again)
	require.NoError(t, err)
	assert.False(t, claimed)
	require.NoError(t, s.Reserve(ctx, *repair, 500))
	require.NoError(t, s.BeginSend(ctx, *repair, "responses", "repair-response-wire"))
	raw := plannerSchemaResponse(t, `{"version":1,"unknown":"still invalid"}`)
	require.NoError(t, s.Finish(ctx, *repair, raw, true, true, 130))
	cause := s.ProposeStored(ctx, owner, *repair)
	requireTeamContextError(t, cause, "team_planner_invalid")
	require.NoError(t, s.Reject(ctx, *repair, cause))
	_, _, err = s.PrepareRepair(ctx, owner, *repair)
	requireTeamContextError(t, err, "team_planner_repair_denied")
	run, err := runs.Read(ctx, owner, parent.RunID)
	require.NoError(t, err)
	assert.Equal(t, "paused", run.State)
	assert.Equal(t, 2, run.StartedModelSteps)
	assert.EqualValues(t, 250, run.SettledQuota)
	assert.Zero(t, run.ReservedQuota)
	var unchanged model.TeamModelStep
	require.NoError(t, s.DB.First(&unchanged, "id = ?", parent.ID).Error)
	assert.Equal(t, original, unchanged)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("run_id = ?", run.ID).Count(&count).Error)
	assert.EqualValues(t, 2, count)
	require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", run.ID, "planner.repair_prepared").Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestTeamPlannerRepairAddsTextFormatToLegacyParent(t *testing.T) {
	s, _, owner, parent := rejectedPlannerFixture(t)
	var request map[string]json.RawMessage
	require.NoError(t, common.Unmarshal([]byte(parent.RequestJSON), &request))
	delete(request, "text")
	raw, err := common.Marshal(request)
	require.NoError(t, err)
	digest, err := TeamJSONDigest(raw)
	require.NoError(t, err)
	parent.RequestJSON, parent.RequestDigest = model.TeamDocument(raw), digest
	fields := map[string]any{"request_json": string(raw), "request_digest": digest}
	require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", parent.ID).Updates(fields).Error)
	require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", parent.ID).Updates(fields).Error)
	repair, _, err := s.PrepareRepair(context.Background(), owner, *parent)
	require.NoError(t, err)
	assert.Contains(t, string(repair.RequestJSON), `"text":`+teamPlannerTextFormat)
	var original model.TeamPlannerAttempt
	require.NoError(t, s.DB.First(&original, "id = ?", parent.ID).Error)
	assert.Equal(t, parent.RequestJSON, original.RequestJSON)
	assert.Equal(t, parent.RequestDigest, original.RequestDigest)
}

func TestTeamPlannerRepairRejectsUnknownDriftAndAnyRoleEffect(t *testing.T) {
	for _, change := range []string{"owner", "version", "epoch", "receipt", "turn", "workspace", "client", "session", "config", "canceled", "billing_false", "billing_null", "unknown", "response_digest", "request_digest", "permission_error", "task", "grant", "tool", "handoff", "dispatch", "unresolved_step", "step_budget", "quota_budget", "context_cancel"} {
		t.Run(change, func(t *testing.T) {
			s, _, owner, parent := rejectedPlannerFixture(t)
			db := s.DB
			scope := db.Model(&model.TeamRun{}).Where("id = ?", parent.RunID)
			switch change {
			case "owner":
				owner.UserID++
			case "version":
				require.NoError(t, scope.Update("version", parent.RunVersion+1).Error)
			case "epoch":
				require.NoError(t, scope.Update("worker_epoch", parent.WorkerEpoch+1).Error)
			case "receipt":
				require.NoError(t, scope.Update("input_snapshot_id", "new-receipt").Error)
			case "turn":
				require.NoError(t, scope.Update("latest_turn_id", "other-turn").Error)
			case "workspace":
				require.NoError(t, scope.Update("workspace_epoch", "different-workspace").Error)
			case "client":
				require.NoError(t, scope.Update("client_instance_id", "other-client").Error)
			case "session":
				require.NoError(t, scope.Update("session_id", "other-session").Error)
			case "config":
				require.NoError(t, scope.Update("config_snapshot_id", parent.ConfigSnapshotID+1).Error)
			case "canceled":
				require.NoError(t, scope.Update("state", "cancel_requested").Error)
			case "billing_false":
				require.NoError(t, db.Model(&model.TeamModelStep{}).Where("id = ?", parent.ID).Update("billing_confirmed", false).Error)
			case "billing_null":
				require.NoError(t, db.Model(&model.TeamModelStep{}).Where("id = ?", parent.ID).Update("billing_confirmed", nil).Error)
			case "unknown":
				require.NoError(t, db.Model(&model.TeamModelStep{}).Where("id = ?", parent.ID).Update("state", "unknown").Error)
			case "response_digest":
				require.NoError(t, db.Model(&model.TeamModelStep{}).Where("id = ?", parent.ID).Update("response_digest", "changed").Error)
			case "request_digest":
				require.NoError(t, db.Model(&model.TeamPlannerAttempt{}).Where("id = ?", parent.ID).Update("request_digest", "changed").Error)
			case "permission_error":
				payload, err := common.Marshal(map[string]any{"attempt_id": parent.ID, "code": "team_model_access_denied"})
				require.NoError(t, err)
				require.NoError(t, db.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", parent.RunID, "planner.rejected").Update("payload", model.TeamDocument(payload)).Error)
			case "task":
				require.NoError(t, db.Create(&model.TeamTask{ID: "effect", RunID: parent.RunID, TaskKey: "effect", State: "ready"}).Error)
			case "grant":
				require.NoError(t, db.Create(&model.TeamGrant{ID: "effect", RunID: parent.RunID, TokenHash: "effect", State: "active"}).Error)
			case "tool":
				require.NoError(t, db.Create(&model.TeamToolOperation{ID: "effect", RunID: parent.RunID, OperationKey: "effect", State: "unknown"}).Error)
			case "handoff":
				require.NoError(t, db.Create(&model.TeamHandoffCandidate{ID: "effect", RunID: parent.RunID, State: "pending"}).Error)
			case "dispatch":
				require.NoError(t, db.Create(&model.TeamDispatchRecord{ID: "effect", RunID: parent.RunID, State: "pending"}).Error)
			case "unresolved_step":
				require.NoError(t, db.Create(&model.TeamModelStep{ID: "effect", RunID: parent.RunID, IdempotencyKey: "effect", State: "unknown"}).Error)
			case "step_budget":
				require.NoError(t, scope.Update("max_model_steps", 1).Error)
			case "quota_budget":
				require.NoError(t, scope.Update("max_cost_quota", 120).Error)
			}
			var before model.TeamRun
			require.NoError(t, db.First(&before, "id = ?", parent.RunID).Error)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if change == "context_cancel" {
				cancel()
			}
			_, _, err := s.PrepareRepair(ctx, owner, *parent)
			require.Error(t, err)
			var after model.TeamRun
			require.NoError(t, db.First(&after, "id = ?", parent.RunID).Error)
			assert.Equal(t, before, after)
			var count int64
			require.NoError(t, db.Model(&model.TeamPlannerAttempt{}).Where("run_id = ?", parent.RunID).Count(&count).Error)
			assert.EqualValues(t, 1, count)
		})
	}
}

func TestTeamPlannerRepairCannotTreatIncompleteAsKnownInvalidPlan(t *testing.T) {
	s, _, owner, parent := rejectedPlannerFixture(t)
	raw := []byte(`{"status":"incomplete","output":[],"incomplete_details":{"reason":"max_output_tokens"}}`)
	digest, err := TeamJSONDigest(raw)
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", parent.ID).Updates(map[string]any{"response_json": model.TeamDocument(raw), "response_digest": digest}).Error)
	_, _, err = s.PrepareRepair(context.Background(), owner, *parent)
	requireTeamContextError(t, err, "team_planner_repair_denied")
}
