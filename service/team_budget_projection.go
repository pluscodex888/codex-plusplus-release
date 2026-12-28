package service

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Read-only receipt of an already applied decision, never new budget authority.
type TeamAppliedBudgetAdjustment struct {
	Schema            string `json:"schema"`
	RunID             string `json:"run_id"`
	DecisionID        string `json:"decision_id"`
	EventSequence     int64  `json:"event_sequence"`
	PreviousMaxSteps  int    `json:"previous_max_model_steps"`
	MaxSteps          int    `json:"max_model_steps"`
	CostCap           int64  `json:"max_cost_quota"`
	StartedAtDecision int    `json:"started_model_steps_at_decision"`
	DecisionDigest    string `json:"decision_digest"`
}

func (s TeamPlannerService) AppliedBudgetAdjustment(ctx context.Context, owner TeamOwner, runID string) (*TeamAppliedBudgetAdjustment, error) {
	run, err := (TeamRunService{DB: s.DB}).Read(ctx, owner, runID)
	if err != nil {
		return nil, err
	}
	var event model.TeamRunEvent
	err = s.DB.WithContext(ctx).Where("run_id = ? AND kind = ?", runID, teamPlannerBudgetDecisionEvent).First(&event).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	invalid := teamProtocolError("team_budget_adjustment_invalid", 409, "applied budget decision does not match this run")
	var receipt TeamPlannerBudgetDecisionReceipt
	if common.DecodeJsonStrict([]byte(event.Payload), &receipt) != nil || receipt.Schema != "team-planner-budget-decision/v1" {
		return nil, invalid
	}
	d := receipt.Decision
	raw, err := common.Marshal(d)
	if err != nil {
		return nil, err
	}
	if TeamBytesDigest(raw) != receipt.DecisionDigest || d.RunID != run.ID || d.AuthorityRef == "" || d.DecisionID == "" || d.ExpectedMaxSteps < 1 || d.NewMaxSteps <= d.ExpectedMaxSteps || d.NewMaxSteps > 100 || d.NewMaxSteps != run.MaxModelSteps || d.UnchangedCostCap != run.MaxCostQuota || d.ExpectedStarted < 0 || d.ExpectedStarted > run.StartedModelSteps || run.StartedModelSteps > run.MaxModelSteps || event.Sequence > run.EventSequence || event.Sequence <= d.RejectionSequence || receipt.AppliedAt < d.IssuedAt || receipt.AppliedAt > d.ExpiresAt {
		return nil, invalid
	}
	var attempt model.TeamPlannerAttempt
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ? AND owner_key = ?", receipt.AttemptID, run.ID, run.OwnerKey).First(&attempt).Error; err != nil {
		return nil, err
	}
	if attempt.RequestDigest != receipt.RequestDigest || attempt.IdempotencyKey != "budget-decision:"+d.DecisionID {
		return nil, invalid
	}
	return &TeamAppliedBudgetAdjustment{Schema: "team-applied-budget-adjustment/v1", RunID: run.ID, DecisionID: d.DecisionID, EventSequence: event.Sequence, PreviousMaxSteps: d.ExpectedMaxSteps, MaxSteps: d.NewMaxSteps, CostCap: d.UnchangedCostCap, StartedAtDecision: d.ExpectedStarted, DecisionDigest: receipt.DecisionDigest}, nil
}
