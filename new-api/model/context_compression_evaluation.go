package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"regexp"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrCompressionEvaluationInvalid  = errors.New("compression_evaluation_invalid")
	ErrCompressionEvaluationConflict = errors.New("compression_evaluation_conflict")
	ErrCompressionEvaluationStore    = errors.New("compression_evaluation_store_unavailable")
	compressionEvaluationLabel       = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_./:@+\-]{0,191}$`)
)

// Metadata only: no source text, generated text, response, credential, media,
// free-form exception or session body is accepted by this schema.
type ContextCompressionEvaluation struct {
	ID                    string `gorm:"primaryKey;size:64"`
	RunID                 string `gorm:"size:128;not null;index:idx_compression_eval_run"`
	Arm                   string `gorm:"size:16;not null"`
	SampleSHA256          string `gorm:"size:64;not null;index:idx_compression_eval_sample"`
	SampleMode            string `gorm:"size:40;not null"`
	TargetRatePPM         int64  `gorm:"not null"`
	PipelineVersion       string `gorm:"size:192;not null"`
	Model                 string `gorm:"size:192;not null"`
	ModelRevision         string `gorm:"size:192;not null"`
	Tokenizer             string `gorm:"size:192;not null"`
	SourceEvidenceSHA256  string `gorm:"size:64;not null"`
	InputSHA256           string `gorm:"size:64;not null"`
	OutputSHA256          string `gorm:"size:64"`
	InputBytes            int64  `gorm:"not null"`
	OutputBytes           *int64
	InputTokens           *int64
	OutputTokens          *int64
	WallMS                *int64
	CPUMS                 *int64
	PeakRSSBytes          *int64
	ExactLiteralTotal     *int64
	ExactLiteralMissing   *int64
	Status                string `gorm:"size:16;not null"`
	ReasonCode            string `gorm:"size:40;not null"`
	ScorerRan             bool   `gorm:"not null"`
	ResultSHA256          string `gorm:"size:64;not null"`
	QualityStatus         string `gorm:"size:16;not null"`
	QualityScore          *float64
	QualityPassed         *bool
	Evaluator             string `gorm:"size:192"`
	EvaluatorVersion      string `gorm:"size:192"`
	QualityEvidenceSHA256 string `gorm:"size:64"`
	QualityReasonCode     string `gorm:"size:40"`
	QualitySHA256         string `gorm:"size:64"`
	CreatedAt             int64  `gorm:"not null;autoCreateTime:false"`
	EvaluatedAt           *int64 `gorm:"autoUpdateTime:false"`
}

type ContextCompressionArm struct {
	Arm                 string `json:"arm"`
	InputSHA256         string `json:"input_sha256"`
	OutputSHA256        string `json:"output_sha256"`
	InputBytes          int64  `json:"input_bytes"`
	OutputBytes         *int64 `json:"output_bytes"`
	InputTokens         *int64 `json:"input_tokens"`
	OutputTokens        *int64 `json:"output_tokens"`
	WallMS              *int64 `json:"wall_ms"`
	CPUMS               *int64 `json:"cpu_ms"`
	PeakRSSBytes        *int64 `json:"peak_rss_bytes"`
	ExactLiteralTotal   *int64 `json:"exact_literal_total"`
	ExactLiteralMissing *int64 `json:"exact_literal_missing"`
	Status              string `json:"status"`
	ReasonCode          string `json:"reason_code"`
	ScorerRan           bool   `json:"scorer_ran"`
}

// One run compares the same sample, target rate, model and tokenizer. Missing
// arms must be represented explicitly as skipped/failed, never omitted/pass.
type ContextCompressionComparison struct {
	RunID                string                  `json:"run_id"`
	SampleSHA256         string                  `json:"sample_sha256"`
	SampleMode           string                  `json:"sample_mode"`
	TargetRatePPM        int64                   `json:"target_rate_ppm"`
	PipelineVersion      string                  `json:"pipeline_version"`
	Model                string                  `json:"model"`
	ModelRevision        string                  `json:"model_revision"`
	Tokenizer            string                  `json:"tokenizer"`
	SourceEvidenceSHA256 string                  `json:"source_evidence_sha256"`
	Arms                 []ContextCompressionArm `json:"arms"`
}

type ContextCompressionQuality struct {
	ID               string  `json:"id"`
	ResultSHA256     string  `json:"result_sha256"`
	Evaluator        string  `json:"evaluator"`
	EvaluatorVersion string  `json:"evaluator_version"`
	EvidenceSHA256   string  `json:"evidence_sha256"`
	ReasonCode       string  `json:"reason_code"`
	Score            float64 `json:"score"`
	Passed           bool    `json:"passed"`
}

type ContextCompressionEvaluationStore struct {
	db  *gorm.DB
	now func() time.Time
}

func NewContextCompressionEvaluationStore(db *gorm.DB) *ContextCompressionEvaluationStore {
	return &ContextCompressionEvaluationStore{db: db, now: time.Now}
}

func compressionEvaluationDigest(s string) bool {
	b, e := hex.DecodeString(s)
	return e == nil && len(b) == 32 && hex.EncodeToString(b) == s
}

func compressionEvaluationHash(value any) (string, error) {
	raw, err := common.Marshal(value)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// Normalize validates and deep-copies metadata before a caller returns to its
// business request. The copy prevents later mutation of nullable metrics.
func NormalizeContextCompressionComparison(input ContextCompressionComparison) (ContextCompressionComparison, error) {
	return normalizeContextCompressionEvaluation(input, 4)
}

// A production observation records only the arm that actually ran. Absence of
// the other three arms is not a skipped experiment or a fabricated measurement.
func NormalizeContextCompressionObservation(input ContextCompressionComparison) (ContextCompressionComparison, error) {
	if input.SampleMode != "production_shadow" {
		return ContextCompressionComparison{}, ErrCompressionEvaluationInvalid
	}
	return normalizeContextCompressionEvaluation(input, 1)
}

func normalizeContextCompressionEvaluation(input ContextCompressionComparison, arms int) (ContextCompressionComparison, error) {
	var zero ContextCompressionComparison
	if !compressionEvaluationLabel.MatchString(input.RunID) || len(input.RunID) > 128 || !compressionEvaluationDigest(input.SampleSHA256) || !compressionEvaluationDigest(input.SourceEvidenceSHA256) || input.TargetRatePPM < 1 || input.TargetRatePPM > 1000000 || len(input.Arms) != arms {
		return zero, ErrCompressionEvaluationInvalid
	}
	if input.SampleMode != "synthetic_parallel_manual" && input.SampleMode != "production_shadow" && input.SampleMode != "offline_regression" {
		return zero, ErrCompressionEvaluationInvalid
	}
	for _, v := range []string{input.PipelineVersion, input.Model, input.ModelRevision, input.Tokenizer} {
		if !compressionEvaluationLabel.MatchString(v) {
			return zero, ErrCompressionEvaluationInvalid
		}
	}
	seen := map[string]bool{}
	for _, arm := range input.Arms {
		switch arm.Arm {
		case "zh_full", "en_full", "zh_summary", "en_summary":
		default:
			return zero, ErrCompressionEvaluationInvalid
		}
		if seen[arm.Arm] || !compressionEvaluationDigest(arm.InputSHA256) || arm.InputBytes < 0 {
			return zero, ErrCompressionEvaluationInvalid
		}
		seen[arm.Arm] = true
		for _, v := range []*int64{arm.OutputBytes, arm.InputTokens, arm.OutputTokens, arm.WallMS, arm.CPUMS, arm.PeakRSSBytes, arm.ExactLiteralTotal, arm.ExactLiteralMissing} {
			if v != nil && *v < 0 {
				return zero, ErrCompressionEvaluationInvalid
			}
		}
		if (arm.ExactLiteralTotal == nil) != (arm.ExactLiteralMissing == nil) ||
			(arm.ExactLiteralTotal != nil && *arm.ExactLiteralMissing > *arm.ExactLiteralTotal) {
			return zero, ErrCompressionEvaluationInvalid
		}
		switch arm.ReasonCode {
		case "scored", "no_reduction", "protected_retained", "inference_failed", "candidate_rejected", "not_sampled", "not_supported", "source_unavailable", "budget_exceeded", "execution_failed":
		default:
			return zero, ErrCompressionEvaluationInvalid
		}
		switch arm.Status {
		case "scored":
			if !arm.ScorerRan || arm.ReasonCode != "scored" || arm.OutputBytes == nil || !compressionEvaluationDigest(arm.OutputSHA256) {
				return zero, ErrCompressionEvaluationInvalid
			}
		case "applied":
			if !arm.ScorerRan || (arm.ReasonCode != "scored" && arm.ReasonCode != "candidate_rejected" && arm.ReasonCode != "inference_failed") || arm.OutputBytes == nil || *arm.OutputBytes >= arm.InputBytes || !compressionEvaluationDigest(arm.OutputSHA256) {
				return zero, ErrCompressionEvaluationInvalid
			}
		case "retained", "fallback":
			if arm.OutputBytes == nil || *arm.OutputBytes != arm.InputBytes || arm.OutputSHA256 != arm.InputSHA256 {
				return zero, ErrCompressionEvaluationInvalid
			}
			if arm.ReasonCode != "no_reduction" && arm.ReasonCode != "protected_retained" && arm.ReasonCode != "inference_failed" && arm.ReasonCode != "candidate_rejected" && arm.ReasonCode != "execution_failed" {
				return zero, ErrCompressionEvaluationInvalid
			}
		case "skipped", "failed":
			if arm.OutputSHA256 != "" || arm.OutputBytes != nil || arm.OutputTokens != nil || arm.ExactLiteralTotal != nil {
				return zero, ErrCompressionEvaluationInvalid
			}
			if arm.ReasonCode == "scored" || arm.ReasonCode == "no_reduction" || arm.ReasonCode == "protected_retained" {
				return zero, ErrCompressionEvaluationInvalid
			}
		default:
			return zero, ErrCompressionEvaluationInvalid
		}
	}
	raw, err := common.Marshal(input)
	if err != nil {
		return zero, ErrCompressionEvaluationInvalid
	}
	var copy ContextCompressionComparison
	if common.DecodeJsonStrict(raw, &copy) != nil {
		return zero, ErrCompressionEvaluationInvalid
	}
	return copy, nil
}

// All four rows are inserted atomically, with immutable result identities. A
// retry of the same run is idempotent; changed observations require a new run.
func (s *ContextCompressionEvaluationStore) PutComparison(ctx context.Context, input ContextCompressionComparison) ([]ContextCompressionEvaluation, error) {
	input, err := NormalizeContextCompressionComparison(input)
	if err != nil {
		return nil, err
	}
	return s.put(ctx, input)
}

func (s *ContextCompressionEvaluationStore) PutObservation(ctx context.Context, input ContextCompressionComparison) ([]ContextCompressionEvaluation, error) {
	input, err := NormalizeContextCompressionObservation(input)
	if err != nil {
		return nil, err
	}
	return s.put(ctx, input)
}

func (s *ContextCompressionEvaluationStore) put(ctx context.Context, input ContextCompressionComparison) ([]ContextCompressionEvaluation, error) {
	if s == nil || s.db == nil || s.now == nil {
		return nil, ErrCompressionEvaluationStore
	}
	stamp := s.now().UnixMilli()
	if stamp <= 0 {
		return nil, ErrCompressionEvaluationStore
	}
	rows := make([]ContextCompressionEvaluation, 0, len(input.Arms))
	for _, a := range input.Arms {
		id, err := compressionEvaluationHash([]string{"context-compression-evaluation-v1", input.RunID, a.Arm})
		if err != nil {
			return nil, err
		}
		identity := input
		identity.Arms = []ContextCompressionArm{a}
		result, err := compressionEvaluationHash(identity)
		if err != nil {
			return nil, err
		}
		rows = append(rows, ContextCompressionEvaluation{ID: id, RunID: input.RunID, Arm: a.Arm, SampleSHA256: input.SampleSHA256, SampleMode: input.SampleMode, TargetRatePPM: input.TargetRatePPM, PipelineVersion: input.PipelineVersion, Model: input.Model, ModelRevision: input.ModelRevision, Tokenizer: input.Tokenizer, SourceEvidenceSHA256: input.SourceEvidenceSHA256, InputSHA256: a.InputSHA256, OutputSHA256: a.OutputSHA256, InputBytes: a.InputBytes, OutputBytes: a.OutputBytes, InputTokens: a.InputTokens, OutputTokens: a.OutputTokens, WallMS: a.WallMS, CPUMS: a.CPUMS, PeakRSSBytes: a.PeakRSSBytes, ExactLiteralTotal: a.ExactLiteralTotal, ExactLiteralMissing: a.ExactLiteralMissing, Status: a.Status, ReasonCode: a.ReasonCode, ScorerRan: a.ScorerRan, ResultSHA256: result, QualityStatus: "pending", CreatedAt: stamp})
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for i := range rows {
			want := rows[i]
			if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoNothing: true}).Create(&want).Error; err != nil {
				return err
			}
			var actual ContextCompressionEvaluation
			if err := tx.Where("id = ?", want.ID).Take(&actual).Error; err != nil {
				return err
			}
			if actual.ResultSHA256 != want.ResultSHA256 {
				return ErrCompressionEvaluationConflict
			}
			rows[i] = actual
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func (s *ContextCompressionEvaluationStore) Evaluate(ctx context.Context, q ContextCompressionQuality) error {
	if s == nil || s.db == nil {
		return ErrCompressionEvaluationStore
	}
	if !compressionEvaluationDigest(q.ID) || !compressionEvaluationDigest(q.ResultSHA256) || !compressionEvaluationDigest(q.EvidenceSHA256) || !compressionEvaluationLabel.MatchString(q.Evaluator) || !compressionEvaluationLabel.MatchString(q.EvaluatorVersion) || math.IsNaN(q.Score) || math.IsInf(q.Score, 0) || q.Score < 0 || q.Score > 1 {
		return ErrCompressionEvaluationInvalid
	}
	switch q.ReasonCode {
	case "manual_review", "exact_recall_probe", "relation_probe", "regression_suite":
	default:
		return ErrCompressionEvaluationInvalid
	}
	qualitySHA, err := compressionEvaluationHash(q)
	if err != nil {
		return err
	}
	stamp := s.now().UnixMilli()
	query := s.db.WithContext(ctx).Model(&ContextCompressionEvaluation{}).Where("id = ? AND result_sha256 = ? AND quality_status = ? AND status IN ?", q.ID, q.ResultSHA256, "pending", []string{"scored", "applied", "retained", "fallback"})
	if q.Passed {
		// Unknown literal coverage does not become a pass on its own. An actual
		// evaluator may decide it; already observed losses cannot be overridden.
		query = query.Where("exact_literal_missing IS NULL OR exact_literal_missing = ?", 0)
	}
	result := query.Updates(map[string]any{"quality_status": "evaluated", "quality_score": q.Score, "quality_passed": q.Passed, "evaluator": q.Evaluator, "evaluator_version": q.EvaluatorVersion, "quality_evidence_sha256": q.EvidenceSHA256, "quality_reason_code": q.ReasonCode, "quality_sha256": qualitySHA, "evaluated_at": stamp})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 1 {
		return nil
	}
	var row ContextCompressionEvaluation
	if err := s.db.WithContext(ctx).Where("id = ?", q.ID).Take(&row).Error; err != nil {
		return err
	}
	if row.ResultSHA256 == q.ResultSHA256 && row.QualityStatus == "evaluated" && row.QualitySHA256 == qualitySHA {
		return nil
	}
	return ErrCompressionEvaluationConflict
}

func (s *ContextCompressionEvaluationStore) ReadComparison(ctx context.Context, runID string) ([]ContextCompressionEvaluation, error) {
	if s == nil || s.db == nil {
		return nil, ErrCompressionEvaluationStore
	}
	if !compressionEvaluationLabel.MatchString(runID) || len(runID) > 128 {
		return nil, ErrCompressionEvaluationInvalid
	}
	var rows []ContextCompressionEvaluation
	err := s.db.WithContext(ctx).Where("run_id = ?", runID).Order("arm ASC").Find(&rows).Error
	return rows, err
}
