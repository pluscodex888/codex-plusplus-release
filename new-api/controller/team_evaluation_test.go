package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamEvaluationHTTPFreezeReplayCaptureAndIsolation(t *testing.T) {
	setupTeamControllerTestDB(t)
	require.NoError(t, model.DB.AutoMigrate(&model.TeamRun{}, &model.TeamProject{}, &model.TeamModelStep{}, &model.TeamToolOperation{}, &model.TeamTask{}, &model.TeamPlannerAttempt{}, &model.TeamRoleRelayAttempt{}, &model.TeamEvaluationPlan{}, &model.TeamEvaluationResult{}, &model.TeamProjectDocumentVersion{}, &model.TeamProjectRepositoryBinding{}, &model.Channel{}, &model.Ability{}))
	user := model.User{Username: "evaluation-owner", Password: "test-password"}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.EnsureDefaultTeamsForUser(user.Id))
	var team model.Team
	require.NoError(t, model.DB.Where("user_id = ?", user.Id).First(&team).Error)
	config, _, err := model.GetTeamExecutionSnapshot(context.Background(), team.ID, user.Id)
	require.NoError(t, err)
	ownerBody, err := common.Marshal([]any{user.Id, "evaluation-answer-user"})
	require.NoError(t, err)
	ownerKey := service.TeamBytesDigest(ownerBody)
	project := model.TeamProject{ID: "evaluation-project", UserID: user.Id, TeamID: team.ID, OwnerKey: ownerKey, SourceKey: "evaluation-project-source"}
	require.NoError(t, model.DB.Create(&project).Error)
	run := model.TeamRun{ID: "evaluation-run", UserID: user.Id, TeamID: team.ID, OwnerKey: ownerKey, AnswerUserID: "evaluation-answer-user", ProjectID: project.ID, State: "planning", ConfigSnapshotID: config.ID, ConfigSnapshotDigest: config.Digest, MaxModelSteps: 5, MaxCostQuota: 2500, CreatedAt: time.Now().Unix()}
	require.NoError(t, model.DB.Create(&run).Error)
	oldPrice := ratio_setting.ModelPrice2JSONString()
	t.Cleanup(func() { require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(oldPrice)) })
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"evaluation-target":0.002}`))
	channel := model.Channel{Id: 53, Name: "evaluation-target-route", Key: "synthetic-fixture", Status: common.ChannelStatusEnabled, Models: "evaluation-target"}
	require.NoError(t, model.DB.Create(&channel).Error)
	input := service.TeamEvaluationInput{RunID: run.ID, IdempotencyKey: "freeze-http", ProjectDefinition: "Fixed fixture project", AcceptanceCriteria: []string{"Behavior and boundaries verified independently"}, Models: []string{"evaluation-target"}, Weights: service.TeamEvaluationWeights{Quality: 45, Cost: 40, Time: 15}}
	body, err := common.Marshal(input)
	require.NoError(t, err)
	request := func(method, body, path, planID, resultID string, userID int, handler gin.HandlerFunc) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(method, path, strings.NewReader(body))
		c.Request.Header.Set("Content-Type", "application/json")
		c.Set("id", userID)
		c.Params = gin.Params{{Key: "id", Value: strconv.FormatInt(team.ID, 10)}, {Key: "evaluation_id", Value: planID}, {Key: "result_id", Value: resultID}}
		handler(c)
		return w
	}
	created := request(http.MethodPost, string(body), "/evaluation", "", "", user.Id, FreezeTeamEvaluation)
	require.Equal(t, 200, created.Code, created.Body.String())
	var envelope struct {
		Success bool                       `json:"success"`
		Data    service.TeamEvaluationView `json:"data"`
	}
	require.NoError(t, common.Unmarshal(created.Body.Bytes(), &envelope))
	require.True(t, envelope.Success)
	plan := envelope.Data
	assert.Equal(t, "pending_git_archive", plan.ArchiveState)
	t.Run("wall_clock_freeze_and_unfinished_capture", func(t *testing.T) {
		linearRun := run
		linearRun.ID, linearRun.MaxCostQuota = "wall-clock-run", 50000
		require.NoError(t, model.DB.Create(&linearRun).Error)
		linear := input
		linear.RunID, linear.IdempotencyKey = linearRun.ID, "freeze-wall-clock"
		linear.Weights = service.TeamEvaluationWeights{Quality: 60, Cost: 30, Time: 10}
		limit := int64(1800)
		linear.ScoringScale = &service.TeamEvaluationScoringScale{
			Schema: "budget-linear-wall/v1", CostTargetQuota: 50000, WallLimitSeconds: &limit,
		}
		raw, err := common.Marshal(linear)
		require.NoError(t, err)
		res := request(http.MethodPost, string(raw), "/evaluation", "", "", user.Id, FreezeTeamEvaluation)
		require.Equal(t, 200, res.Code, res.Body.String())
		var result struct {
			Data service.TeamEvaluationView `json:"data"`
		}
		require.NoError(t, common.Unmarshal(res.Body.Bytes(), &result))
		planID := result.Data.ID
		require.NotEmpty(t, planID)
		forged := request(http.MethodPost, `{"idempotency_key":"capture-clock","wall_duration_seconds":0}`,
			"/evaluation", planID, "", user.Id, CaptureTeamEvaluationResult)
		require.Equal(t, 400, forged.Code)
		res = request(http.MethodPost, `{"idempotency_key":"capture-clock"}`, "/evaluation", planID, "", user.Id, CaptureTeamEvaluationResult)
		require.Equal(t, 200, res.Code, res.Body.String())
		require.NoError(t, common.Unmarshal(res.Body.Bytes(), &result))
		res = request(http.MethodGet, "", "/evaluation/summary", planID, result.Data.ID, user.Id, GetTeamEvaluationSummary)
		require.Equal(t, 200, res.Code, res.Body.String())
		var view struct {
			Data service.TeamEvaluationSummary `json:"data"`
		}
		require.NoError(t, common.Unmarshal(res.Body.Bytes(), &view))
		require.Equal(t, linear.ScoringScale, view.Data.ScoringScale)
		require.Equal(t, linear.Weights, view.Data.Weights)
		require.Contains(t, view.Data.Gaps, "project_wall_clock_incomplete")
		require.Nil(t, view.Data.WallDurationSeconds)
		require.Nil(t, view.Data.CompositeScore)
	})
	// Replays remain available when the current target route has disappeared.
	require.NoError(t, model.DB.Model(&channel).Update("status", common.ChannelStatusManuallyDisabled).Error)
	replayed := request(http.MethodPost, string(body), "/evaluation", "", "", user.Id, FreezeTeamEvaluation)
	require.Equal(t, 200, replayed.Code, replayed.Body.String())
	assert.JSONEq(t, created.Body.String(), replayed.Body.String())
	foreign := request(http.MethodGet, "", "/evaluation", plan.ID, "", user.Id+1, GetTeamEvaluation)
	assert.Equal(t, 404, foreign.Code)
	unknownField := strings.TrimSuffix(string(body), "}") + `,"max_cost_quota":999999}`
	invalid := request(http.MethodPost, unknownField, "/evaluation", "", "", user.Id, FreezeTeamEvaluation)
	assert.Equal(t, 400, invalid.Code, "client cannot inject a bigger budget")
	captured := request(http.MethodPost, `{"idempotency_key":"capture-http"}`, "/evaluation", plan.ID, "", user.Id, CaptureTeamEvaluationResult)
	require.Equal(t, 200, captured.Code, captured.Body.String())
	require.NoError(t, common.Unmarshal(captured.Body.Bytes(), &envelope))
	read := request(http.MethodGet, "", "/evaluation", plan.ID, envelope.Data.ID, user.Id, GetTeamEvaluationResult)
	require.Equal(t, 200, read.Code)
	assert.JSONEq(t, captured.Body.String(), read.Body.String())
	summary := request(http.MethodGet, "", "/evaluation/summary", plan.ID, envelope.Data.ID, user.Id, GetTeamEvaluationSummary)
	require.Equal(t, 200, summary.Code, summary.Body.String())
	var summaryEnvelope struct {
		Success bool                          `json:"success"`
		Data    service.TeamEvaluationSummary `json:"data"`
	}
	require.NoError(t, common.Unmarshal(summary.Body.Bytes(), &summaryEnvelope))
	assert.True(t, summaryEnvelope.Success)
	assert.Nil(t, summaryEnvelope.Data.CompositeScore)
	assert.Contains(t, summaryEnvelope.Data.Gaps, "quality_review_missing")
	assert.Contains(t, summaryEnvelope.Data.Gaps, "scoring_scale_not_frozen")
	for _, path := range []string{"/evaluation/summary?weights=100", "/evaluation/summary?review_id=a&review_id=b"} {
		bad := request(http.MethodGet, "", path, plan.ID, envelope.Data.ID, user.Id, GetTeamEvaluationSummary)
		assert.Equal(t, 400, bad.Code)
	}
	assert.Equal(t, 404, request(http.MethodGet, "", "/evaluation/summary", plan.ID, envelope.Data.ID, user.Id+1, GetTeamEvaluationSummary).Code)
	var steps int64
	require.NoError(t, model.DB.Model(&model.TeamModelStep{}).Count(&steps).Error)
	assert.Zero(t, steps)
	var stored model.TeamRun
	require.NoError(t, model.DB.First(&stored, "id = ?", run.ID).Error)
	assert.Equal(t, run.MaxCostQuota, stored.MaxCostQuota)
	assert.Zero(t, stored.SettledQuota)
}
