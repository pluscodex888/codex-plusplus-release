package service

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamEvaluationQualityReviewIsIndependentImmutableAndIdempotent(t *testing.T) {
	s, run, owner, input := evaluationFixture(t)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamEvaluationQualityReview{}))
	ctx := context.Background()
	plan, err := s.Freeze(ctx, owner.UserID, run.TeamID, input, evaluationPrice)
	require.NoError(t, err)
	result, err := s.Capture(ctx, owner.UserID, run.TeamID, plan.ID, "capture-quality")
	require.NoError(t, err)

	reviewInput := TeamEvaluationQualityReviewInput{
		IdempotencyKey: "quality-once",
		ReviewerRole:   "independent_expert",
		Score:          87,
		Criteria:       []string{"all required files were delivered", "boundary behavior was tested"},
		EvidenceRefs:   []string{"git:commit-abc", "test:boundary-1"},
		Summary:        "The delivered result meets the frozen acceptance criteria.",
	}
	review, err := s.SubmitQualityReview(ctx, owner.UserID, run.TeamID, plan.ID, result.ID, reviewInput)
	require.NoError(t, err)
	assert.Equal(t, "pending_git_archive", review.ArchiveState)
	var snapshot TeamEvaluationQualityReviewSnapshot
	require.NoError(t, common.Unmarshal([]byte(review.Content), &snapshot))
	assert.Equal(t, 87, snapshot.Score)
	assert.Equal(t, owner.UserID, snapshot.ReviewerID)
	assert.Equal(t, result.ID, snapshot.ResultID)

	replay, err := s.SubmitQualityReview(ctx, owner.UserID, run.TeamID, plan.ID, result.ID, reviewInput)
	require.NoError(t, err)
	assert.Equal(t, review, replay)
	changed := reviewInput
	changed.Score = 86
	_, err = s.SubmitQualityReview(ctx, owner.UserID, run.TeamID, plan.ID, result.ID, changed)
	requireTeamContextError(t, err, "team_evaluation_quality_conflict")
	_, err = s.ReadQualityReview(ctx, owner.UserID+1, run.TeamID, plan.ID, result.ID, review.ID)
	assert.ErrorIs(t, err, model.ErrTeamNotFound)
	assert.ErrorIs(t, s.DB.Model(&model.TeamEvaluationQualityReview{}).Where("id = ?", review.ID).Update("digest", "changed").Error, model.ErrTeamEvaluationImmutable)
}
