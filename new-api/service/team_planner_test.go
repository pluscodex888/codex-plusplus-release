package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func plannerFixture(t *testing.T) (TeamPlannerService, TeamRunService, TeamOwner, *model.TeamPlannerAttempt) {
	t.Helper()
	runs, _, owner, _, receipt := teamRunFixture(t)
	require.NoError(t, runs.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
	run, _ := startTeamRun(t, runs, owner, receipt)
	s := TeamPlannerService{DB: runs.DB}
	attempt, step, err := s.Prepare(context.Background(), owner, run.RunID, "planner1")
	require.NoError(t, err)
	assert.Equal(t, "prepared", step.State)
	return s, runs, owner, attempt
}

func TestTeamPlannerFrozenInputClaimAndBudget(t *testing.T) {
	s, runs, owner, attempt := plannerFixture(t)
	ctx := context.Background()
	assert.Contains(t, string(attempt.RequestJSON), `"model":"glm-5.3-flash"`)
	assert.Contains(t, string(attempt.RequestJSON), `"effort":"high"`)
	assert.Contains(t, string(attempt.RequestJSON), `"text":`+teamPlannerTextFormat)
	assert.Contains(t, string(attempt.RequestJSON), "input_bindings")
	again, _, err := s.Prepare(ctx, owner, attempt.RunID, "planner1")
	require.NoError(t, err)
	assert.Equal(t, attempt.ID, again.ID)
	_, _, err = s.Prepare(ctx, TeamOwner{UserID: 2, AnswerUserID: owner.AnswerUserID}, attempt.RunID, "planner1")
	require.Error(t, err)
	_, _, err = s.Prepare(ctx, owner, attempt.RunID, "second")
	requireTeamContextError(t, err, "team_planner_active")
	require.Error(t, s.Reserve(ctx, *attempt, 100))
	claimed, err := s.Claim(ctx, attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	stale := *attempt
	claimed, err = s.Claim(ctx, again)
	require.NoError(t, err)
	assert.False(t, claimed)
	require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", attempt.ID).Update("claim_expires_at", time.Now().Unix()-1).Error)
	claimed, err = s.Claim(ctx, attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	requireTeamContextError(t, s.Reserve(ctx, stale, 100), "team_planner_claim_lost")
	requireTeamContextError(t, s.Reserve(ctx, *attempt, 10001), "team_budget_exhausted")
	require.NoError(t, s.Reserve(ctx, *attempt, 500))
	requireTeamContextError(t, s.Reserve(ctx, *attempt, 500), "team_planner_already_started")
	run, err := runs.Read(ctx, owner, attempt.RunID)
	require.NoError(t, err)
	assert.Equal(t, 1, run.StartedModelSteps)
	assert.EqualValues(t, 500, run.ReservedQuota)
	require.NoError(t, s.BeginSend(ctx, *attempt))
	require.Error(t, s.BeginSend(ctx, *attempt))
	require.NoError(t, s.Finish(ctx, *attempt, nil, false, false, 0))
	run, err = runs.Read(ctx, owner, attempt.RunID)
	require.NoError(t, err)
	assert.Equal(t, "paused", run.State)
	assert.EqualValues(t, 500, run.ReservedQuota)
	claimed, err = s.Claim(ctx, attempt)
	require.Error(t, err)
	assert.False(t, claimed)
}

func TestTeamPlannerTerminalAndInvalidPlanStillAccountActualQuota(t *testing.T) {
	s, runs, owner, attempt := plannerFixture(t)
	ctx := context.Background()
	claimed, err := s.Claim(ctx, attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.Reserve(ctx, *attempt, 500))
	require.NoError(t, s.BeginSend(ctx, *attempt, "responses", "wire-digest"))
	raw := []byte(`{"status":"completed","output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"not JSON"}]}],"usage":{"input_tokens":20,"output_tokens":2,"total_tokens":22}}`)
	assert.True(t, TeamPlannerResponseComplete(raw))
	_, err = ParseTeamPlannerResponse(raw)
	require.Error(t, err)
	require.NoError(t, s.Finish(ctx, *attempt, raw, true, true, 120))
	require.NoError(t, s.Finish(ctx, *attempt, raw, true, true, 120))
	requireTeamContextError(t, s.Finish(ctx, *attempt, raw, true, true, 121), "team_planner_completion_conflict")
	run, err := runs.Read(ctx, owner, attempt.RunID)
	require.NoError(t, err)
	assert.EqualValues(t, 120, run.SettledQuota)
	assert.Zero(t, run.ReservedQuota)
	err = s.ProposeStored(ctx, owner, *attempt)
	require.Error(t, err)
	require.NoError(t, s.Reject(ctx, *attempt, err))
	run, err = runs.Read(ctx, owner, attempt.RunID)
	require.NoError(t, err)
	assert.Equal(t, "paused", run.State)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamHandoffCandidate{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestTeamPlannerCancelFencesSendAndDiscardsLateCompletion(t *testing.T) {
	s, runs, owner, attempt := plannerFixture(t)
	ctx := context.Background()
	claimed, err := s.Claim(ctx, attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.Reserve(ctx, *attempt, 500))
	require.NoError(t, s.BeginSend(ctx, *attempt))
	require.NoError(t, runs.Cancel(ctx, owner, attempt.RunID))
	require.NoError(t, s.Finish(ctx, *attempt, []byte(`{"status":"completed","output":[]}`), true, true, 100))
	var step model.TeamModelStep
	require.NoError(t, s.DB.Where("id = ?", attempt.ID).First(&step).Error)
	assert.Equal(t, "discarded", step.State)
	require.Error(t, s.BeginSend(ctx, *attempt))
	run, err := runs.Read(ctx, owner, attempt.RunID)
	require.NoError(t, err)
	assert.EqualValues(t, 100, run.SettledQuota)
}

func TestTeamPlannerWireTerminalAndPriceChecks(t *testing.T) {
	request := []byte(`{"model":"glm-5.3-flash","reasoning":{"effort":"high"},"stream":false}`)
	digest, err := TeamJSONDigest(request)
	require.NoError(t, err)
	o := &TeamPlannerRelay{Attempt: model.TeamPlannerAttempt{RequestDigest: digest}}
	require.NoError(t, o.ValidateOutbound(request))
	require.NoError(t, o.ValidateOutbound([]byte(`{"tools":[],"stream":false,"reasoning":{"effort":"high"},"model":"glm-5.3-flash"}`)))
	require.Error(t, o.ValidateOutbound([]byte(`{"model":"gpt-6-astra","reasoning":{"effort":"high"},"stream":false}`)))
	for _, raw := range []string{`{"status":"completed","output":[]}`, `{"status":"incomplete","output":[],"usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}`, `{"status":"completed","status":"completed","output":[]}`} {
		require.Error(t, o.ObserveProviderResponse([]byte(raw)))
	}
	assert.False(t, o.ProviderCompleted())
	require.Error(t, o.ObserveChatResponse([]byte(`{"choices":[{"finish_reason":"length"}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`)))
	require.NoError(t, o.ObserveChatResponse([]byte(`{"choices":[{"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`)))
	assert.True(t, o.ProviderCompleted())
	info := &relaycommon.RelayInfo{PriceData: types.PriceData{UsePrice: true, ModelPrice: 0.01, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1.5}}}
	quota, err := TeamPlannerQuotaBound(info, 100)
	require.NoError(t, err)
	assert.Equal(t, int(0.01*common.QuotaPerUnit*1.5), quota)
	info.PriceData.ModelPrice = -1
	_, err = TeamPlannerQuotaBound(info, 100)
	require.Error(t, err)
}
