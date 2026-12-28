package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTeamEvaluationSummaryFrozenInputsAndMissingEvidence(t *testing.T) {
	for _, mode := range []string{"complete_measurements", "old_plan", "no_review", "missing_duration", "unsettled", "changed_budget", "run_in_progress"} {
		t.Run(mode, func(t *testing.T) {
			s, run, owner, input := evaluationFixture(t)
			require.NoError(t, s.DB.AutoMigrate(&model.TeamEvaluationQualityReview{}))
			ctx := context.Background()
			if mode != "old_plan" {
				input.ScoringScale = &TeamEvaluationScoringScale{Schema: "target-ratio/v1", CostTargetQuota: 250, RelayTimeTargetMS: 500}
			}
			plan, err := s.Freeze(ctx, owner.UserID, run.TeamID, input, evaluationPrice)
			require.NoError(t, err)
			var definition TeamEvaluationDefinition
			require.NoError(t, common.Unmarshal([]byte(plan.Content), &definition))
			step := seedUsageStep(t, TeamUsageService{DB: s.DB}, run, "summary-call", "completed", time.Now().Unix(), 500)
			updates := map[string]any{"billing_confirmed": mode != "unsettled", "sent_at": time.Now().Unix()}
			if mode != "missing_duration" {
				updates["relay_duration_ms"] = int64(1000)
			}
			require.NoError(t, s.DB.Model(&step).Updates(updates).Error)
			runUpdates := map[string]any{"state": "completed", "settled_quota": 500, "started_model_steps": 1}
			if mode == "run_in_progress" {
				runUpdates["state"] = "running"
			}
			if mode == "changed_budget" {
				runUpdates["max_model_steps"] = run.MaxModelSteps + 1
			}
			require.NoError(t, s.DB.Model(run).Updates(runUpdates).Error)
			result, err := s.Capture(ctx, owner.UserID, run.TeamID, plan.ID, "summary-result")
			require.NoError(t, err)
			reviewInput := TeamEvaluationQualityReviewInput{IdempotencyKey: "summary-review", ReviewerRole: "independent_expert", Score: 80, Criteria: []string{"fixed behavior"}, EvidenceRefs: []string{"fixture:evidence"}, Summary: "Synthetic review for summary contract"}
			for _, role := range definition.Config.Roles {
				reviewInput.RoleMatches = append(reviewInput.RoleMatches, TeamEvaluationRoleMatch{RoleKey: role.RoleKey, Score: 75, Reason: "Fixture role assessment", EvidenceRefs: []string{"fixture:role"}})
			}
			reviewID := ""
			if mode != "no_review" {
				review, err := s.SubmitQualityReview(ctx, owner.UserID, run.TeamID, plan.ID, result.ID, reviewInput)
				require.NoError(t, err)
				reviewID = review.ID
			}
			summary, err := s.Summary(ctx, owner.UserID, run.TeamID, plan.ID, result.ID, reviewID)
			require.NoError(t, err)
			assert.Equal(t, input.Weights, summary.Weights)
			assert.EqualValues(t, 500, summary.Totals.RecordedQuota)
			assert.Len(t, summary.Roles, len(definition.Config.Roles))
			assert.Contains(t, summary.Gaps, "git_archive_pending:"+plan.ID)
			if mode == "complete_measurements" {
				require.NotNil(t, summary.CompositeScore)
				assert.InDelta(t, 63.5, *summary.CompositeScore, 0.00001)
				assert.Equal(t, "provisional", summary.State, "unarchived evidence must not be accepted")
				assert.EqualValues(t, 1000, summary.RelayDurationMS)
				assert.Equal(t, 75, summary.Roles[0].Assessment.Score)
			} else {
				assert.Nil(t, summary.CompositeScore)
				gap := map[string]string{"old_plan": "scoring_scale_not_frozen", "no_review": "quality_review_missing", "missing_duration": "relay_duration_incomplete", "unsettled": "ledger_not_reconciled", "changed_budget": "budget_changed_or_exceeded", "run_in_progress": "run_not_completed"}[mode]
				assert.Contains(t, summary.Gaps, gap)
			}
			// Later ordinary progress cannot change the frozen summary or its weights.
			require.NoError(t, s.DB.Model(&step).Update("actual_quota", 999).Error)
			require.NoError(t, s.DB.Model(run).Update("settled_quota", 999).Error)
			again, err := s.Summary(ctx, owner.UserID, run.TeamID, plan.ID, result.ID, reviewID)
			require.NoError(t, err)
			assert.Equal(t, summary, again)
			_, err = s.Summary(ctx, owner.UserID+1, run.TeamID, plan.ID, result.ID, reviewID)
			assert.ErrorIs(t, err, model.ErrTeamNotFound)
			_, err = s.Summary(ctx, owner.UserID, run.TeamID+1, plan.ID, result.ID, reviewID)
			assert.ErrorIs(t, err, model.ErrTeamNotFound)
			if reviewID != "" {
				other, err := s.Capture(ctx, owner.UserID, run.TeamID, plan.ID, "different-result")
				require.NoError(t, err)
				_, err = s.Summary(ctx, owner.UserID, run.TeamID, plan.ID, other.ID, reviewID)
				assert.ErrorIs(t, err, model.ErrTeamNotFound)
			}
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Count(&count).Error)
			assert.EqualValues(t, 1, count, "reading never creates another model request")
			// Bypass immutable hooks to simulate at-rest corruption, never production writes.
			require.NoError(t, s.DB.Session(&gorm.Session{SkipHooks: true}).Model(&model.TeamEvaluationResult{}).Where("id = ?", result.ID).Update("digest", "corrupt").Error)
			_, err = s.Summary(ctx, owner.UserID, run.TeamID, plan.ID, result.ID, reviewID)
			assert.ErrorIs(t, err, model.ErrTeamSnapshotInvalid)
		})
	}
}

func TestTeamEvaluationScoringScaleAndRoleAssessmentCannotBeRewritten(t *testing.T) {
	s, run, owner, input := evaluationFixture(t)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamEvaluationQualityReview{}))
	ctx := context.Background()
	input.ScoringScale = &TeamEvaluationScoringScale{Schema: "target-ratio/v1", CostTargetQuota: 100, RelayTimeTargetMS: 100}
	plan, err := s.Freeze(ctx, owner.UserID, run.TeamID, input, evaluationPrice)
	require.NoError(t, err)
	input.ScoringScale.CostTargetQuota = 200
	_, err = s.Freeze(ctx, owner.UserID, run.TeamID, input, evaluationPrice)
	requireTeamContextError(t, err, "team_evaluation_conflict")
	input.ScoringScale.RelayTimeTargetMS = 0
	_, err = s.Freeze(ctx, owner.UserID, run.TeamID, input, evaluationPrice)
	requireTeamContextError(t, err, "team_evaluation_invalid")
	result, err := s.Capture(ctx, owner.UserID, run.TeamID, plan.ID, "role-result")
	require.NoError(t, err)
	review := TeamEvaluationQualityReviewInput{IdempotencyKey: "role-review", ReviewerRole: "expert", Score: 70, Criteria: []string{"criterion"}, EvidenceRefs: []string{"fixture:raw"}, Summary: "role test", RoleMatches: []TeamEvaluationRoleMatch{{RoleKey: "unknown-role", Score: 70, Reason: "reason", EvidenceRefs: []string{"fixture:raw"}}}}
	_, err = s.SubmitQualityReview(ctx, owner.UserID, run.TeamID, plan.ID, result.ID, review)
	requireTeamContextError(t, err, "team_evaluation_quality_invalid")
	var definition TeamEvaluationDefinition
	require.NoError(t, common.Unmarshal([]byte(plan.Content), &definition))
	review.RoleMatches[0].RoleKey = definition.Config.Roles[0].RoleKey
	first, err := s.SubmitQualityReview(ctx, owner.UserID, run.TeamID, plan.ID, result.ID, review)
	require.NoError(t, err)
	replayed, err := s.SubmitQualityReview(ctx, owner.UserID, run.TeamID, plan.ID, result.ID, review)
	require.NoError(t, err)
	assert.Equal(t, first, replayed)
	review.RoleMatches[0].Score = 99
	_, err = s.SubmitQualityReview(ctx, owner.UserID, run.TeamID, plan.ID, result.ID, review)
	requireTeamContextError(t, err, "team_evaluation_quality_conflict")
	review.RoleMatches = append(review.RoleMatches, review.RoleMatches[0])
	_, err = s.SubmitQualityReview(ctx, owner.UserID, run.TeamID, plan.ID, result.ID, review)
	requireTeamContextError(t, err, "team_evaluation_quality_invalid")
}
