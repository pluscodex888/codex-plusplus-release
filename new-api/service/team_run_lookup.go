package service

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// LookupStart resolves a lost run_start receipt without creating a run,
// enqueueing a planner, changing a budget, or replaying an external effect.
// The caller supplies its original frozen start body so the same DTO digest
// checks identity without returning private input or allowing replacement.
func (s TeamRunService) LookupStart(ctx context.Context, owner TeamOwner, request dto.TeamStartRequest) (*dto.TeamRunAccepted, error) {
	if owner.UserID <= 0 || owner.AnswerUserID == "" {
		return nil, teamProtocolError("team_auth_required", 401, "authenticated owner is required")
	}
	if !validTeamIdentifier(request.ContextReceiptID) || !validTeamIdentifier(request.ClientTurnID) || !validTeamIdentifier(request.IdempotencyKey) || len(request.Input) == 0 || len(request.Input) > dto.TeamHistoryByteBudget || common.ValidateJSONNoDuplicateObjectKeys(request.Input) != nil {
		return nil, teamProtocolError("team_run_invalid", 400, "invalid team turn lookup")
	}
	receipt, err := (TeamContextService{DB: s.DB}).Read(ctx, owner, request.ContextReceiptID)
	if err != nil {
		return nil, err
	}
	notFound := teamProtocolError("team_run_not_found", 404, "team run was not found")
	if receipt.ClientTurnID != request.ClientTurnID {
		return nil, notFound
	}
	var turn model.TeamRunTurn
	err = s.DB.WithContext(ctx).Where("owner_key = ? AND project_id = ? AND session_id = ? AND client_turn_id = ?", teamScopeKey(owner.UserID, owner.AnswerUserID), receipt.ProjectID, receipt.SessionID, request.ClientTurnID).First(&turn).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, notFound
	}
	if err != nil {
		return nil, err
	}
	raw, err := common.Marshal(request)
	if err != nil {
		return nil, err
	}
	digest, err := TeamJSONDigest(raw)
	if err != nil {
		return nil, err
	}
	return s.replayTurn(ctx, owner, turn, digest)
}
