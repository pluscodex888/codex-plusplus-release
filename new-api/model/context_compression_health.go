package model

import (
	"context"
	"time"
)

// CompressionHealthSample deliberately excludes history, identifiers and model
// error bodies. A bounded sample is not a count of all production requests.
type CompressionHealthSample struct {
	Status            string `json:"status"`
	ReasonCode        string `json:"reason_code"`
	ScorerRan         bool   `json:"scorer_ran"`
	QualityStatus     string `json:"quality_status"`
	QualityPassed     *bool  `json:"quality_passed"`
	QualityReasonCode string `json:"quality_reason_code"`
	CreatedAt         int64  `json:"created_at"`
	EvaluatedAt       *int64 `json:"evaluated_at"`
}

func ReadContextCompressionHealthSamples(ctx context.Context, now time.Time) ([]CompressionHealthSample, error) {
	if DB == nil {
		return nil, ErrCompressionEvaluationStore
	}
	var rows []CompressionHealthSample
	err := DB.WithContext(ctx).Model(&ContextCompressionEvaluation{}).
		Select("status, reason_code, scorer_ran, quality_status, quality_passed, quality_reason_code, created_at, evaluated_at").
		Where("sample_mode = ? AND created_at >= ?", "production_shadow", now.Add(-24*time.Hour).UnixMilli()).
		Order("created_at DESC").Order("id DESC").Limit(100).Find(&rows).Error
	if err != nil {
		return nil, ErrCompressionEvaluationStore
	}
	return rows, nil
}
