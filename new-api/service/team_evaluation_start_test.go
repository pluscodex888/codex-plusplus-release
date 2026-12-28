package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func evaluationStartFixture(t *testing.T) (TeamRunService, TeamOwner, TeamEvaluationStartRequest) {
	t.Helper()
	s, _, owner, _, receipt := teamRunFixture(t)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamEvaluationPlan{}, &model.TeamEvaluationResult{}, &model.TeamProjectDocumentVersion{}, &model.TeamProjectRepositoryBinding{}))
	input := TeamEvaluationStartRequest{Start: dto.TeamStartRequest{Model: "team:11", ContextReceiptID: receipt.SnapshotID, ClientTurnID: "turn1", IdempotencyKey: "evaluation-start", Input: []byte(`"开发并测试"`), MaxModelSteps: 8, MaxCostQuota: 10000},
		Evaluation: TeamEvaluationInput{IdempotencyKey: "evaluation-plan", ProjectDefinition: "Fixed project", AcceptanceCriteria: []string{"Independent verification"}, Models: []string{"gemini-3.1-pro", "glm-5.3-flash"}, Weights: TeamEvaluationWeights{Quality: 45, Cost: 40, Time: 15}}}
	return s, owner, input
}

func TestTeamEvaluationStartAtomicAndReplayWithoutPrices(t *testing.T) {
	s, owner, input := evaluationStartFixture(t)
	sql, err := s.DB.DB()
	require.NoError(t, err)
	sql.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	quotes := 0
	resolve := func(name, group, effort string) (types.PriceData, string, error) {
		var count int64
		require.NoError(t, s.DB.WithContext(ctx).Model(&model.TeamRun{}).Count(&count).Error)
		assert.Zero(t, count, "no run exposed while resolving prices")
		quotes++
		return evaluationPrice(name, group, effort)
	}
	started, err := s.StartEvaluation(ctx, owner, input, resolve)
	require.NoError(t, err)
	assert.Equal(t, 4, quotes, "two models and two distinct reasoning efforts")
	assert.Equal(t, "planning", started.Run.State)
	var plan model.TeamEvaluationPlan
	require.NoError(t, s.DB.First(&plan, "run_id = ?", started.Run.RunID).Error)
	assert.Equal(t, started.Evaluation.ID, plan.ID)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Count(&count).Error)
	assert.Zero(t, count)
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", started.Run.RunID).Updates(map[string]any{"started_model_steps": 1, "state": "running"}).Error)
	replayed, err := s.StartEvaluation(ctx, owner, input, nil)
	require.NoError(t, err)
	assert.Equal(t, started.Run.RunID, replayed.Run.RunID)
	assert.Equal(t, started.Evaluation, replayed.Evaluation)
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	changed := input
	changed.Evaluation.ProjectDefinition = "Replace original definition"
	_, err = s.StartEvaluation(ctx, owner, changed, nil)
	requireTeamContextError(t, err, "team_evaluation_conflict")
	changed = input
	changed.Evaluation.IdempotencyKey = "replacement-plan"
	_, err = s.StartEvaluation(ctx, owner, changed, nil)
	requireTeamContextError(t, err, "team_evaluation_conflict")
	changed = input
	changed.Start.MaxCostQuota++
	_, err = s.StartEvaluation(ctx, owner, changed, nil)
	requireTeamContextError(t, err, "team_idempotency_conflict")
}

func TestTeamEvaluationStartFailureRollsBackRunAndProject(t *testing.T) {
	for _, mode := range []string{"plan_insert", "config_changed", "foreign", "bad_price"} {
		t.Run(mode, func(t *testing.T) {
			s, owner, input := evaluationStartFixture(t)
			if mode == "plan_insert" {
				require.NoError(t, s.DB.Callback().Create().Before("gorm:create").Register("evaluation_start_failure", func(tx *gorm.DB) {
					if tx.Statement.Table == "team_evaluation_plans" {
						tx.AddError(errors.New("injected evaluation plan insert failure"))
					}
				}))
			}
			resolve := TeamUsagePriceResolver(evaluationPrice)
			if mode == "bad_price" {
				resolve = func(string, string, string) (types.PriceData, string, error) {
					return types.PriceData{}, "", errors.New("no quote")
				}
			}
			if mode == "foreign" {
				owner.UserID++
			}
			if mode == "config_changed" {
				resolve = func(name, group, effort string) (types.PriceData, string, error) {
					require.NoError(t, s.DB.Model(&model.Team{}).Where("id = ?", 11).Update("execution_config_revision", 99).Error)
					return evaluationPrice(name, group, effort)
				}
			}
			_, err := s.StartEvaluation(context.Background(), owner, input, resolve)
			require.Error(t, err)
			for _, entity := range []any{&model.TeamRun{}, &model.TeamRunTurn{}, &model.TeamEvaluationPlan{}, &model.TeamProjectDocumentVersion{}, &model.TeamModelStep{}} {
				var count int64
				require.NoError(t, s.DB.Model(entity).Count(&count).Error)
				assert.Zero(t, count)
			}
			var project model.TeamProject
			require.NoError(t, s.DB.First(&project).Error)
			assert.Empty(t, project.ActiveRunID)
		})
	}
}

func TestTeamEvaluationStartCannotAdoptOrdinaryRunOrAmendIt(t *testing.T) {
	s, owner, input := evaluationStartFixture(t)
	ordinary, err := s.Start(context.Background(), owner, input.Start)
	require.NoError(t, err)
	_, err = s.StartEvaluation(context.Background(), owner, input, nil)
	requireTeamContextError(t, err, "team_evaluation_existing_run")
	before, err := s.Read(context.Background(), owner, ordinary.RunID)
	require.NoError(t, err)
	input.Start.IdempotencyKey = "another-evaluation"
	input.Start.ClientTurnID = "another-turn"
	_, err = s.StartEvaluation(context.Background(), owner, input, evaluationPrice)
	require.Error(t, err)
	after, err := s.Read(context.Background(), owner, ordinary.RunID)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	input.Start.ParentRunID = ordinary.RunID
	_, err = s.StartEvaluation(context.Background(), owner, input, evaluationPrice)
	requireTeamContextError(t, err, "team_evaluation_start_invalid")
}
