package service

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type TeamEvaluationStartRequest struct {
	Start      dto.TeamStartRequest `json:"start"`
	Evaluation TeamEvaluationInput  `json:"evaluation"`
}

type TeamEvaluationStarted struct {
	Run        *dto.TeamRunAccepted `json:"run"`
	Evaluation *TeamEvaluationView  `json:"evaluation"`
}

// StartEvaluation commits the run and its evaluation before any consumer can
// dispatch it. The caller may enqueue only after this transaction returns.
func (s TeamRunService) StartEvaluation(ctx context.Context, owner TeamOwner, input TeamEvaluationStartRequest, resolve TeamUsagePriceResolver) (*TeamEvaluationStarted, error) {
	if input.Evaluation.RunID != "" || input.Start.WorkstreamProtocol != "" || input.Start.ParentRunID != "" {
		return nil, teamProtocolError("team_evaluation_start_invalid", 400, "evaluation requires a distinct new root run")
	}
	receipt, err := (TeamContextService{DB: s.DB}).Read(ctx, owner, input.Start.ContextReceiptID)
	if err != nil {
		return nil, err
	}
	definition := input.Evaluation
	definition.RunID = "pending-new-run"
	if err := validateTeamEvaluationInput(owner.UserID, receipt.TeamID, definition); err != nil {
		return nil, err
	}
	raw, err := common.Marshal(input.Start)
	if err != nil {
		return nil, err
	}
	digest, err := TeamJSONDigest(raw)
	if err != nil {
		return nil, err
	}
	ownerKey := teamScopeKey(owner.UserID, owner.AnswerUserID)
	var turn model.TeamRunTurn
	err = s.DB.WithContext(ctx).Where("owner_key = ? AND project_id = ? AND session_id = ? AND (idempotency_key = ? OR client_turn_id = ?)", ownerKey, receipt.ProjectID, receipt.SessionID, input.Start.IdempotencyKey, input.Start.ClientTurnID).First(&turn).Error
	if err == nil {
		accepted, err := s.replayTurn(ctx, owner, turn, digest)
		if err != nil {
			return nil, err
		}
		var plan model.TeamEvaluationPlan
		if err := s.DB.WithContext(ctx).Where("run_id = ? AND user_id = ? AND team_id = ?", accepted.RunID, owner.UserID, receipt.TeamID).First(&plan).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, teamProtocolError("team_evaluation_existing_run", 409, "existing ordinary run cannot become a retrospective evaluation")
			}
			return nil, err
		}
		if plan.IdempotencyKey != definition.IdempotencyKey {
			return nil, teamProtocolError("team_evaluation_conflict", 409, "run already has a different evaluation identity")
		}
		definition.RunID = accepted.RunID
		// Existing plans replay without a live price resolver, even after execution.
		view, err := (TeamEvaluationService{DB: s.DB}).Freeze(ctx, owner.UserID, receipt.TeamID, definition, nil)
		if err != nil {
			return nil, err
		}
		return &TeamEvaluationStarted{Run: accepted, Evaluation: view}, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	var config model.TeamExecutionSnapshot
	err = s.DB.WithContext(ctx).Table("team_execution_snapshots AS snapshot").Select("snapshot.*").Joins("JOIN teams ON teams.id = snapshot.team_id AND teams.execution_config_revision = snapshot.execution_config_revision").Where("teams.id = ? AND teams.user_id = ?", receipt.TeamID, owner.UserID).Take(&config).Error
	if err != nil {
		return nil, err
	}
	var execution model.TeamExecutionConfig
	if TeamBytesDigest([]byte(config.ConfigJSON)) != config.Digest || common.Unmarshal([]byte(config.ConfigJSON), &execution) != nil || len(execution.Roles) == 0 || len(execution.Roles) > 16 {
		return nil, model.ErrTeamSnapshotInvalid
	}
	if resolve == nil {
		return nil, teamProtocolError("team_evaluation_price_unavailable", 422, "verified candidate prices required")
	}
	type quote struct {
		Price types.PriceData
		Group string
	}
	quotes := map[[2]string]quote{}
	// Ordinary pricing may query the global pool: keep it outside the write transaction.
	for _, name := range definition.Models {
		for _, role := range execution.Roles {
			key := [2]string{name, role.ReasoningEffort}
			if _, ok := quotes[key]; ok {
				continue
			}
			price, group, err := resolve(name, "", role.ReasoningEffort)
			if err != nil || group == "" || !validTeamUsagePrice(price) {
				return nil, teamProtocolError("team_evaluation_price_unavailable", 422, "candidate price cannot be frozen")
			}
			quotes[key] = quote{Price: price, Group: group}
		}
	}
	cached := func(name, _ string, effort string) (types.PriceData, string, error) {
		value, ok := quotes[[2]string{name, effort}]
		if !ok {
			return types.PriceData{}, "", model.ErrTeamSnapshotInvalid
		}
		return value.Price, value.Group, nil
	}
	var result TeamEvaluationStarted
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var project model.TeamProject
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", receipt.ProjectID, ownerKey).First(&project).Error; err != nil {
			return err
		}
		if project.ActiveRunID != "" {
			return teamProtocolError("team_evaluation_project_busy", 409, "new evaluation cannot amend an existing active run; retry the original evaluation key to recover")
		}
		local := s
		local.DB = tx
		accepted, err := local.Start(ctx, owner, input.Start)
		if err != nil {
			return err
		}
		if accepted.Amendment || accepted.State != "planning" {
			return teamProtocolError("team_evaluation_start_invalid", 409, "evaluation requires an unstarted root run")
		}
		run, err := local.Read(ctx, owner, accepted.RunID)
		if err != nil {
			return err
		}
		if run.ConfigSnapshotDigest != config.Digest {
			return model.ErrTeamSnapshotInvalid
		}
		definition.RunID = accepted.RunID
		view, err := (TeamEvaluationService{DB: tx}).Freeze(ctx, owner.UserID, receipt.TeamID, definition, cached)
		if err != nil {
			return err
		}
		result = TeamEvaluationStarted{Run: accepted, Evaluation: view}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}
