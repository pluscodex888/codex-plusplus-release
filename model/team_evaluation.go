package model

import (
	"errors"

	"gorm.io/gorm"
)

var ErrTeamEvaluationImmutable = errors.New("team evaluation records are immutable")

type TeamEvaluationPlan struct {
	ID                string `gorm:"primaryKey;size:64"`
	UserID            int    `gorm:"uniqueIndex:idx_team_eval_request,priority:1"`
	TeamID            int64  `gorm:"uniqueIndex:idx_team_eval_request,priority:2"`
	ProjectID         string `gorm:"size:64;index"`
	RunID             string `gorm:"size:64;uniqueIndex"`
	IdempotencyKey    string `gorm:"size:128;uniqueIndex:idx_team_eval_request,priority:3"`
	RequestDigest     string `gorm:"size:64"`
	Digest            string `gorm:"size:64"`
	Content           TeamDocument
	DocumentVersionID string `gorm:"size:64"`
	CreatedAt         int64
}

func (*TeamEvaluationPlan) BeforeUpdate(*gorm.DB) error { return ErrTeamEvaluationImmutable }
func (*TeamEvaluationPlan) BeforeDelete(*gorm.DB) error { return ErrTeamEvaluationImmutable }

type TeamEvaluationResult struct {
	ID                string `gorm:"primaryKey;size:64"`
	PlanID            string `gorm:"size:64;uniqueIndex:idx_team_eval_result,priority:1"`
	IdempotencyKey    string `gorm:"size:128;uniqueIndex:idx_team_eval_result,priority:2"`
	Digest            string `gorm:"size:64"`
	Content           TeamDocument
	DocumentVersionID string `gorm:"size:64"`
	CreatedAt         int64
}

func (*TeamEvaluationResult) BeforeUpdate(*gorm.DB) error { return ErrTeamEvaluationImmutable }
func (*TeamEvaluationResult) BeforeDelete(*gorm.DB) error { return ErrTeamEvaluationImmutable }

// TeamEvaluationQualityReview is an independent review of a delivered result.
// It is deliberately separate from TeamEvaluationResult: usage/cost/time are
// observations, while quality is a reviewer assertion with its own evidence.
type TeamEvaluationQualityReview struct {
	ID                string `gorm:"primaryKey;size:64"`
	UserID            int    `gorm:"index"`
	TeamID            int64  `gorm:"index"`
	ProjectID         string `gorm:"size:64;index"`
	PlanID            string `gorm:"size:64;index"`
	ResultID          string `gorm:"size:64;index;uniqueIndex:idx_team_eval_quality,priority:1"`
	ReviewerID        int    `gorm:"index"`
	ReviewerRole      string `gorm:"size:64"`
	IdempotencyKey    string `gorm:"size:128;uniqueIndex:idx_team_eval_quality,priority:2"`
	RequestDigest     string `gorm:"size:64"`
	Digest            string `gorm:"size:64"`
	Content           TeamDocument
	DocumentVersionID string `gorm:"size:64"`
	CreatedAt         int64
}

func (*TeamEvaluationQualityReview) BeforeUpdate(*gorm.DB) error { return ErrTeamEvaluationImmutable }
func (*TeamEvaluationQualityReview) BeforeDelete(*gorm.DB) error { return ErrTeamEvaluationImmutable }
