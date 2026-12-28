package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamEvaluationWallClockBudget(t *testing.T) {
	for _, mode := range []string{"half", "no_relay_duration", "zero_duration", "expired", "missing", "other_run", "duplicate", "future", "unsettled", "steps_missing", "no_review"} {
		t.Run(mode, func(t *testing.T) {
			s, run, owner, input := evaluationFixture(t)
			ctx := context.Background()
			require.NoError(t, s.DB.AutoMigrate(&model.TeamEvaluationQualityReview{}))
			seconds := int64(1800)
			input.ScoringScale = &TeamEvaluationScoringScale{Schema: teamEvaluationLinearWall, CostTargetQuota: 50000, WallLimitSeconds: &seconds}
			input.Weights = TeamEvaluationWeights{Quality: 60, Cost: 30, Time: 10}
			elapsed := int64(900)
			switch mode {
			case "expired":
				elapsed = 2000
			case "zero_duration":
				elapsed = 0
			}
			now := time.Now().Unix()
			require.NoError(t, s.DB.Model(run).Updates(map[string]any{"created_at": now - elapsed, "max_cost_quota": 50000}).Error)
			plan, err := s.Freeze(ctx, owner.UserID, run.TeamID, input, evaluationPrice)
			require.NoError(t, err)
			var def TeamEvaluationDefinition
			require.NoError(t, common.Unmarshal([]byte(plan.Content), &def))
			event := model.TeamRunEvent{RunID: run.ID, Sequence: run.EventSequence + 1, Kind: "project.completed", CreatedAt: def.FrozenAt, Payload: model.TeamDocument("{}")}
			// Keep an exact fixture interval even when the clock ticks during Freeze.
			require.NoError(t, s.DB.Model(run).Update("created_at", def.FrozenAt-elapsed).Error)
			if mode == "other_run" {
				event.RunID = "unrelated-run"
			}
			if mode == "future" {
				event.CreatedAt += 86400
			}
			if mode != "missing" {
				require.NoError(t, s.DB.Create(&event).Error)
			}
			if mode == "duplicate" {
				event.ID = 0
				event.Sequence++
				require.NoError(t, s.DB.Create(&event).Error)
			}
			step := seedUsageStep(t, TeamUsageService{DB: s.DB}, run, "linear-cost", "completed", def.FrozenAt, 25000)
			fields := map[string]any{"billing_confirmed": mode != "unsettled", "sent_at": def.FrozenAt}
			if mode != "no_relay_duration" {
				fields["relay_duration_ms"] = int64(125)
			}
			require.NoError(t, s.DB.Model(&step).Updates(fields).Error)
			started := 1
			if mode == "steps_missing" {
				started++
			}
			require.NoError(t, s.DB.Model(run).Updates(map[string]any{"state": "completed", "event_sequence": event.Sequence, "settled_quota": 25000, "started_model_steps": started}).Error)
			result, err := s.Capture(ctx, owner.UserID, run.TeamID, plan.ID, "wall-clock-capture")
			require.NoError(t, err)
			reviewID := ""
			if mode != "no_review" {
				review := TeamEvaluationQualityReviewInput{IdempotencyKey: "independent-review", ReviewerRole: "independent_expert", Score: 80, Criteria: []string{"independent fixture check"}, EvidenceRefs: []string{"fixture:review"}, Summary: "Controlled scoring fixture"}
				for _, role := range def.Config.Roles {
					review.RoleMatches = append(review.RoleMatches, TeamEvaluationRoleMatch{RoleKey: role.RoleKey, Score: 80, Reason: "Controlled role evidence", EvidenceRefs: []string{"fixture:role"}})
				}
				accepted, err := s.SubmitQualityReview(ctx, owner.UserID, run.TeamID, plan.ID, result.ID, review)
				require.NoError(t, err)
				reviewID = accepted.ID
			}
			summary, err := s.Summary(ctx, owner.UserID, run.TeamID, plan.ID, result.ID, reviewID)
			require.NoError(t, err)
			require.Equal(t, "run_created_to_project_completed_unix_seconds", summary.TimeBasis)
			gap := map[string]string{"missing": "project_wall_clock_incomplete", "other_run": "project_wall_clock_incomplete", "duplicate": "project_wall_clock_incomplete", "future": "project_wall_clock_incomplete", "unsettled": "ledger_not_reconciled", "steps_missing": "model_step_count_mismatch", "no_review": "quality_review_missing"}[mode]
			if gap != "" {
				require.Nil(t, summary.CompositeScore)
				require.Contains(t, summary.Gaps, gap)
				return
			}
			require.NotNil(t, summary.WallDurationSeconds)
			require.Equal(t, elapsed, *summary.WallDurationSeconds)
			require.Equal(t, event.Sequence, summary.WallClock.CompletionSequence)
			require.NotNil(t, summary.CompositeScore)
			// 60*0.8 + 30*0.5 + time points, independent of relay duration.
			expected := map[string]float64{"half": 68, "no_relay_duration": 68, "expired": 63, "zero_duration": 73}
			assert.InDelta(t, expected[mode], *summary.CompositeScore, 0.000001)
			require.Equal(t, "provisional", summary.State)
			require.NoError(t, s.DB.Model(run).Updates(map[string]any{"created_at": now - 5000, "settled_quota": 1}).Error)
			again, err := s.Summary(ctx, owner.UserID, run.TeamID, plan.ID, result.ID, reviewID)
			require.NoError(t, err)
			require.Equal(t, summary, again)
		})
	}
}

func TestTeamEvaluationWallFreezeContract(t *testing.T) {
	s, run, owner, input := evaluationFixture(t)
	ctx := context.Background()
	limit, zero := int64(1800), int64(0)
	for _, scale := range []TeamEvaluationScoringScale{
		{Schema: teamEvaluationLinearWall, CostTargetQuota: run.MaxCostQuota},
		{Schema: teamEvaluationLinearWall, CostTargetQuota: run.MaxCostQuota, WallLimitSeconds: &zero},
		{Schema: teamEvaluationLinearWall, CostTargetQuota: run.MaxCostQuota, WallLimitSeconds: &limit, RelayTimeTargetMS: 1},
		{Schema: teamEvaluationLinearWall, CostTargetQuota: run.MaxCostQuota + 1, WallLimitSeconds: &limit},
		{Schema: "target-ratio/v1", CostTargetQuota: 1, RelayTimeTargetMS: 1, WallLimitSeconds: &limit},
	} {
		input.ScoringScale = &scale
		_, err := s.Freeze(ctx, owner.UserID, run.TeamID, input, evaluationPrice)
		requireTeamContextError(t, err, "team_evaluation_invalid")
	}
	input.ScoringScale = &TeamEvaluationScoringScale{Schema: teamEvaluationLinearWall, CostTargetQuota: run.MaxCostQuota, WallLimitSeconds: &limit}
	plan, err := s.Freeze(ctx, owner.UserID, run.TeamID, input, evaluationPrice)
	require.NoError(t, err)
	replay, err := s.Freeze(ctx, owner.UserID, run.TeamID, input, nil)
	require.NoError(t, err)
	require.Equal(t, plan, replay)
	limit++
	_, err = s.Freeze(ctx, owner.UserID, run.TeamID, input, nil)
	requireTeamContextError(t, err, "team_evaluation_conflict")
	old, err := common.Marshal(TeamEvaluationScoringScale{Schema: "target-ratio/v1", CostTargetQuota: 50, RelayTimeTargetMS: 100})
	require.NoError(t, err)
	require.Equal(t, `{"schema":"target-ratio/v1","cost_target_quota":50,"relay_time_target_ms":100}`, string(old))
}
