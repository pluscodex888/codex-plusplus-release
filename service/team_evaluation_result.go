package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The immutable project completion event closes the clock. Capturing a result
// later, updating the run, or reading it again must never lengthen a trial.
type TeamEvaluationWallClock struct {
	StartedAt          int64 `json:"started_at"`
	CompletedAt        int64 `json:"completed_at"`
	CompletionSequence int64 `json:"completion_sequence"`
	StartedModelSteps  int   `json:"started_model_steps"`
}

type TeamEvaluationResultSnapshot struct {
	Schema          string                      `json:"schema"`
	PlanID          string                      `json:"plan_id"`
	PlanDigest      string                      `json:"plan_sha256"`
	ProjectID       string                      `json:"project_id"`
	RunID           string                      `json:"run_id"`
	RunState        string                      `json:"run_state"`
	PriceFrozenAt   int64                       `json:"price_frozen_at"`
	CapturedAt      int64                       `json:"captured_at"`
	BudgetExceeded  bool                        `json:"budget_exceeded"`
	BudgetChanged   bool                        `json:"budget_changed"`
	RunSettledQuota int64                       `json:"run_settled_quota"`
	Totals          dto.TeamUsageTotals         `json:"totals"`
	Steps           []dto.TeamUsageStep         `json:"steps"`
	Comparison      *dto.TeamUsageCompareResult `json:"comparison"`
	WallClock       *TeamEvaluationWallClock    `json:"wall_clock,omitempty"`
}

func (s TeamEvaluationService) ReadResult(ctx context.Context, userID int, teamID int64, planID, id string) (*TeamEvaluationView, error) {
	var plan model.TeamEvaluationPlan
	if err := s.DB.WithContext(ctx).Where("id = ? AND user_id = ? AND team_id = ?", planID, userID, teamID).First(&plan).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, model.ErrTeamNotFound
		}
		return nil, err
	}
	var result model.TeamEvaluationResult
	if err := s.DB.WithContext(ctx).Where("id = ? AND plan_id = ?", id, plan.ID).First(&result).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, model.ErrTeamNotFound
		}
		return nil, err
	}
	return s.view(ctx, result.ID, plan.ProjectID, result.Digest, result.Content, result.DocumentVersionID)
}

// Capture is an observation, not an execution, independent score or acceptance.
// Every capture has a stable idempotency key and retains the complete source
// cohort. Replaying it does not incorporate subsequent ledger reconciliation.
func (s TeamEvaluationService) Capture(ctx context.Context, userID int, teamID int64, planID, key string) (*TeamEvaluationView, error) {
	if !validTeamEvaluationText(key, 128) {
		return nil, teamProtocolError("team_evaluation_invalid", 400, "capture idempotency key required")
	}
	var plan model.TeamEvaluationPlan
	var result model.TeamEvaluationResult
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("id = ? AND user_id = ? AND team_id = ?", planID, userID, teamID).First(&plan).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return model.ErrTeamNotFound
			}
			return err
		}
		var project model.TeamProject
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND user_id = ? AND team_id = ?", plan.ProjectID, userID, teamID).First(&project).Error; err != nil {
			return err
		}
		err := tx.Where("plan_id = ? AND idempotency_key = ?", plan.ID, key).First(&result).Error
		if err == nil {
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var definition TeamEvaluationDefinition
		if TeamBytesDigest([]byte(plan.Content)) != plan.Digest || common.Unmarshal([]byte(plan.Content), &definition) != nil || definition.Schema != "team-evaluation-plan/v1" {
			return model.ErrTeamSnapshotInvalid
		}
		var run model.TeamRun
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND user_id = ? AND team_id = ? AND project_id = ? AND owner_key = ?", plan.RunID, userID, teamID, plan.ProjectID, project.OwnerKey).First(&run).Error; err != nil {
			return err
		}
		if run.SettledQuota < 0 || run.ReservedQuota < 0 || run.StartedModelSteps < 0 {
			return teamProtocolError("team_usage_ledger_invalid", 409, "negative execution accounting requires reconciliation")
		}
		asOf := time.Now().Unix()
		filter := TeamUsageFilter{Start: run.CreatedAt, End: asOf + 1, RunID: run.ID}
		rows, err := (TeamUsageService{DB: tx}).rows(ctx, userID, teamID, filter)
		if err != nil {
			return err
		}
		comparison, err := compareTeamUsageRows(teamID, filter, definition.Input.Models, rows, definition.resolve)
		if err != nil {
			return err
		}
		comparison.AsOf = asOf
		comparison.Assumption = "same recorded token categories; target prices frozen in this evaluation plan; excluded inputs remain visible; estimates are not payments or promises of equal quality, tokenization or cache hits"
		for i := range comparison.Comparisons {
			for j := range comparison.Comparisons[i].Prices {
				comparison.Comparisons[i].Prices[j].CapturedAt = definition.FrozenAt
			}
		}
		acc := &usageAccumulator{}
		for _, row := range rows {
			if err := acc.add(row); err != nil {
				return err
			}
		}
		snapshot := TeamEvaluationResultSnapshot{Schema: "team-evaluation-result/v1", PlanID: plan.ID, PlanDigest: plan.Digest, ProjectID: plan.ProjectID, RunID: run.ID, RunState: run.State, PriceFrozenAt: definition.FrozenAt, CapturedAt: asOf, RunSettledQuota: run.SettledQuota, Totals: acc.total, Steps: rows, Comparison: comparison, BudgetExceeded: (run.SettledQuota > definition.MaxCostQuota || run.ReservedQuota > definition.MaxCostQuota-run.SettledQuota) || run.StartedModelSteps > definition.MaxModelSteps, BudgetChanged: run.MaxCostQuota != definition.MaxCostQuota || run.MaxModelSteps != definition.MaxModelSteps}
		if scale := definition.Input.ScoringScale; scale != nil && scale.Schema == teamEvaluationLinearWall && run.State == "completed" {
			var completions []model.TeamRunEvent
			if err := tx.Select("sequence", "created_at").Where("run_id = ? AND kind = ?", run.ID, "project.completed").
				Limit(2).Find(&completions).Error; err != nil {
				return err
			}
			// Ambiguous or absent completion keeps the capture readable but unscored.
			if len(completions) == 1 && completions[0].Sequence > 0 && completions[0].Sequence <= run.EventSequence {
				snapshot.WallClock = &TeamEvaluationWallClock{
					StartedAt: run.CreatedAt, CompletedAt: completions[0].CreatedAt,
					CompletionSequence: completions[0].Sequence, StartedModelSteps: run.StartedModelSteps,
				}
			}
		}
		body, err := common.Marshal(snapshot)
		if err != nil {
			return err
		}
		text := string(body)
		result = model.TeamEvaluationResult{ID: common.GetUUID(), PlanID: plan.ID, IdempotencyKey: key, Digest: TeamBytesDigest(body), Content: model.TeamDocument(text), CreatedAt: asOf}
		doc, err := (TeamProjectDocumentService{DB: tx}).ReceiveInline(ctx, userID, plan.ProjectID, TeamProjectDocumentInput{LogicalPath: "evaluations/" + plan.ID + "/results/" + result.ID + ".json", Kind: "evaluation_result", Content: &text, ContentSHA256: result.Digest, ContentType: "application/json"})
		if err != nil {
			return err
		}
		result.DocumentVersionID = doc.ID
		return tx.Create(&result).Error
	})
	if err != nil {
		return nil, err
	}
	return s.ReadResult(ctx, userID, teamID, plan.ID, result.ID)
}
