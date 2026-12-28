package service

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func evaluationFixture(t *testing.T) (TeamEvaluationService, *model.TeamRun, TeamOwner, TeamEvaluationInput) {
	t.Helper()
	usage, run, owner, _ := teamUsageFixture(t)
	require.NoError(t, usage.DB.AutoMigrate(&model.TeamEvaluationPlan{}, &model.TeamEvaluationResult{}, &model.TeamProjectDocumentVersion{}, &model.TeamProjectRepositoryBinding{}))
	return TeamEvaluationService{DB: usage.DB}, run, owner, TeamEvaluationInput{RunID: run.ID, IdempotencyKey: "freeze-once", ProjectDefinition: "Implement the fixed project and retain all failure evidence", AcceptanceCriteria: []string{"Deliver documented behavior", "Independent test confirms boundaries"}, Models: []string{"target-model"}, Weights: TeamEvaluationWeights{Quality: 45, Cost: 40, Time: 15}}
}

func evaluationPrice(string, string, string) (types.PriceData, string, error) {
	return types.PriceData{UsePrice: true, ModelPrice: 0.002, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}, "verified-target-group", nil
}

func TestTeamEvaluationPriceReadDoesNotHoldWriteConnection(t *testing.T) {
	for _, advance := range []bool{false, true} {
		t.Run(map[bool]string{false: "one_connection", true: "execution_started_during_quote"}[advance], func(t *testing.T) {
			s, run, owner, input := evaluationFixture(t)
			db, err := s.DB.DB()
			require.NoError(t, err)
			db.SetMaxOpenConns(1)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			resolver := func(name, group, effort string) (types.PriceData, string, error) {
				var count int64
				if err := s.DB.WithContext(ctx).Model(&model.Team{}).Count(&count).Error; err != nil {
					return types.PriceData{}, "", err
				}
				if advance {
					if err := s.DB.WithContext(ctx).Model(run).Update("started_model_steps", 1).Error; err != nil {
						return types.PriceData{}, "", err
					}
				}
				return evaluationPrice(name, group, effort)
			}
			_, err = s.Freeze(ctx, owner.UserID, run.TeamID, input, resolver)
			if advance {
				requireTeamContextError(t, err, "team_evaluation_already_started")
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestTeamEvaluationFreezeReplayOwnershipAndImmutability(t *testing.T) {
	s, run, owner, input := evaluationFixture(t)
	ctx := context.Background()
	view, err := s.Freeze(ctx, owner.UserID, run.TeamID, input, evaluationPrice)
	require.NoError(t, err)
	assert.Equal(t, "pending_git_archive", view.ArchiveState)
	assert.Empty(t, view.ArchiveGitCommit)
	var definition TeamEvaluationDefinition
	require.NoError(t, common.Unmarshal([]byte(view.Content), &definition))
	assert.Equal(t, run.ProjectID, definition.ProjectID)
	assert.Equal(t, run.MaxCostQuota, definition.MaxCostQuota)
	assert.Equal(t, run.MaxModelSteps, definition.MaxModelSteps)
	assert.Equal(t, input.AcceptanceCriteria, definition.Input.AcceptanceCriteria)
	require.NotEmpty(t, definition.Prices)
	assert.Equal(t, definition.FrozenAt, definition.Prices[0].CapturedAt)
	// Ordinary run progress and unrelated version increments never invalidate replay.
	require.NoError(t, s.DB.Model(run).Updates(map[string]any{"version": 99, "started_model_steps": 1, "state": "running"}).Error)
	replay, err := s.Freeze(ctx, owner.UserID, run.TeamID, input, func(string, string, string) (types.PriceData, string, error) {
		t.Fatal("replay queried live prices")
		return types.PriceData{}, "", nil
	})
	require.NoError(t, err)
	assert.Equal(t, view, replay)
	input.ProjectDefinition = "replace the old goal"
	_, err = s.Freeze(ctx, owner.UserID, run.TeamID, input, evaluationPrice)
	requireTeamContextError(t, err, "team_evaluation_conflict")
	_, err = s.Read(ctx, owner.UserID+1, run.TeamID, view.ID)
	assert.ErrorIs(t, err, model.ErrTeamNotFound)
	_, err = s.Read(ctx, owner.UserID, run.TeamID+1, view.ID)
	assert.ErrorIs(t, err, model.ErrTeamNotFound)
	assert.ErrorIs(t, s.DB.Model(&model.TeamEvaluationPlan{}).Where("id = ?", view.ID).Update("digest", "changed").Error, model.ErrTeamEvaluationImmutable)
	var stored model.TeamRun
	require.NoError(t, s.DB.First(&stored, "id = ?", run.ID).Error)
	assert.Equal(t, run.MaxCostQuota, stored.MaxCostQuota)
	assert.Zero(t, stored.SettledQuota)
}

func TestTeamEvaluationRejectsLateInvalidAndRollsBackDocuments(t *testing.T) {
	for _, mode := range []string{"started", "existing_step", "bad_price", "bad_weights", "failed_insert", "foreign"} {
		t.Run(mode, func(t *testing.T) {
			s, run, owner, input := evaluationFixture(t)
			resolve := TeamUsagePriceResolver(evaluationPrice)
			user := owner.UserID
			switch mode {
			case "started":
				require.NoError(t, s.DB.Model(run).Update("started_model_steps", 1).Error)
			case "existing_step":
				seedUsageStep(t, TeamUsageService{DB: s.DB}, run, "already-reserved", "reserved", time.Now().Unix(), 0)
			case "bad_price":
				resolve = func(string, string, string) (types.PriceData, string, error) {
					return types.PriceData{}, "", errors.New("missing route")
				}
			case "bad_weights":
				input.Weights = TeamEvaluationWeights{Quality: 10, Cost: 10, Time: 80}
			case "foreign":
				user++
			case "failed_insert":
				require.NoError(t, s.DB.Callback().Create().Before("gorm:create").Register("evaluation_insert_failure", func(tx *gorm.DB) {
					if tx.Statement.Table == "team_evaluation_plans" {
						tx.AddError(errors.New("injected evaluation insert failure"))
					}
				}))
			}
			_, err := s.Freeze(context.Background(), user, run.TeamID, input, resolve)
			require.Error(t, err)
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamEvaluationPlan{}).Count(&count).Error)
			assert.Zero(t, count)
			require.NoError(t, s.DB.Model(&model.TeamProjectDocumentVersion{}).Where("kind = ?", "evaluation_plan").Count(&count).Error)
			assert.Zero(t, count, "document intake rolls back with plan insert")
		})
	}
}

func TestTeamEvaluationCaptureUsesFrozenPricesAndExactRun(t *testing.T) {
	s, run, owner, input := evaluationFixture(t)
	ctx := context.Background()
	view, err := s.Freeze(ctx, owner.UserID, run.TeamID, input, evaluationPrice)
	require.NoError(t, err)
	var definition TeamEvaluationDefinition
	require.NoError(t, common.Unmarshal([]byte(view.Content), &definition))
	effort := definition.Config.Roles[0].ReasoningEffort
	// Real usage observer and billing snapshot encoding, with explicit synthetic provider usage.
	o := &TeamPlannerRelay{}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil).WithContext(WithTeamPlannerRelay(ctx, o))
	info := &relaycommon.RelayInfo{OriginModelName: "source-model", ReasoningEffort: effort, UsingGroup: "source-group", PriceData: types.PriceData{UsePrice: true, ModelPrice: 0.001, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
	raw := []byte(`{"usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120,"input_tokens_details":{"cached_tokens":40,"cached_creation_tokens":0}}}`)
	ObserveTeamProviderUsage(c, raw)
	observeTeamBillingUsage(c, info, &dto.Usage{PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120, PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 40}})
	snapshot, err := teamUsageSnapshot(info, model.TeamRoleMainProgram, "Worker", "role_work")
	require.NoError(t, err)
	step := seedUsageStep(t, TeamUsageService{DB: s.DB}, run, "original-call", "completed", time.Now().Unix(), 500)
	require.NoError(t, s.DB.Model(&step).Updates(map[string]any{"usage_snapshot_json": snapshot, "usage_json": o.UsageDocument(), "billing_confirmed": true, "sent_at": time.Now().Unix(), "relay_duration_ms": 1250}).Error)
	other := *run
	other.ID = "other-evaluation-run"
	other.ProjectID = "unrelated-project"
	require.NoError(t, s.DB.Create(&other).Error)
	seedUsageStep(t, TeamUsageService{DB: s.DB}, &other, "foreign-project-call", "completed", time.Now().Unix(), 9000)
	require.NoError(t, s.DB.Model(run).Updates(map[string]any{"settled_quota": 500, "started_model_steps": 1, "state": "completed"}).Error)
	result, err := s.Capture(ctx, owner.UserID, run.TeamID, view.ID, "capture-once")
	require.NoError(t, err)
	var captured TeamEvaluationResultSnapshot
	require.NoError(t, common.Unmarshal([]byte(result.Content), &captured))
	require.Len(t, captured.Steps, 1)
	assert.EqualValues(t, 500, captured.Totals.RecordedQuota)
	require.Len(t, captured.Comparison.Comparisons, 1)
	comparison := captured.Comparison.Comparisons[0]
	assert.Equal(t, 1, comparison.MatchedSteps)
	require.NotNil(t, comparison.EstimatedQuota)
	assert.EqualValues(t, 1000, *comparison.EstimatedQuota)
	assert.EqualValues(t, 500, *comparison.SourceQuota)
	assert.Equal(t, definition.FrozenAt, comparison.Prices[0].CapturedAt)
	assert.Equal(t, "pending_git_archive", result.ArchiveState)
	// Changed source ledger is a new observation, not permission to rewrite an old result.
	require.NoError(t, s.DB.Model(&step).Update("actual_quota", 700).Error)
	replayed, err := s.Capture(ctx, owner.UserID, run.TeamID, view.ID, "capture-once")
	require.NoError(t, err)
	assert.Equal(t, result, replayed)
	newResult, err := s.Capture(ctx, owner.UserID, run.TeamID, view.ID, "capture-after-reconciliation")
	require.NoError(t, err)
	assert.NotEqual(t, result.Digest, newResult.Digest)
	_, err = s.ReadResult(ctx, owner.UserID+1, run.TeamID, view.ID, result.ID)
	assert.ErrorIs(t, err, model.ErrTeamNotFound)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Count(&count).Error)
	assert.EqualValues(t, 2, count, "capture must not dispatch or replay")
	assert.ErrorIs(t, s.DB.Model(&model.TeamEvaluationResult{}).Where("id = ?", result.ID).Update("digest", "changed").Error, model.ErrTeamEvaluationImmutable)
}

func TestTeamEvaluationOldRunStillCapturesWithoutWideningPublicQueries(t *testing.T) {
	s, run, owner, input := evaluationFixture(t)
	ctx := context.Background()
	start := time.Now().Add(-40 * 24 * time.Hour).Unix()
	require.NoError(t, s.DB.Model(run).Update("created_at", start).Error)
	view, err := s.Freeze(ctx, owner.UserID, run.TeamID, input, evaluationPrice)
	require.NoError(t, err)
	seedUsageStep(t, TeamUsageService{DB: s.DB}, run, "old-evaluation-step", "failed", start+1, 11)
	result, err := s.Capture(ctx, owner.UserID, run.TeamID, view.ID, "capture-old")
	require.NoError(t, err)
	var captured TeamEvaluationResultSnapshot
	require.NoError(t, common.Unmarshal([]byte(result.Content), &captured))
	require.Len(t, captured.Steps, 1)
	assert.EqualValues(t, 11, captured.Totals.RecordedQuota)
	_, err = (TeamUsageService{DB: s.DB}).rows(ctx, owner.UserID, run.TeamID, TeamUsageFilter{Start: start, End: time.Now().Unix() + 1})
	requireTeamContextError(t, err, "team_usage_range_invalid")
}
